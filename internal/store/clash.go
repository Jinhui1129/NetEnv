package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"netenv/internal/network"
)

var ErrProtection = errors.New("无法读取或保护节点凭据，请使用原 Windows 用户登录，或重新导入订阅")

const sealedPrefix = "NetEnv:DPAPI:1\n"

func encodeCredential(data []byte) (string, error) {
	if !ProtectedStorage {
		return string(data), nil
	}
	encrypted, err := transform(data, true)
	if err != nil {
		return "", err
	}
	return sealedPrefix + string(encrypted), nil
}
func readCredential(path string, max int64) ([]byte, bool, error) {
	data, e := readLimited(path, max+65536)
	if e != nil {
		return nil, false, e
	}
	sealed := bytes.HasPrefix(data, []byte(sealedPrefix))
	if sealed {
		data, e = transform(data[len(sealedPrefix):], false)
		if e != nil {
			return nil, false, e
		}
	}
	if int64(len(data)) > max {
		return nil, false, ErrProtection
	}
	return data, sealed, nil
}

var ErrWireGuardFile = errors.New("这是 WireGuard 配置。请用 netenv network import NAME FILE 导入，或改用 Clash 订阅链接")

func ReadCatalogFile(path string) (network.Catalog, error) {
	var empty network.Catalog
	abs, err := filepath.Abs(path)
	if err != nil || ordinaryPath(abs) != nil || !localFile(abs) {
		return empty, errors.New("订阅须为本机普通文件，禁止链接和网络路径")
	}
	st, e := os.Lstat(abs)
	if e != nil || !st.Mode().IsRegular() || st.Size() > network.MaxSubscription {
		return empty, errors.New("订阅文件须为不超过 4 MiB 的普通文件")
	}
	f, e := os.Open(abs)
	if e != nil {
		return empty, errors.New("无法读取订阅文件")
	}
	defer f.Close()
	now, e := f.Stat()
	if e != nil || !now.Mode().IsRegular() || !os.SameFile(st, now) {
		return empty, errors.New("订阅文件发生变化")
	}
	raw, e := io.ReadAll(io.LimitReader(f, network.MaxSubscription+1))
	defer clear(raw)
	if e != nil || len(raw) > network.MaxSubscription {
		return empty, errors.New("订阅文件读取失败")
	}
	if _, e := network.Parse(raw); e == nil {
		return empty, ErrWireGuardFile
	}
	return network.ParseCatalog(raw)
}

// Two environments may use the same provider. Bind the content digest to
// the environment so WireGuard's unique-client rule remains independent.
func nodeIdentity(id string, data []byte) string {
	sum := sha256.Sum256(data)
	return "clash:" + id + ":" + hex.EncodeToString(sum[:])
}
func (s *DB) ImportNode(v *Env, n network.Node) error {
	if !n.Valid() {
		return network.ErrNode
	}
	data, err := json.Marshal(n)
	if err != nil {
		return network.ErrNode
	}
	defer clear(data)
	body, e := encodeCredential(data)
	if e != nil {
		return e
	}
	return s.replace(v, nodeIdentity(v.ID, data), body)
}
func readLimited(path string, limit int64) ([]byte, error) {
	if ordinaryPath(path) != nil {
		return nil, network.ErrNode
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, network.ErrNode
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, network.ErrNode
	}
	return data, nil
}
func (s *DB) ReadNode(v Env) (network.Node, error) {
	var n network.Node
	if !v.IsClash() {
		return n, network.ErrNode
	}
	data, _, e := readCredential(s.ConfigFile(v), 16<<10)
	defer clear(data)
	if e != nil {
		return network.Node{}, e
	}
	if nodeIdentity(v.ID, data) != v.Identity || json.Unmarshal(data, &n) != nil || !n.Valid() {
		return network.Node{}, network.ErrNode
	}
	return n, nil
}
func (s *DB) CheckConfig(v Env) bool {
	if v.IsClash() {
		_, e := s.ReadNode(v)
		return e == nil
	}
	p, e := ReadProfile(s.ConfigFile(v))
	return e == nil && p.Identity == v.Identity
}
func (s *DB) catalogPath() string   { return filepath.Join(s.Root, "clash-nodes.json") }
func (s *DB) catalogIDPath() string { return filepath.Join(s.Root, "clash-nodes.id") }

