package engine

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"netenv/internal/store"
)

type Status struct {
	Network     string `json:"network,omitempty"`
	Node        string `json:"node,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Generation  int64  `json:"generation"`
	Observed    string `json:"observed_at"`
	Tunnel      string `json:"tunnel"`
	Guard       string `json:"guard"`
	Browser     string `json:"browser"`
	Reason      string `json:"reason,omitempty"`
	Stage       string `json:"stage,omitempty"`
	Recovery    string `json:"recovery,omitempty"`
	Preview     bool   `json:"preview,omitempty"`
	URL         string `json:"url,omitempty"`
	Fingerprint string `json:"certificate_sha256,omitempty"`
	// Login mirrors the environment preference so the panel can show the
	// current choice without a second request. Absent means off.
	Login string `json:"login,omitempty"`
	TUN   bool   `json:"tun,omitempty"`
}

func Snapshot(v store.Env) Status {
	x := Status{Name: v.Name, Generation: v.Generation, State: v.Phase, Observed: time.Now().UTC().Format(time.RFC3339), Guard: "inactive", Browser: "inactive", Tunnel: "inactive", Reason: v.Failure, Stage: v.Stage, Login: v.Prefs.Login}
	if v.IsClash() {
		x.Network = "clash"
		x.TUN = v.Prefs.TUN
	} else if v.Config != "" {
		x.Network = "wireguard"
	}
	if v.Phase == store.Starting || v.Phase == store.Stopping || v.Phase == store.Failed {
		x.Guard, x.Browser, x.Tunnel = "unknown", "unknown", "unknown"
	}
	return x
}
func (s *Engine) exec(ctx context.Context, id, user string, cmd ...string) (string, error) {
	r, e := s.c.ExecCreate(ctx, id, client.ExecCreateOptions{Cmd: cmd, TTY: true, AttachStdout: true, User: user})
	if e != nil {
		return "", Unavailable
	}
	stream, e := s.c.ExecAttach(ctx, r.ID, client.ExecAttachOptions{TTY: true})
	if e != nil {
		return "", Unavailable
	}
	defer stream.Close()
	stop := context.AfterFunc(ctx, func() { stream.Close() })
	defer stop()
	data, e := io.ReadAll(io.LimitReader(stream.Reader, 16385))
	if e != nil || len(data) > 16384 {
		return "", Unsafe
	}
	result, e := s.c.ExecInspect(ctx, r.ID, client.ExecInspectOptions{})
	// With fast commands the attach stream can end just before the daemon
	// publishes the process exit status. Retry inspection, never the command.
	for i := 0; i < 8 && e == nil && result.Running; i++ {
		select {
		case <-ctx.Done():
			return "", Unsafe
		case <-time.After(25 * time.Millisecond):
		}
		result, e = s.c.ExecInspect(ctx, r.ID, client.ExecInspectOptions{})
	}
	if e != nil || result.Running || result.ExitCode != 0 {
		return "", Unsafe
	}
	return strings.TrimSpace(string(data)), nil
}
func (s *Engine) guardOK(ctx context.Context, v store.Env) (container.InspectResponse, error) {
	g, e := s.inspect(ctx, v, "guard")
	if e != nil {
		return g, e
	}
	if !g.State.Running || g.NetworkSettings == nil || len(g.NetworkSettings.Networks) != 1 || g.NetworkSettings.Networks[name(v, "bridge")] == nil {
		return g, Unsafe
	}
	if v.Runtime.Bridge != "" && g.NetworkSettings.Networks[name(v, "bridge")].NetworkID != v.Runtime.Bridge {
		return g, Ownership
	}
	if _, e = endpoint(g); e != nil {
		return g, e
	}
	if _, e = s.exec(ctx, g.ID, "", "guard", "verify"); e != nil {
		return g, e
	}
	return g, nil
}
func (s *Engine) vpnOK(ctx context.Context, v store.Env, g string) error {
	vpn, e := s.inspect(ctx, v, "vpn")
	if e != nil {
		return e
	}
	if vpn.HostConfig.NetworkMode.ConnectedContainer() != g || !vpn.State.Running {
		return Unsafe
	}
	if v.IsClash() {
		if vpn.Config.Image != Mihomo || vpn.Config.User != "65532:65532" {
			return Ownership
		}
		if v.Prefs.TUN {
			return s.tunReady(ctx, g)
		}
		return s.proxyReady(ctx, g)
	}
	if vpn.State.Health == nil || vpn.State.Health.Status != "healthy" {
		return Timeout
	}
	if _, e = s.exec(ctx, g, "", "guard", "ready"); e != nil {
		return Timeout
	}
	return nil
}
func (s *Engine) desktop(ctx context.Context, v store.Env, guardID, url string) (string, error) {
	app, e := s.inspect(ctx, v, "browser")
	if e != nil {
		return "", e
	}
	if !app.State.Running || app.HostConfig.NetworkMode.ConnectedContainer() != guardID {
		return "", ServiceFailed
	}
	if !profileMounted(v, app.Mounts) {
		return "", Ownership
	}
	resolv, e := s.exec(ctx, app.ID, "1000", "cat", "/etc/resolv.conf")
	if e != nil || !resolverOK(resolv) {
		return "", Unsafe
	}
	// Fetch the certificate from inside this exact namespace before sending credentials
	// to the loopback endpoint. Never trust a self-signed certificate by hostname alone.
	raw, e := s.exec(ctx, guardID, "", "curl", "-ksS", "--max-time", "2", "--noproxy", "*", "-o", "/dev/null", "-w", "%{certs}", "https://127.0.0.1:3001/")
	i := strings.Index(raw, "-----BEGIN CERTIFICATE-----")
	if e != nil || i < 0 {
		return "", ServiceFailed
	}
	block, _ := pem.Decode([]byte(raw[i:]))
	if block == nil {
		return "", Unsafe
	}
	pin := sha256.Sum256(block.Bytes)
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, // public PKI is replaced by an exact DER pin.
		VerifyConnection: func(c tls.ConnectionState) error {
			if len(c.PeerCertificates) == 0 || sha256.Sum256(c.PeerCertificates[0].Raw) != pin {
				return Unsafe
			}
			return nil
		},
	}}
	defer transport.CloseIdleConnections()
	httpc := http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// Login is off by default. Only when it is on must an unauthenticated
	// request be refused and the per-run password be accepted.
	if v.Prefs.LoginOn() {
		pw, e := os.ReadFile(s.db.PasswordFile(v))
		if e != nil || len(pw) != 32 {
			return "", Unsafe
		}
		for _, auth := range []bool{false, true} {
			req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
			if e != nil {
				return "", Unsafe
			}
			if auth {
				req.SetBasicAuth("netenv", string(pw))
			}
			res, e := httpc.Do(req)
			if e != nil {
				return "", ServiceFailed
			}
			res.Body.Close()
			if !auth && res.StatusCode != 401 || auth && res.StatusCode != 200 {
				return "", Unsafe
			}
		}
		return hex.EncodeToString(pin[:]), nil
	}
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return "", Unsafe
	}
	res, e := httpc.Do(req)
	if e != nil {
		return "", ServiceFailed
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return "", Unsafe
	}
	return hex.EncodeToString(pin[:]), nil
}
func profileMounted(v store.Env, mounts []container.MountPoint) bool {
	if v.Volume == "" || v.Runtime.ProfilePending {
		return false
	}
	found := false
	for _, m := range mounts {
		if m.Destination != "/config" {
			continue
		}
		if found || m.Type != mount.TypeVolume || m.Name != name(v, "profile") || !m.RW {
			return false
		}
		found = true
	}
	return found
}
func resolverOK(raw string) bool {
	count := 0
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "nameserver" {
			if len(fields) != 2 || fields[1] != "127.0.0.1" {
				return false
			}
			count++
		}
	}
	return count == 1
}
func (s *Engine) Observe(ctx context.Context, v store.Env) Status {
	x := Snapshot(v)
	if v.Phase != store.Running && v.Phase != store.Starting && v.Phase != store.Blocked {
		return x
	}
	x.Guard = "unknown"
	x.Tunnel = "unknown"
	x.Browser = "unknown"
	failed := func(e error, code string) Status {
		x.State = store.Failed
		x.Reason = code
		if errors.Is(e, Ownership) {
			x.Reason = "OWNER_MISMATCH"
		}
		if !errdefs.IsNotFound(e) && !errors.Is(e, Unsafe) && !errors.Is(e, ServiceFailed) && !errors.Is(e, Ownership) {
			x.State = store.Unknown
			x.Reason = "ENGINE_UNAVAILABLE"
		}
		return x
	}
	g, e := s.guardOK(ctx, v)
	if e != nil {
		if errdefs.IsNotFound(e) || (g.State != nil && !g.State.Running) {
			return failed(e, "GUARD_EXITED")
		}
		return failed(e, "POLICY_UNVERIFIED")
	}
	x.Guard = "verified"
	if e = s.vpnOK(ctx, v, g.ID); e != nil {
		x.Tunnel = "unhealthy"
		if errors.Is(e, Timeout) {
			x.State = store.Blocked
			x.Reason = "VPN_UNHEALTHY"
			return x
		}
		return failed(e, "VPN_EXITED")
	}
	x.Tunnel = "healthy"
	u, e := endpoint(g)
	if e != nil {
		return failed(e, "PORT_INVALID")
	}
	fp, e := s.desktop(ctx, v, g.ID, u)
	if e != nil {
		return failed(e, "APP_NOT_READY")
	}
	x.State = store.Running
	x.URL = u
	x.Fingerprint = fp
	x.Browser = "ready"
	x.Reason = ""
	return x
}
func wait(ctx context.Context, check func() bool) error {
	for !check() {
		select {
		case <-ctx.Done():
			return Timeout
		case <-time.After(time.Second):
		}
	}
	return nil
}
func (s *Engine) Start(ctx context.Context, v *store.Env, out io.Writer) (err error) {
	if e := s.CheckOwner(*v); e != nil {
		return e
	}
	if v.Phase == store.Running {
		if s.Observe(ctx, *v).State == store.Running {
			return nil
		}
		return store.Conflict
	}
	if v.Phase != store.Stopped {
		return store.Conflict
	}
	plan, e := s.gateway(ctx, *v)
	if e != nil {
		return e
	}
	defer clear(plan.config)
	priorEngine := v.Engine
	createVolume := v.Volume == "" || v.Runtime.ProfilePending
	if !createVolume {
		if e = s.volume(ctx, *v, false, false); e != nil {
			return e
		}
	}
	v.Runtime = store.Runtime{ProfilePending: v.Runtime.ProfilePending}
	v.Phase = store.Starting
	v.Stage = "IMAGES"
	v.Generation++
	v.Operation = store.ID()
	v.Engine = s.ID
	v.Failure = ""
	if e = s.db.Save(v); e != nil {
		return e
	}
	parent := ctx
	startCtx, finish := watchStop(parent, s.db, v.ID, v.Operation)
	networkAttempted := false
	defer func() {
		finish()
		if err == nil {
			return
		}
		cancelled, _ := s.db.StopRequested(v.ID, v.Operation)
		if cancelled || errors.Is(err, context.Canceled) || errors.Is(parent.Err(), context.Canceled) {
			err = context.Canceled
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(parent.Err(), context.DeadlineExceeded) {
			err = Timeout
		}
		reason := startFailure(err, v.Stage)
		if networkAttempted {
			v.Phase, v.Stage = store.Stopping, "CLEANUP"
			// Even if metadata writes fail, still try to remove this generation.
			_ = s.db.Save(v)
			clean, cancel := context.WithTimeout(context.Background(), 55*time.Second)
			defer cancel()
			if s.Clean(clean, *v) != nil || s.db.ClearPassword(*v) != nil {
				err = Cleanup
			}
		} else {
			v.Engine = priorEngine
		}
		v.Phase, v.Failure = store.Stopped, reason
		if errors.Is(err, Cleanup) {
			v.Phase, v.Failure = store.Failed, "CLEANUP_INCOMPLETE"
		} else {
			v.Runtime = store.Runtime{ProfilePending: v.Runtime.ProfilePending}
		}
		if s.db.Save(v) != nil {
			err = Cleanup
		}
	}()
	if e = s.ensureImages(startCtx, out, gatewayImage(*v), Browser); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(startCtx, 90*time.Second)
	defer cancel()
	v.Stage = "GUARD"
	if e = s.db.Save(v); e != nil {
		return e
	}
	networkAttempted = true
	fmt.Fprintln(out, "准备专用网络与保护规则")
	net, e := s.bridge(ctx, *v)
	if e != nil {
		return e
	}
	v.Runtime.Bridge = net
	if e = s.db.Save(v); e != nil {
		return e
	}
	g, e := s.launchContainer(ctx, v, "guard", plan.guardConfig(), plan.guardHost(net), true)
	if e != nil {
		return e
	}
	if e = waitGuard(ctx, s, *v); e != nil {
		return e
	}
	v.Stage = "VPN"
	if e = s.db.Save(v); e != nil {
		return e
	}
	shared := container.NetworkMode("container:" + g)
	if v.IsClash() {
		fmt.Fprintln(out, "启动 Clash，检查独立代理和网络保护")
		cfg, h := mihomoTemplate(shared, plan.useTUN)
		id, err := s.launchContainer(ctx, v, "vpn", cfg, h, true)
		if err != nil {
			return err
		}
		if err = s.provision(ctx, id, plan.config); err != nil {
			return err
		}
		// Pin the namespace resolver before the browser starts, so neither the
		// proxy nor the browser can be answered with a TUN client's Fake-IP.
		if !s.pinNamespaceResolver(ctx, g) {
			return Unsafe
		}
	} else {
		fmt.Fprintln(out, "连接 WireGuard，等待隧道和路由检查")
		vpn, h := vpnTemplate(shared, s.db.ConfigFile(*v))
		if _, e = s.launchContainer(ctx, v, "vpn", vpn, h, true); e != nil {
			return e
		}
	}
	successes := 0
	for successes < 2 {
		if _, e = s.guardOK(ctx, *v); e != nil {
			return Unsafe
		}
		e = s.vpnOK(ctx, *v, g)
		if e == nil {
			successes++
		} else if errors.Is(e, Timeout) {
			successes = 0
		} else {
			return ServiceFailed
		}
		if successes == 2 {
			break
		}
		select {
		case <-ctx.Done():
			return Timeout
		case <-time.After(2 * time.Second):
		}
	}
	fmt.Fprintln(out, "准备浏览器，验证本机入口及认证")
	v.Stage = "BROWSER"
	if v.Volume == "" {
		v.Volume = store.ID()
		v.Runtime.ProfilePending = true
	}
	if e = s.db.Save(v); e != nil {
		return e
	}
	if e = s.volume(ctx, *v, createVolume, false); e != nil {
		return e
	}
	if v.Runtime.ProfilePending {
		v.Runtime.ProfilePending = false
		if e = s.db.Save(v); e != nil {
			return e
		}
	}
	// Rotating the password is pointless and leaves a secret on disk when the
	// desktop does not require one.
	if v.Prefs.LoginOn() {
		if e = s.db.NewPassword(*v); e != nil {
			return e
		}
	}
	app, h := s.browserTemplate(*v, shared)
	if _, e = s.launchContainer(ctx, v, "browser", app, h, true); e != nil {
		return e
	}
	for {
		if ctx.Err() != nil {
			return Timeout
		}
		observed := s.Observe(ctx, *v)
		if observed.State == store.Running {
			break
		}
		if observed.Guard != "verified" || observed.Tunnel != "healthy" {
			return Unsafe
		}
		select {
		case <-ctx.Done():
			return Timeout
		case <-time.After(time.Second):
		}
	}
	v.Phase = store.Running
	return s.db.Save(v)
}
func (s *Engine) browserTemplate(v store.Env, shared container.NetworkMode) (*container.Config, *container.HostConfig) {
	app := &container.Config{Image: Browser, Env: []string{"PUID=1000", "PGID=1000", "CUSTOM_USER=netenv", "TITLE=NetEnv " + v.Name, "SELKIES_ENABLE_SHARING=false|locked", "SELKIES_ENABLE_TERMINAL=false|locked"}}
	h := &container.HostConfig{NetworkMode: shared, CapDrop: []string{"NET_RAW"}, ShmSize: 1 << 30, Mounts: []mount.Mount{
		{Type: mount.TypeVolume, Source: name(v, "profile"), Target: "/config"},
	}}
	// FILE__PASSWORD makes the image expose PASSWORD, and PASSWORD is what
	// enables Selkies basic auth. Without the mount the desktop opens directly.
	if v.Prefs.LoginOn() {
		app.Env = append(app.Env, "FILE__PASSWORD=/run/secrets/desktop")
		h.Mounts = append(h.Mounts, bind(s.db.PasswordFile(v), "/run/secrets/desktop"))
	}
	// Pin the Xwayland backend for graceful browser window closure on stop.
	flags := "--ozone-platform=x11 --disable-quic --disable-background-networking --force-webrtc-ip-handling-policy=disable_non_proxied_udp"
	if v.IsClash() && !v.Prefs.TUN {
		flags += " --proxy-server=" + proxyURL
	}
	app.Env = append(app.Env, "CHROME_CLI="+flags)
	// Chromium's prepopulated list starts with DuckDuckGo, so a fresh profile
	// would pick it. Managed policy sets the engine on every launch.
	if policy, err := s.db.PreferredSearch(v); err == nil {
		h.Mounts = append(h.Mounts, bind(policy, "/etc/chromium/policies/managed/netenv.json"))
	}
	return app, h
}

func vpnTemplate(mode container.NetworkMode, file string) (*container.Config, *container.HostConfig) {
	vpn := &container.Config{Image: VPN, Env: []string{
		"VPN_SERVICE_PROVIDER=custom", "VPN_TYPE=wireguard", "VPN_INTERFACE=tun0", "WIREGUARD_IMPLEMENTATION=userspace",
		"FIREWALL=on", "FIREWALL_INPUT_PORTS=3001", "DNS_UPSTREAM_RESOLVER_TYPE=dot", "DNS_UPSTREAM_IPV6=off",
		"PUBLICIP_ENABLED=false", "VERSION_INFORMATION=off", "HTTP_CONTROL_SERVER_ADDRESS=127.0.0.1:8000",
	}}
	h := &container.HostConfig{NetworkMode: mode, CapAdd: []string{"NET_ADMIN"}, Mounts: []mount.Mount{bind(file, "/gluetun/wireguard/wg0.conf")}}
	h.Devices = tun()
	return vpn, h
}

func waitGuard(ctx context.Context, s *Engine, v store.Env) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if wait(ctx, func() bool { _, e := s.guardOK(ctx, v); return e == nil }) != nil {
		return Unsafe
	}
	return nil
}
func (s *Engine) Stop(ctx context.Context, v *store.Env) error {
	if e := s.CheckOwner(*v); e != nil {
		return e
	}
	if v.Phase == store.Stopped {
		return nil
	}
	if v.Phase == store.Empty || v.Phase == store.Deleting {
		return store.Conflict
	}
	set, err := s.inventory(ctx, *v)
	if err != nil {
		return err
	}
	return s.finishStop(ctx, v, set)
}
