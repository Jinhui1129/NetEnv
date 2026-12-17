package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"time"

	"netenv/internal/engine"
	"netenv/internal/network"
	"netenv/internal/store"
)

const version = "0.3.0-alpha.2"
const help = "NetEnv " + version + `  ·  本机多网络浏览器环境
用法  netenv <命令> [--json]

  web [--no-open]                启动仅本机可访问的管理面板
  doctor                         检查本机 Docker 和保护规则
  prepare                        下载缺少的固定版本镜像，不启动环境
  create NAME                    创建环境
  clash import URL_OR_FILE       导入 Clash 订阅链接或 YAML/节点文件
  clash list | clash clear       查看或清除本机缓存的 Clash 节点列表
  clash use NAME INDEX_OR_NODE   为环境指定 Clash 节点（序号或名称）
  prefs NAME [--login on|off]    查看或设置桌面登录认证（默认关闭）
  network import NAME FILE       导入 WireGuard 全隧道配置
  list | status NAME             查看运行状态
  start NAME | stop NAME         启动、取消启动或停止（保留浏览器资料）
  recover NAME [--dry-run]       重新识别运行实例或回收中断的资源，可先预览
  open NAME [--show-password]    打开浏览器，按需在终端显示桌面口令
  check NAME --endpoint URL [--compare-host]
                                 检测公网出口，可选宿主机对照
  diagnose NAME                  输出脱敏诊断
  remove NAME                    预览永久删除的资源
  remove NAME --purge --confirm NAME --plan PLAN
  remove NAME --resume OP_ID     继续已确认的删除
  version | help

开发版仅用于受控测试，请勿依赖尚未实测的断网保护处理敏感数据。`

