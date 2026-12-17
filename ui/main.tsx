import { useState, useEffect, useRef, useCallback } from "react";
import { createRoot } from "react-dom/client";
import {
  LayoutGrid,
  ServerCog,
  BookOpen,
  Plus,
  RefreshCw,
  ShieldCheck,
  ArrowRight,
  LogOut,
  Menu,
  X,
  CircleCheck,
  CircleAlert,
  Play,
  Square,
  PanelsTopLeft,
  FileKey2,
  Globe2,
  ChevronRight,
  Activity,
  Monitor,
  Search,
  LoaderCircle,
  Container,
  Download,
  Power,
  SlidersHorizontal,
  Cable,
  CircleHelp,
  WifiOff,
  Clock3,
  Shield,
  Layers3,
  RotateCcw,
  type LucideIcon,
} from "lucide-react";
import { NetworkArt, Lines } from "./Art";
import {
  api,
  authorize,
  forget,
  Failure,
  message,
  envPath,
  liveURL,
  sessionKey,
  stateText,
  time,
  stageText,
  reasons,
  type Env,
  type Runtime,
  type Job,
} from "./api";
import { Dialogs, type Modal, type Action } from "./Dialogs";
import { Theme, Protection, Batch } from "./Tools";
import "./style.css";

const pages = [
  {
    label: "网络环境",
    icon: LayoutGrid,
    description: "管理独立的浏览器资料和 VPN 连接。",
  },
  {
    label: "运行检查",
    icon: ServerCog,
    description: "检查本机 Docker、网络保护与应用镜像。",
  },
  {
    label: "使用指南",
    icon: BookOpen,
    description: "了解如何创建独立网络环境，以及如何保护你的配置。",
  },
];
const welcome = "欢迎使用 NetEnv";
type Notice = { text: string; error?: boolean };
const Spin = () => <LoaderCircle className="spin" />;
type Pending = Record<string, Job>;
const runtimeKey = "@runtime";
const actions: Record<string, string> = {
  start: "启动环境",
  stop: "停止环境",
  prepare: "准备镜像",
  doctor: "检测运行条件",
  "docker-start": "启动 Docker",
  check: "检测出口",
  switch: "切换节点",
  recover: "恢复环境",
  preview: "预览恢复",
};

