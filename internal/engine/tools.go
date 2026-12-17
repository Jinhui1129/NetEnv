package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"netenv/guard"
	"netenv/internal/network"
	"netenv/internal/store"
)

// Use the same validated local daemon and only the two embedded files. Never
// send the working directory, credentials or arbitrary Dockerfiles to a build.
func guardContext() (*bytes.Buffer, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, part := range []struct{ name, body string }{{"Dockerfile", guard.Dockerfile}, {"guard.sh", guard.Script}} {
		data := strings.ReplaceAll(part.body, "\r\n", "\n")
		if err := tw.WriteHeader(&tar.Header{Name: part.name, Mode: 0644, Size: int64(len(data))}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(tw, data); err != nil {
			return nil, err
		}
	}
	return &buf, tw.Close()
}

var buildSlot = make(chan struct{}, 1)

func (s *Engine) buildGuard(ctx context.Context, out io.Writer, tag string) error {
	select {
	case buildSlot <- struct{}{}:
		defer func() { <-buildSlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, e := s.c.ImageInspect(ctx, tag); e == nil {
		return nil
	} else if !errdefs.IsNotFound(e) {
		return Unavailable
	}
	fmt.Fprintln(out, "构建网络保护镜像")
	data, e := guardContext()
	if e != nil {
		return MissingGuard
	}
	cmd := exec.CommandContext(ctx, "docker", "--host", s.c.DaemonHost(), "build", "--tag", tag, "-")
	cmd.Stdin = data
	if cmd.Run() != nil {
		return MissingGuard
	}
	if _, e = s.c.ImageInspect(ctx, tag); e != nil {
		return MissingGuard
	}
	return nil
}

type Usage struct {
	CPU        float64 `json:"cpu"`
	Memory     uint64  `json:"memory"`
	RX         uint64  `json:"rx"`
	TX         uint64  `json:"tx"`
	Generation int64   `json:"generation"`
}

func (s *Engine) Usage(ctx context.Context, v store.Env) (Usage, error) {
	result := Usage{Generation: v.Generation}
	if s.CheckOwner(v) != nil || v.Phase != store.Running {
		return result, store.Conflict
	}
	type sample struct {
		role string
		data container.StatsResponse
		err  error
	}
	ch := make(chan sample, 3)
	for _, role := range []string{"guard", "vpn", "browser"} {
		go func() {
			item := sample{role: role}
			defer func() { ch <- item }()
			x, e := s.inspect(ctx, v, role)
			if e != nil || !x.State.Running {
				item.err = Unavailable
				return
			}
			r, e := s.c.ContainerStats(ctx, x.ID, client.ContainerStatsOptions{IncludePreviousSample: true})
			if e != nil {
				item.err = Unavailable
				return
			}
			defer r.Body.Close()
			if json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&item.data) != nil {
				item.err = Unavailable
			}
		}()
	}
	for range 3 {
		a := <-ch
		if a.err != nil {
			return result, a.err
		}
		cur, prev := a.data.CPUStats, a.data.PreCPUStats
		if prev.SystemUsage != 0 && cur.SystemUsage > prev.SystemUsage && cur.CPUUsage.TotalUsage >= prev.CPUUsage.TotalUsage {
			result.CPU += float64(cur.CPUUsage.TotalUsage-prev.CPUUsage.TotalUsage) / float64(cur.SystemUsage-prev.SystemUsage) * float64(cur.OnlineCPUs) * 100
		}
		result.Memory += a.data.MemoryStats.Usage
		// Shared namespace. Count only the guard's external interface.
		if a.role == "guard" {
			nic := a.data.Networks["eth0"]
			result.RX = nic.RxBytes
			result.TX = nic.TxBytes
		}
	}
	return result, nil
}

// A single explicit probe uses its own disposable, guarded gateway. curl
// measures the request, excluding Docker setup. No unproxied fallback.
func (s *Engine) TestNode(ctx context.Context, n network.Node) (result map[string]any, err error) {
	if !n.Valid() {
		return nil, network.ErrNode
	}
	addr, e := network.PublicServer(ctx, n.Server)
	if e != nil {
		return nil, e
	}
	plan, e := proxyPlan(n, addr, false)
	if e != nil {
		return nil, e
	}
	defer clear(plan.config)
	for _, img := range []string{Guard, Mihomo} {
		if _, e = s.c.ImageInspect(ctx, img); e != nil {
			return nil, NeedImages
		}
	}
	v := store.Env{ID: store.ID(), Engine: s.ID, Operation: store.ID(), Generation: 1, Identity: "clash:probe"}
	bridge, e := s.bridge(ctx, v)
	if e != nil {
		return nil, e
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if s.Clean(clean, v) != nil {
			err = Cleanup
		}
	}()
	g, e := s.launch(ctx, v, "guard", plan.guardConfig(), guardHost(bridge))
	if e != nil {
		return nil, e
	}
	if waitGuard(ctx, s, v) != nil {
		return nil, Unsafe
	}
	cfg, h := mihomoTemplate(container.NetworkMode("container:"+g), false)
	id, e := s.launch(ctx, v, "vpn", cfg, h)
	if e != nil {
		return nil, e
	}
	if s.provision(ctx, id, plan.config) != nil || !s.pinNamespaceResolver(ctx, g) {
		return nil, ServiceFailed
	}
	if wait(ctx, func() bool { return s.vpnOK(ctx, v, g) == nil }) != nil {
		return nil, Timeout
	}
	if _, e = s.guardOK(ctx, v); e != nil {
		return nil, Unsafe
	}
	body, e := s.exec(ctx, g, "1000", "curl", "--disable", "--silent", "--proxy", proxyURL, "--noproxy", "", "--proto", "=https", "--max-time", "10", "--max-filesize", "1024", "--write-out", "|%{http_code}|%{time_total}", TraceURL)
	parts := strings.Split(body, "|")
	if e != nil || len(parts) != 3 || parts[1] != "200" {
		return nil, ProbeFailed
	}
	u, _ := parseURL(TraceURL)
	exit, e := decodeExit(u, parts[0])
	if e != nil {
		return nil, e
	}
	d, e := time.ParseDuration(parts[2] + "s")
	if e != nil {
		return nil, ProbeFailed
	}
	return map[string]any{"exit_ip": exit.IP, "country": exit.Country, "latency_ms": d.Milliseconds(), "observed_at": time.Now().UTC()}, nil
}