// The catalog id names one saved node list. A panel checks it before writing
// a chosen node, so a list that was cleared or downloaded again after a restart
// cannot silently select a different route. The id is local only; it never
// encodes a URL or a provider token.
func (s *DB) CatalogID() string {
	data, err := readLimited(s.catalogIDPath(), 128)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(data))
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return ""
	}
	return id
}
func (s *DB) CatalogCurrent(id string) bool {
	return id != "" && id == s.CatalogID()
}
func (s *DB) ForgetCatalogID() error { return removeIfExists(s.catalogIDPath()) }
func (s *DB) SaveCatalog(c network.Catalog, id string) error {
	return s.ReplaceCatalog(c, id, nil)
}

// A nil expectation is used by explicit CLI imports. The panel sends the
// saved revision it displayed, including "" when no list existed.
func (s *DB) ReplaceCatalog(c network.Catalog, id string, expected *string) error {
	unlock, e := s.fileLock("catalog.lock")
	if e != nil {
		return e
	}
	defer unlock()
	if expected != nil && *expected != s.CatalogID() {
		return Conflict
	}
	if !ProtectedStorage && c.Source != "" {
		return ErrProtection
	}
	b, err := json.Marshal(struct {
		network.Catalog
		Link string `json:"link,omitempty"`
	}{c, c.Source})
	defer clear(b)
	if err != nil || len(b) > 8<<20 {
		return network.ErrFormat
	}
	body, err := encodeCredential(b)
	if err != nil {
		return err
	}
	// Invalidate the old revision before replacing any node data. A crash
	// between files cannot leave an old revision pointing to new nodes.
	if err := s.ForgetCatalogID(); err != nil {
		return err
	}
	if err := writePrivate(s.catalogPath(), body); err != nil {
		return err
	}
	return writePrivate(s.catalogIDPath(), id)
}
func (s *DB) ReadCatalog() (network.Catalog, error) {
	var c network.Catalog
	if _, err := os.Lstat(s.catalogPath()); os.IsNotExist(err) {
		return c, nil
	}
	data, sealed, e := readCredential(s.catalogPath(), 8<<20)
	defer clear(data)
	if e != nil {
		return c, e
	}
	var saved struct {
		network.Catalog
		Link string `json:"link"`
	}
	if json.Unmarshal(data, &saved) != nil || len(saved.Nodes) > network.MaxNodes {
		return network.Catalog{}, network.ErrFormat
	}
	// Legacy plaintext never included a refresh address. Reject one even
	// during migration so it cannot become a trusted subscription source.
	if saved.Link != "" && (!sealed || !ProtectedStorage) {
		return network.Catalog{}, ErrProtection
	}
	c = saved.Catalog
	c.Source = saved.Link
	for _, n := range c.Nodes {
		if !n.Valid() {
			return network.Catalog{}, network.ErrFormat
		}
	}
	return c, nil
}
func (s *DB) CatalogSnapshot() (network.Catalog, string, error) {
	unlock, e := s.fileLock("catalog.lock")
	if e != nil {
		return network.Catalog{}, "", e
	}
	defer unlock()
	c, e := s.ReadCatalog()
	if e != nil || len(c.Nodes) == 0 {
		return c, "", e
	}
	id := s.CatalogID()
	if id == "" {
		id = ID()
		if e = writePrivate(s.catalogIDPath(), id); e != nil {
			return network.Catalog{}, "", e
		}
	}
	return c, id, nil
}
func (s *DB) ForgetCatalog() error { return s.ClearCatalog(nil) }
func (s *DB) ClearCatalog(expected *string) error {
	unlock, e := s.fileLock("catalog.lock")
	if e != nil {
		return e
	}
	defer unlock()
	if expected != nil && *expected != s.CatalogID() {
		return Conflict
	}
	if err := removeIfExists(s.catalogPath()); err != nil {
		return err
	}
	return s.ForgetCatalogID()
}

