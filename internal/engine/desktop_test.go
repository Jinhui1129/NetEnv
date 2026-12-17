//go:build integration

package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"

	"netenv/internal/store"
)

// TestChromiumDesktop tests the real desktop behind an offline guard. No
// outbound VPN is available. This is not a test of a provider or public DNS.
func TestChromiumDesktop(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "desktop"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	s, err := Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.c.ImageInspect(ctx, Browser); errdefs.IsNotFound(err) {
		t.Skip("prepare the Chromium image first")
	} else if err != nil {
		t.Fatal(err)
	}
	v := store.Env{ID: store.ID(), Name: "desktop-test", Engine: s.ID, Operation: store.ID(), Generation: 1, Volume: store.ID()}
	bridge, err := s.bridge(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, close := context.WithTimeout(context.Background(), 50*time.Second)
		defer close()
		if e := s.Clean(c, v); e != nil {
			t.Error(e)
		}
		if e := s.volume(c, v, false, true); e != nil {
			t.Error(e)
		}
	}()
	guard, err := s.launch(ctx, v, "guard", guardConfig("install", "192.0.2.1", "51820"), guardHost(bridge))
	if err != nil {
		t.Fatal(err)
	}
	if err = waitGuard(ctx, s, v); err != nil {
		t.Fatal(err)
	}
	// Supply the namespace's expected loopback resolver in the absence of
	// Gluetun. The fixture has no DNS server and external traffic is blocked.
	if _, err = s.exec(ctx, guard, "", "sh", "-c", "echo nameserver 127.0.0.1 > /etc/resolv.conf"); err != nil {
		t.Fatal(err)
	}
	if err = s.volume(ctx, v, true, false); err != nil {
		t.Fatal(err)
	}
	// Login is off by default, so the desktop must answer an anonymous request.
	// The password file is absent on purpose: a stale secret must not gate it.
	app, h := s.browserTemplate(v, container.NetworkMode("container:"+guard))
	id, err := s.launch(ctx, v, "browser", app, h)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.guardOK(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	url, err := endpoint(g)
	if err != nil {
		t.Fatal(err)
	}
	c, stop := context.WithTimeout(ctx, 55*time.Second)
	defer stop()
	var last error
	if wait(c, func() bool {
		var fp string
		fp, last = s.desktop(c, v, guard, url)
		return last == nil && len(fp) == 64
	}) != nil {
		x, _ := s.inspect(ctx, v, "browser")
		resolv, _ := s.exec(ctx, id, "1000", "cat", "/etc/resolv.conf")
		t.Fatalf("desktop not ready, running=%v resolver=%v last=%v", x.State != nil && x.State.Running, resolverOK(resolv), last)
	}
	if _, err = s.guardOK(ctx, v); err != nil {
		t.Fatal(err)
	}
	t.Log("Chromium HTTPS answered 200 to an anonymous request on the pinned certificate (login off by default)")
}
