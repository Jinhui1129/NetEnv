//go:build integration

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"netenv/internal/engine"
	"netenv/internal/network"
	"netenv/internal/store"
)

// Explicit opt-in, with no writes to the catalog home or its runtime.
func TestSwitchRealPair(t *testing.T) {
	home := os.Getenv("NETENV_TEST_CATALOG_HOME")
	pair := strings.Split(os.Getenv("NETENV_TEST_PAIR"), ",")
	if home == "" || len(pair) != 2 || os.Getenv("NETENV_TEST_PUBLIC") != "yes" {
		t.Skip("requires two approved test routes")
	}
	source, e := (&store.DB{Root: home}).ReadCatalog()
	if e != nil {
		t.Fatal("catalog read failed")
	}
	var list network.Catalog
	for _, raw := range pair {
		index, e := strconv.Atoi(raw)
		if e != nil || index < 0 || index >= len(source.Nodes) || pair[0] == pair[1] {
			t.Fatal("bad selection")
		}
		list.Nodes = append(list.Nodes, source.Nodes[index])
	}
	db, e := store.Open(filepath.Join(t.TempDir(), "switch"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	id := store.ID()
	if e = db.SaveCatalog(list, id); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	s, e := engine.Connect(ctx, db)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	p := newPanel(ctx, db, "127.0.0.1:31001")
	defer p.quit()
	v, e := db.Create("switch-test")
	if e != nil {
		t.Fatal(e)
	}
	v.Prefs.Login = store.LoginOn
	if e = db.ImportNode(&v, list.Nodes[0]); e != nil {
		t.Fatal("import failed")
	}
	defer func() {
		clean, stop := context.WithTimeout(context.Background(), 90*time.Second)
		defer stop()
		current, e := db.Get(v.Name)
		if e != nil {
			t.Error(e)
			return
		}
		if current.Phase != store.Stopped {
			if e = s.Stop(clean, &current); e != nil {
				t.Error(e)
				return
			}
		}
		if e = db.BeginDelete(&current, current.Name, current.Plan(db.Install)); e != nil {
			t.Error(e)
			return
		}
		if e = s.RemoveVolume(clean, current); e != nil {
			t.Error(e)
			return
		}
		if e = db.FinishDelete(current, current.Operation); e != nil {
			t.Error(e)
		}
	}()
	if e = s.Start(ctx, &v, io.Discard); e != nil {
		t.Fatal(e)
	}
	in := actionRequest{Action: "switch", Generation: v.Generation, Catalog: id, Choice: 2}
	if _, e = p.switchNode(ctx, v.Name, in, io.Discard); e != nil {
		t.Fatal(e)
	}
	now, e := db.Get(v.Name)
	if e != nil || now.Generation != v.Generation+1 || now.Volume != v.Volume || !now.Prefs.LoginOn() {
		t.Fatal("switch changed profile or preferences")
	}
	if _, e = p.switchNode(ctx, v.Name, in, io.Discard); e == nil {
		t.Fatal("stale switch accepted")
	}
	x, e := s.Check(ctx, now, engine.TraceURL, false)
	if e != nil {
		t.Fatal(e)
	}
	t.Log("switch succeeded, same profile, stale switch rejected, region", x["country"])
}