// Clone settings only. Unique Chromium volumes, session secrets and WireGuard
// client identities must never be shared by the copy.
func (s *DB) Clone(from, to string) (Env, error) {
	if from == to || !NamePattern.MatchString(to) {
		return Env{}, Conflict
	}
	unlock, e := s.Lock(from)
	if e != nil {
		return Env{}, e
	}
	defer unlock()
	src, e := s.Get(from)
	if e != nil {
		return Env{}, e
	}
	if src.Phase != Stopped && src.Phase != Empty && src.Phase != Running {
		return Env{}, Conflict
	}
	dest := Env{ID: ID(), Name: to, Phase: Empty, Prefs: src.Prefs}
	prefs, e := json.Marshal(dest.Prefs)
	if e != nil {
		return Env{}, e
	}
	if src.IsClash() {
		n, e := s.ReadNode(src)
		if e != nil {
			return Env{}, e
		}
		raw, e := json.Marshal(n)
		if e != nil {
			return Env{}, e
		}
		defer clear(raw)
		dest.Config, dest.Identity, dest.Phase = ID(), nodeIdentity(dest.ID, raw), Stopped
		body, e := encodeCredential(raw)
		if e != nil {
			return Env{}, e
		}
		if e = writePrivate(s.ConfigFile(dest), body); e != nil {
			return Env{}, e
		}
	}
	r, e := s.db.Exec("INSERT INTO environments(name,id,phase,config,identity,prefs) VALUES(?,?,?,?,?,?) ON CONFLICT(name) DO NOTHING", dest.Name, dest.ID, dest.Phase, dest.Config, dest.Identity, string(prefs))
	if e == nil {
		if count, _ := r.RowsAffected(); count != 1 {
			e = Conflict
		}
	}
	if e != nil {
		if dest.Config != "" {
			_ = removeIfExists(s.ConfigFile(dest))
		}
		return Env{}, e
	}
	return s.Get(to)
}

// Explicit migration for credential files written by older releases. Do
// not rewrite the user's files merely because a new binary reads them.
func (s *DB) ProtectExisting() (int, error) {
	if !ProtectedStorage {
		return 0, ErrProtection
	}
	count := 0
	protect := func(path string, limit int64) error {
		data, e := readLimited(path, limit+65536)
		if e != nil {
			return e
		}
		defer clear(data)
		if bytes.HasPrefix(data, []byte(sealedPrefix)) {
			return nil
		}
		body, e := encodeCredential(data)
		if e != nil {
			return e
		}
		if e = writePrivate(path, body); e != nil {
			return e
		}
		count++
		return nil
	}
	err := func() error {
		unlock, e := s.fileLock("catalog.lock")
		if e != nil {
			return e
		}
		defer unlock()
		list, e := s.ReadCatalog()
		if e != nil || len(list.Nodes) == 0 {
			return e
		}
		return protect(s.catalogPath(), 8<<20)
	}()
	if err != nil {
		return count, err
	}
	rows, e := s.List()
	if e != nil {
		return count, e
	}
	for _, v := range rows {
		if !v.IsClash() {
			continue
		}
		unlock, e := s.Lock(v.Name)
		if e != nil {
			return count, e
		}
		current, e := s.Get(v.Name)
		if e == nil && current.ID == v.ID && current.IsClash() && current.Phase != Deleting {
			if _, e = s.ReadNode(current); e == nil {
				e = protect(s.ConfigFile(current), 16<<10)
			}
		}
		unlock()
		if e != nil {
			return count, e
		}
	}
	return count, nil
}
