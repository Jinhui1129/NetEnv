package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"netenv/internal/store"
)

func interrupted(t *testing.T) (*Engine, store.Env) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	v, err := db.Create("work")
	if err != nil {
		t.Fatal(err)
	}
	v.Generation, v.Engine, v.Operation, v.Phase, v.Stage = 2, "engine", store.ID(), store.Starting, "BROWSER"
	v.Runtime = store.Runtime{Bridge: "net-id", Guard: "g-id", VPN: "v-id", Browser: "b-id"}
	if err := db.Save(&v); err != nil {
		t.Fatal(err)
	}
	return &Engine{ID: "engine", db: db}, v
}

func TestAdoption(t *testing.T) {
	s, v := interrupted(t)
	old := v
	next := v
	healthy := Status{State: store.Running, Guard: "verified", Tunnel: "healthy", Browser: "ready", URL: "https://127.0.0.1:1234/", Stage: v.Stage}
	for _, state := range []string{store.Unknown, store.Blocked, store.Failed} {
		x := healthy
		x.State = state
		if got, err := s.adopt(&v, next, x, false); err == nil || got.URL != "" {
			t.Fatal("unhealthy recovery exposed a desktop", state)
		}
	}
	if plan, err := s.adopt(&v, next, healthy, true); err != nil || !plan.Preview || plan.Recovery != "ADOPT" || plan.URL != "" {
		t.Fatal("unsafe preview", plan, err)
	}
	if saved, err := s.db.Get(v.Name); err != nil || saved != old || v != old {
		t.Fatal("state changed before adoption")
	}
	got, err := s.adopt(&v, next, healthy, false)
	if err != nil || got.Recovery != "ADOPT" || got.Stage != "" || got.URL == "" {
		t.Fatal(got, err)
	}
	if saved, err := s.db.Get(v.Name); err != nil || saved.Phase != store.Running || saved.Stage != "" || saved.Generation != old.Generation || saved.Operation != old.Operation {
		t.Fatal("adoption created a new instance")
	}
	before := v
	if got, err = s.adopt(&v, v, healthy, false); err != nil || got.Recovery != "NONE" || v != before {
		t.Fatal("healthy retry must be a no-op", err)
	}
	s, v = interrupted(t)
	if err = s.db.RequestStop(v); err != nil {
		t.Fatal(err)
	}
	if got, err = s.adopt(&v, v, healthy, false); !errors.Is(err, context.Canceled) || got.URL != "" {
		t.Fatal("cancelled generation adopted", err)
	}
}

func TestProfileMount(t *testing.T) {
	v := store.Env{Volume: store.ID()}
	m := container.MountPoint{Type: mount.TypeVolume, Destination: "/config", RW: true, Name: name(v, "profile")}
	if !profileMounted(v, []container.MountPoint{m}) || profileMounted(v, []container.MountPoint{m, m}) {
		t.Fatal("expected exactly one profile mount")
	}
	for _, bad := range []container.MountPoint{
		{Type: mount.TypeVolume, Destination: "/config", RW: true, Name: "other"},
		{Type: mount.TypeBind, Destination: "/config", RW: true, Name: m.Name},
		{Type: mount.TypeVolume, Destination: "/config", Name: m.Name},
	} {
		if profileMounted(v, []container.MountPoint{bad}) {
			t.Fatal("accepted unsafe profile mount")
		}
	}
	v.Runtime.ProfilePending = true
	if profileMounted(v, []container.MountPoint{m}) {
		t.Fatal("accepted uncommitted profile")
	}
}

