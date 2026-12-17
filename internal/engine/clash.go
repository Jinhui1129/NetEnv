package engine

import (
	"context"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"netenv/guard"
	"netenv/internal/network"
	"netenv/internal/store"
)

const proxyURL = "http://127.0.0.1:17890"

func gatewayImage(v store.Env) string {
	if v.IsClash() {
		return Mihomo
	}
	return VPN
}

type gatewayPlan struct {
	useTUN    bool
	endpoint  netip.AddrPort
	transport string
	config    []byte
	host      string
	addr      netip.Addr
}

func (s *Engine) gateway(ctx context.Context, v store.Env) (gatewayPlan, error) {
	if !v.IsClash() {
		p, e := store.ReadProfile(s.db.ConfigFile(v))
		if e != nil || v.Identity != p.Identity {
			return gatewayPlan{}, Unsafe
		}
		return gatewayPlan{endpoint: p.Endpoint}, nil
	}
	n, err := s.db.ReadNode(v)
	if err != nil {
		return gatewayPlan{}, err
	}
	c, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	addr, err := network.PublicServer(c, n.Server)
	if err != nil {
		return gatewayPlan{}, err
	}
	return proxyPlan(n, addr, v.Prefs.TUN)
}

func proxyPlan(n network.Node, ip netip.Addr, useTUN bool) (gatewayPlan, error) {
	config, err := n.ProxyConfig(ip, useTUN)
	if err != nil {
		return gatewayPlan{}, err
	}
	return gatewayPlan{useTUN: useTUN, endpoint: netip.AddrPortFrom(ip, uint16(n.Port)), transport: n.Transport(), config: config, host: n.Server, addr: ip}, nil
}

func (plan gatewayPlan) guardHost(bridge string) *container.HostConfig {
	h := guardHost(bridge)
	if plan.useTUN {
		h.Devices = tun()
	}
	return h
}
func (plan gatewayPlan) guardConfig() *container.Config {
	cfg := guardConfig("install", plan.endpoint.Addr().String(), strconv.Itoa(int(plan.endpoint.Port())))
	if plan.config != nil {
		// Older guard images do not know the proxy mode. Supply the same audited
		// script from this build, and pass only numeric arguments + transport.
		cfg.Entrypoint = []string{"/bin/sh", "-c", strings.ReplaceAll(guard.Script, "\r\n", "\n"), "guard"}
		cfg.Cmd = append(cfg.Cmd, plan.transport)
		if plan.useTUN {
			cfg.Cmd = append(cfg.Cmd, "tun")
		}
	}
	return cfg
}

func mihomoTemplate(shared container.NetworkMode, useTUN bool) (*container.Config, *container.HostConfig) {
	cfg := &container.Config{
		Image: Mihomo, User: "65532:65532", Entrypoint: []string{"/bin/sh", "-ec"},
		Cmd: []string{"for i in $(seq 1 100); do if test -f /tmp/ready; then exec /mihomo -d /tmp -f /tmp/config.yaml; fi; sleep 0.2 2>/dev/null || sleep 1; done; exit 1"},
	}
	h := &container.HostConfig{NetworkMode: shared, CapDrop: []string{"ALL"}, ReadonlyRootfs: true,
		SecurityOpt: []string{"no-new-privileges:true"},
		Tmpfs:       map[string]string{"/tmp": "rw,noexec,nosuid,nodev,size=32m,mode=1777"},
		LogConfig:   container.LogConfig{Type: "none"},
	}
	if useTUN {
		h.Devices = tun()
	}
	return cfg, h
}

// Use a tmpfs inside the dedicated proxy container. Never put secrets in
// CLI arguments, the image, Docker environment variables, or browser mounts.
func (s *Engine) provision(ctx context.Context, id string, config []byte) error {
	r, err := s.c.ExecCreate(ctx, id, client.ExecCreateOptions{
		User:         "65532:65532",
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          []string{"/bin/sh", "-ec", "umask 077 && cat > /tmp/config.yaml && : > /tmp/ready"},
	})
	if err != nil {
		return ServiceFailed
	}
	stream, err := s.c.ExecAttach(ctx, r.ID, client.ExecAttachOptions{})
	if err != nil {
		return ServiceFailed
	}
	defer stream.Close()
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	defer stop()
	if _, err = stream.Conn.Write(config); err != nil {
		return ServiceFailed
	}
	if stream.CloseWrite() != nil {
		return ServiceFailed
	}
	if _, err = io.Copy(io.Discard, io.LimitReader(stream.Reader, 4096)); err != nil {
		return ServiceFailed
	}
	res, err := s.c.ExecInspect(ctx, r.ID, client.ExecInspectOptions{})
	if err != nil || res.Running || res.ExitCode != 0 {
		return ServiceFailed
	}
	return nil
}

func (s *Engine) tunReady(ctx context.Context, guardID string) error {
	// Check the actual packet path, including a live TUN consumer and local DNS.
	const check = `set -eu
ip -o link show dev tun0 | grep -q LOWER_UP
ip -4 route get 1.1.1.1 uid 1000 | grep -q 'dev tun0 '
ip -4 route get 1.1.1.1 uid 65532 | grep -q 'dev eth0 '
nslookup -retry=1 -timeout=1 -type=a netenv-check.invalid 127.0.0.1 | grep -q '^Address: 198[.]18[.]'`
	if _, err := s.exec(ctx, guardID, "0", "sh", "-c", check); err != nil {
		return Timeout
	}
	return nil
}

// Readiness is checked on every observation; the resolver is installed once at
// startup, because writing the namespace file on every poll costs an exec
// round-trip and would race a running browser.
func (s *Engine) proxyReady(ctx context.Context, guardID string) error {
	// Check only the loopback HTTP listener. A remote egress test is opt-in.
	code, e := s.exec(ctx, guardID, "1000", "curl", "--disable", "--silent", "--noproxy", "*", "--max-time", "2", "-o", "/dev/null", "-w", "%{http_code}", proxyURL+"/")
	if e != nil || code == "000" || len(code) != 3 {
		return Timeout
	}
	return nil
}

// pinNamespaceResolver makes the shared namespace resolve through loopback.
// A local TUN client can answer the namespace resolver with a Fake-IP address.
// The node host is pinned in the proxy config, so the resolver must not send
// names to a host DNS server; browser lookups go to the proxy, which resolves
// them on the node side. The guard installs the same file, but Docker's
// embedded resolver may still answer when it is absent or was replaced.
func (s *Engine) pinNamespaceResolver(ctx context.Context, guardID string) bool {
	if _, e := s.exec(ctx, guardID, "0", "sh", "-ec", "umask 022; printf 'nameserver 127.0.0.1\n' > /etc/resolv.conf"); e != nil {
		return false
	}
	out, e := s.exec(ctx, guardID, "0", "cat", "/etc/resolv.conf")
	return e == nil && strings.Contains(out, "127.0.0.1")
}
