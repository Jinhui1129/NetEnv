package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"netenv/internal/engine"
	"netenv/internal/store"
)

type actionRequest struct {
	Catalog    string `json:"catalog,omitempty"`
	Choice     int    `json:"choice,omitempty"`
	Generation int64  `json:"generation,omitempty"`
	Action     string `json:"action"`
	Endpoint   string `json:"endpoint,omitempty"`
	Compare    bool   `json:"compare_host,omitempty"`
}
type panelJob struct {
	ID       string `json:"id"`
	Action   string `json:"action"`
	Name     string `json:"name,omitempty"`
	Done     bool   `json:"done"`
	Progress string `json:"progress,omitempty"`
	Data     any    `json:"data,omitempty"`
	Error    *issue `json:"error,omitempty"`
	input    actionRequest
	key      string
	updated  time.Time
	cancel   context.CancelFunc
}

func (p *panel) active(w http.ResponseWriter, r *http.Request) {
	rows := []panelJob{}
	p.mu.Lock()
	for _, j := range p.jobs {
		if !j.Done {
			rows = append(rows, *j)
		}
	}
	p.mu.Unlock()
	reply(w, 200, rows, nil, "operations")
}

func (p *panel) cancelDownload(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	j := p.jobs[r.PathValue("id")]
	if j == nil || j.Done || j.Action != "prepare" {
		p.mu.Unlock()
		reply(w, 409, nil, store.Conflict, "cancel")
		return
	}
	j.cancel()
	p.mu.Unlock()
	reply(w, 202, nil, nil, "cancel")
}

// Caller holds p.mu.
func (p *panel) working() bool {
	for _, j := range p.jobs {
		if !j.Done {
			return true
		}
	}
	return false
}
func (p *panel) operation(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	j := p.jobs[r.PathValue("id")]
	if j == nil {
		p.mu.Unlock()
		reply(w, 404, nil, store.NotFound, "operation")
		return
	}
	result := *j
	p.mu.Unlock()
	reply(w, 200, result, nil, "operation")
}

func (req actionRequest) args(n string) []string {
	if req.Action != "check" && (req.Endpoint != "" || req.Compare) {
		return nil
	}
	if req.Action == "switch" && n != "" && req.Catalog != "" && req.Choice > 0 && req.Generation > 0 {
		return []string{"switch", n}
	}
	if req.Catalog != "" || req.Choice != 0 || req.Generation != 0 {
		return nil
	}
	if n == "" {
		switch req.Action {
		case "doctor", "prepare":
			return []string{req.Action}
		case "docker-start":
			if runtime.GOOS == "windows" {
				return []string{"docker-start"}
			}
		}
		return nil
	}
	switch req.Action {
	case "start", "stop", "recover":
		return []string{req.Action, n}
	case "preview":
		return []string{"recover", n, "--dry-run"}
	case "check":
		if req.Endpoint == "" {
			return nil
		}
		a := []string{"check", n, "--endpoint", req.Endpoint}
		if req.Compare {
			a = append(a, "--compare-host")
		}
		return a
	}
	return nil
}

func (p *panel) action(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name != "" && !validName(w, name) {
		return
	}
	var input actionRequest
	if !decode(w, r, &input) {
		return
	}
	args := input.args(name)
	key := r.Header.Get("Idempotency-Key")
	if args == nil || len(key) < 16 || len(key) > 80 {
		reply(w, 400, nil, invalid("不支持该操作或缺少请求标识"), "action")
		return
	}
	p.mu.Lock()
	count := 0
	for id, j := range p.jobs {
		if j.Done && time.Since(j.updated) > 10*time.Minute {
			delete(p.jobs, id)
			continue
		}
		if !j.Done {
			count++
		}
		if j.key == key || (!j.Done && j.Name == name && j.Action == input.Action) {
			current := *j
			p.mu.Unlock()
			if current.input != input || current.Name != name {
				reply(w, 409, nil, store.Conflict, "action")
				return
			}
			reply(w, 202, current, nil, "action")
			return
		}
	}
	if p.closing || len(p.jobs) >= 256 || (count >= 8 && input.Action != "stop") {
		p.mu.Unlock()
		reply(w, 409, nil, store.Conflict, "action")
		return
	}
	ctx, cancel := context.WithCancel(p.ctx)
	job := &panelJob{ID: store.ID(), Name: name, Action: input.Action, key: key, input: input, cancel: cancel}
	initial := *job
	p.jobs[job.ID] = job
	p.wg.Add(1)
	p.mu.Unlock()
	go p.runJob(ctx, job, args)
	reply(w, 202, initial, nil, "action")
}

type panelProgress struct {
	p *panel
	j *panelJob
}

func (s panelProgress) Write(b []byte) (int, error) {
	line := strings.TrimSpace(string(b))
	for _, prefix := range []string{"构建网络保护镜像", "镜像层下载进度", "准备专用网络", "连接 WireGuard", "启动 Clash", "准备浏览器", "下载固定镜像", "镜像已就绪"} {
		if strings.HasPrefix(line, prefix) {
			if strings.HasPrefix(line, "下载固定镜像") {
				line = "正在下载应用镜像"
			}
			s.p.mu.Lock()
			s.j.Progress = line
			s.p.mu.Unlock()
			break
		}
	}
	return len(b), nil
}

func (p *panel) runJob(parent context.Context, j *panelJob, args []string) {
	defer p.wg.Done()
	defer j.cancel()
	limit := 2 * time.Minute
	if j.Action == "prepare" || j.Action == "start" || j.Action == "switch" {
		limit = 2 * time.Hour
	}
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	var data any
	var err error
	if j.Action == "switch" {
		data, err = p.switchNode(ctx, j.Name, j.input, panelProgress{p, j})
	} else if j.Action == "docker-start" {
		if exec.CommandContext(ctx, "docker", "desktop", "start", "--timeout", "100").Run() != nil {
			err = engine.Unavailable
		}
	} else {
		data, err = executeDB(ctx, p.db, args, true, panelProgress{p, j})
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	j.Done, j.Data, j.updated = true, data, time.Now()
	if err != nil {
		problem, _ := describe(err, j.Action)
		j.Error = &problem
	}
}

// The preview binds the confirmation to the original installation, revision
// and environment. Removing an interrupted deletion requires its original ID.
func (p *panel) remove(w http.ResponseWriter, r *http.Request) {
	n := r.PathValue("name")
	if !validName(w, n) {
		return
	}
	args := []string{"remove", n}
	if r.Method == "DELETE" {
		var req struct {
			Confirm string `json:"confirm"`
			Plan    string `json:"plan"`
			Resume  string `json:"resume"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Confirm != n || (req.Resume == "") == (req.Plan == "") {
			reply(w, 409, nil, store.InvalidPlan, "remove")
			return
		}
		if req.Resume != "" {
			args = append(args, "--resume", req.Resume)
		} else {
			args = append(args, "--purge", "--confirm", n, "--plan", req.Plan)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	data, err := executeDB(ctx, p.db, args, true, io.Discard)
	if errors.Is(err, store.Conflict) {
		data = nil
	}
	reply(w, 200, data, err, "remove")
}
