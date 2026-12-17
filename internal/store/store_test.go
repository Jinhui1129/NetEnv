package store

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"netenv/internal/network"
)

func TestUpgradePreviewStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".netenv-home"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite3", filepath.Join(dir, "netenv.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Build the schema a 0.2.0-dev.1 database had: no stage, runtime or prefs.
	legacy := strings.Replace(schema,
		", failure TEXT NOT NULL DEFAULT '',\n stage TEXT NOT NULL DEFAULT '', runtime TEXT NOT NULL DEFAULT '{}', prefs TEXT NOT NULL DEFAULT '{}'",
		", failure TEXT NOT NULL DEFAULT ''", 1)
	if strings.Contains(legacy, "prefs") || strings.Contains(legacy, "runtime TEXT") {
		t.Fatal("legacy schema still has new columns")
	}
	if _, err = old.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	id, config, volume := ID(), ID(), ID()
	if _, err = old.Exec("INSERT INTO environments(name,id,phase,revision,config,volume) VALUES('old',?,'STOPPED',8,?,?)", id, config, volume); err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		db, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		v, err := db.Get("old")
		db.Close()
		if err != nil || v.Stage != "" || v.ID != id || v.Revision != 8 || v.Config != config || v.Volume != volume || v.Phase != Stopped {
			t.Fatal("upgrade changed existing environment")
		}
	}
	backups, err := filepath.Glob(filepath.Join(dir, "before-recovery-*.db"))
	if err != nil || len(backups) != 1 {
		t.Fatal("expected one pre-upgrade snapshot", err)
	}
	prev, err := sql.Open("sqlite3", backups[0])
	if err != nil {
		t.Fatal(err)
	}
	defer prev.Close()
	var saved string
	var migrated int
	if err = prev.QueryRow("SELECT id FROM environments WHERE name='old'").Scan(&saved); err != nil || saved != id {
		t.Fatal("invalid snapshot", err)
	}
	if err = prev.QueryRow("SELECT COUNT(*) FROM pragma_table_info('environments') WHERE name IN ('runtime','prefs')").Scan(&migrated); err != nil || migrated != 0 {
		t.Fatal("backup taken too late")
	}
}