type issue struct {
	Code    string `json:"code"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
	Retry   bool   `json:"retryable"`
}
type inputError struct{ error }

func invalid(s string) error { return inputError{errors.New(s)} }
func describe(e error, stage string) (issue, int) {
	code, n, retry, msg := "STORE_ERROR", 7, false, "无法完成本地存储操作，请检查专用目录和读写权限"
	var bad inputError
	switch {
	case errors.As(e, &bad):
		code, n, msg = "INVALID_ARGUMENT", 2, bad.Error()
		if stage == "network" {
			code = "INVALID_CONFIG"
		}
	case errors.Is(e, engine.InvalidURL):
		code, n, msg = "INVALID_URL", 2, engine.InvalidURL.Error()
	case errors.Is(e, network.ErrLink):
		code, n, msg = "SUBSCRIPTION_URL", 2, network.ErrLink.Error()
	case errors.Is(e, network.ErrTLS):
		code, n, msg = "SUBSCRIPTION_TLS", 2, network.ErrTLS.Error()
	case errors.Is(e, network.ErrFetch):
		code, n, retry, msg = "SUBSCRIPTION_FETCH", 5, true, network.ErrFetch.Error()
	case errors.Is(e, errCatalogChanged):
		code, n, msg = "CATALOG_CHANGED", 4, errCatalogChanged.Error()
	case errors.Is(e, network.ErrFormat):
		code, n, msg = "SUBSCRIPTION_FORMAT", 2, network.ErrFormat.Error()
	case errors.Is(e, store.ErrProtection):
		code, n, msg = "CREDENTIAL_PROTECTION", 6, store.ErrProtection.Error()
	case errors.Is(e, network.ErrNode):
		code, n, msg = "CLASH_NODE", 2, network.ErrNode.Error()
	case errors.Is(e, network.ErrResolve):
		code, n, retry, msg = "CLASH_RESOLVE", 5, true, network.ErrResolve.Error()
	case errors.Is(e, network.ErrDNS):
		code, n, retry, msg = "CLASH_RESOLVE", 5, true, network.ErrDNS.Error()
	case errors.Is(e, store.IdentityUsed):
		code, n, msg = "IDENTITY_IN_USE", 4, store.IdentityUsed.Error()
	case errors.Is(e, store.NotFound):
		code, n, msg = "NOT_FOUND", 4, store.NotFound.Error()
	case errors.Is(e, store.Conflict):
		code, n, msg = "STATE_CONFLICT", 4, store.Conflict.Error()
	case errors.Is(e, store.InvalidPlan):
		code, n, msg = "STALE_PLAN", 4, store.InvalidPlan.Error()
	case errors.Is(e, engine.Unsupported):
		code, n, msg = "UNSUPPORTED_RUNTIME", 3, engine.Unsupported.Error()
	case errors.Is(e, engine.Unavailable):
		code, n, retry, msg = "ENGINE_UNAVAILABLE", 3, true, engine.Unavailable.Error()
	case errors.Is(e, engine.NeedImages):
		code, n, retry, msg = "PREPARE_IMAGES", 3, true, engine.NeedImages.Error()
	case errors.Is(e, engine.MissingGuard):
		code, n, retry, msg = "GUARD_MISSING", 3, true, engine.MissingGuard.Error()
	case errors.Is(e, engine.ImageFailed):
		code, n, retry, msg = "IMAGE_PULL_FAILED", 5, true, engine.ImageFailed.Error()
	case errors.Is(e, engine.Ownership):
		code, n, msg = "OWNER_MISMATCH", 6, engine.Ownership.Error()
	case errors.Is(e, engine.ProfileMissing):
		code, n, msg = "PROFILE_MISSING", 6, engine.ProfileMissing.Error()
	case errors.Is(e, engine.Unsafe):
		code, n, msg = "POLICY_UNVERIFIED", 6, engine.Unsafe.Error()
	case errors.Is(e, engine.Timeout), errors.Is(e, context.DeadlineExceeded):
		code, n, retry, msg = "START_TIMEOUT", 5, true, engine.Timeout.Error()
	case errors.Is(e, engine.ProbeFailed):
		code, n, retry, msg = "PROBE_FAILED", 5, true, engine.ProbeFailed.Error()
	case errors.Is(e, engine.ServiceFailed):
		code, n, retry, msg = "APP_NOT_READY", 5, true, e.Error()
	case errors.Is(e, engine.Cleanup):
		code, n, retry, msg = "CLEANUP_INCOMPLETE", 7, true, engine.Cleanup.Error()
	case errors.Is(e, context.Canceled):
		code, n, retry, msg = "CANCELLED", 5, true, "操作已取消"
	}
	return issue{code, stage, msg, retry}, n
}
func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
func run(args []string, out, progress io.Writer) int {
	jsonMode := false
	var a []string
	for _, s := range args {
		if s == "--json" {
			jsonMode = true
		} else {
			a = append(a, s)
		}
	}
	if len(a) == 0 {
		a = []string{"help"}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if a[0] == "web" {
		if jsonMode || len(a) > 2 || (len(a) == 2 && a[1] != "--no-open") {
			fmt.Fprintln(progress, "用法 netenv web [--no-open]")
			return 2
		}
		if err := servePanel(ctx, len(a) == 1, out); err != nil {
			fmt.Fprintln(progress, "管理面板启动失败，请检查数据目录权限及本机端口。")
			return 7
		}
		return 0
	}
	limit := 20 * time.Minute
	if a[0] == "prepare" {
		limit = 2 * time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	data, err := execute(ctx, a, jsonMode, progress)
	response := map[string]any{"ok": err == nil}
	if data != nil {
		response["data"] = data
	}
	n := 0
	if err != nil {
		stage := a[0]
		if !known(stage) {
			stage = "cli"
		}
		problem, status := describe(err, stage)
		n = status
		response["error"] = problem
		if !jsonMode {
			fmt.Fprintf(progress, "%s  %s\n", problem.Code, problem.Message)
		}
	}
	if jsonMode {
		json.NewEncoder(out).Encode(response)
	} else if data != nil {
		display(out, data)
	}
	return n
}
func display(out io.Writer, data any) {
	switch x := data.(type) {
	case string:
		fmt.Fprintln(out, x)
	case []nodeSummary:
		if len(x) == 0 {
			fmt.Fprintln(out, "暂无缓存节点。使用 netenv clash import URL_OR_FILE 导入。")
		}
		for _, n := range x {
			fmt.Fprintf(out, "%-5d %-12s %s\n", n.Index, n.Type, n.Name)
		}
	case []engine.Status:
		if len(x) == 0 {
			fmt.Fprintln(out, "暂无环境。使用 netenv create NAME 创建。")
		}
		for _, v := range x {
			route := ""
			if v.Node != "" {
				route = "[" + v.Node + "]"
			} else if v.Network == "wireguard" {
				route = "[wireguard]"
			}
			fmt.Fprintf(out, "%-32s %-15s %s\n", v.Name, v.State, strings.TrimSpace(route+" "+v.Stage+" "+v.URL+" "+v.Reason))
		}
	case engine.Status:
		fmt.Fprintf(out, "%s  %s  %s\n", x.Name, x.State, x.Reason)
		if x.Network == "clash" && x.Node != "" {
			fmt.Fprintf(out, "线路 Clash · %s (%s)\n", x.Node, x.Protocol)
		} else if x.Network == "wireguard" {
			fmt.Fprintln(out, "线路 WireGuard")
		}
		if x.Login == store.LoginOn {
			fmt.Fprintln(out, "桌面登录认证已开启")
		} else {
			fmt.Fprintln(out, "桌面登录认证已关闭（直接打开即可）")
		}
		if x.Recovery != "" {
			action := map[string]string{"ADOPT": "重新识别已通过检查的运行环境", "CLEANUP": "回收当前代次的运行资源，保留配置和浏览器资料", "NONE": "无需恢复"}[x.Recovery]
			if x.Preview {
				fmt.Fprintln(out, "恢复预览（未执行）", action)
			} else {
				fmt.Fprintln(out, "恢复结果", action)
			}
		}
		if x.Stage != "" {
			fmt.Fprintln(out, "当前阶段", x.Stage)
		}
		if next := advice(x); next != "" {
			fmt.Fprintln(out, next)
		}
		if x.Generation > 0 {
			fmt.Fprintf(out, "VPN %s   Guard %s   Chromium %s\n", x.Tunnel, x.Guard, x.Browser)
		}
		if x.URL != "" {
			fmt.Fprintf(out, "%s\n证书 SHA-256  %s\n", x.URL, x.Fingerprint)
		}
	default:
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.Encode(data)
	}
}
func known(cmd string) bool {
	switch cmd {
	case "doctor", "prepare", "create", "list", "status", "network", "clash", "prefs", "start", "stop", "recover", "open", "check", "diagnose", "remove":
		return true
	}
	return false
}
func execute(ctx context.Context, a []string, jsonMode bool, log io.Writer) (any, error) {
	cmd := a[0]
	switch cmd {
	case "help", "--help", "-h":
		return help, nil
	case "version", "--version":
		return version, nil
	}
	if !known(cmd) {
		return nil, invalid("未知命令，请查看 netenv help")
	}
	if cmd == "network" {
		if len(a) != 4 || a[1] != "import" {
			return nil, invalid("用法 netenv network import NAME FILE")
		}
		a = []string{"network", a[2], a[3]}
	}
	if cmd == "prefs" {
		if len(a) < 2 || len(a) == 3 || len(a) > 4 || !store.NamePattern.MatchString(a[1]) {
			return nil, invalid("用法 netenv prefs NAME [--login on|off]")
		}
		if len(a) == 4 {
			if a[2] != "--login" || (a[3] != store.LoginOn && a[3] != store.LoginOff) {
				return nil, invalid("用法 netenv prefs NAME [--login on|off]")
			}
		}
	} else if cmd == "clash" {
		if len(a) < 2 {
			return nil, invalid("用法 netenv clash <import|list|use|clear>")
		}
		switch a[1] {
		case "import":
			if len(a) != 3 || strings.TrimSpace(a[2]) == "" {
				return nil, invalid("用法 netenv clash import URL_OR_FILE")
			}
		case "list", "clear":
			if len(a) != 2 {
				return nil, invalid("该命令不接受其他参数")
			}
		case "use":
			if len(a) != 4 || !store.NamePattern.MatchString(a[2]) || strings.TrimSpace(a[3]) == "" {
				return nil, invalid("用法 netenv clash use NAME INDEX_OR_NODE")
			}
		default:
			return nil, invalid("用法 netenv clash <import|list|use|clear>")
		}
	} else if cmd == "doctor" || cmd == "prepare" || cmd == "list" {
		if len(a) != 1 {
			return nil, invalid("该命令不接受其他参数")
		}
	} else {
		if len(a) < 2 || !store.NamePattern.MatchString(a[1]) {
			return nil, invalid("名称用小写字母开头，限 1–32 个小写字母、数字或连字符")
		}
		if cmd == "recover" && len(a) != 2 && (len(a) != 3 || a[2] != "--dry-run") {
			return nil, invalid("用法 netenv recover NAME [--dry-run]")
		}
		if cmd != "network" && cmd != "open" && cmd != "check" && cmd != "remove" && cmd != "recover" && len(a) != 2 {
			return nil, invalid("参数过多，请查看 netenv help")
		}
	}
	root, e := store.DefaultDir()
	if e != nil {
		return nil, e
	}
	s, e := store.Open(root)
	if e != nil {
		return nil, e
	}
	defer s.Close()
	return executeDB(ctx, s, a, jsonMode, log)
}

// Both frontends validate their own input and use the same lock and lifecycle.
func executeDB(ctx context.Context, s *store.DB, a []string, jsonMode bool, log io.Writer) (any, error) {
	cmd := a[0]
	var e error
	var rt *engine.Engine
	connect := sync.OnceValue(func() error {
		var err error
		rt, err = engine.Connect(ctx, s)
		return err
	})
	defer func() {
		if rt != nil {
			rt.Close()
		}
	}()
	if cmd == "doctor" {
		if e = connect(); e != nil {
			return nil, e
		}
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return rt.Doctor(c)
	}
	if cmd == "prepare" {
		if e = connect(); e != nil {
			return nil, e
		}
		if e = rt.EnsureImages(ctx, log); e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, e
		}
		return map[string]any{"images_ready": true, "engine": rt.Version}, nil
	}
	if cmd == "clash" {
		return executeClash(ctx, s, a[1:], jsonMode)
	}
	observeState := func(v store.Env) engine.Status {
		x := engine.Snapshot(v)
		if v.Phase == store.Starting || v.Phase == store.Stopping {
			x.Guard, x.Tunnel, x.Browser = "unknown", "unknown", "unknown"
			// A process still holding the mutation lock owns the transition.
			unlock, lockErr := s.Lock(v.Name)
			if lockErr == nil {
				defer unlock()
				x.State, x.Reason = store.Failed, "RECOVERY_REQUIRED"
			} else if !errors.Is(lockErr, store.Conflict) {
				x.State, x.Reason = store.Unknown, "LOCK_UNAVAILABLE"
			}
			return x
		}
		if v.Phase != store.Running && v.Phase != store.Blocked {
			return x
		}
		if e := connect(); e != nil {
			x.State = store.Unknown
			x.Guard = "unknown"
			x.Browser = "unknown"
			x.Tunnel = "unknown"
			x.Reason = "ENGINE_UNAVAILABLE"
			return x
		}
		c, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		return rt.Observe(c, v)
	}
	observe := func(v store.Env) engine.Status {
		return attachNode(s, v, observeState(v))
	}
	if cmd == "list" {
		all, e := s.List()
		if e != nil {
			return nil, e
		}
		return observeAll(all, observe), nil
	}
	name := a[1]
	if cmd == "prefs" {
		return executePrefs(s, a)
	}
	if cmd != "status" && cmd != "diagnose" {
		unlock, e := s.Lock(name)
		if e != nil {
			if errors.Is(e, store.Conflict) && (cmd == "stop" || cmd == "start") {
				return busyCommand(s, cmd, name)
			}
			return nil, e
		}
		defer unlock()
	}
	if cmd == "create" {
		v, e := s.Create(name)
		if e != nil {
			return nil, e
		}
		return snapshotEnv(s, v), nil
	}
	v, e := s.Get(name)
	if e != nil {
		return nil, e
	}
	switch cmd {
	case "diagnose":
		x := observe(v)
		return map[string]any{"version": version, "network": x.Network, "protocol": x.Protocol, "state": x.State, "guard": x.Guard, "browser": x.Browser, "tunnel": x.Tunnel, "reason": x.Reason, "platform": runtime.GOOS, "stage": x.Stage, "next_step": advice(x)}, nil
	case "status":
		x := observe(v)
		if x.State == store.Unknown {
			return x, engine.Unavailable
		}
		return x, nil
	case "network":
		p, e := store.ReadProfile(a[2])
		if e != nil {
			return nil, inputError{e}
		}
		if e = s.Import(&v, p); e != nil {
			return nil, e
		}
		return map[string]any{"name": name, "state": v.Phase, "revision": v.Revision, "type": "wireguard", "route": "0.0.0.0/0"}, nil
	case "remove":
		flags := flag.NewFlagSet("remove", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		purge := flags.Bool("purge", false, "")
		confirm := flags.String("confirm", "", "")
		plan := flags.String("plan", "", "")
		resume := flags.String("resume", "", "")
		if flags.Parse(a[2:]) != nil || flags.NArg() != 0 {
			return nil, invalid("删除参数无效，请查看 netenv help")
		}
		if len(a) == 2 {
			if v.Phase == store.Deleting {
				return map[string]any{"name": name, "operation_id": v.Operation, "state": v.Phase}, nil
			}
			if v.Phase != store.Stopped && v.Phase != store.Empty {
				return nil, store.Conflict
			}
			return map[string]any{"name": name, "plan": v.Plan(s.Install), "delete_browser_data": v.Volume != "", "delete_imported_copy": v.Config != "", "delete_metadata": true, "original_preserved": true}, nil
		}
		if *resume != "" {
			if *purge || *plan != "" || *confirm != "" || v.Phase != store.Deleting || v.Operation != *resume {
				return nil, store.InvalidPlan
			}
		} else {
			if !*purge || *confirm == "" || *plan == "" {
				return nil, store.InvalidPlan
			}
			if e = s.BeginDelete(&v, *confirm, *plan); e != nil {
				return nil, e
			}
		}
		pending := map[string]any{"operation_id": v.Operation, "state": store.Deleting}
		if v.Volume != "" {
			if e = connect(); e != nil {
				return pending, e
			}
			if e = rt.RemoveVolume(ctx, v); e != nil {
				return pending, e
			}
		}
		if e = s.FinishDelete(v, v.Operation); e != nil {
			return pending, e
		}
		return map[string]any{"removed": name}, nil
	case "recover":
		preview := len(a) == 3
		if (v.Phase == store.Empty || v.Phase == store.Stopped) && v.Volume == "" {
			x := snapshotEnv(s, v)
			x.Recovery, x.Preview = "NONE", preview
			return x, nil
		}
		if v.Phase == store.Deleting {
			return nil, store.Conflict
		}
		if e = connect(); e != nil {
			return nil, e
		}
		c, cancel := context.WithTimeout(ctx, 65*time.Second)
		defer cancel()
		res, err := rt.Recover(c, &v, preview)
		return attachNode(s, v, res), err
	case "stop":
		if v.Phase == store.Stopped {
			return snapshotEnv(s, v), nil
		}
		if e = connect(); e != nil {
			return nil, e
		}
		if e = rt.Stop(ctx, &v); e != nil {
			return nil, e
		}
		return snapshotEnv(s, v), nil
	case "start":
		if v.Phase != store.Stopped && v.Phase != store.Running {
			return nil, store.Conflict
		}
		if e = connect(); e != nil {
			return nil, e
		}
		if e = rt.Start(ctx, &v, log); e != nil {
			if current, err := s.Get(name); err == nil {
				return snapshotEnv(s, current), e
			}
			return nil, e
		}
		return observe(v), nil
	case "open":
		show := len(a) == 3 && a[2] == "--show-password"
		if len(a) > 2 && !show {
			return nil, invalid("用法 netenv open NAME [--show-password]")
		}
		if show && (jsonMode || !interactive(log)) {
			return nil, invalid("只能在交互终端查看口令，禁止重定向或 JSON 输出")
		}
		x := observe(v)
		if x.State != store.Running {
			return nil, store.Conflict
		}
		if !jsonMode {
			fmt.Fprintln(log, "请核对证书 SHA-256", x.Fingerprint)
			if !v.Prefs.LoginOn() {
				if show {
					return nil, invalid("该环境未开启登录认证，直接打开即可")
				}
				fmt.Fprintln(log, "该环境未开启登录认证，打开后可直接使用。")
			} else if show {
				pw, e := os.ReadFile(s.PasswordFile(v))
				if e != nil {
					return nil, e
				}
				fmt.Fprintln(log, "用户 netenv，桌面口令", string(pw))
			} else {
				fmt.Fprintln(log, "需要口令时使用 netenv open "+v.Name+" --show-password")
			}
			if e = openURL(x.URL); e != nil {
				fmt.Fprintln(log, "无法自动打开，请手动访问本机 URL")
			}
		}
		return x, nil
	case "check":
		flags := flag.NewFlagSet("check", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		url := flags.String("endpoint", "", "")
		compare := flags.Bool("compare-host", false, "")
		if flags.Parse(a[2:]) != nil || flags.NArg() != 0 || *url == "" {
			return nil, engine.InvalidURL
		}
		if v.Phase != store.Running {
			return nil, store.Conflict
		}
		if e = connect(); e != nil {
			return nil, e
		}
		return rt.Check(ctx, v, *url, *compare)
	}
	return nil, invalid("命令无效")
}
func interactive(w io.Writer) bool {
	if w != os.Stderr {
		return false
	}
	for _, f := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		st, e := f.Stat()
		if e != nil || st.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}
func openURL(url string) error {
	if !strings.HasPrefix(url, "https://127.0.0.1:") && !strings.HasPrefix(url, "http://127.0.0.1:") {
		return engine.Unsafe
	}
	c := exec.Command("xdg-open", url)
	if runtime.GOOS == "windows" {
		c = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	}
	if e := c.Start(); e != nil {
		return e
	}
	return c.Process.Release()
}
