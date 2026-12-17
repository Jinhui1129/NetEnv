package main

import (
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"netenv/internal/network"
	"netenv/internal/store"
)

var errCatalogChanged = errors.New("本机节点列表已变化或正在使用，请重新打开导入窗口")

type subscriptionCache struct {
	mu      sync.Mutex
	id      string
	catalog network.Catalog
	expiry  *time.Timer
}

// The caller holds mu. An already queued timer must never drop a newer preview.
func (c *subscriptionCache) resetLocked() {
	if c.expiry != nil {
		c.expiry.Stop()
		c.expiry = nil
	}
	c.id, c.catalog = "", network.Catalog{}
}

func (c *subscriptionCache) previewLocked(id string, catalog network.Catalog) {
	c.resetLocked()
	c.id, c.catalog = id, catalog
	c.expiry = time.AfterFunc(30*time.Minute, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.id == id {
			c.resetLocked()
		}
	})
}

// Private fields and the service URL must never go into the preview.
type nodeSummary struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Type  string `json:"type"`
}

func summarizeNodes(nodes []network.Node) []nodeSummary {
	list := make([]nodeSummary, len(nodes))
	for i, n := range nodes {
		list[i] = nodeSummary{Index: i, Name: n.Name, Type: n.Type}
	}
	return list
}

// Keep the transient preview separate from the on-disk list. Opening a new
// dialog always reads the current saved list, including changes from the CLI.
func (p *panel) subscription(w http.ResponseWriter, r *http.Request) {
	var next network.Catalog
	var err error
	var id string
	var expected *string
	var savePreview string
	cache := &p.subscriptions
	if r.Method == "POST" || r.Method == "PUT" {
		if r.Header.Get("Content-Type") == "application/octet-stream" {
			data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, network.MaxSubscription))
			defer clear(data)
			if e != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(e, &tooLarge) {
					reply(w, 400, nil, invalid("订阅文件不能超过 4 MiB"), "subscription")
				} else {
					reply(w, 400, nil, network.ErrFormat, "subscription")
				}
				return
			}
			next, err = network.ParseCatalog(data)
		} else {
			var body struct {
				Remember bool    `json:"remember"`
				Refresh  bool    `json:"refresh"`
				URL      string  `json:"url"`
				ID       string  `json:"id"`
				Previous *string `json:"previous"`
			}
			if !decode(w, r, &body) {
				return
			}
			if r.Method == "PUT" && body.ID != "" && body.URL == "" && body.Previous != nil {
				savePreview, expected = body.ID, body.Previous
			} else {
				if body.Refresh {
					var previous network.Catalog
					var revision string
					previous, revision, err = p.db.CatalogSnapshot()
					if err != nil || r.Method != "POST" || body.ID != revision || body.ID == "" || previous.Source == "" {
						reply(w, 409, nil, errCatalogChanged, "subscription")
						return
					}
					body.URL, body.Remember = previous.Source, true
				}
				if body.Remember && !store.ProtectedStorage {
					reply(w, 400, nil, store.ErrProtection, "subscription")
					return
				}
				next, err = network.Download(r.Context(), body.URL)
				if err == nil && body.Remember {
					next.Source = body.URL
				}
			}
		}
		if err != nil {
			reply(w, 400, nil, err, "subscription")
			return
		}
	} else if r.Method == "DELETE" && r.ContentLength != 0 {
		var body struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &body) {
			return
		}
		expected = &body.ID
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	switch r.Method {
	case "GET":
		next, id, err = p.db.CatalogSnapshot()
	case "DELETE":
		err = p.db.ClearCatalog(expected)
	case "POST":
		id = store.ID()
		cache.previewLocked(id, next)
	case "PUT":
		if savePreview != "" {
			if savePreview != cache.id {
				reply(w, 400, nil, invalid("预览已过期，请重新读取节点"), "subscription")
				return
			}
			next = cache.catalog
		}
		id = store.ID()
		err = p.db.ReplaceCatalog(next, id, expected)
	}
	if err != nil {
		if errors.Is(err, store.Conflict) {
			reply(w, 409, nil, errCatalogChanged, "subscription")
			return
		}
		reply(w, 400, nil, err, "subscription")
		return
	}
	if r.Method == "DELETE" || r.Method == "PUT" {
		cache.resetLocked()
	}
	reply(w, 200, map[string]any{"id": id, "nodes": summarizeNodes(next.Nodes), "saved": r.Method != "POST" && len(next.Nodes) > 0, "protected_storage": store.ProtectedStorage, "refreshable": next.Source != "", "skipped": next.Skipped}, nil, "subscription")
}

func (p *panel) chooseNode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		ID    string `json:"id"`
		Index *int   `json:"index"`
	}
	if !validName(w, name) || !decode(w, r, &req) {
		return
	}
	n, err := p.node(req.ID, req.Index)
	if err != nil {
		reply(w, 400, nil, err, "subscription")
		return
	}
	unlock, err := p.db.Lock(name)
	if err != nil {
		reply(w, 409, nil, err, "network")
		return
	}
	defer unlock()
	v, err := p.db.Get(name)
	if err == nil {
		err = p.db.ImportNode(&v, n)
	}
	if err != nil {
		reply(w, 400, nil, err, "network")
		return
	}
	reply(w, 200, snapshotEnv(p.db, v), nil, "network")
}

func (p *panel) node(key string, index *int) (network.Node, error) {
	cache := &p.subscriptions
	cache.mu.Lock()
	catalog, id := cache.catalog, cache.id
	cache.mu.Unlock()
	if key != "" && key != id {
		var e error
		catalog, id, e = p.db.CatalogSnapshot()
		if e != nil {
			return network.Node{}, e
		}
	}
	if key == "" || key != id || index == nil || *index < 0 || *index >= len(catalog.Nodes) {
		return network.Node{}, invalid("节点列表已更改，请重新选择")
	}
	return catalog.Nodes[*index], nil
}
