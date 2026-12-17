// Package store persists non-secret metadata and manages restricted credential files.
package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "github.com/ncruces/go-sqlite3/driver"
	"netenv/internal/network"
)

const (
	Empty    = "UNCONFIGURED"
	Stopped  = "STOPPED"
	Starting = "STARTING"
	Running  = "RUNNING"
	Blocked  = "BLOCKED"
	Stopping = "STOPPING"
	Failed   = "FAILED"
	Deleting = "DELETING"
	Unknown  = "UNKNOWN"
)

var (
	NamePattern  = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
	validID      = regexp.MustCompile("^[0-9a-f]{32}$")
	Conflict     = errors.New("环境已存在、状态冲突或正在执行其他操作")
	NotFound     = errors.New("找不到环境")
	IdentityUsed = errors.New("该客户端与对端组合已在另一环境使用")
	InvalidPlan  = errors.New("确认名称或删除预览已失效，请重新预览")
)

func ID() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }

type DB struct {
	db            *sql.DB
	Root, Install string
}
type Env struct {
	Name                                                 string
	ID                                                   string
	Phase                                                string
	Stage                                                string
	Revision                                             int64
	Generation                                           int64
	Config, Identity, Engine, Operation, Volume, Failure string
	Runtime                                              Runtime
	// Prefs are user choices for this environment. They survive restarts and
	// never describe Docker resources, so they are stored apart from Runtime.
	Prefs Prefs
}

// Login defaults to off: the desktop listens on loopback only and a person who
// owns the machine is the expected user. SearchEngine defaults to Google.
type Prefs struct {
	TUN          bool   `json:"tun,omitempty"`
	Login        string `json:"login,omitempty"`
	SearchEngine string `json:"search,omitempty"`
}

const (
	LoginOff = "off"
	LoginOn  = "on"
)

// LoginOn reports whether the desktop requires the per-run password.
func (p Prefs) LoginOn() bool { return p.Login == LoginOn }

// Search returns the selected engine, defaulting to Google.
func (p Prefs) Search() string {
	if _, ok := searchEngines[p.SearchEngine]; ok {
		return p.SearchEngine
	}
	return "google"
}

// searchEngines maps a stable key to the template and name Chromium needs.
var searchEngines = map[string]struct{ Name, Template, Suggest string }{
	"google":     {"Google", "https://www.google.com/search?q={searchTerms}", "https://www.google.com/complete/search?client=chrome&q={searchTerms}"},
	"bing":       {"Bing", "https://www.bing.com/search?q={searchTerms}", "https://api.bing.com/osjson.aspx?q={searchTerms}"},
	"duckduckgo": {"DuckDuckGo", "https://duckduckgo.com/?q={searchTerms}", "https://duckduckgo.com/ac/?q={searchTerms}"},
	"baidu":      {"百度", "https://www.baidu.com/s?wd={searchTerms}", "https://suggestion.baidu.com/su?wd={searchTerms}"},
}

// Runtime binds one generation to Docker IDs. A reserved profile has never
// been handed to a browser, so an interrupted first creation can be retried.
type Runtime struct {
	Bridge, Guard, VPN, Browser string
	ProfilePending              bool
}

func (e Env) Plan(install string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s:%d:%s:%s", install, e.ID, e.Engine, e.Revision, e.Volume, e.Config)))
	return hex.EncodeToString(sum[:16])
}

const schema = `
PRAGMA busy_timeout=4000;
CREATE TABLE IF NOT EXISTS settings(singleton INTEGER PRIMARY KEY CHECK(singleton=1), installation TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS environments(
 name TEXT PRIMARY KEY, id TEXT NOT NULL UNIQUE, phase TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1,
 generation INTEGER NOT NULL DEFAULT 0, config TEXT NOT NULL DEFAULT '', identity TEXT NOT NULL DEFAULT '',
 engine TEXT NOT NULL DEFAULT '', operation TEXT NOT NULL DEFAULT '', volume TEXT NOT NULL DEFAULT '', failure TEXT NOT NULL DEFAULT '',
 stage TEXT NOT NULL DEFAULT '', runtime TEXT NOT NULL DEFAULT '{}', prefs TEXT NOT NULL DEFAULT '{}'
);
CREATE UNIQUE INDEX IF NOT EXISTS active_identity ON environments(identity)
 WHERE identity<>'' AND phase NOT IN ('STOPPED','UNCONFIGURED','DELETING');
`

