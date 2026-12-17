//go:build integration

package engine

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"netenv/internal/store"
)

type tunnel struct {
	env              store.Env
	guard, vpn, peer string
}

// TestTwoTunnels uses identical inner addresses on two disconnected networks.
// Only the test fixture bypasses the production validator's public-IP requirement.
func TestTwoTunnels(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "data"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(db.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	s, e := Connect(ctx, db)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	create := func(letter string) tunnel {
		v := store.Env{ID: store.ID(), Engine: s.ID, Operation: store.ID(), Generation: 1, Config: store.ID()}
		net, e := s.bridge(ctx, v)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() {
			c, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			if e := s.Clean(c, v); e != nil {
				t.Error(e)
			}
		})
		server, e := ecdh.X25519().GenerateKey(rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		local, e := ecdh.X25519().GenerateKey(rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		enc := base64.StdEncoding.EncodeToString
		keyfile := filepath.Join(db.Root, "peer-"+v.ID+".conf")
		body := fmt.Sprintf("[Interface]\nPrivateKey = %s\nListenPort = 51820\n[Peer]\nPublicKey = %s\nAllowedIPs = 10.119.0.3/32\n", enc(server.Bytes()), enc(local.PublicKey().Bytes()))
		if e = os.WriteFile(keyfile, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		useInit := true
		peer, e := s.launch(ctx, v, "browser", &container.Config{Image: "netenv-peer:test", Cmd: []string{letter}}, &container.HostConfig{
			Init: &useInit, NetworkMode: container.NetworkMode(net), CapAdd: []string{"NET_ADMIN"}, Mounts: []mount.Mount{bind(keyfile, "/run/peer.conf")},
			Sysctls: map[string]string{"net.ipv4.ip_forward": "0"},
		})
		if e != nil {
			t.Fatal(e)
		}
		x, e := s.inspect(ctx, v, "browser")
		if e != nil {
			t.Fatal(e)
		}
		ip := x.NetworkSettings.Networks[name(v, "bridge")].IPAddress.String()
		wg := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.119.0.3/32\n[Peer]\nPublicKey = %s\nEndpoint = %s:51820\nAllowedIPs = 0.0.0.0/0\n", enc(local.Bytes()), enc(server.PublicKey().Bytes()), ip)
		if e = os.WriteFile(db.ConfigFile(v), []byte(wg), 0600); e != nil {
			t.Fatal(e)
		}
		g, e := s.launch(ctx, v, "guard", guardConfig("install", ip, "51820"), guardHost(net))
		if e != nil {
			t.Fatal(e)
		}
		if e = waitGuard(ctx, s, v); e != nil {
			t.Fatal(e)
		}
		cfg, h := vpnTemplate(container.NetworkMode("container:"+g), db.ConfigFile(v))
		// Test sites are offline. Do not restart the tunnel on an Internet check failure.
		cfg.Env = append(cfg.Env, "HEALTH_RESTART_VPN=off", "DNS_UPDATE_PERIOD=0")
		vpn, e := s.launch(ctx, v, "vpn", cfg, h)
		if e != nil {
			t.Fatal(e)
		}
		return tunnel{v, g, vpn, peer}
	}
	a, b := create("A"), create("B")
	fetch := func(x tunnel) (string, error) {
		return s.exec(ctx, x.guard, "1000", "curl", "-fsS", "--noproxy", "*", "--max-time", "2", "http://192.0.2.7:8181/")
	}
	check := func(x tunnel, expect string) {
		c, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		if wait(c, func() bool { out, e := fetch(x); return e == nil && out == expect }) != nil {
			status, _ := s.exec(ctx, x.peer, "", "ip", "-s", "link", "show", "wgtest")
			route, _ := s.exec(ctx, x.guard, "", "ip", "route", "get", "192.0.2.7")
			t.Fatalf("tunnel %s failed. Peer link %s, route %s", expect, status, route)
		}
		t.Log("observed response", expect)
	}
	check(a, "A")
	check(b, "B")
	if _, e = s.c.ContainerRemove(ctx, a.vpn, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.guardOK(ctx, a.env); e != nil {
		t.Fatal(e)
	}
	if _, e = fetch(a); !errors.Is(e, Unsafe) {
		t.Fatal("unexpected connectivity on disconnected A", e)
	}
	t.Log("A blocked after VPN removal")
	check(b, "B")
}
