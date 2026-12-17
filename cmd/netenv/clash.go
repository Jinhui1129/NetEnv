package main

import (
	"context"
	"strconv"
	"strings"

	"netenv/internal/engine"
	"netenv/internal/network"
	"netenv/internal/store"
)

// Nodes are private proxy credentials. Text output only shows index and name.
func snapshotEnv(s *store.DB, v store.Env) engine.Status {
	return attachNode(s, v, engine.Snapshot(v))
}

func attachNode(s *store.DB, v store.Env, x engine.Status) engine.Status {
	if !v.IsClash() {
		return x
	}
	x.Network = "clash"
	if n, err := s.ReadNode(v); err == nil {
		x.Node, x.Protocol = n.Name, n.Type
	}
	return x
}

// Loading a subscription keeps it in the local catalog so a second
// environment can pick a different node without another download.
func clashImport(ctx context.Context, s *store.DB, arg string) (any, error) {
	var c network.Catalog
	var err error
	switch {
	case strings.HasPrefix(strings.TrimSpace(arg), "https://"):
		c, err = network.Download(ctx, arg)
	case strings.Contains(arg, "://"):
		err = network.ErrLink
	default:
		c, err = store.ReadCatalogFile(arg)
		if err == store.ErrWireGuardFile {
			return nil, inputError{err}
		}
	}
	if err != nil {
		return nil, err
	}
	if err = s.SaveCatalog(c, store.ID()); err != nil {
		return nil, err
	}
	return summarizeNodes(c.Nodes), nil
}

func clashChoose(s *store.DB, name, target string) (any, error) {
	c, err := s.ReadCatalog()
	if err != nil {
		return nil, err
	}
	if len(c.Nodes) == 0 {
		return nil, invalid("本机还没有订阅节点。请先执行 netenv clash import URL_OR_FILE")
	}
	index, convErr := strconv.Atoi(target)
	var node network.Node
	switch {
	case convErr == nil && index >= 0 && index < len(c.Nodes):
		node = c.Nodes[index]
	case convErr != nil:
		matched := -1
		for i, n := range c.Nodes {
			if strings.EqualFold(n.Name, target) {
				if matched >= 0 {
					return nil, invalid("有多个同名节点，请用 netenv clash list 查看并指定序号")
				}
				matched = i
			}
		}
		if matched < 0 {
			return nil, invalid("没有这个名称的节点。请用 netenv clash list 查看序号")
		}
		node = c.Nodes[matched]
	default:
		return nil, invalid("节点序号超出范围。请用 netenv clash list 查看序号")
	}
	unlock, err := s.Lock(name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	v, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	if err = s.ImportNode(&v, node); err != nil {
		return nil, err
	}
	return snapshotEnv(s, v), nil
}

func executeClash(ctx context.Context, s *store.DB, a []string, jsonMode bool) (any, error) {
	switch a[0] {
	case "import":
		return clashImport(ctx, s, a[1])
	case "list":
		c, err := s.ReadCatalog()
		if err != nil {
			return nil, err
		}
		return summarizeNodes(c.Nodes), nil
	case "clear":
		if err := s.ForgetCatalog(); err != nil {
			return nil, err
		}
		return "已清除本机缓存的节点列表。各环境已选线路不受影响。", nil
	}
	return clashChoose(s, a[1], a[2])
}

// executePrefs reads or changes the desktop login choice. It is kept apart from
// start because the choice applies to the next launch.
func executePrefs(s *store.DB, a []string) (any, error) {
	unlock, err := s.Lock(a[1])
	if err != nil {
		return nil, err
	}
	defer unlock()
	v, err := s.Get(a[1])
	if err != nil {
		return nil, err
	}
	if len(a) == 4 {
		if v.Phase == store.Running || v.Phase == store.Starting || v.Phase == store.Stopping || v.Phase == store.Blocked {
			return nil, store.Conflict
		}
		v.Prefs.Login = a[3]
		if err = s.Save(&v); err != nil {
			return nil, err
		}
	}
	x := engine.Snapshot(v)
	x.Login = v.Prefs.Login
	if x.Login == "" {
		x.Login = store.LoginOff
	}
	return x, nil
}