function App() {
  const [auth, setAuth] = useState("loading"),
    [page, setPage] = useState(0),
    [menu, setMenu] = useState(false);
  const [envs, setEnvs] = useState<Env[]>(),
    [system, setSystem] = useState<Runtime>();
  const [modal, setModal] = useState<Modal>(),
    [toast, setToast] = useState<Notice>();
  const [pending, setPending] = useState<Pending>({}),
    [sync, setSync] = useState(false);
  const [fault, setFault] = useState(""),
    [updated, setUpdated] = useState("");
  const [diagnosis, setDiagnosis] = useState<Record<string, boolean>>();
  const sequence = useRef(0),
    runtimeSeq = useRef(0),
    loading = useRef(false);
  const refreshSystem = useCallback(async () => {
    const id = ++runtimeSeq.current;
    try {
      const data = await api<Runtime>("/runtime");
      if (id === runtimeSeq.current) setSystem(data);
    } catch {
      if (id === runtimeSeq.current) setSystem(undefined);
    }
  }, []);
  const refresh = useCallback(
    async (manual = false) => {
      if (loading.current && !manual) return;
      loading.current = true;
      const id = ++sequence.current;
      if (manual) {
        setSync(true);
        void refreshSystem();
      }
      try {
        const rows = await api<Env[]>("/environments");
        if (id === sequence.current) {
          setEnvs(rows);
          setFault("");
          setUpdated(new Date().toISOString());
        }
      } catch (e) {
        if (id === sequence.current) setFault(message(e));
      } finally {
        if (id === sequence.current) {
          loading.current = false;
          setSync(false);
        }
      }
    },
    [refreshSystem],
  );
  useEffect(() => {
    const expired = () => setAuth("expired");
    window.addEventListener("signedout", expired);
    authorize()
      .then((ok) => setAuth(ok ? "ready" : "expired"))
      .catch(expired);
    return () => window.removeEventListener("signedout", expired);
  }, []);
  useEffect(() => {
    if (auth !== "ready") return;
    void refresh(true);
    const list = setInterval(() => {
      if (!document.hidden) void refresh();
    }, 6000);
    const docker = setInterval(() => {
      if (!document.hidden) void refreshSystem();
    }, 25000);
    const visible = () => {
      if (!document.hidden) void refresh(true);
    };
    document.addEventListener("visibilitychange", visible);
    return () => {
      clearInterval(list);
      clearInterval(docker);
      document.removeEventListener("visibilitychange", visible);
    };
  }, [auth, refresh, refreshSystem]);
  useEffect(() => {
    if (!toast) return;
    const timer = setTimeout(
      () => setToast(undefined),
      toast.error ? 8500 : 3700,
    );
    return () => clearTimeout(timer);
  }, [toast]);

  const act: Action = async (name, action, extra = {}, active?: Job) => {
    const key = name || runtimeKey;
    const put = (job: Job) => setPending((last) => ({ ...last, [key]: job }));
    put({ id: "", name, action, done: false });
    let id = "";
    try {
      let job =
        active ||
        (await api<Job>(
          (name ? envPath(name) : "/runtime") + "/actions",
          "POST",
          { action, ...extra },
        ));
      id = job.id;
      put(job);
      void refresh();
      while (!job.done) {
        await new Promise((resolve) => setTimeout(resolve, 900));
        job = await api<Job>("/operations/" + id);
        setPending((old) =>
          old[key]?.id === id ? { ...old, [key]: job } : old,
        );
      }
      if (job.error) throw new Failure(job.error);
      if (action === "doctor")
        setDiagnosis(job.data as Record<string, boolean>);
      return job.data;
    } finally {
      setPending((old) => {
        if (old[key]?.id && old[key]?.id !== id) return old;
        const copy = { ...old };
        delete copy[key];
        return copy;
      });
      void refresh(true);
    }
  };
  useEffect(() => {
    if (auth !== "ready") return;
    void api<Job[]>("/operations")
      .then((jobs) => {
        for (const job of jobs)
          void act(job.name || "", job.action, {}, job).catch((e) =>
            setToast({ text: message(e), error: true }),
          );
      })
      .catch(() => {});
  }, [auth]);
  const boot =
    system?.platform_host === "windows" &&
    system.problem?.code === "ENGINE_UNAVAILABLE";
  async function run(name: string, action: string) {
    if (!name) setDiagnosis(undefined);
    try {
      if (action === "cancel-download") {
        await api("/operations/" + pending[runtimeKey].id + "/cancel", "POST");
        setToast({ text: "已请求取消下载" });
        return;
      }
      if (action === "start" && boot) await act("", "docker-start");
      const result = (await act(name, action)) as Env | undefined;
      if (action === "start" && result?.state !== "RUNNING") return;
      setToast({
        text: name
          ? name + " · " + (stateText[result?.state || ""] || "操作完成")
          : actions[action] + "完成",
      });
    } catch (e) {
      if (e instanceof Failure && e.problem.code === "CANCELLED") return;
      setToast({ text: (name ? name + " · " : "") + message(e), error: true });
    }
  }
  // Reserve a tab during the click. Never navigate it to an unverified or
  // outdated desktop. A blocked popup falls back to the explicit link.
  async function openFromCard(m: Modal) {
    const env = envs?.find((e) => e.name === m.name);
    if (m.kind !== "desktop" || !env || env.login === "on" || !liveURL(env)) {
      setModal(m);
      return;
    }
    const tab = window.open("about:blank", "_blank");
    if (!tab) {
      setModal(m);
      return;
    }
    try {
      tab.opener = null;
      tab.sessionStorage.removeItem(sessionKey);
      tab.document.title = "NetEnv · " + env.name;
      tab.document.body.textContent = "正在验证 " + env.name + " 的桌面入口…";
      const verified = await api<Env>(envPath(env.name) + "/desktop", "POST", {
        generation: env.generation,
        fingerprint: env.certificate_sha256,
      });
      if (tab.closed) return;
      if (
        !liveURL(verified) ||
        verified.login === "on" ||
        verified.name !== env.name ||
        verified.url !== env.url ||
        verified.certificate_sha256 !== env.certificate_sha256 ||
        verified.generation !== env.generation
      ) {
        tab.close();
        setToast({ text: "桌面入口已变化，请刷新后重试。", error: true });
        void refresh(true);
        return;
      }
      if (tab.location.href === "about:blank")
        tab.location.replace(verified.url!);
    } catch (e) {
      tab.close();
      setToast({ text: env.name + " · " + message(e), error: true });
    }
  }
  function navigate(index: number) {
    setPage(index);
    setMenu(false);
    window.scrollTo(0, 0);
  }
  function logout() {
    forget();
    setAuth("closed");
  }
  if (auth !== "ready")
    return (
      <main className="auth">
        <img src="/logo.svg" alt="NetEnv" width="54" />
        {auth === "loading" ? (
          <Spin />
        ) : (
          <>
            <h2>
              {auth === "closed" ? "管理面板已退出" : "需要重新打开本机面板"}
            </h2>
            <p>
              {auth === "closed"
                ? "已运行的环境将继续工作，可以关闭此标签页。"
                : "请双击项目目录中的 NetEnv.cmd，使用新窗口访问面板。"}
            </p>
          </>
        )}
      </main>
    );
  const home = page === 0,
    empty = envs?.length === 0,
    job = pending[runtimeKey];
  return (
    <div className="layout">
      {menu && (
        <button
          className="scrim"
          aria-label="关闭导航"
          onClick={() => setMenu(false)}
        />
      )}
      <aside className={menu ? "shown" : ""}>
        <div className="brand">
          <img src="/logo.svg" width="36" alt="" />
          NetEnv
          <button
            className="icon only-small"
            aria-label="关闭"
            onClick={() => setMenu(false)}
          >
            <X />
          </button>
        </div>
        <div className="nav-title">工作空间</div>
        <nav>
          {pages.map(({ label, icon: Icon }, i) => (
            <button
              key={label}
              className={i === page ? "active" : ""}
              onClick={() => navigate(i)}
            >
              <Icon />
              {label}
            </button>
          ))}
        </nav>
        <div className="spacer" />
        <Lines />
        <div className="side-info">
          <ShieldCheck />
          <div>
            <b>仅本机访问</b>
            <small>NetEnv {system?.version ? "v" + system.version : ""}</small>
          </div>
        </div>
        <button className="logout" onClick={() => setModal({ kind: "quit" })}>
          <LogOut />
          退出面板
        </button>
      </aside>
      <div className="workspace">
        <header>
          <div className="breadcrumbs">
            <button
              className="icon only-small"
              aria-label="打开导航"
              onClick={() => setMenu(true)}
            >
              <Menu />
            </button>
            <span className="desktop-only">
              <PanelsTopLeft />
              工作台
              <ChevronRight />
            </span>
            <strong>{pages[page].label}</strong>
          </div>
          <div className="toolbar">
            <button className="link docker" onClick={() => navigate(1)}>
              <i
                className={
                  "dot " + (system?.engine ? "green" : system ? "amber" : "")
                }
              />
              {system?.engine
                ? "Docker 已连接"
                : system
                  ? "Docker 未连接"
                  : "检查 Docker"}
            </button>
            <span className="divider" />
            <Theme />
            <button
              title="使用指南"
              className="icon"
              aria-label="查看使用指南"
              onClick={() => navigate(2)}
            >
              <CircleHelp />
            </button>
          </div>
        </header>
        <main className="content">
          <div className="page-title">
            <div>
              <h1>{pages[page].label}</h1>
              <p>{pages[page].description}</p>
            </div>
            {page !== 2 && (
              <div className="row">
                <button
                  className="btn square"
                  aria-label="刷新状态"
                  title="刷新状态"
                  disabled={sync}
                  onClick={() => void refresh(true)}
                >
                  <RefreshCw className={sync ? "spin" : ""} />
                </button>
                {home ? (
                  <button
                    className="btn primary"
                    onClick={() => setModal({ kind: "create" })}
                  >
                    <Plus />
                    新建环境
                  </button>
                ) : (
                  <button
                    className="btn primary"
                    disabled={!!job}
                    onClick={() => run("", "doctor")}
                  >
                    <Activity />
                    运行检查
                  </button>
                )}
              </div>
            )}
          </div>
          {fault && (
            <div className="warning">
              <WifiOff />
              {fault} 当前列表可能已过期。
            </div>
          )}
          {home && !envs && !fault && (
            <div className="loading">
              <Spin />
              正在读取环境
            </div>
          )}
          {home && empty && (
            <section className="hero">
              <div className="hero-text">
                <span className="eyebrow">
                  <i />
                  {welcome}
                </span>
                <h2>创建第一个网络环境</h2>
                <p>
                  为每个浏览器分配独立的 VPN 线路。
                  <br />
                  登录信息与浏览记录分开保存，本机继续使用原有网络。
                </p>
                <button
                  className="btn primary large"
                  onClick={() => setModal({ kind: "create" })}
                >
                  开始创建
                  <ArrowRight />
                </button>
              </div>
              <NetworkArt />
            </section>
          )}
          {home && envs && !empty && (
            <>
              {!system?.engine && system && (
                <button className="notice" onClick={() => navigate(1)}>
                  <CircleAlert />
                  Docker 未连接。可先创建环境、导入配置，再到运行检查中连接
                  Docker。
                  <ChevronRight />
                </button>
              )}
              <EnvironmentList
                act={act}
                envs={envs}
                pending={pending}
                open={openFromCard}
                run={run}
                updated={updated}
                offline={!!fault}
                boot={boot}
              />
            </>
          )}
          {((home && empty) || page === 1) && (
            <Setup
              system={system}
              job={job}
              compact={home}
              run={(a) => run("", a)}
              guide={() => navigate(2)}
              check={() => navigate(1)}
              diagnosis={diagnosis}
            />
          )}
          {page === 2 && (
            <Guide
              create={() => setModal({ kind: "create" })}
              check={() => navigate(1)}
            />
          )}
        </main>
      </div>
      {modal && (
        <Dialogs
          key={modal.kind + modal.name}
          modal={modal}
          env={envs?.find((e) => e.name === modal.name)}
          open={setModal}
          act={act}
          logout={logout}
          refresh={() => void refresh(true)}
          success={(text) => {
            setToast({ text });
            setModal(undefined);
            navigate(0);
            void refresh(true);
          }}
        />
      )}
      {toast && (
        <div role="status" className={"toast " + (toast.error ? "error" : "")}>
          {toast.error ? <CircleAlert /> : <CircleCheck />}
          <span>{toast.text}</span>
          <button
            className="icon"
            aria-label="关闭消息"
            onClick={() => setToast(undefined)}
          >
            <X />
          </button>
        </div>
      )}
    </div>
  );
}

