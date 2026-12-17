package engine

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"netenv/internal/store"
)

var cleanupOrder = [...]string{"browser", "vpn", "guard"}

type inventory struct {
	containers map[string]container.InspectResponse
	bridge     string
}

func resourceID(ids store.Runtime, role string) string {
	switch role {
	case "browser":
		return ids.Browser
	case "vpn":
		return ids.VPN
	case "guard":
		return ids.Guard
	}
	return ""
}

// Inspect by name as well as by label. Names detect foreign replacements,
// labels detect duplicates and containers renamed out of the expected slot.
// No stop or delete is issued until the entire generation passes both checks.
func (s *Engine) inventory(ctx context.Context, v store.Env) (inventory, error) {
	set := inventory{containers: make(map[string]container.InspectResponse)}
	if v.Engine == "" || v.Engine != s.ID || v.Operation == "" || v.ID == "" {
		return set, Ownership
	}
	ids := make(map[string]bool)
	for _, role := range cleanupOrder {
		x, err := s.inspect(ctx, v, role)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			if errors.Is(err, Ownership) {
				return set, Ownership
			}
			return set, Unavailable
		}
		if strings.TrimPrefix(x.Name, "/") != name(v, role) || ids[x.ID] {
			return set, Ownership
		}
		ids[x.ID] = true
		set.containers[role] = x
	}
	n, err := s.c.NetworkInspect(ctx, name(v, "bridge"), client.NetworkInspectOptions{})
	if err == nil {
		b := n.Network
		if b.ID == "" || b.Name != name(v, "bridge") || b.Driver != "bridge" || !s.owns(v, "bridge", b.Labels) ||
			(v.Runtime.Bridge != "" && v.Runtime.Bridge != b.ID) {
			return set, Ownership
		}
		for id := range b.Containers {
			if !ids[id] {
				return set, Ownership
			}
		}
		set.bridge = b.ID
	} else if !errdefs.IsNotFound(err) {
		return set, Unavailable
	}
	filters := make(client.Filters).Add("label", "netenv.env="+v.ID)
	all, err := s.c.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return set, Unavailable
	}
	for _, x := range all.Items {
		if !ids[x.ID] {
			return set, Ownership
		}
		delete(ids, x.ID)
	}
	if len(ids) != 0 {
		return set, Ownership
	}
	networks, err := s.c.NetworkList(ctx, client.NetworkListOptions{Filters: filters})
	if err != nil {
		return set, Unavailable
	}
	if set.bridge == "" && len(networks.Items) != 0 ||
		set.bridge != "" && (len(networks.Items) != 1 || networks.Items[0].ID != set.bridge) {
		return set, Ownership
	}
	return set, nil
}

// Use only the inspected IDs. Stop in reverse order so a failed browser
// shutdown leaves the VPN and network protection in place.
func (s *Engine) removeRuntime(ctx context.Context, set inventory) error {
	for _, role := range cleanupOrder {
		x, ok := set.containers[role]
		if !ok {
			continue
		}
		if x.State.Running {
			timeout := 5
			if role == "browser" {
				timeout = 20
				// Give the main Chromium process time to flush cookies, SQLite
				// journals and bookmarks before Docker tears down the desktop.
				// Keep the network guard in place throughout shutdown.
				if x.Config != nil && x.Config.Image == Browser {
					grace, cancel := context.WithTimeout(ctx, 8*time.Second)
					_, _ = s.exec(grace, x.ID, "1000", "sh", "-c", `
export HOME=/config DISPLAY=:0
# Close only this container's Chromium windows, as its unprivileged user.
# The normal close path commits pending cookies before the service exits.
for wid in $(xdotool search --onlyvisible --class '^chromium$' 2>/dev/null); do
  xdotool windowfocus "$wid" && xdotool key ctrl+shift+w 2>/dev/null || continue
  sleep 0.25
done
sleep 3
for i in $(seq 1 10); do
  pgrep -x chromium >/dev/null || exit 0
  sleep 0.2
done`)
					cancel()
				}
			}
			if _, err := s.c.ContainerStop(ctx, x.ID, client.ContainerStopOptions{Timeout: &timeout}); err != nil {
				return Cleanup
			}
		}
		if _, err := s.c.ContainerRemove(ctx, x.ID, client.ContainerRemoveOptions{RemoveVolumes: true}); err != nil {
			return Cleanup
		}
	}
	if set.bridge != "" {
		if _, err := s.c.NetworkRemove(ctx, set.bridge, client.NetworkRemoveOptions{}); err != nil {
			return Cleanup
		}
	}
	return nil
}