func Open(path string) (*DB, error) {
	if !filepath.IsAbs(path) || filepath.Dir(path) == path || strings.HasPrefix(filepath.VolumeName(path), "\\\\") {
		return nil, errors.New("需要本机专用数据目录")
	}
	// Never change permissions of an unrelated directory selected via NETENV_HOME.
	if entries, e := os.ReadDir(path); e == nil && len(entries) > 0 {
		if _, e := os.Lstat(filepath.Join(path, ".netenv-home")); e != nil {
			return nil, errors.New("请指定空目录或已有的 NetEnv 目录")
		}
	}
	if e := os.MkdirAll(path, 0700); e != nil {
		return nil, e
	}
	if ordinaryPath(path) != nil || !localFile(path) {
		return nil, errors.New("需要本机专用数据目录")
	}
	if e := secureDir(path); e != nil {
		return nil, e
	}
	marker, e := os.OpenFile(filepath.Join(path, ".netenv-home"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e == nil {
		marker.Close()
	} else if !errors.Is(e, os.ErrExist) {
		return nil, e
	}
	db, e := sql.Open("sqlite3", filepath.Join(path, "netenv.db"))
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	s := &DB{db: db, Root: path}
	if _, e = db.Exec(schema); e == nil {
		e = migrate(db, path)
	}
	if e == nil {
		_, e = db.Exec("INSERT OR IGNORE INTO settings VALUES(1,?)", ID())
	}
	if e == nil {
		e = db.QueryRow("SELECT installation FROM settings").Scan(&s.Install)
	}
	if e != nil || !validID.MatchString(s.Install) {
		db.Close()
		return nil, errors.New("初始化元数据失败，请检查数据目录")
	}
	return s, nil
}

// Both preview schemas can be upgraded without rewriting existing rows.
func migrate(db *sql.DB, root string) error {
	// VACUUM INTO captures a consistent SQLite snapshot, including committed
	// WAL pages. It must run outside the schema transaction.
	var needsBackup bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM environments)
		AND (SELECT count(*) FROM pragma_table_info('environments') WHERE name IN ('stage','runtime','prefs')) < 3`).Scan(&needsBackup); err != nil {
		return err
	}
	if needsBackup {
		file, err := os.CreateTemp(root, "before-recovery-*.db")
		if err != nil {
			return err
		}
		if err = file.Close(); err != nil {
			return err
		}
		if _, err = db.Exec("VACUUM INTO ?", file.Name()); err != nil {
			os.Remove(file.Name())
			return err
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, col := range []struct{ name, ddl string }{
		{"stage", "ALTER TABLE environments ADD COLUMN stage TEXT NOT NULL DEFAULT ''"},
		{"runtime", "ALTER TABLE environments ADD COLUMN runtime TEXT NOT NULL DEFAULT '{}'"},
		{"prefs", "ALTER TABLE environments ADD COLUMN prefs TEXT NOT NULL DEFAULT '{}'"},
	} {
		var count int
		if err = tx.QueryRow("SELECT COUNT(*) FROM pragma_table_info('environments') WHERE name=?", col.name).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err = tx.Exec(col.ddl); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
func (s *DB) Close() { s.db.Close() }

func (s *DB) Lock(name string) (func(), error) {
	if !NamePattern.MatchString(name) {
		return nil, errors.New("环境名称无效")
	}
	return s.fileLock("lock-" + name)
}

func (s *DB) fileLock(key string) (func(), error) {
	f, e := os.OpenFile(filepath.Join(s.Root, key), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if lockFile(f) != nil {
		f.Close()
		return nil, Conflict
	}
	return func() { f.Close() }, nil
}

func (s *DB) Create(name string) (Env, error) {
	if !NamePattern.MatchString(name) {
		return Env{}, errors.New("环境名称无效")
	}
	r, e := s.db.Exec("INSERT INTO environments(name,id,phase) VALUES(?,?,?) ON CONFLICT(name) DO NOTHING", name, ID(), Empty)
	if e != nil {
		return Env{}, e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Env{}, Conflict
	}
	return s.Get(name)
}

const selectEnv = "SELECT name,id,phase,revision,generation,config,identity,engine,operation,volume,failure,stage,runtime,prefs FROM environments"

type scanner interface{ Scan(...any) error }

func read(row scanner) (Env, error) {
	var v Env
	var refs, prefs string
	err := row.Scan(&v.Name, &v.ID, &v.Phase, &v.Revision, &v.Generation, &v.Config, &v.Identity, &v.Engine, &v.Operation, &v.Volume, &v.Failure, &v.Stage, &refs, &prefs)
	if errors.Is(err, sql.ErrNoRows) {
		return v, NotFound
	}
	if err != nil {
		return v, err
	}
	if json.Unmarshal([]byte(refs), &v.Runtime) != nil || json.Unmarshal([]byte(prefs), &v.Prefs) != nil || !NamePattern.MatchString(v.Name) || !validID.MatchString(v.ID) || (v.Config != "" && !validID.MatchString(v.Config)) || (v.Volume != "" && !validID.MatchString(v.Volume)) {
		return Env{}, errors.New("元数据异常")
	}
	return v, nil
}
func (s *DB) Get(name string) (Env, error) {
	return read(s.db.QueryRow(selectEnv+" WHERE name=?", name))
}
func (s *DB) List() ([]Env, error) {
	rows, e := s.db.Query(selectEnv + " ORDER BY name")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Env{}
	for rows.Next() {
		v, e := read(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RequestStop only signals the current operation. Its lock holder remains
// the sole owner of resource cleanup and of the next revision.
func (s *DB) RequestStop(v Env) error {
	if v.Operation == "" || v.Phase != Starting {
		return Conflict
	}
	r, err := s.db.Exec("UPDATE environments SET phase=?,stage='CANCELLING' WHERE id=? AND operation=? AND phase=?", Stopping, v.ID, v.Operation, Starting)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Conflict
	}
	return nil
}

func (s *DB) StopRequested(id, op string) (bool, error) {
	var phase string
	err := s.db.QueryRow("SELECT phase FROM environments WHERE id=? AND operation=?", id, op).Scan(&phase)
	if err != nil {
		return false, err
	}
	return phase == Stopping, nil
}

// Save commits a new revision. Cancellation and the last RUNNING transition
// must race in a single SQL statement, even between two watcher polls.
func (s *DB) Save(v *Env) error {
	if v.Phase != Starting && v.Phase != Stopping {
		v.Stage = ""
	}
	refs, err := json.Marshal(v.Runtime)
	if err != nil {
		return err
	}
	prefs, err := json.Marshal(v.Prefs)
	if err != nil {
		return err
	}
	r, e := s.db.Exec(`UPDATE environments SET phase=?,generation=?,config=?,identity=?,engine=?,operation=?,volume=?,failure=?,stage=?,runtime=?,prefs=?,revision=revision+1
		WHERE id=? AND revision=? AND NOT(phase='STOPPING' AND ? IN ('STARTING','RUNNING'))`, v.Phase, v.Generation, v.Config, v.Identity, v.Engine, v.Operation, v.Volume, v.Failure, v.Stage, string(refs), string(prefs), v.ID, v.Revision, v.Phase)
	if e != nil {
		if strings.Contains(e.Error(), "environments.identity") {
			return IdentityUsed
		}
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		if cancelled, _ := s.StopRequested(v.ID, v.Operation); cancelled {
			return context.Canceled
		}
		return Conflict
	}
	v.Revision++
	return nil
}
func (v Env) IsClash() bool { return strings.HasPrefix(v.Identity, "clash:") }
func (s *DB) ConfigFile(v Env) string {
	if v.IsClash() {
		return filepath.Join(s.Root, "clash-"+v.Config+".json")
	}
	return filepath.Join(s.Root, "wg-"+v.Config+".conf")
}
func (s *DB) PasswordFile(v Env) string { return filepath.Join(s.Root, "auth-"+v.ID) }
func (s *DB) NewPassword(v Env) error   { return writePrivate(s.PasswordFile(v), ID()) }
func (s *DB) Import(v *Env, p network.Profile) error {
	return s.replace(v, p.Identity, p.INI())
}
func (s *DB) replace(v *Env, identity, body string) error {
	if v.Phase != Stopped && v.Phase != Empty {
		return Conflict
	}
	next := *v
	next.Config = ID()
	next.Identity = identity
	if !next.IsClash() {
		next.Prefs.TUN = false
	}
	next.Phase = Stopped
	next.Failure = ""
	file := s.ConfigFile(next)
	if err := writePrivate(file, body); err != nil {
		return err
	}
	if err := s.Save(&next); err != nil {
		os.Remove(file)
		return err
	}
	old := *v
	*v = next
	if old.Config != "" {
		return removeIfExists(s.ConfigFile(old))
	}
	return nil
}
func removeIfExists(file string) error {
	e := os.Remove(file)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	return e
}
func (s *DB) ClearPassword(v Env) error { return removeIfExists(s.PasswordFile(v)) }
func (s *DB) BeginDelete(v *Env, confirm, plan string) error {
	if v.Name != confirm || v.Plan(s.Install) != plan {
		return InvalidPlan
	}
	if v.Phase != Stopped && v.Phase != Empty {
		return Conflict
	}
	v.Operation = ID()
	v.Phase = Deleting
	return s.Save(v)
}

// FinishDelete is called only after the engine verifies/removes the managed volume.
func (s *DB) FinishDelete(v Env, op string) error {
	if op == "" || op != v.Operation || v.Phase != Deleting {
		return InvalidPlan
	}
	if v.Config != "" {
		if e := removeIfExists(s.ConfigFile(v)); e != nil {
			return e
		}
	}
	if e := s.ClearPassword(v); e != nil {
		return e
	}
	r, e := s.db.Exec("DELETE FROM environments WHERE id=? AND revision=? AND operation=? AND phase=?", v.ID, v.Revision, op, Deleting)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Conflict
	}
	return nil
}

// PreferredSearch writes the engine the browser starts with. Chromium reads
// managed policy at every launch, so a profile that already exists is changed
// too and a manual choice does not silently win.
//
// The file sits in the data directory and is mounted read-only. It contains no
// credentials and no environment-specific data.
func (s *DB) PreferredSearch(v Env) (string, error) {
	key := v.Prefs.Search()
	engine := searchEngines[key]
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{
		"WebRtcIPHandling":                "disable_non_proxied_udp",
		"DnsOverHttpsMode":                "off",
		"DefaultSearchProviderEnabled":    true,
		"DefaultSearchProviderName":       engine.Name,
		"DefaultSearchProviderSearchURL":  engine.Template,
		"DefaultSearchProviderSuggestURL": engine.Suggest,
	}); err != nil {
		return "", err
	}
	path := s.SearchPolicyFile(v)
	if err := writePrivate(path, buf.String()); err != nil {
		return "", err
	}
	return path, nil
}

// SearchPolicyFile is the per-data-directory policy file shared by all
// environments; the engine is chosen per environment, so the content is
// written for the one being started.
func (s *DB) SearchPolicyFile(v Env) string {
	return filepath.Join(s.Root, "browser-policy.json")
}
