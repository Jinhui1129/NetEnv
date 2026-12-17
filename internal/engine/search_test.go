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

// The browser template must carry the search engine policy, or a fresh profile
// would open with DuckDuckGo, which Chromium lists first.
func TestChromiumSearchEngine(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "search"))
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
	v := store.Env{ID: store.ID(), Name: "search-test", Engine: s.ID, Operation: store.ID(), Generation: 1, Volume: store.ID()}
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
	guard, err := s.launch(ctx, v, "guard", guardConfig("install", "192.0.2.1", "51820"), guardHost(bridge))
	if err != nil {
		t.Fatal(err)
	}
	if err = waitGuard(ctx, s, v); err != nil {
		t.Fatal(err)
	}
	if _, err = s.exec(ctx, guard, "", "sh", "-c", "echo nameserver 127.0.0.1 > /etc/resolv.conf"); err != nil {
		t.Fatal(err)
	}
	if err = s.volume(ctx, v, true, false); err != nil {
		t.Fatal(err)
	}
	app, h := s.browserTemplate(v, container.NetworkMode("container:"+guard))
	mounted := false
	for _, m := range h.Mounts {
		if m.Target == "/etc/chromium/policies/managed/netenv.json" {
			mounted = true
		}
	}
	if !mounted {
		t.Fatal("search policy not mounted")
	}
	browser, err := s.launch(ctx, v, "browser", app, h)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.guardOK(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = endpoint(g); err != nil {
		t.Fatal(err)
	}
	// Wait for the desktop to come up the same way the engine does, otherwise
	// Chromium never creates its profile and the policy cannot be observed.
	g, err = s.guardOK(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	url, err := endpoint(g)
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, waitStop := context.WithTimeout(ctx, 60*time.Second)
	defer waitStop()
	var lastErr error
	if wait(waitCtx, func() bool { _, lastErr = s.desktop(waitCtx, v, guard, url); return lastErr == nil }) != nil {
		t.Fatalf("desktop not ready: %v", lastErr)
	}
	c, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	var out string
	var last error
	for {
		out, last = s.exec(c, browser, "0", "sh", "-c", `grep -o '"short_name":"[^"]*"' /config/.config/chromium/Default/Preferences 2>/dev/null | head -4`)
		if last == nil && contains(out, "short_name") {
			break
		}
		if c.Err() != nil {
			t.Fatalf("Preferences never appeared: %v (%s)", last, out)
		}
		select {
		case <-c.Done():
			t.Fatalf("Preferences never appeared: %v (%s)", last, out)
		case <-time.After(time.Second):
		}
	}
	if !contains(out, "Google") {
		t.Fatalf("default search engine is not Google: %s", out)
	}
	t.Logf("profile search engines: %s", out)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
