// Package engine only connects to a local Docker daemon.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"netenv/internal/store"
)

const (
	Guard   = "netenv-guard:0.1.0-dev"
	Mihomo  = "metacubex/mihomo@sha256:7f176a7a6d3f7b6a96aef3c3c811962c58e95e2508f30f6d5fc4a1d9f5936c40"
	VPN     = "qmcgaw/gluetun@sha256:90cc66519b39d01d1c3e4a25e825a7eb58348173af5a985bab1a7074a91d6993"
	Browser = "linuxserver/chromium@sha256:669d4cd25ce58f2b06be2fb6db9b2443d338e34f753ef7280b520bd6139727be"
)

var (
	Unavailable    = errors.New("本机 Docker 不可用，请启动 Docker 并选择本地 Linux 容器")
	Unsupported    = errors.New("需要本机 x86-64 Linux 容器与 Docker Engine 28 或更新版本")
	Ownership      = errors.New("资源归属、配置或 Engine 身份不匹配，已拒绝操作")
	ProfileMissing = errors.New("找不到已登记的浏览器资料卷，请核对原 Docker 数据盘或从备份恢复")
	Unsafe         = errors.New("网络保护或浏览器认证未通过验证")
	NeedImages     = errors.New("测速需要网络保护和 Mihomo 镜像，请在运行检查中先准备镜像")
	MissingGuard   = errors.New("缺少网络保护镜像或构建失败，请检查 Docker 构建功能和网络后点击准备镜像")
	ImageFailed    = errors.New("镜像下载失败，请检查 Docker Hub 网络和磁盘空间")
	ServiceFailed  = errors.New("容器启动失败，请检查组件状态")
	Timeout        = errors.New("网络或应用没有在规定时间内就绪")
	Cleanup        = errors.New("未能完整回收资源，恢复 Docker 后重试 stop")
	port           = network.MustParsePort("3001/tcp")
	loopback       = netip.MustParseAddr("127.0.0.1")
)

type Engine struct {
	c           *client.Client
	ID, Version string
	db          *store.DB
}