function Setup({
  system: s,
  compact,
  job,
  run,
  guide,
  check,
  diagnosis,
}: {
  system?: Runtime;
  compact: boolean;
  job?: Job;
  run: (a: string) => void;
  guide: () => void;
  check: () => void;
  diagnosis?: Record<string, boolean>;
}) {
  const connected = !!s?.engine;
  const rows: {
    icon: LucideIcon;
    title: string;
    body: string;
    ok?: boolean;
    button?: string;
    fn?: () => void;
  }[] = [
    {
      icon: Container,
      title: "Docker 引擎",
      body: !s
        ? "正在连接本机引擎…"
        : connected
          ? "已连接 Linux 引擎 " + s.engine
          : s.problem?.code === "UNSUPPORTED_RUNTIME"
            ? "请切换至本机 Docker Linux 容器。"
            : "启动 Docker 后即可运行浏览器环境。",
      ok: connected,
      button:
        !connected &&
        s?.platform_host === "windows" &&
        s.problem?.code !== "UNSUPPORTED_RUNTIME"
          ? "启动 Docker"
          : undefined,
      fn: () => run("docker-start"),
    },
    {
      icon: Layers3,
      title: "应用镜像",
      body: !connected
        ? "连接 Docker 后检查 Chromium、VPN 和网络保护组件。"
        : s?.images_ready
          ? "Chromium、VPN 和网络保护镜像已就绪。"
          : s?.guard_cached === false
            ? "首次启动将自动构建网络保护镜像并下载所需组件。"
            : "缺少 " +
              [
                !s?.browser_cached ? "Chromium" : "",
                !s?.vpn_cached ? "Gluetun" : "",
                !s?.mihomo_cached ? "Mihomo" : "",
              ]
                .filter(Boolean)
                .join(" 和 ") +
              "，首次启动时会自动下载。",
      ok: s?.images_ready,
      button: connected && !s?.images_ready ? "准备镜像" : undefined,
      fn: () => run("prepare"),
    },
    compact
      ? {
          icon: FileKey2,
          title: "网络线路",
          body: "准备 Clash 订阅链接、YAML 或 WireGuard 配置，在创建环境时导入。",
          button: "配置要求",
          fn: guide,
        }
      : {
          icon: ShieldCheck,
          title: "网络保护",
          body:
            diagnosis?.tun && diagnosis.nftables
              ? "TUN 设备、nftables 规则和文件挂载检查通过。"
              : "运行检查会临时建立检测网络，结束后自动回收。",
          ok: !!diagnosis?.tun,
        },
  ];
  return (
    <section className="setup">
      {compact && (
        <div className="section-heading">
          <h3>启动前的准备</h3>
          <button className="link" onClick={check}>
            运行检查
            <ChevronRight />
          </button>
        </div>
      )}
      <div className="panel settings">
        {rows.map(({ icon: Icon, title, body, ok, button, fn }) => (
          <div key={title} className="setting">
            <div className="symbol">
              <Icon />
            </div>
            <div className="setting-text">
              <strong>{title}</strong>
              <p>{body}</p>
            </div>
            {ok ? (
              <span className="ready">
                <CircleCheck />
                已就绪
              </span>
            ) : button ? (
              <button className="btn light" onClick={fn} disabled={!!job}>
                {button}
                {button === "准备镜像" ? (
                  <Download />
                ) : button === "启动 Docker" ? (
                  <Power />
                ) : (
                  <ChevronRight />
                )}
              </button>
            ) : (
              <span className="muted">
                <Clock3 />
                待检查
              </span>
            )}
          </div>
        ))}
      </div>
      {job && (
        <div className="notice">
          <Spin />
          {job.progress || actions[job.action] + "中…"}
          {job.action === "prepare" && job.id && (
            <button
              className="btn light"
              onClick={() => run("cancel-download")}
            >
              取消下载
            </button>
          )}
        </div>
      )}
      {!compact && s?.platform_host === "windows" && <Protection />}
      {!compact && (
        <div className="note">
          <Shield />
          运行检查只检测本机条件。各线路是否连通，请在环境详情中查看。
        </div>
      )}
    </section>
  );
}

