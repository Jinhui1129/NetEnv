//go:build integration

package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"netenv/internal/network"
	"netenv/internal/store"
)

// A local CONNECT responder stands in for the provider. The fixture IP is
// injected after address validation, without allowing private nodes in the UI.
func TestClashDesktop(t *testing.T) { testClashDesktop(t, false) }
func TestClashTUN(t *testing.T)     { testClashDesktop(t, true) }

func testClashDesktop(t *testing.T, useTUN bool) {
	db, err := store.Open(filepath.Join(t.TempDir(), "clash"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 95*time.Second)
	defer cancel()
	s, err := Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v := store.Env{ID: store.ID(), Name: "clash-test", Engine: s.ID, Operation: store.ID(), Generation: 1, Volume: store.ID(), Identity: "clash:fixture"}
	v.Prefs.TUN = useTUN
	bridge, err := s.bridge(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 50*time.Second)
		defer stop()
		if e := s.Clean(c, v); e != nil {
			t.Error(e)
		}
		if e := s.volume(c, v, false, true); e != nil {
			t.Error(e)
		}
	}()
	peer, err := s.launch(ctx, v, "fixture", &container.Config{Image: Guard, Entrypoint: []string{"sh", "-c"}, Cmd: []string{`cat > /tmp/answer <<'EOF'
#!/bin/sh
# Chromium may open unrelated background connections in parallel.
read -r method target rest || exit 1
[ "$method" = CONNECT ] && [ "$target" = test.example.org:80 ] || exit 1
end=$(printf '\r')
headers() {
    while read -r line; do [ "$line" = "$end" ] && return 0; done
    exit 1
}
headers
printf 'HTTP/1.1 200 Connection established\r\n\r\n'
read -r method target rest || exit 1
[ "$method" = GET ] || exit 1
headers
printf 'HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nready'
EOF
chmod 700 /tmp/answer
exec nc -lk -p 8181 -e /tmp/answer`}, Healthcheck: &container.HealthConfig{Test: []string{"NONE"}}}, &container.HostConfig{NetworkMode: container.NetworkMode(bridge), CapDrop: []string{"ALL"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, e := s.c.ContainerRemove(context.Background(), peer, client.ContainerRemoveOptions{Force: true}); e != nil {
			t.Error(e)
		}
	}()
	remote, err := s.inspect(ctx, v, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	ip := remote.NetworkSettings.Networks[name(v, "bridge")].IPAddress
	plan, err := proxyPlan(network.Node{Type: "http", Name: "test", Server: "proxy.example.org", Port: 8181}, ip, useTUN)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.launch(ctx, v, "guard", plan.guardConfig(), plan.guardHost(bridge))
	if err != nil {
		t.Fatal(err)
	}
	if err = waitGuard(ctx, s, v); err != nil {
		t.Fatal("guard", err)
	}
	shared := container.NetworkMode("container:" + g)
	cfg, h := mihomoTemplate(shared, useTUN)
	vpn, err := s.launch(ctx, v, "vpn", cfg, h)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.provision(ctx, vpn, plan.config); err != nil {
		t.Fatal("provision", err)
	}
	c, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	if wait(c, func() bool { err = s.vpnOK(c, v, g); return err == nil }) != nil {
		x, _ := s.inspect(ctx, v, "vpn")
		if useTUN {
			out, _ := s.exec(ctx, g, "0", "sh", "-c", "ip link show tun0; ip rule; ip route get 1.1.1.1 uid 1000; ip route get 1.1.1.1 uid 65532; nslookup -type=a netenv-check.invalid 127.0.0.1")
			t.Log(out)
		}
		t.Fatalf("Mihomo not ready, running=%v last=%v", x.State != nil && x.State.Running, err)
	}
	proxied := func(id string) (string, error) {
		if useTUN {
			return s.exec(ctx, id, "1000", "curl", "--disable", "-sS", "--noproxy", "*", "--max-time", "5", "http://test.example.org/")
		}
		return s.exec(ctx, id, "1000", "curl", "--disable", "--silent", "--proxy", proxyURL, "--noproxy", "", "--max-time", "5", "http://test.example.org/")
	}
	if b, e := proxied(g); e != nil || b != "ready" {
		t.Fatalf("proxy response %q %v", b, e)
	}
	t.Log("Mihomo CONNECT succeeded")
	if err = s.volume(ctx, v, true, false); err != nil {
		t.Fatal(err)
	}
	v.Prefs.Login = store.LoginOn
	if err = db.NewPassword(v); err != nil {
		t.Fatal(err)
	}
	app, h := s.browserTemplate(v, shared)
	browser, err := s.launch(ctx, v, "browser", app, h)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := s.guardOK(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	url, err := endpoint(guard)
	if err != nil {
		t.Fatal(err)
	}
	d, end := context.WithTimeout(ctx, 55*time.Second)
	defer end()
	if wait(d, func() bool { _, err = s.desktop(d, v, g, url); return err == nil }) != nil {
		t.Fatal("desktop", err)
	}
	if useTUN {
		if _, err := s.exec(ctx, browser, "1000", "sh", "-ec", `getent ahostsv4 test.example.org | grep -q '^198[.]18[.]'
ip -color=never route get 1.1.1.1 | grep -q 'dev tun0'`); err != nil {
			t.Fatal("browser missing TUN route or local DNS", err)
		}
		if _, e := s.exec(ctx, browser, "1000", "curl", "--disable", "--silent", "--max-time", "2", proxyURL+"/"); e == nil {
			t.Fatal("unexpected HTTP proxy in TUN mode")
		}
	} else if wait(d, func() bool {
		_, err = s.exec(d, browser, "1000", "sh", "-c", `for p in /proc/[0-9]*/cmdline; do tr '\000' '\n' < "$p" 2>/dev/null | grep -qxF -- '--proxy-server=http://127.0.0.1:17890' && exit 0; done; exit 1`)
		return err == nil
	}) != nil {
		t.Fatal("browser missing proxy flag")
	}
	if b, e := proxied(browser); e != nil || b != "ready" {
		t.Fatal("browser network probe failed", b, e)
	}
	direct := func() {
		// Verify the socket itself. A failed HTTP request could simply
		// mean the fixture rejected a GET without an initial CONNECT.
		out, e := s.exec(ctx, browser, "1000", "python3", "-c", `import socket,sys
s=socket.socket()
s.settimeout(1)
print("blocked" if s.connect_ex((sys.argv[1],8181)) else "connected")`, ip.String())
		if e != nil || out != "blocked" {
			t.Fatal("direct socket check", out, e)
		}
	}
	direct()
	if _, e := s.c.ContainerRemove(ctx, vpn, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); e != nil {
		t.Fatal(e)
	}
	if useTUN && s.tunReady(ctx, g) == nil {
		t.Fatal("orphan TUN marked healthy")
	}
	if _, e := proxied(browser); e == nil {
		t.Fatal("proxy should be offline")
	}
	direct()
	if _, err = s.guardOK(ctx, v); err != nil {
		t.Fatal(err)
	}
	t.Log("Authenticated desktop, selected route and fail-closed policy verified, TUN:", useTUN)
}
