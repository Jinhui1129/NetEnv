package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"netenv/internal/engine"
	"netenv/internal/store"
)

func TestStopAcrossCLIHandles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home")
	t.Setenv("NETENV_HOME", root)
	t.Setenv("DOCKER_HOST", "tcp://remote.invalid:2375")
	t.Setenv("DOCKER_CONTEXT", "")
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := db.Create("work")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := db.Lock(v.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	v.Phase = store.Starting
	v.Stage = "VPN"
	v.Operation = store.ID()
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	command := func(op, want, stage string) {
		t.Helper()
		var out, log bytes.Buffer
		if n := run([]string{op, "work", "--json"}, &out, &log); n != 0 {
			t.Fatal(n, out.String())
		}
		var response struct{ Data engine.Status }
		if err := json.Unmarshal(out.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Data.State != want || response.Data.Stage != stage {
			t.Fatal(out.String())
		}
	}
	command("start", store.Starting, "VPN")
	command("stop", store.Stopping, "CANCELLING")
	command("stop", store.Stopping, "CANCELLING")
	command("status", store.Stopping, "CANCELLING")
	old := v
	for _, next := range []string{store.Starting, store.Running} {
		v.Phase = next
		if err = db.Save(&v); !errors.Is(err, context.Canceled) {
			t.Fatal("stop was lost", err)
		}
	}
	v.Phase = store.Stopped
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	v.Phase = store.Starting
	v.Operation = store.ID()
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	if err = db.RequestStop(old); !errors.Is(err, store.Conflict) {
		t.Fatal("stale stop request applied")
	}
}

func TestListConcurrency(t *testing.T) {
	var active, peak atomic.Int32
	list := make([]store.Env, 13)
	for i := range list {
		list[i].Name = fmt.Sprintf("env-%02d", i)
	}
	ready, release := make(chan struct{}, len(list)), make(chan struct{})
	done := make(chan []engine.Status, 1)
	go func() {
		done <- observeAll(list, func(v store.Env) engine.Status {
			n := active.Add(1)
			defer active.Add(-1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			ready <- struct{}{}
			<-release
			return engine.Snapshot(v)
		})
	}()
	for range 4 {
		select {
		case <-ready:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("observations serialized")
		}
	}
	close(release)
	rows := <-done
	if peak.Load() != 4 || len(rows) != len(list) {
		t.Fatal("unexpected concurrency")
	}
	for i, row := range rows {
		if row.Name != list[i].Name {
			t.Fatal("wrong order")
		}
	}
}

func TestRecoveryOnlyAfterLockRelease(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home")
	t.Setenv("NETENV_HOME", root)
	t.Setenv("DOCKER_HOST", "tcp://remote.invalid:2375")
	t.Setenv("DOCKER_CONTEXT", "")
	db, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := db.Create("work")
	if err != nil {
		t.Fatal(err)
	}
	v.Phase, v.Stage, v.Operation, v.Engine = store.Starting, "GUARD", store.ID(), "private-engine"
	v.Runtime.Guard = "private-guard"
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	unlock, err := db.Lock(v.Name)
	if err != nil {
		t.Fatal(err)
	}
	call := func(want int, cmd ...string) []byte {
		t.Helper()
		var out, logs bytes.Buffer
		if got := run(append(cmd, "--json"), &out, &logs); got != want || !json.Valid(out.Bytes()) {
			t.Fatalf("got %d: %s", got, out.String())
		}
		for _, s := range []string{root, v.ID, v.Operation, v.Engine, v.Runtime.Guard} {
			if bytes.Contains(out.Bytes(), []byte(s)) {
				t.Fatal("diagnostic leaked private metadata")
			}
		}
		return out.Bytes()
	}
	call(4, "recover", v.Name)
	call(4, "recover", v.Name, "--dry-run")
	if data := call(0, "status", v.Name); !bytes.Contains(data, []byte("STARTING")) {
		t.Fatal("active startup treated as interrupted")
	}
	unlock()
	if data := call(0, "diagnose", v.Name); !bytes.Contains(data, []byte("RECOVERY_REQUIRED")) || !bytes.Contains(data, []byte("--dry-run")) {
		t.Fatal(string(data))
	}
	call(3, "recover", v.Name, "--dry-run")
	if saved, err := db.Get(v.Name); err != nil || saved != v {
		t.Fatal("unavailable engine changed environment")
	}
	v.Phase = store.Deleting
	if err = db.Save(&v); err != nil {
		t.Fatal(err)
	}
	call(4, "recover", v.Name)
	if saved, err := db.Get(v.Name); err != nil || saved != v {
		t.Fatal("recovery touched a deletion")
	}
}
