//go:build integration

package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"netenv/internal/store"
)

// TestDockerGuard uses a private fixture on the same bridge as guard. It performs
// no public network requests and needs neither user credentials nor a VPN account.
func TestDockerGuard(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "data"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	s, e := Connect(ctx, db)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	v := store.Env{ID: store.ID(), Engine: s.ID, Operation: store.ID(), Generation: 1}
	net, e := s.bridge(ctx, v)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		if e := s.Clean(c, v); e != nil {
			t.Error("cleanup", e)
		}
	}()
	fixture, e := s.launch(ctx, v, "vpn", &container.Config{Image: Guard, Entrypoint: []string{"/bin/sh", "-c"}, Cmd: []string{`while true; do printf 'HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nready' | nc -w 2 -l -p 8181 >/dev/null; done`}, Healthcheck: &container.HealthConfig{Test: []string{"NONE"}}}, &container.HostConfig{NetworkMode: container.NetworkMode(net)})
	if e != nil {
		t.Fatal(e)
	}
	remote, e := s.inspect(ctx, v, "vpn")
	if e != nil {
		t.Fatal(e)
	}
	target := remote.NetworkSettings.Networks[name(v, "bridge")].IPAddress
	url := fmt.Sprintf("http://%s:8181/test", target)
	g, e := s.launch(ctx, v, "guard", guardConfig("install", "192.0.2.1", "51820"), guardHost(net))
	if e != nil {
		t.Fatal(e)
	}
	if e = waitGuard(ctx, s, v); e != nil {
		t.Fatal(e)
	}
	probe := func(id string) (string, error) {
		return s.exec(ctx, id, "1000", "curl", "--noproxy", "*", "-fsS", "--max-time", "2", url)
	}
	// Prove the fixture responds to an unprotected client before testing denial.
	launchClient := func(network string) string {
		id, e := s.launch(ctx, v, "browser", &container.Config{Image: Guard, Entrypoint: []string{"sleep"}, Cmd: []string{"infinity"}, Healthcheck: &container.HealthConfig{Test: []string{"NONE"}}}, &container.HostConfig{NetworkMode: container.NetworkMode(network), CapDrop: []string{"ALL"}})
		if e != nil {
			t.Fatal(e)
		}
		return id
	}
	control := launchClient(net)
	if out, e := probe(control); e != nil || out != "ready" {
		t.Fatal("control failed", e)
	}
	if _, e = s.c.ContainerRemove(ctx, control, client.ContainerRemoveOptions{Force: true}); e != nil {
		t.Fatal(e)
	}
	app := launchClient("container:" + g)
	if out, e := probe(app); !errors.Is(e, Unsafe) || out != "" {
		t.Fatal("unexpected cleartext connection", e)
	}
	if out, e := probe(fixture); e != nil || out != "ready" {
		t.Fatal("fixture unavailable after test")
	}
	if _, e = s.guardOK(ctx, v); e != nil {
		t.Fatal(e)
	}
	if _, e = s.exec(ctx, g, "", "nft", "add", "chain", "inet", "netenv", "test_change"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.guardOK(ctx, v); !errors.Is(e, Unsafe) {
		t.Fatal("changed policy not detected", e)
	}
	if _, e = s.exec(ctx, g, "", "nft", "list", "table", "inet", "netenv_lock"); e != nil {
		t.Fatal("emergency rule not installed", e)
	}
}