// These responses model Docker restarts and races without access to a daemon.
// Each failure must be discovered before the first destructive request.
func TestRecoverGeneration(t *testing.T) {
	for _, scenario := range []string{"foreign engine", "wrong role", "replaced ID", "foreign network", "foreign endpoint", "duplicate", "renamed", "lost daemon", "missing profile", "stopped", "partial", "stop fails", "interrupted stop", "reserved profile"} {
		t.Run(scenario, func(t *testing.T) {
			s, v := interrupted(t)
			switch scenario {
			case "foreign engine":
				s.ID = "new-engine"
			case "missing profile":
				v.Volume = store.ID()
			case "reserved profile":
				v.Volume = store.ID()
				v.Runtime.ProfilePending = true
			case "stopped":
				v.Phase = store.Running
			case "interrupted stop":
				v.Phase = store.Stopping
			}
			if err := s.db.Save(&v); err != nil {
				t.Fatal(err)
			}
			old := v
			var changes []string
			calls := 0
			transport := fakeTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				respond := func(status int, data any) (*http.Response, error) {
					b, _ := json.Marshal(data)
					return &http.Response{StatusCode: status, Status: http.StatusText(status), Request: r,
						Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
				}
				path := strings.TrimPrefix(r.URL.Path, "/v1.54")
				if r.Method != "GET" {
					changes = append(changes, r.Method+" "+path)
					if scenario == "stop fails" {
						return respond(500, map[string]any{"message": "unavailable"})
					}
					return respond(204, nil)
				}
				if scenario == "lost daemon" {
					return respond(500, map[string]any{"message": "raw Docker error"})
				}
				missing := func() (*http.Response, error) { return respond(404, map[string]any{"message": "missing"}) }
				absent := func(role string) bool {
					return (role == "vpn" && scenario == "partial") || (role == "browser" && scenario == "renamed")
				}
				for _, role := range cleanupOrder {
					if path != "/containers/"+name(v, role)+"/json" {
						continue
					}
					if absent(role) {
						return missing()
					}
					labels := s.labels(v, role)
					if role == "guard" && scenario == "wrong role" {
						labels["netenv.role"] = "vpn"
					}
					id := resourceID(old.Runtime, role)
					if role == "guard" && scenario == "replaced ID" {
						id = "replaced"
					}
					return respond(200, map[string]any{
						"Id": id, "Name": "/" + name(v, role), "Config": map[string]any{"Labels": labels},
						"HostConfig": map[string]any{}, "State": map[string]any{"Running": scenario != "stopped"},
					})
				}
				switch path {
				case "/networks/" + name(v, "bridge"):
					labels := s.labels(v, "bridge")
					if scenario == "foreign network" {
						labels["netenv.operation"] = "other"
					}
					endpoints := map[string]any{}
					if scenario == "foreign endpoint" {
						endpoints["unmanaged"] = map[string]any{}
					}
					return respond(200, map[string]any{"Id": "net-id", "Driver": "bridge", "Name": name(v, "bridge"), "Labels": labels, "Containers": endpoints})
				case "/containers/json":
					if r.URL.Query().Get("all") != "1" || !strings.Contains(r.URL.Query().Get("filters"), "netenv.env="+v.ID) {
						t.Error("missing environment filter")
					}
					items := []map[string]string{{"Id": "b-id"}, {"Id": "g-id"}}
					if !absent("vpn") {
						items = append(items, map[string]string{"Id": "v-id"})
					}
					if scenario == "duplicate" {
						items = append(items, map[string]string{"Id": "duplicate"})
					}
					return respond(200, items)
				case "/networks":
					return respond(200, []map[string]string{{"Id": "net-id"}})
				case "/volumes/" + name(v, "profile"):
					return missing()
				}
				t.Errorf("unexpected request %s", path)
				return missing()
			})
			c, err := client.New(client.WithAPIVersion("1.54"), client.WithHTTPClient(&http.Client{Transport: transport}))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			s.c = c
			ctx := t.Context()
			ok := scenario == "partial" || scenario == "stopped" || scenario == "interrupted stop" || scenario == "stop fails" || scenario == "reserved profile"
			// Simulate a missing VPN during the first allocation and a browser stop failure.
			if scenario == "stop fails" || scenario == "reserved profile" {
				v.Phase = store.Stopping
				if err := s.db.Save(&v); err != nil {
					t.Fatal(err)
				}
				old = v
			}
			if ok {
				plan, err := s.Recover(ctx, &v, true)
				if err != nil || plan.Recovery != "CLEANUP" || !plan.Preview || v != old || len(changes) > 0 {
					t.Fatal("preview", plan, err, changes)
				}
			}
			got, err := s.Recover(ctx, &v, false)
			if !ok {
				expected := Ownership
				if scenario == "lost daemon" {
					expected = Unavailable
				}
				if scenario == "missing profile" {
					expected = ProfileMissing
				}
				if !errors.Is(err, expected) || len(changes) != 0 || got.URL != "" {
					t.Fatal("unsafe reconciliation", got, err, changes)
				}
				if scenario == "lost daemon" && got.State != store.Unknown {
					t.Fatal("should report unknown")
				}
				if scenario == "foreign engine" && calls != 0 {
					t.Fatal("contacted foreign engine")
				}
				if saved, e := s.db.Get(old.Name); e != nil || saved != old {
					t.Fatal("changed local record")
				}
				return
			}
			if scenario == "stop fails" {
				if !errors.Is(err, Cleanup) || !slices.Equal(changes, []string{"POST /containers/b-id/stop"}) || v.Phase != store.Stopping {
					t.Fatal("gateway removed after failed browser stop", changes, err)
				}
				return
			}
			expected := []string{}
			for _, id := range []string{"b-id", "v-id", "g-id"} {
				if id == "v-id" && scenario == "partial" {
					continue
				}
				if scenario != "stopped" {
					expected = append(expected, "POST /containers/"+id+"/stop")
				}
				expected = append(expected, "DELETE /containers/"+id)
			}
			expected = append(expected, "DELETE /networks/net-id")
			if err != nil || !slices.Equal(expected, changes) || got.State != store.Stopped || v.Runtime.ProfilePending != old.Runtime.ProfilePending {
				t.Fatal("wrong recovery order", err, changes, got)
			}
			if repeat, err := s.Recover(ctx, &v, false); err != nil || repeat.Recovery != "NONE" || !slices.Equal(expected, changes) {
				t.Fatal("repeated cleanup", err)
			}
		})
	}
}
