package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"netenv/internal/engine"
	"netenv/internal/network"
	"netenv/internal/store"
)

//go:embed web/*
var panelFiles embed.FS

type panel struct {
	db              *store.DB
	origin          string
	ctx             context.Context
	quit            context.CancelFunc
	mu              sync.Mutex
	ticket, session string
	expires         time.Time
	jobs            map[string]*panelJob
	subscriptions   subscriptionCache
	wg              sync.WaitGroup
	closing         bool
}

func newPanel(parent context.Context, db *store.DB, addr string) *panel {
	ctx, cancel := context.WithCancel(parent)
	return &panel{db: db, ctx: ctx, quit: cancel, origin: "http://" + addr, ticket: store.ID() + store.ID(), expires: time.Now().Add(5 * time.Minute), jobs: make(map[string]*panelJob)}
}

func servePanel(ctx context.Context, launch bool, out io.Writer) error {
	root, err := store.DefaultDir()
	if err != nil {
		return err
	}
	db, err := store.Open(root)
	if err != nil {
		return err
	}
	defer db.Close()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	p := newPanel(ctx, db, ln.Addr().String())
	defer p.quit()
	srv := &http.Server{
		Handler: p.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return p.ctx },
	}
	link := p.origin + "/#" + p.ticket
	ended := make(chan error, 1)
	go func() { ended <- srv.Serve(ln); p.quit() }()
	fmt.Fprintln(out, "NetEnv "+version+"   本机管理面板")
	fmt.Fprintln(out, "首次登录链接仅限本机使用，5 分钟内有效，请勿分享。")
	fmt.Fprintln(out, link)
	fmt.Fprintln(out, "使用期间请保留此窗口。退出面板不会停止已运行的浏览器环境。")
	if launch {
		_ = openURL(link)
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
run:
	for {
		select {
		case <-p.ctx.Done():
			break run
		case now := <-tick.C:
			p.mu.Lock()
			expired := now.After(p.expires) && !p.working()
			p.mu.Unlock()
			if expired {
				p.quit()
			}
		}
	}
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	// Await handlers and rollback of interrupted jobs before closing SQLite.
	_ = srv.Shutdown(context.Background())
	p.wg.Wait()
	if err = <-ended; errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (p *panel) handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/environments/{name}/usage", p.usage)
	api.HandleFunc("POST /api/v1/environments/{name}/clone", p.clone)
	api.HandleFunc("POST /api/v1/subscriptions/probe", p.probeNode)
	api.HandleFunc("POST /api/v1/subscriptions/protect", p.protectExisting)
	api.HandleFunc("GET /api/v1/runtime", p.runtimeInfo)
	api.HandleFunc("POST /api/v1/runtime/actions", p.action)
	api.HandleFunc("GET /api/v1/environments", p.list)
	api.HandleFunc("POST /api/v1/environments", p.create)
	api.HandleFunc("GET /api/v1/subscriptions", p.subscription)
	api.HandleFunc("POST /api/v1/subscriptions", p.subscription)
	api.HandleFunc("PUT /api/v1/subscriptions", p.subscription)
	api.HandleFunc("DELETE /api/v1/subscriptions", p.subscription)
	api.HandleFunc("PUT /api/v1/environments/{name}/clash", p.chooseNode)
	api.HandleFunc("PUT /api/v1/environments/{name}/prefs", p.prefs)
	api.HandleFunc("GET /api/v1/environments/{name}", p.status)
	api.HandleFunc("PUT /api/v1/environments/{name}/network", p.importVPN)
	api.HandleFunc("POST /api/v1/environments/{name}/remove-preview", p.remove)
	api.HandleFunc("DELETE /api/v1/environments/{name}", p.remove)
	api.HandleFunc("POST /api/v1/environments/{name}/actions", p.action)
	api.HandleFunc("POST /api/v1/environments/{name}/desktop", p.desktop)
	api.HandleFunc("POST /api/v1/environments/{name}/password", p.desktop)
	api.HandleFunc("GET /api/v1/operations", p.active)
	api.HandleFunc("GET /api/v1/operations/{id}", p.operation)
	api.HandleFunc("POST /api/v1/operations/{id}/cancel", p.cancelDownload)
	api.HandleFunc("POST /api/v1/quit", p.shutdown)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		origin := r.Header.Get("Origin")
		if "http://"+r.Host != p.origin || r.URL.RawQuery != "" || r.URL.RawPath != "" || (origin != "" && origin != p.origin) || (r.Method != http.MethodGet && origin != p.origin) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet {
			switch r.URL.Path {
			case "/", "/app.js", "/app.css", "/logo.svg", "/app.js.LEGAL.txt":
				file := r.URL.Path
				if file == "/" {
					file = "/index.html"
				}
				b, err := panelFiles.ReadFile("web" + file)
				if err != nil {
					http.NotFound(w, r)
					return
				}
				h.Set("Content-Type", map[string]string{
					"/index.html":       "text/html; charset=utf-8",
					"/app.css":          "text/css; charset=utf-8",
					"/app.js":           "text/javascript; charset=utf-8",
					"/app.js.LEGAL.txt": "text/plain; charset=utf-8",
					"/logo.svg":         "image/svg+xml",
				}[file])
				w.Write(b)
				return
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			w.WriteHeader(403)
			return
		}
		p.mu.Lock()
		valid := !p.closing && time.Now().Before(p.expires)
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/session" {
			if valid && equalToken(r.Header.Get("X-NetEnv-Ticket"), p.ticket) {
				p.ticket = ""
				p.session = store.ID() + store.ID()
				p.expires = time.Now().Add(8 * time.Hour)
				session := p.session
				p.mu.Unlock()
				reply(w, 200, map[string]string{"session": session}, nil, "session")
				return
			}
			p.mu.Unlock()
			w.WriteHeader(401)
			return
		}
		valid = valid && equalToken(r.Header.Get("X-NetEnv-Session"), p.session)
		if valid {
			p.expires = time.Now().Add(8 * time.Hour)
		}
		p.mu.Unlock()
		if !valid {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func equalToken(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func reply(w http.ResponseWriter, status int, data any, err error, stage string) {
	result := map[string]any{"ok": err == nil}
	if data != nil {
		result["data"] = data
	}
	if err != nil {
		problem, n := describe(err, stage)
		result["error"] = problem
		status = map[int]int{2: 400, 3: 503, 4: 409, 5: 502, 6: 422, 7: 500}[n]
		if errors.Is(err, store.NotFound) {
			status = 404
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(result)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	limit := int64(4096)
	if r.URL.Path == "/api/v1/subscriptions" {
		limit = 16384
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if r.Header.Get("Content-Type") != "application/json" || d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		reply(w, 400, nil, invalid("请求格式无效"), "request")
		return false
	}
	return true
}
func validName(w http.ResponseWriter, name string) bool {
	if store.NamePattern.MatchString(name) {
		return true
	}
	reply(w, 400, nil, invalid("名称应以小写字母开头，可使用小写字母、数字和连字符，最多 32 个字符"), "request")
	return false
}

func (p *panel) runtimeInfo(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	rt, err := engine.Connect(ctx, p.db)
	var info map[string]any
	if err == nil {
		defer rt.Close()
		info, err = rt.Images(ctx)
	}
	if err != nil {
		problem, _ := describe(err, "runtime")
		if info == nil {
			info = map[string]any{}
		}
		info["problem"] = problem
	}
	info["version"], info["platform_host"] = version, runtime.GOOS
	reply(w, 200, info, nil, "runtime")
}
func (p *panel) list(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	data, err := executeDB(ctx, p.db, []string{"list"}, true, io.Discard)
	reply(w, 200, data, err, "list")
}
func (p *panel) status(w http.ResponseWriter, r *http.Request) {
	n := r.PathValue("name")
	if !validName(w, n) {
		return
	}
	data, err := executeDB(r.Context(), p.db, []string{"status", n}, true, io.Discard)
	reply(w, 200, data, err, "status")
}
func (p *panel) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &input) || !validName(w, input.Name) {
		return
	}
	data, err := executeDB(r.Context(), p.db, []string{"create", input.Name}, true, io.Discard)
	reply(w, 201, data, err, "create")
}
func (p *panel) importVPN(w http.ResponseWriter, r *http.Request) {
	n := r.PathValue("name")
	if !validName(w, n) {
		return
	}
	if r.Header.Get("Content-Type") != "application/octet-stream" {
		reply(w, 400, nil, invalid("请选择 WireGuard .conf 文件"), "network")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, network.MaxSize))
	defer clear(raw)
	if err != nil {
		reply(w, 400, nil, invalid("配置读取失败，文件不能超过 64 KiB"), "network")
		return
	}
	profile, err := network.Parse(raw)
	if err != nil {
		reply(w, 400, nil, inputError{err}, "network")
		return
	}
	unlock, err := p.db.Lock(n)
	if err != nil {
		reply(w, 409, nil, err, "network")
		return
	}
	defer unlock()
	v, err := p.db.Get(n)
	if err == nil {
		err = p.db.Import(&v, profile)
	}
	if err != nil {
		reply(w, 400, nil, err, "network")
		return
	}
	reply(w, 200, engine.Snapshot(v), nil, "network")
}

// Desktop preferences apply to the next start. Changing login while a browser
// is running would leave the open desktop authenticated one way and the record
// another, so the request is refused until the environment is stopped.
func (p *panel) prefs(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		Login string `json:"login"`
		TUN   *bool  `json:"tun"`
	}
	if !validName(w, name) || !decode(w, r, &req) {
		return
	}
	if req.Login != "" && req.Login != store.LoginOff && req.Login != store.LoginOn {
		reply(w, 400, nil, invalid("登录方式只能是 on 或 off"), "prefs")
		return
	}
	unlock, err := p.db.Lock(name)
	if err != nil {
		reply(w, 409, nil, err, "prefs")
		return
	}
	defer unlock()
	v, err := p.db.Get(name)
	if err != nil {
		reply(w, 400, nil, err, "prefs")
		return
	}
	if v.Phase == store.Running || v.Phase == store.Starting || v.Phase == store.Stopping || v.Phase == store.Blocked {
		reply(w, 409, nil, store.Conflict, "prefs")
		return
	}
	if req.TUN != nil {
		if !v.IsClash() || v.Phase != store.Stopped {
			reply(w, 409, nil, store.Conflict, "prefs")
			return
		}
		v.Prefs.TUN = *req.TUN
	}
	if req.Login != "" {
		v.Prefs.Login = req.Login
	}
	if err = p.db.Save(&v); err != nil {
		reply(w, 409, nil, err, "prefs")
		return
	}
	reply(w, 200, engine.Snapshot(v), nil, "prefs")
}

// Re-check the protected desktop under the same lock as the password read.
// Explicit reveal is a separate, non-cacheable plain text response only.
func (p *panel) desktop(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		Generation  int64  `json:"generation"`
		Fingerprint string `json:"fingerprint"`
	}
	if !validName(w, name) || !decode(w, r, &req) {
		return
	}
	bad := func(err error) { reply(w, 400, nil, err, "open") }
	unlock, err := p.db.Lock(name)
	if err != nil {
		bad(err)
		return
	}
	defer unlock()
	v, err := p.db.Get(name)
	if err != nil {
		bad(err)
		return
	}
	if v.Phase != store.Running || req.Generation != v.Generation {
		bad(store.Conflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	rt, err := engine.Connect(ctx, p.db)
	if err != nil {
		bad(err)
		return
	}
	defer rt.Close()
	status := rt.Observe(ctx, v)
	if status.State != store.Running || status.Fingerprint == "" || status.Fingerprint != req.Fingerprint {
		bad(engine.Unsafe)
		return
	}
	if r.URL.Path != "/api/v1/environments/"+name+"/password" {
		reply(w, 200, status, nil, "open")
		return
	}
	// The desktop has no password when login is off. Refusing here keeps a
	// stale panel from handing out a secret the running desktop would ignore.
	if !v.Prefs.LoginOn() {
		bad(invalid("该环境未开启登录认证，无需口令"))
		return
	}
	secret, err := os.ReadFile(p.db.PasswordFile(v))
	defer clear(secret)
	if err != nil || len(secret) != 32 {
		bad(engine.Unsafe)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(secret)
}
func (p *panel) shutdown(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	if p.working() {
		p.mu.Unlock()
		reply(w, 409, nil, store.Conflict, "quit")
		return
	}
	p.closing = true
	p.mu.Unlock()
	reply(w, 200, nil, nil, "quit")
	p.quit()
}

func (p *panel) clone(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		Name string `json:"name"`
	}
	if !validName(w, name) || !decode(w, r, &req) || !validName(w, req.Name) {
		return
	}
	v, e := p.db.Clone(name, req.Name)
	if e != nil {
		reply(w, 400, nil, e, "clone")
		return
	}
	reply(w, 201, snapshotEnv(p.db, v), nil, "clone")
}
func (p *panel) protectExisting(w http.ResponseWriter, r *http.Request) {
	n, e := p.db.ProtectExisting()
	reply(w, 200, map[string]int{"count": n}, e, "protect")
}
func (p *panel) usage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !validName(w, name) {
		return
	}
	v, e := p.db.Get(name)
	if e != nil {
		reply(w, 400, nil, e, "usage")
		return
	}
	if v.Phase != store.Running {
		reply(w, 409, nil, store.Conflict, "usage")
		return
	}
	c, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	s, e := engine.Connect(c, p.db)
	if e != nil {
		reply(w, 400, nil, e, "usage")
		return
	}
	defer s.Close()
	x, e := s.Usage(c, v)
	reply(w, 200, x, e, "usage")
}

var probeSlot = make(chan struct{}, 1)

func (p *panel) probeNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string `json:"id"`
		Index *int   `json:"index"`
	}
	if !decode(w, r, &req) {
		return
	}
	n, e := p.node(req.ID, req.Index)
	if e != nil {
		reply(w, 400, nil, e, "subscription")
		return
	}
	select {
	case probeSlot <- struct{}{}:
		defer func() { <-probeSlot }()
	default:
		reply(w, 409, nil, store.Conflict, "probe")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	s, e := engine.Connect(ctx, p.db)
	if e != nil {
		reply(w, 400, nil, e, "probe")
		return
	}
	defer s.Close()
	x, e := s.TestNode(ctx, n)
	reply(w, 200, x, e, "probe")
}
func (p *panel) switchNode(ctx context.Context, name string, in actionRequest, out io.Writer) (any, error) {
	index := in.Choice - 1
	n, e := p.node(in.Catalog, &index)
	if e != nil {
		return nil, e
	}
	unlock, e := p.db.Lock(name)
	if e != nil {
		return nil, e
	}
	defer unlock()
	v, e := p.db.Get(name)
	if e != nil {
		return nil, e
	}
	if v.Generation != in.Generation || !v.IsClash() || v.Phase != store.Running {
		return nil, store.Conflict
	}
	old, e := p.db.ReadNode(v)
	if e != nil {
		return nil, e
	}
	s, e := engine.Connect(ctx, p.db)
	if e != nil {
		return nil, e
	}
	defer s.Close()
	// Verify the new endpoint before interrupting the desktop.
	if _, e = network.PublicServer(ctx, n.Server); e != nil {
		return nil, e
	}
	if e = s.Stop(ctx, &v); e != nil {
		return nil, e
	}
	if e = p.db.ImportNode(&v, n); e == nil {
		e = s.Start(ctx, &v, out)
	}
	if e != nil {
		if v.Phase == store.Stopped {
			if restore := p.db.ImportNode(&v, old); restore != nil {
				return nil, restore
			}
			return nil, invalid("切换失败，已恢复原节点配置，环境已停止。请检查线路后重新启动。")
		}
		return nil, e
	}
	return snapshotEnv(p.db, v), nil
}