func localEndpoint(value string, platform string) bool {
	if platform == "windows" {
		return value == "npipe:////./pipe/docker_engine" || value == "npipe:////./pipe/dockerDesktopLinuxEngine"
	}
	return platform == "linux" && strings.HasPrefix(value, "unix:///") && !strings.Contains(value, "..")
}
func Connect(ctx context.Context, db *store.DB) (*Engine, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// Resolve context metadata with the CLI. No Docker API request before endpoint validation.
	host := os.Getenv("DOCKER_HOST")
	if host == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		b, e := exec.CommandContext(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
		if e != nil {
			return nil, Unavailable
		}
		host = strings.TrimSpace(string(b))
	}
	if !localEndpoint(host, runtime.GOOS) {
		return nil, Unsupported
	}
	c, e := client.New(client.WithHost(host))
	if e != nil {
		return nil, Unavailable
	}
	info, e := c.Info(ctx, client.InfoOptions{})
	if e != nil {
		c.Close()
		return nil, Unavailable
	}
	i := info.Info
	major, _, _ := strings.Cut(i.ServerVersion, ".")
	n, _ := strconv.Atoi(major)
	if n < 28 || i.ID == "" || i.OSType != "linux" || (i.Architecture != "x86_64" && i.Architecture != "amd64") {
		c.Close()
		return nil, Unsupported
	}
	return &Engine{c: c, db: db, ID: i.ID, Version: i.ServerVersion}, nil
}
func (s *Engine) Close() { s.c.Close() }
func (s *Engine) CheckOwner(v store.Env) error {
	if v.Engine != "" && s.ID != v.Engine || v.Engine == "" && v.Volume != "" {
		return Ownership
	}
	return nil
}
func (s *Engine) labels(v store.Env, role string) map[string]string {
	l := map[string]string{"netenv.install": s.db.Install, "netenv.env": v.ID, "netenv.role": role}
	if role == "profile" {
		l["netenv.volume"] = v.Volume
	} else {
		l["netenv.generation"] = strconv.FormatInt(v.Generation, 10)
		l["netenv.operation"] = v.Operation
	}
	return l
}
func (s *Engine) owns(v store.Env, role string, labels map[string]string) bool {
	if s.CheckOwner(v) != nil {
		return false
	}
	for k, x := range s.labels(v, role) {
		if x == "" || labels[k] != x {
			return false
		}
	}
	return true
}
func name(v store.Env, role string) string {
	if role == "profile" {
		return "netenv-profile-" + v.Volume
	}
	return fmt.Sprintf("netenv-%s-%d-%s", v.ID, v.Generation, role)
}
func (s *Engine) inspect(ctx context.Context, v store.Env, role string) (container.InspectResponse, error) {
	r, e := s.c.ContainerInspect(ctx, name(v, role), client.ContainerInspectOptions{})
	if e != nil {
		return container.InspectResponse{}, e
	}
	x := r.Container
	if x.ID == "" || x.Config == nil || x.State == nil || x.HostConfig == nil || x.HostConfig.Privileged || !s.owns(v, role, x.Config.Labels) {
		return container.InspectResponse{}, Ownership
	}
	if want := resourceID(v.Runtime, role); want != "" && want != x.ID {
		return container.InspectResponse{}, Ownership
	}
	return x, nil
}
func bind(src, dst string) mount.Mount {
	return mount.Mount{Type: mount.TypeBind, Source: src, Target: dst, ReadOnly: true}
}
func tun() []container.DeviceMapping {
	return []container.DeviceMapping{{PathOnHost: "/dev/net/tun", PathInContainer: "/dev/net/tun", CgroupPermissions: "rw"}}
}
func endpoint(c container.InspectResponse) (string, error) {
	if c.NetworkSettings == nil {
		return "", Unsafe
	}
	bindings := c.NetworkSettings.Ports[port]
	if len(bindings) != 1 || bindings[0].HostIP != loopback {
		return "", Unsafe
	}
	for p, b := range c.NetworkSettings.Ports {
		if p != port && len(b) > 0 {
			return "", Unsafe
		}
	}
	n, e := strconv.ParseUint(bindings[0].HostPort, 10, 16)
	if e != nil || n == 0 {
		return "", Unsafe
	}
	return "https://127.0.0.1:" + bindings[0].HostPort + "/", nil
}
func (s *Engine) EnsureImages(ctx context.Context, out io.Writer) error {
	return s.ensureImages(ctx, out, VPN, Browser, Mihomo)
}
func (s *Engine) ensureImages(ctx context.Context, out io.Writer, images ...string) error {
	if err := s.buildGuard(ctx, out, Guard); err != nil {
		return err
	}
	for _, img := range images {
		if _, e := s.c.ImageInspect(ctx, img); e == nil {
			continue
		} else if !errdefs.IsNotFound(e) {
			return Unavailable
		}
		fmt.Fprintln(out, "下载固定镜像", img)
		pull, e := s.c.ImagePull(ctx, img, client.ImagePullOptions{})
		if e != nil {
			return ImageFailed
		}
		last := time.Time{}
		layers := make(map[string]int64)
		var downloaded int64
		for event, err := range pull.JSONMessages(ctx) {
			if err != nil || event.Error != nil {
				return ImageFailed
			}
			p := event.Progress
			if event.Status != "Downloading" || p == nil || event.ID == "" || p.Current <= layers[event.ID] {
				continue
			}
			downloaded += p.Current - layers[event.ID]
			layers[event.ID] = p.Current
			if time.Since(last) >= 3*time.Second {
				fmt.Fprintf(out, "镜像层下载进度  %.1f MiB\n", float64(downloaded)/(1<<20))
				last = time.Now()
			}
		}
		if _, e = s.c.ImageInspect(ctx, img); e != nil {
			return ImageFailed
		}
		fmt.Fprintln(out, "镜像已就绪", strings.SplitN(img, "@", 2)[0])
	}
	return nil
}
func guardHost(net string) *container.HostConfig {
	initProcess := true
	return &container.HostConfig{Init: &initProcess, NetworkMode: container.NetworkMode(net), CapDrop: []string{"ALL"}, CapAdd: []string{"NET_ADMIN"}, PortBindings: network.PortMap{port: {{HostIP: loopback}}}}
}
func guardConfig(args ...string) *container.Config {
	return &container.Config{Image: Guard, Cmd: args, ExposedPorts: network.PortSet{port: {}}}
}
func (s *Engine) launch(ctx context.Context, v store.Env, role string, c *container.Config, h *container.HostConfig) (string, error) {
	return s.launchContainer(ctx, &v, role, c, h, false)
}
func (s *Engine) launchContainer(ctx context.Context, v *store.Env, role string, c *container.Config, h *container.HostConfig, track bool) (string, error) {
	c.Labels = s.labels(*v, role)
	r, e := s.c.ContainerCreate(ctx, client.ContainerCreateOptions{Name: name(*v, role), Config: c, HostConfig: h})
	if e != nil {
		return "", fmt.Errorf("%w：%s 创建失败，请检查镜像、挂载及设备", ServiceFailed, role)
	}
	if track {
		switch role {
		case "guard":
			v.Runtime.Guard = r.ID
		case "vpn":
			v.Runtime.VPN = r.ID
		case "browser":
			v.Runtime.Browser = r.ID
		default:
			return "", Ownership
		}
		if e = s.db.Save(v); e != nil {
			return r.ID, e
		}
	}
	if _, e = s.c.ContainerStart(ctx, r.ID, client.ContainerStartOptions{}); e != nil {
		return r.ID, fmt.Errorf("%w：%s 无法启动", ServiceFailed, role)
	}
	return r.ID, nil
}
func (s *Engine) bridge(ctx context.Context, v store.Env) (string, error) {
	off := false
	r, e := s.c.NetworkCreate(ctx, name(v, "bridge"), client.NetworkCreateOptions{Driver: "bridge", EnableIPv6: &off, Labels: s.labels(v, "bridge")})
	if e != nil {
		return "", fmt.Errorf("%w，无法建立专用 bridge 网络", ServiceFailed)
	}
	return r.ID, nil
}