type EnvGridProps = {
  act: Action;
  envs: Env[];
  pending: Pending;
  open: (m: Modal) => void;
  run: (name: string, a: string) => void;
  updated: string;
  offline: boolean;
  boot: boolean;
};
function EnvironmentList({
  act,
  envs,
  pending,
  open,
  run,
  updated,
  offline,
  boot,
}: EnvGridProps) {
  const [query, setQuery] = useState(""),
    [filter, setFilter] = useState("all");
  const [selected, setSelected] = useState<string[]>([]);
  const rows = envs.filter(
    (e) =>
      [e.name, e.node, e.protocol].some((v) =>
        v?.toLowerCase().includes(query.trim().toLowerCase()),
      ) &&
      (filter === "all" || e.state === filter),
  );
  const active = envs.filter((e) => e.state === "RUNNING").length;
  return (
    <>
      <div className="filters">
        <div className="count">
          全部环境 <b>{envs.length}</b>
          <span />
          <i className="dot green" />
          运行中 {active}
        </div>
        <div className="row search-row">
          <label className="search">
            <Search />
            <input
              type="search"
              aria-label="搜索环境"
              placeholder="搜索环境或节点"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </label>
          <select
            aria-label="按状态筛选"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          >
            <option value="all">全部状态</option>
            {Object.entries(stateText).map(([k, label]) => (
              <option key={k} value={k}>
                {label}
              </option>
            ))}
          </select>
        </div>
      </div>
      <Batch
        rows={rows}
        act={act}
        boot={boot}
        disabled={offline || Object.keys(pending).length > 0}
        selected={selected}
        select={setSelected}
      />
      <section className="cards">
        {rows.map((x) => {
          const job = pending[x.name],
            busy = !!job || offline;
          const show = (kind: Modal["kind"]) => open({ kind, name: x.name });
          const needsVPN = x.state === "UNCONFIGURED",
            stopped = x.state === "STOPPED",
            running = x.state === "RUNNING";
          const starting = x.state === "STARTING" || job?.action === "start",
            live = running || x.state === "BLOCKED";
          const warning =
            (x.reason && x.reason !== "CANCELLED") ||
            x.state === "FAILED" ||
            x.state === "UNKNOWN";
          return (
            <article className="panel env-card" key={x.name}>
              <div className="card-top">
                <input
                  type="checkbox"
                  className="env-pick"
                  aria-label={"选择环境 " + x.name}
                  checked={selected.includes(x.name)}
                  onChange={(e) =>
                    setSelected(
                      e.target.checked
                        ? [...selected, x.name]
                        : selected.filter((n) => n !== x.name),
                    )
                  }
                />
                <div
                  className={"symbol avatar " + (running ? "connected" : "")}
                >
                  <Globe2 />
                </div>
                <div className="card-title">
                  <h3>{x.name}</h3>
                  {x.network === "clash" && (running || stopped) ? (
                    <button
                      className="link switch-link"
                      disabled={busy}
                      onClick={() => show("import")}
                    >
                      <RefreshCw />
                      切换节点
                    </button>
                  ) : (
                    <span>Chromium</span>
                  )}
                </div>
                <span className={"badge " + x.state}>
                  <i className="dot" />
                  {stateText[x.state] || x.state}
                </span>
              </div>
              <div className="metrics">
                <span>
                  <Cable />
                  {x.network === "clash" ? "Clash 线路" : "VPN 隧道"}
                  <strong>
                    {needsVPN
                      ? "未导入"
                      : x.network === "clash" && x.node
                        ? x.node
                        : x.tunnel === "healthy"
                          ? "已连接"
                          : x.tunnel === "unhealthy"
                            ? "异常"
                            : x.tunnel === "inactive"
                              ? "未连接"
                              : "待确认"}
                  </strong>
                </span>
                <span>
                  <ShieldCheck />
                  网络保护
                  <strong>
                    {x.guard === "verified"
                      ? "已验证"
                      : x.guard === "inactive"
                        ? "未启用"
                        : "待确认"}
                  </strong>
                </span>
                <span>
                  <Monitor />
                  浏览器
                  <strong>
                    {x.browser === "ready"
                      ? "可用"
                      : x.browser === "inactive"
                        ? "未启动"
                        : "待确认"}
                  </strong>
                </span>
              </div>
              <div className={"card-note " + (warning ? "warn" : "")}>
                {job || (x.stage && !warning) ? (
                  <Spin />
                ) : warning ? (
                  <CircleAlert />
                ) : needsVPN ? (
                  <FileKey2 />
                ) : (
                  <Clock3 />
                )}
                {job
                  ? job.progress || actions[job.action] + "中…"
                  : warning && x.reason
                    ? reasons[x.reason] || x.reason
                    : x.stage
                      ? stageText[x.stage] || x.stage
                      : needsVPN
                        ? "导入 Clash 订阅或 WireGuard 配置后即可启动"
                        : x.reason
                          ? reasons[x.reason] || x.reason
                          : "上次检查 " + time(x.observed_at)}
              </div>
              <div className="card-actions">
                {needsVPN ? (
                  <button
                    className="btn primary"
                    disabled={busy}
                    onClick={() => show("import")}
                  >
                    <FileKey2 />
                    导入线路
                  </button>
                ) : starting ? (
                  <button
                    className="btn"
                    disabled={
                      offline ||
                      job?.action === "stop" ||
                      x.state !== "STARTING"
                    }
                    onClick={() => run(x.name, "stop")}
                  >
                    <Square />
                    取消启动
                  </button>
                ) : stopped ? (
                  <button
                    className="btn primary"
                    disabled={busy || !!pending[runtimeKey]}
                    onClick={() => run(x.name, "start")}
                  >
                    {pending[runtimeKey]?.action === "docker-start" ? (
                      <>
                        <Spin />
                        启动 Docker 中
                      </>
                    ) : (
                      <>
                        <Play />
                        {boot ? "启动 Docker 和环境" : "启动"}
                      </>
                    )}
                  </button>
                ) : live ? (
                  <>
                    <button
                      className="btn primary"
                      disabled={busy || !running}
                      onClick={() => show("desktop")}
                    >
                      <PanelsTopLeft />
                      打开浏览器
                    </button>
                    <button
                      className="btn"
                      disabled={busy}
                      onClick={() => run(x.name, "stop")}
                    >
                      <Square />
                      停止
                    </button>
                  </>
                ) : x.state === "DELETING" ? (
                  <button className="btn danger" onClick={() => show("remove")}>
                    继续删除
                  </button>
                ) : (
                  <button
                    className="btn"
                    disabled={busy || x.state === "STOPPING"}
                    onClick={() => show("recover")}
                  >
                    <RotateCcw />
                    预览恢复
                  </button>
                )}
                <button
                  className="btn"
                  disabled={offline}
                  onClick={() => show("detail")}
                >
                  <SlidersHorizontal />
                  详情
                </button>
              </div>
            </article>
          );
        })}
      </section>
      {!rows.length && (
        <div className="loading">
          没有匹配的环境
          <button
            className="link"
            onClick={() => {
              setQuery("");
              setFilter("all");
            }}
          >
            重置筛选
          </button>
        </div>
      )}
      <div className="last-sync">
        <RefreshCw />每 6 秒刷新 · 最后更新 {time(updated)}
      </div>
    </>
  );
}

