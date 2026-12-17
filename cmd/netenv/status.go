package main

import (
	"sync"

	"netenv/internal/engine"
	"netenv/internal/store"
)

// An unavailable Docker daemon should cost one connection attempt per list,
// not one attempt per environment. Results stay in SQLite's name order.
func observeAll(all []store.Env, observe func(store.Env) engine.Status) []engine.Status {
	rows := make([]engine.Status, len(all))
	work := make(chan int)
	var pool sync.WaitGroup
	for range min(4, len(all)) {
		pool.Go(func() {
			for i := range work {
				rows[i] = observe(all[i])
			}
		})
	}
	for i := range all {
		work <- i
	}
	close(work)
	pool.Wait()
	return rows
}

func busyCommand(db *store.DB, cmd, name string) (engine.Status, error) {
	v, e := db.Get(name)
	if e != nil {
		return engine.Status{}, e
	}
	switch {
	case cmd == "start" && v.Phase == store.Starting, cmd == "stop" && v.Phase == store.Stopping:
		return engine.Snapshot(v), nil
	case cmd == "stop" && v.Phase == store.Starting:
		if err := db.RequestStop(v); err != nil {
			return engine.Status{}, err
		}
		v.Phase, v.Stage = store.Stopping, "CANCELLING"
		return engine.Snapshot(v), nil
	default:
		return engine.Status{}, store.Conflict
	}
}

func advice(x engine.Status) string {
	if x.State == store.Stopping && x.Stage == "CANCELLING" {
		return "已请求取消。用 status 确认资源回收完成。"
	}
	switch x.Reason {
	case "GUARD_MISSING":
		return "请先构建 guard 镜像，再执行 doctor 检查。"
	case "IMAGES_TIMEOUT", "IMAGE_PULL_FAILED":
		return "请检查 Docker Hub 连接和磁盘空间，再重试 start。"
	case "VPN_TIMEOUT", "VPN_FAILED":
		return "请检查 WireGuard 对端和配置，确认服务允许并发连接。"
	case "VPN_UNHEALTHY":
		return "网络受阻，等待隧道恢复。持续异常时先 stop 再 start。"
	case "CLASH_RESOLVE":
		return "节点域名被本机 DNS 返回了假地址。确认外网可达后重试，或从 Clash 导出 YAML 再导入。"
	case "CLASH_NODE":
		return "所选节点信息无效，请重新读取订阅并选择其他节点。"
	case "BROWSER_TIMEOUT", "BROWSER_FAILED", "APP_NOT_READY":
		return "请核对浏览器镜像、内存和资料卷状态。"
	case "ENGINE_UNAVAILABLE":
		return "请恢复本机 Docker 连接后再查询。"
	case "RECOVERY_REQUIRED", "CLEANUP_INCOMPLETE", "VPN_EXITED", "GUARD_EXITED":
		return "先用 recover NAME --dry-run 预览，再用 recover NAME 恢复。"
	case "PROFILE_MISSING":
		return "请核对 Docker 数据盘和资料卷备份。不会用新空卷替换原资料。"
	case "POLICY_UNVERIFIED", "GUARD_FAILED", "GUARD_TIMEOUT":
		return "请停止环境并运行 doctor，不要关闭保护规则。"
	case "OWNER_MISMATCH":
		return "请核对原始 Docker 上下文和数据目录。"
	case "CANCELLED":
		return "启动已取消，保留配置和浏览器资料。"
	}
	return ""
}