// Images reports cached components without creating any Docker resources.
func (s *Engine) Images(ctx context.Context) (map[string]any, error) {
	result := map[string]any{"engine": s.Version, "platform": "linux/amd64"}
	for role, img := range map[string]string{"vpn": VPN, "browser": Browser, "guard": Guard, "mihomo": Mihomo} {
		_, e := s.c.ImageInspect(ctx, img)
		if e != nil && !errdefs.IsNotFound(e) {
			return result, Unavailable
		}
		result[role+"_cached"] = e == nil
	}
	result["images_ready"] = result["guard_cached"] == true && result["vpn_cached"] == true && result["browser_cached"] == true && result["mihomo_cached"] == true
	if result["guard_cached"] == false {
		return result, MissingGuard
	}
	if result["images_ready"] == false {
		result["next_step"] = "netenv prepare"
	}
	return result, nil
}
func (s *Engine) Doctor(ctx context.Context) (result map[string]any, err error) {
	result, err = s.Images(ctx)
	if err != nil {
		return result, err
	}
	v := store.Env{ID: store.ID(), Engine: s.ID, Operation: store.ID()}
	scratch := filepath.Join(s.db.Root, "probe-"+v.ID)
	if e := os.WriteFile(scratch, []byte("netenv"), 0600); e != nil {
		return result, e
	}
	defer os.Remove(scratch)
	net, e := s.bridge(ctx, v)
	if e != nil {
		return result, e
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if e := s.Clean(clean, v); e != nil {
			err = e
		}
	}()
	h := guardHost(net)
	h.Devices = tun()
	h.Mounts = []mount.Mount{bind(scratch, "/run/test-input")}
	id, e := s.launch(ctx, v, "guard", guardConfig("install", "192.0.2.1", "51820", "doctor"), h)
	if e != nil {
		return result, e
	}
	for {
		probe, e := s.c.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if e != nil {
			return result, Unavailable
		}
		state := probe.Container.State
		if state != nil && !state.Running {
			if state.ExitCode != 0 {
				return result, Unsafe
			}
			result["tun"] = true
			result["nftables"] = true
			result["bind_read"] = true
			return result, nil
		}
		select {
		case <-ctx.Done():
			return result, Timeout
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (s *Engine) volume(ctx context.Context, v store.Env, create, remove bool) error {
	if v.Volume == "" || s.CheckOwner(v) != nil {
		return Ownership
	}
	id := name(v, "profile")
	r, e := s.c.VolumeInspect(ctx, id, client.VolumeInspectOptions{})
	if errdefs.IsNotFound(e) {
		if remove {
			return nil
		}
		if !create {
			return ProfileMissing
		}
		vol, e := s.c.VolumeCreate(ctx, client.VolumeCreateOptions{Name: id, Driver: "local", Labels: s.labels(v, "profile")})
		if e != nil {
			return ServiceFailed
		}
		r.Volume = vol.Volume
	} else if e != nil {
		return Unavailable
	}
	if r.Volume.Name != id || r.Volume.Driver != "local" || len(r.Volume.Options) != 0 || !s.owns(v, "profile", r.Volume.Labels) {
		return Ownership
	}
	if remove {
		if _, e = s.c.VolumeRemove(ctx, id, client.VolumeRemoveOptions{}); e != nil {
			return Cleanup
		}
	}
	return nil
}
func (s *Engine) RemoveVolume(ctx context.Context, v store.Env) error {
	if v.Phase != store.Deleting {
		return store.Conflict
	}
	return s.volume(ctx, v, false, true)
}
