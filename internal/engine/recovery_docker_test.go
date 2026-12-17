//go:build integration

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"netenv/internal/store"
)

// The original CLI disappears between container creation and committing RUNNING.
// A second handle must recover just that generation and preserve the named data.
func TestDockerRecovery(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home")
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	s, err := Connect(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	v, err := db.Create("interrupted")
	if err != nil {
		t.Fatal(err)
	}
	v.Phase, v.Stage, v.Engine = store.Starting, "BROWSER", s.ID
	v.Operation, v.Generation, v.Volume, v.Config = store.ID(), 1, store.ID(), store.ID()
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(db.ConfigFile(v), []byte("test-profile"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = db.NewPassword(v); err != nil {
		t.Fatal(err)
	}
	if err = s.volume(ctx, v, true, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 50*time.Second)
		defer stop()
		if err := s.Clean(cleanup, v); err != nil {
			t.Error(err)
		}
		if err := s.volume(cleanup, v, false, true); err != nil {
			t.Error(err)
		}
	})
	net, err := s.bridge(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	v.Runtime.Bridge = net
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	guard, err := s.launchContainer(ctx, &v, "guard", guardConfig("install", "192.0.2.1", "51820"), guardHost(net), true)
	if err != nil {
		t.Fatal(err)
	}
	if err = waitGuard(ctx, s, v); err != nil {
		t.Fatal(err)
	}
	init := true
	testApp := func(mode container.NetworkMode) string {
		app, err := s.launchContainer(ctx, &v, "browser", &container.Config{
			Image: Guard, Entrypoint: []string{"sleep"}, Cmd: []string{"infinity"}, Healthcheck: &container.HealthConfig{Test: []string{"NONE"}},
		}, &container.HostConfig{Init: &init, NetworkMode: mode, CapDrop: []string{"ALL"}, Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: name(v, "profile"), Target: "/config"},
		}}, true)
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	app := testApp(container.NetworkMode("container:" + guard))
	if _, err = s.exec(ctx, app, "", "sh", "-c", "echo persisted >/config/marker"); err != nil {
		t.Fatal(err)
	}
	// Simulate an exited application. A new handle re-reads only persisted state.
	if _, err = s.c.ContainerStop(ctx, app, client.ContainerStopOptions{}); err != nil {
		t.Fatal(err)
	}
	other, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	current, err := other.Get(v.Name)
	if err != nil || current != v || current.Runtime.Browser != app || current.Runtime.Guard != guard {
		t.Fatal("missing persisted container identity", err)
	}
	recovered := *s
	recovered.db = other
	bad := current
	bad.Runtime.Guard = "wrong-id"
	if _, err = recovered.Recover(ctx, &bad, false); !errors.Is(err, Ownership) {
		t.Fatal("accepted mismatched guard", err)
	}
	if result, err := recovered.Recover(ctx, &current, true); err != nil || result.Recovery != "CLEANUP" || !result.Preview {
		t.Fatal("preview", err, result)
	}
	if original, err := db.Get(v.Name); err != nil || original != v {
		t.Fatal("preview modified metadata")
	}
	if x, err := s.inspect(ctx, v, "browser"); err != nil || !profileMounted(v, x.Mounts) {
		t.Fatal("preview changed browser", err)
	}
	if _, err := s.guardOK(ctx, v); err != nil {
		t.Fatal("preview changed guard", err)
	}
	if result, err := recovered.Recover(ctx, &current, false); err != nil || result.State != store.Stopped {
		t.Fatal("recovery", err, result)
	}
	if _, err := s.c.NetworkInspect(ctx, net, client.NetworkInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Fatal("bridge remains", err)
	}
	if _, err := os.Stat(db.PasswordFile(v)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credential remains")
	}
	if data, err := os.ReadFile(db.ConfigFile(v)); err != nil || string(data) != "test-profile" {
		t.Fatal("profile lost")
	}
	if err := s.volume(ctx, current, false, false); err != nil {
		t.Fatal(err)
	}
	v = current
	v.Generation++
	v.Operation, v.Phase = store.ID(), store.Starting
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	next := testApp("none")
	if text, err := s.exec(ctx, next, "", "cat", "/config/marker"); err != nil || text != "persisted" {
		t.Fatal("data lost", err)
	}
	t.Log("foreign ID refused, preview unchanged, interrupted runtime removed, named volume data survived a new generation")
}
