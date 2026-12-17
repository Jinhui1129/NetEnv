export type Problem = { code: string; message: string; retryable: boolean };
export type Env = {
  name: string;
  state: string;
  tunnel: string;
  guard: string;
  browser: string;
  network?: "wireguard" | "clash" | "";
  node?: string;
  protocol?: string;
  observed_at: string;
  reason?: string;
  stage?: string;
  generation: number;
  certificate_sha256?: string;
  url?: string;
  recovery?: "NONE" | "ADOPT" | "CLEANUP";
  tun?: boolean;
  login?: "on" | "off" | "";
};
export type Runtime = {
  engine?: string;
  platform_host: string;
  version: string;
  images_ready?: boolean;
  guard_cached?: boolean;
  browser_cached?: boolean;
  vpn_cached?: boolean;
  mihomo_cached?: boolean;
  problem?: Problem;
};
export type Probe = {
  country?: string;
  host_country?: string;
  latency_ms?: number;
  observed_at: string;
  exit_ip: string | null;
  host_ip?: string | null;
  warning?: string;
};
export type Node = { index: number; name: string; type: string };
export type Subscription = {
  protected_storage?: boolean;
  refreshable?: boolean;
  id: string;
  nodes: Node[];
  saved: boolean;
  skipped?: number;
};
export const protocolText: Record<string, string> = {
  ss: "Shadowsocks",
  vmess: "VMess",
  vless: "VLESS",
  trojan: "Trojan",
  hysteria2: "Hysteria2",
  tuic: "TUIC",
  anytls: "AnyTLS",
  http: "HTTP",
  socks5: "SOCKS5",
  wireguard: "WireGuard",
};
export type Job = {
  id: string;
  name?: string;
  action: string;
  progress?: string;
  done: boolean;
  error?: Problem;
  data?: unknown;
};
export const sessionKey = "netenv-session";
let session = sessionStorage.getItem(sessionKey) || "";

export async function authorize() {
  const ticket = location.hash.slice(1);
  if (!ticket) return !!session;
  history.replaceState(null, "", "/");
  const response = await fetch("/api/v1/session", {
    method: "POST",
    headers: { "X-NetEnv-Ticket": ticket },
  });
  if (!response.ok) return false;
  session = (await response.json()).data.session;
  sessionStorage.setItem(sessionKey, session);
  return true;
}
export function forget() {
  session = "";
  sessionStorage.removeItem(sessionKey);
}

export class Failure extends Error {
  constructor(public problem: Problem) {
    super(problem.message);
  }
}
export function message(err: unknown) {
  if (err instanceof Failure) return err.message;
  return "面板连接中断，请刷新页面或重新启动 NetEnv。";
}
export async function api<T>(
  path: string,
  method = "GET",
  body?: object,
): Promise<T> {
  const headers: Record<string, string> = { "X-NetEnv-Session": session };
  let content: BodyInit | undefined;
  if (body instanceof File) {
    headers["Content-Type"] = "application/octet-stream";
    content = body;
  } else if (body) {
    headers["Content-Type"] = "application/json";
    content = JSON.stringify(body);
  }
  if (path.endsWith("/actions"))
    headers["Idempotency-Key"] = crypto.randomUUID();
  const r = await fetch("/api/v1" + path, {
    method,
    headers,
    body: content,
    cache: "no-store",
    redirect: "error",
  });
  if (r.status === 401) {
    forget();
    window.dispatchEvent(new Event("signedout"));
    throw Error("session expired");
  }
  if (path.endsWith("/password") && r.ok) return (await r.text()) as T;
  const result = await r.json();
  if (!result.ok) throw new Failure(result.error);
  return result.data as T;
}
export const stateText: Record<string, string> = {
  UNCONFIGURED: "待配置",
  STOPPED: "已停止",
  STARTING: "启动中",
  RUNNING: "运行中",
  BLOCKED: "网络受阻",
  STOPPING: "停止中",
  FAILED: "需要处理",
  DELETING: "删除中",
  UNKNOWN: "状态未知",
};
export const reasons: Record<string, string> = {
  RECOVERY_REQUIRED: "上次操作意外中断，请先预览恢复。",
  CLEANUP_INCOMPLETE: "部分资源尚未回收，请预览恢复。",
  ENGINE_UNAVAILABLE: "Docker 未连接，环境可能仍在运行。",
  OWNER_MISMATCH: "资源归属不匹配，请核对原 Docker 和数据目录。",
  GUARD_MISSING: "请在运行检查中点击准备镜像。",
  IMAGE_PULL_FAILED: "镜像下载失败，请检查 Docker Hub 连接和磁盘空间。",
  GUARD_EXITED: "网络保护容器已退出，请预览恢复。",
  VPN_EXITED: "VPN 已退出，请预览恢复。",
  POLICY_UNVERIFIED: "未能确认网络保护，请停止并检查。",
  VPN_UNHEALTHY: "隧道暂不可用，正在等待重新连接。",
  VPN_TIMEOUT: "VPN 连接超时，请核对对端和配置。",
  VPN_FAILED: "VPN 启动失败，请检查配置和服务商。",
  CLASH_NODE: "所选节点不可用，请重新选择线路。",
  CLASH_RESOLVE:
    "节点域名被本机 DNS 返回了假地址（TUN / Fake-IP 模式）。已尝试加密 DNS 仍失败，请确认外网可达后重试。",
  SUBSCRIPTION_FETCH: "订阅读取失败，请检查链接和网络，或改用 YAML 文件导入。",
  SUBSCRIPTION_TLS: "订阅证书校验未通过。请从 Clash 导出 YAML 后导入。",
  SUBSCRIPTION_FORMAT: "订阅里没有可用节点，请确认是 Clash / Mihomo 订阅。",
  SUBSCRIPTION_URL: "请输入服务商提供的公网 HTTPS 订阅地址。",
  BROWSER_TIMEOUT: "浏览器启动超时。",
  APP_NOT_READY: "浏览器尚未就绪，请核对资料卷和镜像。",
  CANCELLED: "已取消启动，配置和资料仍保留。",
  PROFILE_MISSING: "资料卷丢失，请检查 Docker 数据盘。",
};
export const stageText: Record<string, string> = {
  IMAGES: "准备镜像",
  GUARD: "检查网络保护",
  VPN: "启动网络线路",
  BROWSER: "验证浏览器",
  CANCELLING: "取消启动",
  CLEANUP: "回收运行资源",
};
export function time(raw?: string) {
  return raw
    ? new Date(raw).toLocaleTimeString("zh-CN", { hour12: false })
    : "—";
}
export function liveURL(x: Env) {
  return (
    x.state === "RUNNING" &&
    /^https:\/\/127\.0\.0\.1:\d{1,5}\/$/.test(x.url || "") &&
    /^[a-f0-9]{64}$/.test(x.certificate_sha256 || "")
  );
}
export const envPath = (name: string) =>
  "/environments/" + encodeURIComponent(name);