function Guide({ create, check }: { create: () => void; check: () => void }) {
  return (
    <section className="panel guide">
      <h2>从创建到打开浏览器</h2>
      {[
        [
          "准备本机运行环境",
          "启动 Docker Desktop 并选择 Linux 容器。在运行检查中可提前下载应用镜像。首次启动将自动构建网络保护镜像并下载所需组件。",
        ],
        [
          "新建环境并导入线路",
          "环境名用小写字母开头，例如 work-a。可直接粘贴 Clash 订阅地址、选择节点，也可以导入 WireGuard .conf 文件。每个环境可选不同节点。运行中的 Clash 环境支持切换节点，确认后会重启该环境。",
        ],
        [
          "启动并验证连接",
          "点击启动，等待网络保护、VPN 和 Chromium 依次通过检查。点击打开浏览器，默认直接进入桌面。可在详情中核对证书指纹，或停止环境后开启登录认证。",
        ],
        [
          "保留或清理资料",
          "关闭网页不会停止环境。点击停止可保留配置和浏览器资料。若启动意外中断，请先预览恢复。永久删除需再次输入环境名称。",
        ],
      ].map(([label, copy], i) => (
        <div className="guide-item" key={label}>
          <b>{i + 1}</b>
          <div>
            <strong>{label}</strong>
            <p>{copy}</p>
          </div>
        </div>
      ))}
      <h3>支持的接入方式</h3>
      <p>
        <b>Clash 订阅</b>：粘贴服务商的 HTTPS 订阅地址即可读取节点，支持
        SS、VMess、VLESS、Trojan、Hysteria2、TUIC 和 AnyTLS。若订阅地址使用 IP
        证书导致校验失败，可从 Clash 导出 YAML
        后导入。仅所选节点会写入本环境，服务商的规则、DNS 和脚本不会执行。
      </p>
      <p>
        <b>WireGuard</b>：选择不超过 64 KiB 的 UTF-8 .conf
        文件。只支持单个对端、公网 IPv4 数字端点和 AllowedIPs =
        0.0.0.0/0。暂不支持 OpenVPN。
      </p>
      <p>
        同时运行多条线路时，请使用独立的客户端密钥。配置以明文存放在权限受限的本机目录。当前为开发预览版，建议只使用测试配置。
      </p>
      <div className="row">
        <button className="btn primary" onClick={create}>
          <Plus />
          新建环境
        </button>
        <button className="btn" onClick={check}>
          <ServerCog />
          运行检查
        </button>
      </div>
    </section>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
