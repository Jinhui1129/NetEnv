import { ExitResult, Resources, traceURL } from "./Tools";
import { useEffect, useState, useRef, type FormEvent } from "react";
import {
  X,
  Globe2,
  CircleAlert,
  ShieldCheck,
  FileKey2,
  CloudUpload,
  LoaderCircle,
  ArrowRight,
  Trash2,
  Eye,
  Copy,
  ExternalLink,
  RotateCcw,
  Activity,
  Square,
  LogOut,
  Check,
  Monitor,
  Link2,
  RefreshCw,
} from "lucide-react";
import {
  api,
  envPath,
  liveURL,
  stateText,
  stageText,
  reasons,
  time,
  message,
  Failure,
  protocolText,
  type Env,
  type Probe,
  type Job,
  type Subscription,
} from "./api";

const titles = {
  create: "新建环境",
  clone: "复制环境",
  import: "导入线路",
  detail: "环境详情",
  desktop: "打开浏览器",
  recover: "恢复环境",
  remove: "永久删除环境",
  quit: "退出管理面板",
};
export type Modal = { kind: keyof typeof titles; name?: string };
export type Action = (
  name: string,
  action: string,
  extra?: Record<string, unknown>,
  active?: Job,
) => Promise<unknown>;
type Props = {
  modal: Modal;
  env?: Env;
  act: Action;
  success: (s: string) => void;
  open: (m?: Modal) => void;
  logout: () => void;
  refresh: () => void;
};
type Plan = {
  plan?: string;
  operation_id?: string;
  delete_browser_data?: boolean;
  delete_imported_copy?: boolean;
};
const plans = {
  NONE: "无需恢复，环境记录与资源状态一致。",
  ADOPT: "现有实例已通过检查。恢复后可继续使用该实例。",
  CLEANUP:
    "将回收本次启动的残留容器和网络，清除临时桌面口令。VPN 配置和浏览器资料卷将保留。",
};
export function Dialogs({
  modal,
  env,
  act,
  open,
  success,
  logout,
  refresh,
}: Props) {
  const { kind } = modal;
  const ref = useRef<HTMLDialogElement>(null);
  const [name, setName] = useState(modal.name || ""),
    [created, setCreated] = useState(false);
  const [file, setFile] = useState<File>(),
    [source, setSource] = useState<"clash" | "wireguard">("clash");
  const [copyName, setCopyName] = useState("");
  const [secure, setSecure] = useState(false);
  const [remember, setRemember] = useState(false);
  const [tested, setTested] = useState<Probe>();
  const switching =
    kind === "import" && env?.state === "RUNNING" && env.network === "clash";
  const [link, setLink] = useState(""),
    [catalog, setCatalog] = useState<Subscription>(),
    [savedList, setSavedList] = useState<Subscription>(),
    [node, setNode] = useState(-1),
    [search, setSearch] = useState(""),
    [drag, setDrag] = useState(false);
  const [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const [desktop, setDesktop] = useState<Env>(),
    [secret, setSecret] = useState(""),
    [copied, setCopied] = useState(false);
  const [plan, setPlan] = useState<Plan>(),
    [confirmation, setConfirmation] = useState("");
  const [recovery, setRecovery] = useState<Env>(),
    [endpoint, setEndpoint] = useState(traceURL),
    [compare, setCompare] = useState(false);
  const [probe, setProbe] = useState<Probe>();
  const path = envPath(name);
  const reveal = kind === "desktop" && desktop;
  const request = {
    generation: env?.generation,
    fingerprint: env?.certificate_sha256,
  };
  const mayEdit = env?.state === "STOPPED" || env?.state === "UNCONFIGURED";
  const query = search.trim().toLowerCase();
  const choices =
    catalog?.nodes.filter((n) =>
      [n.name, n.type, protocolText[n.type]].some((value) =>
        value?.toLowerCase().includes(query),
      ),
    ) || [];
  const selected = choices.find((n) => n.index === node);
  const ready = source === "wireguard" ? !!file : !!selected;
  const canCreate =
    kind === "create" &&
    !created &&
    (source === "wireguard" ||
      (!link.trim() && !query && !catalog?.nodes.length) ||
      (catalog?.saved && !query && node === -1));
  function showList(list?: Subscription) {
    setCatalog(list);
    setTested(undefined);
    setRemember(false);
    setNode(-1);
    setLink("");
    setSearch("");

    setError("");
  }
  function readList(input: File | string) {
    if (busy) return;
    if (typeof input === "string" && !/^https:\/\//i.test(input.trim())) {
      setError("请输入以 https:// 开头的订阅地址。");
      return;
    }
    if (typeof input !== "string" && (!input.size || input.size > 4 << 20)) {
      setError("请选择 1 字节至 4 MiB 的订阅文件。");
      return;
    }
    setLink("");
    void attempt(async () =>
      showList(
        await api<Subscription>(
          "/subscriptions",
          "POST",
          typeof input === "string" ? { url: input.trim(), remember } : input,
        ),
      ),
    );
  }
  const close = () => {
    if (!busy) open();
  };
  const select = (file?: File) => {
    setDrag(false);
    setError("");
    setFile(undefined);
    if (!file) return;
    if (!/\.conf$/i.test(file.name) || !file.size || file.size > 65536) {
      setError("请选择 1 字节至 64 KiB 的 .conf 文件。");
      return;
    }
    setFile(file);
  };
  async function attempt(fn: () => Promise<void>) {
    setError("");
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      setError(
        e instanceof Failure &&
          kind === "create" &&
          !created &&
          e.problem.code === "STATE_CONFLICT"
          ? "环境名称已存在，请换一个名称。"
          : message(e),
      );
    } finally {
      setBusy(false);
    }
  }
  useEffect(() => {
    const el = ref.current!;
    el.showModal();
    if (kind === "desktop")
      void attempt(async () => {
        const verified = await api<Env>(path + "/desktop", "POST", request);
        if (!liveURL(verified)) throw Error("invalid URL");
        setDesktop(verified);
      });
    if (kind === "remove")
      void attempt(async () =>
        setPlan(await api<Plan>(path + "/remove-preview", "POST")),
      );
    if (kind === "recover")
      void attempt(async () =>
        setRecovery((await act(name, "preview")) as Env),
      );
    // The last saved list is reused so a route can be changed without the provider.
    if (kind === "create" || kind === "import")
      void attempt(async () => {
        const stored = await api<Subscription>("/subscriptions");
        setSecure(!!stored.protected_storage);
        if (stored.saved && stored.nodes.length) {
          setSavedList(stored);
          showList(stored);
        }
      });
    return () => el.close();
  }, []);
  useEffect(() => {
    if (!secret) return;
    const hide = () => {
      setSecret("");
      setCopied(false);
    };
    const id = setTimeout(hide, 30000);
    document.addEventListener("visibilitychange", hide);
    return () => {
      clearTimeout(id);
      document.removeEventListener("visibilitychange", hide);
    };
  }, [secret]);
  useEffect(() => {
    if (
      desktop &&
      (env?.state !== "RUNNING" ||
        env.generation !== desktop.generation ||
        env.certificate_sha256 !== desktop.certificate_sha256 ||
        env.url !== desktop.url)
    ) {
      setDesktop(undefined);
      setSecret("");
      setError("环境状态已变化，请关闭后重试。");
    }
  }, [env, desktop]);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    if ((kind === "import" || kind === "create") && !ready && !canCreate)
      return;
    void attempt(async () => {
      switch (kind) {
        case "clone":
          await api(path + "/clone", "POST", { name: copyName });
          success(copyName + " · 已复制设置，浏览器资料独立");
          break;
        case "create":
        case "import":
          if (kind === "create" && !created) {
            await api("/environments", "POST", { name });
            setCreated(true);
            refresh();
          }
          if (source === "wireguard" && file) {
            await api(path + "/network", "PUT", file);
            success(name + " · 线路已导入，可以启动");
          } else if (source === "clash" && catalog && selected) {
            if (switching) {
              if (
                !confirm(
                  "切换到 " +
                    selected.name +
                    " 需要重启 " +
                    name +
                    "，请先保存正在编辑的内容。确认继续？",
                )
              )
                return;
              await act(name, "switch", {
                catalog: catalog.id,
                choice: selected.index + 1,
                generation: env.generation,
              });
              success(name + " · 已重启并切换至 " + selected.name);
              break;
            }
            await api(path + "/clash", "PUT", {
              id: catalog.id,
              index: selected.index,
            });
            success(name + " · 已选择 " + selected.name + "，可以启动");
          } else {
            success(name + " · 已创建，可稍后导入线路");
          }
          break;
        case "recover":
          if (recovery?.recovery && recovery.recovery !== "NONE") {
            const x = (await act(name, "recover")) as Env;
            success(name + " · " + stateText[x.state]);
          }
          break;
        case "remove":
          if (confirmation !== name || !plan) return;
          await api(path, "DELETE", {
            confirm: name,
            plan: plan.plan,
            resume: plan.operation_id,
          });
          success(name + " 已删除");
          break;
        case "detail":
          setProbe(undefined);
          setProbe(
            (await act(name, "check", {
              endpoint,
              compare_host: compare,
            })) as Probe,
          );
          break;
        case "quit":
          await api("/quit", "POST");
          logout();
          break;
      }
    });
  };
  return (
    <dialog
      ref={ref}
      aria-labelledby="dialog-title"
      onCancel={(e) => {
        e.preventDefault();
        close();
      }}
      onClick={(e) => {
        if (e.target === ref.current) close();
      }}
    >
      <form onSubmit={submit}>
        <div className="modal-heading">
          <div className={"symbol " + (kind === "remove" ? "red" : "")}>
            {kind === "remove" ? (
              <Trash2 />
            ) : kind === "quit" ? (
              <LogOut />
            ) : kind === "import" ? (
              <FileKey2 />
            ) : kind === "desktop" ? (
              <Monitor />
            ) : (
              <Globe2 />
            )}
          </div>
          <h2 id="dialog-title">{switching ? "切换节点" : titles[kind]}</h2>
          <button
            type="button"
            className="icon"
            aria-label="关闭"
            onClick={close}
            disabled={busy}
          >
            <X />
          </button>
        </div>
        {modal.name && (
          <div className="subhead">
            <strong>{name}</strong>
            <span>{env && stateText[env.state]}</span>
          </div>
        )}
        {kind === "clone" && (
          <>
            <label className="field">
              新环境名称
              <input
                required
                value={copyName}
                onChange={(e) => setCopyName(e.target.value)}
                disabled={busy}
                autoComplete="off"
                placeholder="例如 work-copy"
                maxLength={32}
                pattern="[a-z][a-z0-9\-]{0,31}"
              />
            </label>
            <small>
              复制登录偏好
              {env?.network === "clash" ? "、当前 Clash 节点和 TUN 设置" : ""}
              。新环境使用全新的浏览器资料，账号、Cookie 和书签不会复制。
              {env?.network === "wireguard" &&
                "请为副本单独导入 WireGuard 客户端配置。"}
            </small>
          </>
        )}
        {(kind === "create" || kind === "import") && (
          <>
            {kind === "create" && (
              <label className="field">
                环境名称
                <input
                  autoFocus
                  required
                  disabled={created || busy}
                  placeholder="例如 work-a"
                  maxLength={32}
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  pattern="[a-z][a-z0-9\-]{0,31}"
                  title="以小写字母开头，仅使用小写字母、数字和连字符"
                />
                <small>
                  以小写字母开头，可使用数字和连字符，最多 32 个字符。
                </small>
              </label>
            )}
            {created && (
              <p className="notice">
                已创建空环境。可以重新选择文件，也可以稍后导入。
              </p>
            )}
            {kind === "import" && env?.state === "STOPPED" && (
              <p className="warning">
                成功导入后将替换原线路，浏览器资料保持不变。
              </p>
            )}
            {switching ? (
              <p className="notice">
                当前节点为 {env.node}。确认后重启此环境，浏览器资料保留。
              </p>
            ) : (
              <div className="tabs" role="tablist" aria-label="接入方式">
                {(
                  [
                    ["clash", "Clash 订阅", <Link2 key="c" />],
                    ["wireguard", "WireGuard", <FileKey2 key="w" />],
                  ] as const
                ).map(([value, label, icon]) => (
                  <button
                    type="button"
                    key={value}
                    role="tab"
                    aria-label={label}
                    aria-selected={source === value}
                    className={source === value ? "btn primary" : "btn"}
                    disabled={busy}
                    onClick={() => {
                      setSource(value);
                      setLink("");
                      setFile(undefined);
                      setError("");
                    }}
                  >
                    {icon}
                    {label}
                  </button>
                ))}
              </div>
            )}
            {source === "wireguard" ? (
              <>
                <label
                  className={"drop " + (drag ? "drag" : "")}
                  onDragOver={(e) => {
                    e.preventDefault();
                    setDrag(true);
                  }}
                  onDragLeave={() => setDrag(false)}
                  onDrop={(e) => {
                    e.preventDefault();
                    if (!busy) select(e.dataTransfer.files[0]);
                  }}
                >
                  <input
                    type="file"
                    accept=".conf"
                    disabled={busy}
                    aria-label="选择 WireGuard 文件"
                    onChange={(e) => {
                      select(e.currentTarget.files?.[0]);
                      e.currentTarget.value = "";
                    }}
                  />
                  {file ? (
                    <>
                      <FileKey2 />
                      <b>{file.name}</b>
                      <small>已选择 · 点击更换</small>
                    </>
                  ) : (
                    <>
                      <CloudUpload />
                      <strong>点击选择 WireGuard 文件，或拖放到这里</strong>
                      <small>.conf 文件 · 最大 64 KiB</small>
                    </>
                  )}
                </label>
                <p className="hint">
                  <ShieldCheck />
                  配置保存在本机受限目录。仅支持单对端 IPv4
                  全隧道，请使用独立的客户端密钥。
                </p>
              </>
            ) : (
              <>
                {!catalog ? (
                  <>
                    <label className="field">
                      订阅链接
                      <input
                        type="password"
                        autoComplete="new-password"
                        aria-label="订阅链接"
                        maxLength={8192}
                        placeholder="粘贴服务商的 HTTPS 订阅链接"
                        disabled={busy}
                        spellCheck={false}
                        value={link}
                        onChange={(e) => setLink(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter") {
                            e.preventDefault();
                            readList(link);
                          }
                        }}
                      />
                      <small>
                        默认仅读取一次，也可以导入 Clash 导出的 YAML 文件。
                      </small>
                    </label>
                    {secure && (
                      <label className="checkbox opt">
                        <input
                          type="checkbox"
                          checked={remember}
                          disabled={busy}
                          onChange={(e) => setRemember(e.target.checked)}
                        />
                        保存列表时用 Windows 加密保存链接，方便一键更新
                      </label>
                    )}
                    <div className="row">
                      <button
                        type="button"
                        className="btn light"
                        disabled={busy || !link.trim()}
                        onClick={() => readList(link)}
                      >
                        <RefreshCw />
                        读取节点
                      </button>
                      <label className="btn upload">
                        <CloudUpload />
                        导入 YAML
                        <input
                          type="file"
                          aria-label="选择 Clash YAML 文件"
                          accept=".yaml,.yml,.txt"
                          disabled={busy}
                          onChange={(e) => {
                            const f = e.currentTarget.files?.[0];
                            e.currentTarget.value = "";
                            if (f) readList(f);
                          }}
                        />
                      </label>
                    </div>
                    {savedList && (
                      <button
                        type="button"
                        className="btn"
                        disabled={busy}
                        onClick={() => showList(savedList)}
                      >
                        返回已保存的列表
                      </button>
                    )}
                  </>
                ) : (
                  <>
                    <div className="catalog">
                      <div className="subhead">
                        <strong>
                          {catalog.saved ? "本机节点" : "订阅预览"} ·{" "}
                          {catalog.nodes.length}
                        </strong>
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => showList()}
                        >
                          <RefreshCw />
                          更换订阅
                        </button>
                      </div>
                      {catalog.saved && catalog.refreshable && (
                        <button
                          className="btn light"
                          type="button"
                          disabled={busy}
                          onClick={() =>
                            void attempt(async () => {
                              const updated = await api<Subscription>(
                                "/subscriptions",
                                "POST",
                                { refresh: true, id: catalog.id },
                              );
                              showList(updated);
                            })
                          }
                        >
                          <RefreshCw />
                          更新订阅并预览
                        </button>
                      )}
                      <input
                        type="search"
                        aria-label="搜索节点"
                        placeholder="搜索节点名称或协议"
                        disabled={busy}
                        value={search}
                        onChange={(e) => {
                          setTested(undefined);
                          setSearch(e.target.value);
                          setNode(-1);
                        }}
                        onKeyDown={(e) => {
                          if (e.key === "Enter") {
                            e.preventDefault();
                            if (choices.length === 1) setNode(choices[0].index);
                          }
                        }}
                      />
                      <select
                        aria-label="线路节点"
                        value={node}
                        disabled={busy || !choices.length}
                        onChange={(e) => {
                          setNode(Number(e.target.value));
                          setTested(undefined);
                        }}
                      >
                        <option value={-1}>
                          {choices.length ? "请选择线路节点" : "没有匹配的节点"}
                        </option>
                        {choices.map((n) => (
                          <option key={n.index} value={n.index}>
                            {n.name} · {protocolText[n.type] || n.type}
                          </option>
                        ))}
                      </select>
                      <small role="status">
                        {query
                          ? "匹配 " + choices.length + " 个节点"
                          : "共 " + catalog.nodes.length + " 个可用节点"}
                        {catalog.skipped
                          ? "，" + catalog.skipped + " 个不支持的节点已跳过"
                          : ""}
                        。
                      </small>
                    </div>
                    {selected && (
                      <div className="test-node">
                        <button
                          className="btn light"
                          type="button"
                          disabled={busy}
                          onClick={() =>
                            void attempt(async () => {
                              setTested(undefined);
                              setTested(
                                await api<Probe>(
                                  "/subscriptions/probe",
                                  "POST",
                                  { id: catalog.id, index: selected.index },
                                ),
                              );
                            })
                          }
                        >
                          <Activity />
                          测试所选节点
                        </button>
                        <small>
                          使用临时容器访问 Cloudflare，检测可用性、出口和 HTTPS
                          用时。检测服务会看到该节点的出口 IP。
                        </small>
                        {tested && <ExitResult probe={tested} />}
                      </div>
                    )}
                    {catalog.saved ? (
                      <small>
                        节点列表已保存在本机。清除列表不会更改各环境已选的线路。
                        {catalog.refreshable && "清除时也会删除加密链接。"}
                      </small>
                    ) : (
                      <small>
                        直接导入只保存所选节点。保存列表将保留所有节点凭据
                        {catalog.refreshable ? "及订阅链接" : ""}，
                        {secure
                          ? "由 Windows 当前用户加密。"
                          : "以明文放在受限目录。"}
                      </small>
                    )}
                    <div className="row">
                      {catalog.saved ? (
                        <button
                          type="button"
                          className="btn"
                          disabled={busy}
                          onClick={() => {
                            if (
                              !window.confirm(
                                "清除本机节点列表？已导入环境的线路会保留。",
                              )
                            )
                              return;
                            void attempt(async () => {
                              await api("/subscriptions", "DELETE", {
                                id: catalog.id,
                              });
                              setSavedList(undefined);
                              showList();
                            });
                          }}
                        >
                          <Trash2 />
                          清除本机缓存
                        </button>
                      ) : (
                        <>
                          <button
                            type="button"
                            className="btn"
                            disabled={busy}
                            onClick={() => {
                              if (
                                savedList &&
                                !window.confirm(
                                  "用这份订阅替换本机节点列表？现有环境的线路保持不变。",
                                )
                              )
                                return;
                              void attempt(async () => {
                                const stored = await api<Subscription>(
                                  "/subscriptions",
                                  "PUT",
                                  {
                                    id: catalog.id,
                                    previous: savedList?.id || "",
                                  },
                                );
                                setCatalog(stored);
                                setSavedList(stored);
                              });
                            }}
                          >
                            <Check />
                            {savedList ? "替换本机列表" : "保存到本机"}
                          </button>
                          {savedList && (
                            <button
                              type="button"
                              className="btn"
                              disabled={busy}
                              onClick={() => showList(savedList)}
                            >
                              返回原列表
                            </button>
                          )}
                        </>
                      )}
                    </div>
                  </>
                )}
              </>
            )}
          </>
        )}
        {kind === "detail" && env && (
          <>
            <dl>
              <dt>{env.network === "clash" ? "Clash 线路" : "VPN 隧道"}</dt>
              <dd>
                {env.network === "clash" && env.node
                  ? env.node +
                    " · " +
                    (protocolText[env.protocol || ""] || env.protocol || "")
                  : env.tunnel === "healthy"
                    ? "已连接"
                    : env.tunnel === "unhealthy"
                      ? "异常"
                      : env.tunnel === "inactive"
                        ? "未连接"
                        : "待确认"}
              </dd>
              {env.network === "clash" && (
                <>
                  <dt>代理内核</dt>
                  <dd>
                    {env.tunnel === "healthy"
                      ? "已就绪"
                      : env.tunnel === "inactive"
                        ? "未启动"
                        : env.tunnel === "unhealthy"
                          ? "异常"
                          : "待确认"}
                  </dd>
                </>
              )}
              <dt>网络保护</dt>
              <dd>
                {env.guard === "verified"
                  ? "已验证"
                  : env.guard === "inactive"
                    ? "未启用"
                    : "待确认"}
              </dd>
              <dt>浏览器</dt>
              <dd>
                Chromium ·{" "}
                {env.browser === "ready"
                  ? "已就绪"
                  : env.browser === "inactive"
                    ? "未启动"
                    : "待确认"}
              </dd>
              <dt>最近检查</dt>
              <dd>{time(env.observed_at)}</dd>
              {env.stage && (
                <>
                  <dt>操作阶段</dt>
                  <dd>{stageText[env.stage] || env.stage}</dd>
                </>
              )}
            </dl>
            {env.network === "clash" && (
              <div className="probe">
                <label className="checkbox">
                  <input
                    type="checkbox"
                    disabled={busy || env.state !== "STOPPED"}
                    checked={!!env.tun}
                    aria-describedby="tun-hint"
                    onChange={(e) => {
                      const tun = e.currentTarget.checked;
                      void attempt(async () => {
                        await api(path + "/prefs", "PUT", { tun });
                        refresh();
                      });
                    }}
                  />
                  启用虚拟网卡（TUN）
                </label>
                <small id="tun-hint">
                  {env.tun
                    ? "通过虚拟网卡将本环境的 IPv4 流量交给 Clash。UDP 支持取决于节点。"
                    : "当前使用浏览器代理。开启后，未设置代理的应用也能通过 Clash 联网。"}
                  不改变本机和其他环境的网络设置。
                  {env.state === "STOPPED"
                    ? "更改将在下次启动时生效。"
                    : "请先停止环境再修改。"}
                </small>
              </div>
            )}
            {env.network === "wireguard" && (
              <small>WireGuard 已使用虚拟网卡（TUN），无需另行开启。</small>
            )}
            {env.state === "RUNNING" && (
              <Resources key={env.generation} env={env} />
            )}
            {env.state === "RUNNING" && env.certificate_sha256 && (
              <details>
                <summary>桌面证书 SHA-256 指纹</summary>
                <code>{env.certificate_sha256}</code>
              </details>
            )}
            {env.reason && (
              <p className="warning">{reasons[env.reason] || env.reason}</p>
            )}
            {env.state === "RUNNING" && (
              <div className="probe">
                <label className="field">
                  公网出口检测
                  <input
                    type="url"
                    required
                    value={endpoint}
                    onChange={(e) => {
                      setEndpoint(e.target.value);
                      setProbe(undefined);
                    }}
                    placeholder="https://check.example.org/ip"
                  />
                </label>
                <small>
                  默认用 Cloudflare 检测 IP 和地区，也可改用返回单个 IPv4 的
                  HTTPS 服务。仅点击后发送请求，服务会看到相应出口。
                </small>
                <label className="checkbox">
                  <input
                    type="checkbox"
                    checked={compare}
                    onChange={(e) => {
                      setCompare(e.target.checked);
                      setProbe(undefined);
                    }}
                  />
                  同时从本机请求该服务，对比出口
                </label>
                <button className="btn light" disabled={busy}>
                  <Activity />
                  检测出口
                </button>
                {probe && <ExitResult probe={probe} />}
              </div>
            )}
            <div className="probe">
              <label className="checkbox">
                <input
                  type="checkbox"
                  disabled={busy || !mayEdit}
                  checked={env.login === "on"}
                  onChange={(e) =>
                    void attempt(async () => {
                      await api(path + "/prefs", "PUT", {
                        login: e.target.checked ? "on" : "off",
                      });
                      refresh();
                    })
                  }
                />
                打开浏览器时要求登录
              </label>
              <small>
                关闭时，本机其他用户和程序也能进入桌面。开启后每次启动生成新口令，用户名
                netenv。
                {!mayEdit && " 环境运行时不能修改，请先停止。"}
              </small>
            </div>
            <div className="options">
              {(mayEdit || env.state === "RUNNING") && (
                <button
                  type="button"
                  className="btn"
                  disabled={busy}
                  onClick={() => open({ kind: "clone", name })}
                >
                  <Copy />
                  复制环境
                </button>
              )}
              {mayEdit && (
                <button
                  type="button"
                  className="btn"
                  onClick={() => open({ kind: "import", name })}
                >
                  <FileKey2 />
                  {env.state === "STOPPED" ? "更换线路" : "导入线路"}
                </button>
              )}
              {["FAILED", "BLOCKED", "UNKNOWN"].includes(env.state) && (
                <button
                  className="btn"
                  type="button"
                  onClick={() => open({ kind: "recover", name })}
                >
                  <RotateCcw />
                  预览恢复
                </button>
              )}
              {["FAILED", "BLOCKED", "RUNNING", "STARTING"].includes(
                env.state,
              ) && (
                <button
                  className="btn"
                  type="button"
                  disabled={busy}
                  onClick={() =>
                    void attempt(async () => {
                      await act(name, "stop");
                      success("已提交停止操作");
                    })
                  }
                >
                  <Square />
                  停止环境
                </button>
              )}
              {(mayEdit || env.state === "DELETING") && (
                <button
                  type="button"
                  className="btn danger"
                  onClick={() => open({ kind: "remove", name })}
                >
                  <Trash2 />
                  {env.state === "DELETING" ? "继续删除" : "删除环境"}
                </button>
              )}
            </div>
          </>
        )}
        {kind === "quit" && (
          <p>
            退出后将关闭本机面板服务。正在运行的环境会继续工作，重新双击
            NetEnv.cmd 即可管理。
          </p>
        )}
        {kind === "remove" && plan && (
          <>
            <p className="warning">
              {plan.operation_id
                ? "继续上次已确认的删除。"
                : "此操作无法撤销。"}
              将删除该环境的记录
              {(plan.delete_browser_data || plan.operation_id) &&
                "、浏览器资料卷"}
              {(plan.delete_imported_copy || plan.operation_id) &&
                "和受管 VPN 副本"}
              ，原始文件保留。
            </p>
            <label className="field">
              输入 {name} 确认删除
              <input
                value={confirmation}
                onChange={(e) => setConfirmation(e.target.value)}
                autoComplete="off"
                required
              />
            </label>
          </>
        )}
        {kind === "recover" && recovery?.recovery && (
          <p>{plans[recovery.recovery]}</p>
        )}
        {reveal && desktop.login !== "on" && (
          <>
            <p>已关闭登录认证，打开后可直接使用。请核对证书指纹。</p>
            <code>{desktop.certificate_sha256}</code>
            <small>
              如需每次输入口令，可在环境详情中勾选「打开浏览器时要求登录」，停止后重开生效。
            </small>
          </>
        )}
        {reveal && desktop.login === "on" && (
          <>
            <p>请先核对新标签页中的证书 SHA-256 指纹，再使用本轮口令登录。</p>
            <code>{desktop.certificate_sha256}</code>
            <dl>
              <dt>用户名</dt>
              <dd>netenv</dd>
              <dt>桌面口令</dt>
              <dd className="password">{secret || "••••••••"}</dd>
            </dl>
            <div className="row">
              <button
                type="button"
                className="btn"
                disabled={busy}
                onClick={() =>
                  void attempt(async () => {
                    setCopied(false);
                    setSecret(
                      secret
                        ? ""
                        : await api<string>(
                            path + "/password",
                            "POST",
                            request,
                          ),
                    );
                  })
                }
              >
                <Eye />
                {secret ? "隐藏口令" : "显示口令"}
              </button>
              {secret && (
                <button
                  type="button"
                  className="btn"
                  onClick={() =>
                    void attempt(async () => {
                      await navigator.clipboard.writeText(secret);
                      setCopied(true);
                    })
                  }
                >
                  {copied ? <Check /> : <Copy />}
                  {copied ? "已复制" : "复制口令"}
                </button>
              )}
            </div>
            <small>
              口令在 30 秒后或切换标签页时隐藏。已复制的口令仍会留在系统剪贴板。
            </small>
          </>
        )}
        {busy && (
          <div className="hint">
            <LoaderCircle className="spin" />
            正在处理，请稍候…
          </div>
        )}
        {error && (
          <div className="warning" role="alert">
            <CircleAlert />
            {error}
          </div>
        )}
        <footer>
          <button className="btn" type="button" disabled={busy} onClick={close}>
            {kind === "detail" ? "关闭" : "取消"}
          </button>
          {kind === "create" && (
            <button
              className="btn primary"
              disabled={busy || !name || (!ready && !canCreate)}
            >
              {created
                ? "重新导入"
                : ready
                  ? "创建并导入"
                  : catalog?.saved && source === "clash"
                    ? "创建空环境"
                    : "创建环境"}
              <ArrowRight />
            </button>
          )}
          {kind === "clone" && (
            <button
              className="btn primary"
              disabled={busy || !copyName || copyName === name}
            >
              确认复制
            </button>
          )}
          {kind === "import" && (
            <button className="btn primary" disabled={!ready || busy}>
              {switching ? "切换并重启" : "确认导入"}
            </button>
          )}
          {kind === "recover" &&
            recovery?.recovery &&
            recovery.recovery !== "NONE" && (
              <button className="btn primary" disabled={busy}>
                确认恢复
              </button>
            )}
          {kind === "remove" && (
            <button
              className="btn destructive"
              disabled={!plan || busy || confirmation !== name}
            >
              永久删除
            </button>
          )}
          {kind === "quit" && (
            <button className="btn primary" disabled={busy}>
              退出面板
            </button>
          )}
          {reveal && (
            <a
              className="btn primary"
              href={desktop.url}
              target="_blank"
              rel="noopener noreferrer"
            >
              打开浏览器
              <ExternalLink />
            </a>
          )}
        </footer>
      </form>
    </dialog>
  );
}