func (s *Engine) Clean(ctx context.Context, v store.Env) error {
	set, err := s.inventory(ctx, v)
	if err != nil {
		return err
	}
	return s.removeRuntime(ctx, set)
}

func (s *Engine) finishStop(ctx context.Context, v *store.Env, set inventory) error {
	v.Phase, v.Stage = store.Stopping, "CLEANUP"
	if err := s.db.Save(v); err != nil {
		return err
	}
	if err := s.removeRuntime(ctx, set); err != nil {
		return err
	}
	if err := s.db.ClearPassword(*v); err != nil {
		return Cleanup
	}
	v.Phase, v.Failure = store.Stopped, ""
	v.Runtime = store.Runtime{ProfilePending: v.Runtime.ProfilePending}
	return s.db.Save(v)
}

func (set inventory) complete() bool {
	if set.bridge == "" {
		return false
	}
	for _, role := range cleanupOrder {
		x, ok := set.containers[role]
		if !ok || !x.State.Running {
			return false
		}
	}
	return true
}

// Recover never pulls images, starts containers or removes a named volume.
// The caller holds the per-environment lock for both preview and execution.
func (s *Engine) Recover(ctx context.Context, v *store.Env, preview bool) (Status, error) {
	result := Snapshot(*v)
	result.Preview = preview
	fail := func(err error) (Status, error) {
		result.State, result.Reason = store.Failed, startFailure(err, "RECOVERY")
		if errors.Is(err, Unavailable) {
			result.State = store.Unknown
		}
		result.URL, result.Fingerprint, result.Recovery = "", "", ""
		return result, err
	}
	switch v.Phase {
	case store.Stopped, store.Empty:
		if v.Volume != "" && !v.Runtime.ProfilePending {
			if err := s.volume(ctx, *v, false, false); err != nil {
				return fail(err)
			}
		}
		result.Recovery = "NONE"
		return result, nil
	case store.Starting, store.Stopping, store.Running, store.Blocked, store.Failed:
	default:
		return result, store.Conflict
	}
	set, err := s.inventory(ctx, *v)
	if err != nil {
		return fail(err)
	}
	if v.Volume != "" && !v.Runtime.ProfilePending {
		if err = s.volume(ctx, *v, false, false); err != nil {
			return fail(err)
		}
	}
	if v.Phase != store.Stopping && v.Phase != store.Failed && set.complete() {
		// A complete but unhealthy generation may be reconnecting. Do not
		// destroy it or advertise an entry point based only on container state.
		if v.Volume == "" || v.Runtime.ProfilePending ||
			set.containers["guard"].Config.Image != Guard || set.containers["vpn"].Config.Image != gatewayImage(*v) ||
			set.containers["browser"].Config.Image != Browser {
			return fail(Ownership)
		}
		if !s.db.CheckConfig(*v) {
			return fail(Ownership)
		}
		next := *v
		// Pin the verification to these exact four IDs, including when
		// recovering an older installation without saved IDs.
		next.Runtime = store.Runtime{Bridge: set.bridge, Guard: set.containers["guard"].ID, VPN: set.containers["vpn"].ID, Browser: set.containers["browser"].ID}
		return s.adopt(v, next, s.Observe(ctx, next), preview)
	}
	result.Recovery = "CLEANUP"
	if preview {
		return result, nil
	}
	if err := s.finishStop(ctx, v, set); err != nil {
		return fail(err)
	}
	done := Snapshot(*v)
	done.Recovery = result.Recovery
	return done, nil
}

func (s *Engine) adopt(v *store.Env, next store.Env, observed Status, preview bool) (Status, error) {
	observed.Preview = preview
	if observed.State != store.Running {
		observed.URL, observed.Fingerprint = "", ""
		if observed.State == store.Unknown {
			return observed, Unavailable
		}
		if observed.Reason == "OWNER_MISMATCH" {
			return observed, Ownership
		}
		return observed, Unsafe
	}
	if v.Phase == store.Running && next.Runtime == v.Runtime {
		observed.Recovery = "NONE"
		return observed, nil
	}
	if preview {
		result := Snapshot(*v)
		result.Preview, result.Recovery = true, "ADOPT"
		return result, nil
	}
	next.Phase, next.Failure = store.Running, ""
	if err := s.db.Save(&next); err != nil {
		return Snapshot(*v), err
	}
	*v = next
	observed.Stage, observed.Recovery = "", "ADOPT"
	return observed, nil
}
