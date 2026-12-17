import { useEffect, useState } from "react";
import { Moon, Sun, ShieldCheck, Activity, Play, Square } from "lucide-react";
import { api, envPath, message, type Env, type Probe } from "./api";
import type { Action } from "./Dialogs";

export function Theme() {
  const [dark, set] = useState(() => {
    const pref = localStorage.getItem("netenv-theme");
    return pref
      ? pref === "dark"
      : matchMedia("(prefers-color-scheme:dark)").matches;
  });
  useEffect(() => {
    document.documentElement.dataset.theme = dark ? "dark" : "light";
  }, [dark]);
  const label = dark ? "切换浅色模式" : "切换深色模式";
  return (
    <button
      className="icon"
      title={label}
      aria-label={label}
      onClick={() => {
        localStorage.setItem("netenv-theme", dark ? "light" : "dark");
        set(!dark);
      }}
    >
      {dark ? <Sun /> : <Moon />}
    </button>
  );
}

export function Protection() {
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState("");
  return (
    <div className="protect">
      <div>
        <strong>保护旧版 Clash 凭据</strong>
        <small>
          新保存的节点通过 Windows
          当前用户加密。旧版列表和线路可在这里升级。请先保留服务商原始订阅，换电脑或换账户后可能需要重新导入。
        </small>
      </div>
      <button
        disabled={busy}
        className="btn"
        onClick={async () => {
          if (
            !confirm(
              "加密本机旧版 Clash 列表和环境节点？旧版 NetEnv 将无法读取这些文件。",
            )
          )
            return;
          setBusy(true);
          try {
            const r = await api<{ count: number }>(
              "/subscriptions/protect",
              "POST",
            );
            setResult(
              r.count ? "已加密 " + r.count + " 份配置" : "没有需要升级的配置",
            );
          } catch (e) {
            setResult(message(e) + " 可以再次执行，已加密的文件会跳过。");
          } finally {
            setBusy(false);
          }
        }}
      >
        <ShieldCheck />
        加密旧配置
      </button>
      {result && <small role="status">{result}</small>}
    </div>
  );
}

export const traceURL = "https://www.cloudflare.com/cdn-cgi/trace";
function country(code?: string) {
  if (!code || !/^[A-Z]{2}$/.test(code)) return "";
  return (
    " · " +
    (new Intl.DisplayNames("zh-CN", { type: "region" }).of(code) || code)
  );
}
export function ExitResult({ probe }: { probe: Probe }) {
  return (
    <div className="exit-result" role="status">
      <b>
        {probe.exit_ip || "出口未知"}
        {country(probe.country)}
      </b>
      {typeof probe.latency_ms === "number" && (
        <span>HTTPS 用时 {probe.latency_ms} ms</span>
      )}
      {probe.host_ip && (
        <span>
          本机 {probe.host_ip}
          {country(probe.host_country)}
        </span>
      )}
      {probe.warning && <span>两个出口相同，请核对预期线路。</span>}
      <small>
        检测于 {new Date(probe.observed_at).toLocaleTimeString("zh-CN")}
      </small>
    </div>
  );
}
type Usage = {
  cpu: number;
  memory: number;
  rx: number;
  tx: number;
  generation: number;
};
function bytes(n: number) {
  const u = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) {
    i++;
    n /= 1024;
  }
  return n.toFixed(1) + " " + u[i];
}
export function Resources({ env }: { env: Env }) {
  const [data, set] = useState<Usage>();
  const [failed, fail] = useState(false);
  useEffect(() => {
    let live = true,
      timer: number;
    async function load() {
      if (!document.hidden) {
        try {
          const v = await api<Usage>(envPath(env.name) + "/usage");
          if (live) {
            if (v.generation !== env.generation) throw Error();
            set(v);
            fail(false);
          }
        } catch {
          if (live) {
            set(undefined);
            fail(true);
          }
        }
      }
      if (live) timer = window.setTimeout(load, 5000);
    }
    void load();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [env.name, env.generation]);
  return (
    <section className="resources">
      <b>
        <Activity />
        资源使用
      </b>
      {data ? (
        <div>
          {[
            ["CPU", data.cpu.toFixed(1) + "%"],
            ["内存", bytes(data.memory)],
            ["接收", bytes(data.rx)],
            ["发送", bytes(data.tx)],
          ].map(([label, value]) => (
            <span key={label}>
              {label}
              <strong>{value}</strong>
            </span>
          ))}
        </div>
      ) : (
        <small>
          {failed ? "暂时无法读取，将自动重试" : "正在读取 Docker 统计…"}
        </small>
      )}
      <small>
        CPU 按核心计，内存含缓存。流量为本轮外部接口累计值，包含远程桌面。
      </small>
    </section>
  );
}

export function Batch({
  rows,
  selected,
  select,
  act,
  boot,
  disabled,
}: {
  rows: Env[];
  selected: string[];
  select: (v: string[]) => void;
  act: Action;
  boot: boolean;
  disabled: boolean;
}) {
  const [report, setReport] = useState("");
  const [running, setRunning] = useState(false);
  const picks = rows.filter((r) => selected.includes(r.name));
  const targets = (action: string) =>
    picks.filter((r) =>
      action === "start"
        ? r.state === "STOPPED"
        : ["RUNNING", "BLOCKED"].includes(r.state),
    );
  async function execute(action: string) {
    const q = targets(action),
      total = q.length;
    if (!total || running) return;
    if (
      !confirm(
        (action === "start" ? (boot ? "启动 Docker 并启动" : "启动") : "停止") +
          "以下 " +
          total +
          " 个环境？\n" +
          q.map((x) => x.name).join("、"),
      )
    )
      return;
    setRunning(true);
    let count = 0;
    const failures: string[] = [];
    try {
      if (boot && action === "start") {
        setReport("正在启动 Docker…");
        await act("", "docker-start");
      }
      async function worker() {
        while (q.length) {
          const item = q.shift()!;
          setReport("已处理 " + count + " / " + total);
          try {
            await act(item.name, action);
          } catch (e) {
            failures.push(item.name + " · " + message(e));
          }
          count++;
        }
      }
      await Promise.all([worker(), worker()]);
      select([]);
      setReport(
        "成功 " +
          (count - failures.length) +
          " / " +
          total +
          (failures.length ? " · " + failures.join("，") : ""),
      );
    } catch (e) {
      setReport(message(e));
    } finally {
      setRunning(false);
    }
  }
  return (
    <div className="batch">
      <div>
        <button
          className="link"
          disabled={running || !rows.length}
          onClick={() =>
            select(picks.length === rows.length ? [] : rows.map((e) => e.name))
          }
        >
          {picks.length === rows.length && rows.length
            ? "取消全选"
            : "全选当前列表"}
        </button>
        <small>已选 {picks.length}</small>
        {picks.length > 0 && (
          <>
            <button
              className="btn"
              disabled={running || disabled || !targets("start").length}
              onClick={() => void execute("start")}
            >
              <Play />
              批量启动 {targets("start").length}
            </button>
            <button
              className="btn"
              disabled={running || disabled || !targets("stop").length}
              onClick={() => void execute("stop")}
            >
              <Square />
              批量停止 {targets("stop").length}
            </button>
          </>
        )}
      </div>
      {report && <small role="status">{report}</small>}
    </div>
  );
}