func TestEnvironment(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home")
	s, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	a, e := s.Create("work-a")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Create("work-a"); !errors.Is(e, Conflict) {
		t.Fatal(e)
	}
	if _, e = s.Create("../work"); e == nil {
		t.Fatal("unsafe environment name")
	}
	release, e := s.Lock(a.Name)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Lock(a.Name); !errors.Is(e, Conflict) {
		t.Fatal("missing lock")
	}
	release()
	stale := a
	k := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("K", 32)))
	source := filepath.Join(t.TempDir(), "user.conf")
	raw := "[Interface]\nAddress=10.0.0.1/32\nPrivateKey=" + k + "\n[Peer]\nPublicKey=" + k + "\nEndpoint=8.8.8.8:51820\nAllowedIPs=0.0.0.0/0\n"
	if e = os.WriteFile(source, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	p, e := ReadProfile(source)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Import(&a, p); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(s.Save(&stale), Conflict) {
		t.Fatal("stale save")
	}
	path := s.ConfigFile(a)
	if _, e = ReadProfile(path); e != nil {
		t.Fatal(e)
	}
	if e = s.Import(&a, p); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("old secret remains")
	}
	b, e := s.Create("work-b")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Import(&b, p); e != nil {
		t.Fatal(e)
	}
	a.Phase = Starting
	if e = s.Save(&a); e != nil {
		t.Fatal(e)
	}
	b.Phase = Starting
	if !errors.Is(s.Save(&b), IdentityUsed) {
		t.Fatal("concurrent client allowed")
	}
	if !errors.Is(s.Import(&a, p), Conflict) {
		t.Fatal("live import")
	}
	a.Phase = Stopped
	if e = s.Save(&a); e != nil {
		t.Fatal(e)
	}
	plan := a.Plan(s.Install)
	if !errors.Is(s.BeginDelete(&a, b.Name, plan), InvalidPlan) {
		t.Fatal("wrong confirmation")
	}
	if e = s.BeginDelete(&a, a.Name, plan); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(s.FinishDelete(a, ID()), InvalidPlan) {
		t.Fatal("wrong operation")
	}
	if e = s.FinishDelete(a, a.Operation); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(source); e != nil {
		t.Fatal("lost original file")
	}
	if _, e = os.Stat(s.ConfigFile(b)); e != nil {
		t.Fatal("lost other secret")
	}
	c, e := s.Create("work-a")
	if e != nil {
		t.Fatal(e)
	}
	if !errors.Is(s.BeginDelete(&c, c.Name, plan), InvalidPlan) {
		t.Fatal("stale delete accepted")
	}
	db, e := os.ReadFile(filepath.Join(root, "netenv.db"))
	if e != nil || strings.Contains(string(db), k) {
		t.Fatal("unsafe metadata")
	}
}
func TestUnmanagedRoot(t *testing.T) {
	d := t.TempDir()
	if e := os.WriteFile(filepath.Join(d, "unrelated"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	if db, e := Open(d); e == nil {
		db.Close()
		t.Fatal("accepted unknown directory")
	}
}

func TestClashStoreAndConcurrentNodes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home")
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	cat, err := network.ParseCatalog([]byte("proxies:\n  - {name: JP-01, type: trojan, server: jp.example.com, port: 443, password: secret-pw}\n  - {name: US-01, type: vless, server: us.example.com, port: 443, uuid: 11111111-2222-3333-4444-555555555555, tls: true}\n"))
	if err != nil {
		t.Fatal(err)
	}
	id := ID()
	if err = s.SaveCatalog(cat, id); err != nil {
		t.Fatal(err)
	}
	if !s.CatalogCurrent(id) || s.CatalogID() != id || s.CatalogCurrent("0000") {
		t.Fatal("catalog id not persisted")
	}
	// The id is local metadata, never the provider URL or a token.
	if data, err := os.ReadFile(s.catalogPath()); err != nil || strings.Contains(string(data), id) {
		t.Fatal("catalog id written into the node list")
	}
	loaded, err := s.ReadCatalog()
	if err != nil || len(loaded.Nodes) != 2 || loaded.Nodes[0].Name != "JP-01" {
		t.Fatalf("unexpected catalog: %+v %v", loaded, err)
	}

	a, err := s.Create("japan")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Create("japan-2")
	if err != nil {
		t.Fatal(err)
	}
	// Two environments may run concurrently even when choosing the exact same Clash node.
	if err = s.ImportNode(&a, loaded.Nodes[0]); err != nil {
		t.Fatal(err)
	}
	if err = s.ImportNode(&b, loaded.Nodes[0]); err != nil {
		t.Fatal(err)
	}
	if !a.IsClash() || !s.CheckConfig(a) || !s.CheckConfig(b) {
		t.Fatal("clash config check failed")
	}
	a.Phase = Running
	if err = s.Save(&a); err != nil {
		t.Fatal(err)
	}
	b.Phase = Running
	if err = s.Save(&b); err != nil {
		t.Fatalf("same clash node rejected across two environments: %v", err)
	}
	a.Phase = Stopped
	if err = s.Save(&a); err != nil {
		t.Fatal(err)
	}
	oldFile := s.ConfigFile(a)
	// Switching node replaces old clash-<id>.json file cleanly.
	if err = s.ImportNode(&a, loaded.Nodes[1]); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(oldFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("previous clash node file was not removed")
	}
	n, err := s.ReadNode(a)
	if err != nil || n.Name != "US-01" {
		t.Fatal("failed to read updated clash node")
	}
	if err = s.ForgetCatalog(); err != nil {
		t.Fatal(err)
	}
	empty, err := s.ReadCatalog()
	if err != nil || len(empty.Nodes) != 0 {
		t.Fatal("catalog not forgotten")
	}
	// A forgotten list must not keep its id, and the chosen node stays intact.
	if s.CatalogCurrent(id) || s.CatalogID() != "" {
		t.Fatal("forgotten catalog id still accepted")
	}
	if n, err := s.ReadNode(a); err != nil || n.Name != "US-01" {
		t.Fatal("clearing the catalog dropped a chosen node")
	}
	rawDB, err := os.ReadFile(filepath.Join(root, "netenv.db"))
	if err != nil || strings.Contains(string(rawDB), "secret-pw") {
		t.Fatal("secret leaked to sqlite db")
	}
}

func TestCredentialLifecycleAndClone(t *testing.T) {
	db, e := Open(filepath.Join(t.TempDir(), "data"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	cat, e := network.ParseCatalog([]byte("proxies:\n  - {name: one, server: example.org, type: trojan, password: fixture-private, port: 443}"))
	if e != nil {
		t.Fatal(e)
	}
	if ProtectedStorage {
		cat.Source = "https://provider.invalid/sub?secret=fixture-link"
	}
	if e = db.SaveCatalog(cat, ID()); e != nil {
		t.Fatal(e)
	}
	read, e := db.ReadCatalog()
	if e != nil || read.Source != cat.Source {
		t.Fatal("link round trip failed")
	}
	original, _ := db.Create("original")
	original.Prefs.Login = LoginOn
	if e = db.ImportNode(&original, cat.Nodes[0]); e != nil {
		t.Fatal(e)
	}
	copyEnv, e := db.Clone("original", "other")
	if e != nil || !copyEnv.Prefs.LoginOn() || copyEnv.Volume != "" || copyEnv.ID == original.ID || copyEnv.Config == original.Config || !db.CheckConfig(copyEnv) {
		t.Fatal("clone isolation", e)
	}
	if _, e = db.Clone("original", "other"); !errors.Is(e, Conflict) {
		t.Fatal("duplicate clone")
	}
	if !ProtectedStorage {
		cat.Source = "https://provider.invalid"
		if !errors.Is(db.SaveCatalog(cat, ID()), ErrProtection) {
			t.Fatal("unprotected URL accepted")
		}
		return
	}
	assertEncrypted := func(path string) []byte {
		data, e := os.ReadFile(path)
		if e != nil || !bytes.HasPrefix(data, []byte(sealedPrefix)) || bytes.Contains(data, []byte("fixture-")) {
			t.Fatal("credential unprotected")
		}
		return data
	}
	assertEncrypted(db.catalogPath())
	assertEncrypted(db.ConfigFile(original))
	data := assertEncrypted(db.ConfigFile(copyEnv))
	data[len(data)-1] ^= 1
	if os.WriteFile(db.ConfigFile(copyEnv), data, 0600) != nil || db.CheckConfig(copyEnv) {
		t.Fatal("modified ciphertext accepted")
	}
	raw, _ := json.Marshal(cat.Nodes[0])
	list, _ := json.Marshal(cat)
	if writePrivate(db.ConfigFile(copyEnv), string(raw)) != nil || writePrivate(db.catalogPath(), string(list)) != nil {
		t.Fatal("legacy write")
	}
	unsafeList := `{"link":"https://unexpected.invalid",` + string(list[1:])
	if writePrivate(db.catalogPath(), unsafeList) != nil {
		t.Fatal("write fixture")
	}
	if _, e := db.ReadCatalog(); !errors.Is(e, ErrProtection) {
		t.Fatal("plaintext link accepted")
	}
	if _, e := db.ProtectExisting(); !errors.Is(e, ErrProtection) {
		t.Fatal("plaintext link migrated")
	}
	if writePrivate(db.catalogPath(), string(list)) != nil {
		t.Fatal("restore fixture")
	}
	if n, e := db.ProtectExisting(); e != nil || n != 2 || !db.CheckConfig(copyEnv) {
		t.Fatal("migration failed", n, e)
	}
	if n, e := db.ProtectExisting(); e != nil || n != 0 {
		t.Fatal("migration not idempotent")
	}
	assertEncrypted(db.catalogPath())
	assertEncrypted(db.ConfigFile(copyEnv))
}
