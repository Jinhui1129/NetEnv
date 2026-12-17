# NetEnv 技术设计与测试方案

| 项目 | 说明 |
| --- | --- |
| 设计基线 | 2026-12-16 · 0.3.0-alpha.1，保留长期设计目标 |
| 需求来源 | [产品需求文档](PRD.md) 中的 FR-01 至 FR-12 |
| 运行目标 | 单用户本机，Windows 11 + Docker Desktop 或 Linux + Docker Engine，首批 x86-64 |
| 核心选择 | Go CLI、Docker Engine API、SQLite、Gluetun / Mihomo、Chromium |

本文是实现约定。命令、字段、状态和测试均为拟定设计。上游文档能确认组件的单项能力，组合后的兼容性、断线保护和性能必须通过文末的实测才能对外承诺。

开发时优先阅读[网络与凭据](#network)、[生命周期](#lifecycle)和[命令接口](#interfaces)。评审发布条件时可直接查看[验证用例](#tests)。

## 1. 架构决策

| 问题 | v0.1 选择 | 代价与边界 |
| --- | --- | --- |
| 在哪里运行控制程序 | Go 单文件 CLI，按需连接本机 Docker，管理命令共用一个服务层 | 无常驻宿主机服务，状态按查询刷新，保护策略必须能脱离 CLI 独立工作 |
| 环境如何隔离 | 每个环境一张专用 bridge 网络、一个网络命名空间和一个浏览器数据卷 | 仅覆盖容器内应用。Windows 上需要 Linux 容器后端 |
| 谁建立隧道 | 默认复用 Gluetun 的自定义 WireGuard 支持和内置防火墙；Clash 订阅线路改由 Mihomo 承担 | 两种内核各只接受一个受支持子集，升级镜像要复测 |
| 谁持有网络 | 每个环境用小型 guard 容器持有网络、发布端口并维护独立的出站限制 | 比双容器示例多一个组件，换取 VPN 进程故障时仍能保留网络限制。此方案优先做原型验证 |
| 如何使用浏览器 | 固定 LinuxServer Chromium 模板，本地 HTTPS 访问，按环境选择是否认证 | 需要处理证书和容器内桌面的权限。不能直接启动任意宿主机程序 |
| 如何保存状态 | SQLite 记录期望状态、资源身份和操作记录，Docker 实时信息决定当前状态 | 数据库和 Docker 无跨系统事务，必须处理部分成功 |

### 1.1 单个环境的结构

```mermaid
flowchart TB
    CLI["本机 NetEnv CLI"] --> DB[("SQLite")]
    CLI --> Engine["本机 Docker Engine"]
    Host["本机普通应用"] --> Default["原有系统网络"]
    Viewer["本机浏览器窗口"] --> Port["127.0.0.1 上的独立 HTTPS 端口"]
    subgraph EnvA["环境 A · 独立网络命名空间"]
        Guard["guard · 网络与规则"]
        Browser["Chromium · 应用"]
        VPN["Gluetun · WireGuard 与 DNS"]
        Browser -->|业务流量| Tunnel["tun0"]
        Browser -->|域名解析| VPN
        VPN --> Tunnel
        Guard -.->|约束出站| Tunnel
    end
    Engine -.->|创建和查询| Guard
    Port -->|映射至 3001| Browser
    Browser --> Profile[("A 的浏览器资料卷")]
    Tunnel -->|加密封装| Bridge["A 的 bridge 网络"]
    Bridge --> Default
    Default --> Peer["A 的 VPN 对端"]
    Peer --> Site["目标站点"]
```

环境 B 复制以上容器、卷和网络，使用另一组标识与端口。两个环境的加密外层流量仍通过宿主机的物理连接离开。宿主机看得见 VPN 对端，目标站点通常看到 VPN 出口。宿主机若已使用代理或 VPN，NetEnv 保留其原有行为。

### 1.2 组件职责与权限

| 组件 | Docker 配置与权限 | 禁止事项 |
| --- | --- | --- |
| CLI | Go SDK 协商 Engine API 版本，只接受本机 Unix socket 或 Windows 命名管道 | 拒绝远程 Docker 上下文、无认证 TCP 和任意 Docker 请求透传 |
| guard | 连接唯一专用 bridge，持有网络命名空间。以最小权限配置网络规则，仅额外授予所需的 `NET_ADMIN` | 不读 VPN 私钥，不挂载浏览器资料，不提供网络管理端口 |
| vpn | `NetworkMode=container:<guard-id>`，需要 `NET_ADMIN` 与 `/dev/net/tun`。只读挂载本环境的配置 | 不挂 Docker socket、不发布端口、不直接挂第二张网卡 |
| browser | 同样加入 guard 的网络命名空间，使用独立的 `/config` 卷和本次认证文件。共享内存上限初值 1 GiB | 无 `NET_ADMIN`、`NET_RAW`、TUN、VPN 私钥、宿主机目录或 Docker socket。只允许指定的只读输入文件 |

所有容器禁用特权模式、host 网络、host PID 和自动重启，保留默认 seccomp 约束。若镜像需要放宽策略才能启动，记录失败并复核模板。guard 与 vpn 必须互相信任，两者均能修改共享命名空间内的网络规则。该边界不防御恶意 Docker 管理员、被替换的特权镜像或宿主机内核失陷。

Docker 控制权限可以影响宿主机文件与其他容器，权限检查和连接处理遵循 [Docker Engine 安全说明](https://docs.docker.com/engine/security/)与 [API 版本协商机制](https://docs.docker.com/reference/api/engine/)。

### 1.3 建议的代码划分

```text
cmd/netenv/            CLI 入口、文本与 JSON 输出
cmd/netenv-guard/      容器入口、规则安装和本地自检
internal/environment/  生命周期、锁、操作恢复
internal/engine/       本机 Docker SDK 封装、资源归属检查
internal/network/      WireGuard 解析、网络策略和探测
internal/templates/    受信任的 Chromium 模板与权限声明
internal/store/        SQLite 迁移、数据目录、凭据文件
internal/diagnostics/  脱敏报告、错误映射
tests/integration/     受控对端、故障和流量验证
```

控制层只调用环境服务。后续 Web、REST 和 SDK 复用相同的验证、锁和状态机。首版不需要在本机额外监听管理 API 端口。

## 2. 运行条件与资源创建

### 2.1 预检

1. 解析当前本地 Docker 上下文，记录 Engine 身份。拒绝远程端点、Windows 容器模式和不在已测矩阵中的网络模式。首版以 Engine **28.0.0 及以上**为最低设计基线。旧版本的同一二层网络访问限制见 [Docker 端口发布说明](https://docs.docker.com/engine/network/port-publishing/)。
2. 检查架构、镜像清单、数据目录权限、可用空间及 Docker 文件共享。Windows 宿主路径通过 [Docker Desktop 绑定挂载机制](https://docs.docker.com/engine/storage/bind-mounts/)交给 Linux 虚拟机，不能假定宿主路径在虚拟机中原样可见。
3. 静态检查完成后，在临时专用网络中验证 TUN、网络命名空间共享、所需 nf_tables 能力、只读文件挂载和仅绑定回环地址的端口。镜像未缓存时先展示来源和下载提示。临时资源同样记录所有权并在结束后回收。
4. 检查失败时输出具体阻断项。禁止自动开启系统功能、关闭宿主防火墙、开启特权模式或修改宿主路由、DNS、代理。Docker 正常创建的虚拟网桥和端口转发规则属于受管资源。

### 2.2 Docker 资源约定

每次安装生成随机 `installation_id`，每个环境生成不可变的 `env_id`。显示名允许 `^[a-z][a-z0-9-]{0,31}$`，不可用作文件路径。资源名称由安装、环境和代次标识派生，重名时先检查身份，禁止接管同名资源。

| 资源 | 生命周期 | 配置 |
| --- | --- | --- |
| 专用网络 | 启动创建，停止移除 | 用户自定义 bridge，IPv4，有 NAT 出站，关闭此网络的 IPv6。不使用 `internal` 网络，以便连接 VPN 对端 |
| guard / vpn / browser | 每次启动创建一代，停止逆序移除 | 容器标签标明安装、环境、角色、代次和操作 ID。引用真实容器 ID |
| 浏览器资料卷 | 首次启动创建，永久删除时移除 | 每环境一个命名卷，只挂到 browser 的 `/config`。重启不得用空卷覆盖遗失的旧卷 |
| WireGuard 配置副本 | 导入时生成，替换或删除时移除 | 应用私有目录，单文件只读挂载至 vpn 的 `/gluetun/wireguard/wg0.conf` |
| 浏览器认证文件 | 每次启动轮换，停止即清理 | 单独的随机口令文件，只读挂载至 browser，禁止把整个凭据目录挂进去 |

发布端口配置只写在 guard 上。由 Engine 在 `127.0.0.1` 分配空闲端口并映射到共享网络中的 `3001/tcp`。创建后通过 Inspect 读取实际端口，发现空地址、通配地址、额外发布端口或无法核对端口归属时停止启动。浏览器与 vpn 不再传递端口发布、独立 DNS、主机名或额外网络参数。

以下为 Engine 创建请求的关键字段摘录，并非独立可运行的 Compose 文件。

```json
{
  "ExposedPorts": { "3001/tcp": {} },
  "HostConfig": {
    "NetworkMode": "netenv-<installation>-<env>-<generation>",
    "PortBindings": {
      "3001/tcp": [{ "HostIp": "127.0.0.1", "HostPort": "" }]
    },
    "CapAdd": ["NET_ADMIN"],
    "RestartPolicy": { "Name": "no" },
    "Privileged": false
  }
}
```

在 [Compose 原型](https://docs.docker.com/compose/how-tos/networking/)中，vpn 和 browser 均可用 `network_mode: "service:guard"` 表达同一关系。生产实现统一通过 Engine API 管理，避免两套工具竞争同一资源。[Docker 网络说明](https://docs.docker.com/engine/network/)列出了共享网络模式下不可用的选项和内嵌 DNS 行为。

<a id="network"></a>

## 3. 网络与凭据

### 3.1 配置导入协议

只读取本机普通文件，大小上限 64 KiB。拒绝符号链接、设备文件、Windows 重解析点和网络路径。读取一次后在内存中校验，按白名单序列化成新的 INI 文件。禁止把用户输入传给 shell、`wg-quick` 或任意脚本解释器。

| 区段 | 字段 | v0.1 校验 |
| --- | --- | --- |
| 单个 `[Interface]` | `PrivateKey`、`Address` | 必填。标准 Base64 密钥解码为 32 字节，单个带前缀的 IPv4 接口地址 |
| 单个 `[Peer]` | `PublicKey`、`Endpoint`、`AllowedIPs` | 必填。公钥同样校验长度，端点为公网 IPv4 与 1–65535 的 UDP 端口，路由仅接受 `0.0.0.0/0` |
| 同一 `[Peer]` | `PresharedKey`、`PersistentKeepalive` | 可选。密钥长度同上，保活间隔为 0–65535 的整秒。模板必须验证对应设置实际生效 |
| 其他 | 重复字段、多对端、`DNS`、IPv6、脚本、路由表指令及未知字段 | 报错并给出行号、字段名和支持范围。禁止静默丢弃或改写用户的网络意图 |

用本机密钥派生客户端公钥并计算指纹，检测同一安装中并行复用客户端身份的情况。相同客户端与对端组合不能同时启动，避免对端把会话切换到另一环境。导入只验证格式，连通性由启动阶段验证。

**私钥只保存在受限目录中。** Linux 私有目录权限为 `0700`，文件为 `0600`。Windows 设置仅当前用户及必要系统主体可访问的 ACL，验证 Docker Desktop 实际可读且挂载只读。私钥副本为受权限控制的明文文件，WireGuard 配置未做额外的磁盘加密。禁止写入数据库、环境变量、命令参数、镜像层、仓库或诊断包。删除副本不保证擦除备份或底层介质上的历史数据。

导入新版本时先写新文件并校验权限，原子重命名后在事务中切换 `config_ref`，最后清理旧版本。任一步骤失败均保留当前有效引用。启动恢复时只清理已确认归属、无引用且没有活跃操作的旧文件。

### 3.2 隧道与断线保护

模板采用 Gluetun 的[自定义服务商](https://github.com/qdm12/gluetun-wiki/blob/main/setup/providers/custom.md)和 [WireGuard 文件挂载](https://github.com/qdm12/gluetun-wiki/blob/main/setup/options/wireguard.md)方式。以下设置不含凭据。发布时固定经过测试的镜像摘要及对应选项，任何选项失效或变更都需重新验证。

```text
VPN_SERVICE_PROVIDER=custom
VPN_TYPE=wireguard
VPN_INTERFACE=tun0
FIREWALL=on
FIREWALL_INPUT_PORTS=3001
DNS_UPSTREAM_RESOLVER_TYPE=dot
DNS_UPSTREAM_IPV6=off
PUBLICIP_ENABLED=false
VERSION_INFORMATION=off
HTTP_CONTROL_SERVER_ADDRESS=127.0.0.1:8000
```

不开放 VPN 侧入站端口，不允许局域网出站例外，不开启 VPN 端口转发。即使关闭[出口查询和版本检查](https://github.com/qdm12/gluetun-wiki/blob/main/setup/options/others.md)，内置[健康检查](https://github.com/qdm12/gluetun-wiki/blob/main/setup/options/healthcheck.md)和 [DNS](https://github.com/qdm12/gluetun-wiki/blob/main/setup/options/dns.md) 仍可能访问上游服务，应在启动说明中列明实际目标。

**网络规则先于应用生效。** guard 先于 vpn 和 browser 启动，在自己的网络命名空间中用独立的 nftables 表原子安装规则。规则生效后才允许创建下一组件。退出、重连、健康检查失败时不执行清空规则的操作。正常停止时先确认浏览器和探测进程已退出，最后销毁命名空间。规则不得写入宿主机。原型需结合 [Gluetun 防火墙行为](https://github.com/qdm12/gluetun-wiki/blob/main/faq/firewall.md)和 [Netfilter 钩子优先级](https://wiki.nftables.org/wiki-nftables/index.php/Netfilter_hooks)验证两套规则的先后顺序。

| 流量 | 预期处理 |
| --- | --- |
| 默认物理出口上的 WireGuard 外层 UDP | 仅放行已校验的单一对端 IP 和端口，并限制为 VPN 所需的套接字身份。固定模板需验证内核或用户态实现的身份匹配 |
| 浏览器、DNS 和健康检查的外部请求 | 仅可从 `tun0` 发出。阻断目的地址为宿主机、其他环境、本地网段、链路本地与元数据地址的业务连接 |
| 本机浏览器访问桌面 | 只允许经本机映射进入的 TCP 3001 和该连接对应的回包。不得以“所有已建立连接”为由放行隧道切换后的旧业务流 |
| 回环通信 | 允许应用必需的本地服务。阻断外部接口访问 DNS、健康检查、VPN 控制接口和未使用的桌面端口 |
| 其他出站、转发和外部 IPv6 | 默认丢弃。启动时验证无 IPv6 默认出口，不能只关闭 AAAA 查询 |

策略判定顺序需先处理本机管理连接及隧道封装的严格例外，再处理保留地址、隧道流量和默认拒绝。对端在宿主机所在网段、隧道网段冲突、无法识别接口或无法验证规则时，拒绝打开浏览器。即使长期连接已经建立，也需在丢包和接口消失两种情况下逐包验证不会改走直连。

**重连可能改变规则。** vpn 具有 `NET_ADMIN`，可能在重连时重写共享命名空间的规则。需验证其不会覆盖 guard 的独立表，且应用不能借用对端 UDP 例外。能力不足、规则冲突或曾出现直连即暂停该平台发布，不能靠 CLI 轮询补救。若原型失败，下一候选为独立网关命名空间与无直接外网出口的应用网络，需单独评审。

### 3.3 DNS 路径与浏览器入口

[LinuxServer Chromium 镜像说明](https://docs.linuxserver.io/images/docker-chromium/)指出，默认桌面没有认证，且可能提供高权限终端。模板必须显式限制入口并检查实际行为。

- **DNS**。应用解析器必须只指向共享命名空间中的 Gluetun 本地解析服务，预期为 `127.0.0.1:53`，上游 DNS over TLS 经隧道发送。启动时读取应用实际的 `/etc/resolv.conf` 并发起测试查询。若共享模式下未继承预期文件，模板需使用受控的只读解析配置并复测。不能给共享网络的应用追加 `--dns`。
- **绕行检查**。自定义 bridge 可能提供 Docker 内嵌解析器 `127.0.0.11`，它可能把查询交给宿主机配置的 DNS。guard 应在 Docker 的目标地址转换之前阻断对此地址的访问。浏览器自身使用的加密 DNS 也必须受出站策略约束。用唯一测试域名检验实际路径。
- **桌面访问**。启用登录时模板指定 `CUSTOM_USER` 和 `FILE__PASSWORD`，每代生成至少 128 位随机口令。启动时确认未认证访问被拒绝。只发布 HTTPS 3001，不发布 HTTP 3000、健康检查和控制接口。通过专用数据卷保留书签，与登录口令的生命周期分离。
- **证书与口令**。`open` 验证端口归属并显示由受管容器内读取的证书 SHA-256 指纹。首次使用时提示核对自签名证书，指纹不符即终止。**桌面登录认证默认关闭**：入口仍只绑定 `127.0.0.1`，且每个环境独立记录 `prefs.login`。关闭时不挂载口令文件、不生成口令，`desktop()` 以匿名请求返回 200 作为就绪判据；开启时保持原有的 401/200 双检，并按代次轮换一次性口令。仅在用户明确请求且有交互终端时短暂显示桌面口令，禁止通过 URL、JSON、重定向输出或日志传递。运行中不允许切换该开关，避免实际入口与记录不一致。
- **默认搜索引擎**。Chromium 新资料会选中预置搜索引擎列表中的第一项，Debian 打包版把 DuckDuckGo 放在首位，因此早期版本打开即 DuckDuckGo。现在由托管策略文件固定：数据目录中的 `browser-policy.json` 以只读方式挂到 `/etc/chromium/policies/managed/netenv.json`，设置 `DefaultSearchProvider*` 为 Google。策略在每次启动时读取，所以已存在的资料同样生效；文件不含凭据和环境信息。实际桌面入口是有权限的本地服务，应禁用不需要的共享、文件传输和终端功能，逐项验证镜像支持情况。
- **跨环境**。不共享 PID、卷、凭据或 bridge。独立 bridge 不能单独保证所有已发布端口不可达，故须同时验证回环绑定、网关入站限制、认证与跨网访问。共享命名空间内的服务均可触达回环接口，VPN 控制端应配置拒绝未授权操作的认证策略并实测。

### 3.4 Clash 订阅线路

订阅线路与 WireGuard 共用同一套 guard、浏览器模板和环境生命周期，只有 vpn 容器与出口探测不同。

| 环节 | 实现 |
| --- | --- |
| 获取 | 只接受公网 HTTPS，可自定义端口，禁止重定向到其他主机。解析结果必须全部是公网 IPv4，连接时固定该地址并保持 TLS 校验与原始 Host。也接受本机 YAML 或 Base64 节点列表文件，大小上限 4 MiB |
| 解析 | 只取 `proxies` 中受支持的出站类型与字段。服务商的 `rules`、`dns`、`proxy-providers`、`listeners`、脚本和插件不会执行。不支持的节点计入 `skipped` |
| 保存 | 选中的单个节点以独立 JSON 写入该环境的配置槽，身份为节点内容摘要加环境 ID，因此两个环境可以用同一订阅的不同节点。可选将节点列表另存为一份本机缓存，附带一个本地生成的随机 ID；Windows 使用当前用户 DPAPI 加密节点与列表，只有用户选择记住地址并保存列表才保留加密 URL。Linux 禁止保存链接，凭据使用权限受限的文件 |
| 启动 | 创建 `mihomo` 容器加入 guard 命名空间，使用 `127.0.0.1:17890` 的只监听回环的混合端口。配置通过 exec 写入容器内 tmpfs，不进入命令行、环境变量或镜像层。就绪判据为守护进程内访问该端口的 HTTP 响应 |
| 浏览器 | 追加 `--proxy-server=http://127.0.0.1:17890`、`--disable-quic` 与禁用非代理 UDP，使浏览器流量必须经过所选节点 |
| 探测 | 出口检测在浏览器命名空间内以同一代理执行，由所选节点解析目标域名，不使用宿主机 DNS |

**环境内 TUN（0.3.0-alpha.2）**。上表描述默认的浏览器代理。启用 `prefs.tun` 后，guard 在独立网络命名空间中创建持久设备 `tun0`，归 UID 65532 使用，策略路由表 17890 接收应用流量。Mihomo 使用 gVisor 栈、禁用自动改路由，仍以 UID 65532 丢弃全部能力运行。guard 与 Mihomo 映射 `/dev/net/tun`，浏览器无此设备。节点连接和桌面回包通过主路由表，eth0 的输出仍由 nftables 限制为固定上游和已建立的桌面回复。

应用解析器只指向 `127.0.0.1`。Mihomo 用 `198.18.0.0/16` 合成地址并在转发时还原目标域名。禁用 HTTP 监听和 Chromium 显式代理参数。健康检查核对设备载波、不同 UID 的路由和本地 DNS。出口检测在浏览器容器内禁用显式代理，随应用路由进入 TUN。导入时的独立节点测速仍使用临时 HTTP 代理。此设置与宿主机 TUN 独立。参考 [Mihomo TUN](https://wiki.metacubex.one/config/inbound/tun/) 和 [DNS 配置](https://wiki.metacubex.one/config/dns/)。

**本机 TUN / Fake-IP 兼容。** 这类本机客户端会把所有 DNS 回答替换成 `198.18.x.x`，容器内的解析也会被劫持。三条路径共同保证不会把假地址交给代理内核：

1. 解析。`ResolvePublic` 先看系统解析结果，只要不是可用的公网 IPv4 就丢弃，改用加密 DNS（AliDNS / Cloudflare DoH，仍校验证书）重新求值。两条路径都失败时返回 `ErrResolve`，明确说明是假地址而不是笼统的解析失败。
2. 配置。节点 `server` 固定为校验过的地址，域名节点额外写入 `hosts` 条目；TLS 身份（SNI、WS/Host）仍取服务商发布的域名，不取向数值地址。
3. 命名空间。启动阶段把共享命名空间的 `/etc/resolv.conf` 固定为回环（guard 脚本同样写入），使代理内核和浏览器都不能从宿主机 DNS 拿到假地址；浏览器域名交给代理在节点侧解析。

**与 WireGuard 的差异。** Gluetun 在命名空间内接管 `tun0` 和 DNS，Mihomo 只提供应用层代理，因此浏览器级旁路必须靠启动参数关闭 QUIC 与 WebRTC 的非代理 UDP。若节点类型为 UDP（Hysteria2、TUIC），guard 报文类型相应改为 `udp`。该方案的断线保护边界依赖 guard 规则是否允许物理出口直连，实测前不应视为等同 WireGuard 的强保护。

<a id="lifecycle"></a>

## 4. 生命周期与数据一致性

### 4.1 状态机

```mermaid
stateDiagram-v2
    [*] --> UNCONFIGURED
    UNCONFIGURED --> STOPPED: 导入成功
    STOPPED --> STARTING: 启动
    STARTING --> RUNNING: 全部检查通过
    STARTING --> FAILED: 超时或安全检查失败
    STARTING --> STOPPING: 请求取消
    RUNNING --> BLOCKED: 隧道不健康且保护有效
    BLOCKED --> RUNNING: 原代次全部复检通过
    RUNNING --> FAILED: 保护或应用异常
    BLOCKED --> FAILED: 网关退出或保护异常
    RUNNING --> STOPPING: 停止
    BLOCKED --> STOPPING: 停止
    FAILED --> STOPPING: 清理
    STOPPING --> STOPPED: 释放完成
    STOPPING --> FAILED: 清理失败
    UNCONFIGURED --> DELETING: 已确认
    STOPPED --> DELETING: 已确认
    DELETING --> [*]: 删除完成
```

`UNKNOWN` 是无法实时验证 Docker 时的查询结果，覆盖展示而不改写持久状态。失败清理后若无有效配置，回到 `UNCONFIGURED`。删除失败保留 `DELETING`、失败步骤和资源引用供同一操作重试。

### 4.2 启动、运行、停止

1. **准备**。锁定环境，读取配置版本、Engine 身份和模板版本。已有健康实例则直接返回。若存在残留，先进入恢复流程。在短事务中登记操作和新代次，拉取并核对固定镜像摘要。下载阶段与启动阶段独立计时。
2. **创建网络**。建立或核实资料卷，创建网络和 guard。等候规则检查、端口归属及 IPv6 检查通过。保留每一步的资源 ID。保护未就绪时不得启动 VPN 或应用。
3. **建立 VPN**。创建 vpn，检查 Docker 健康状态、接口、有效路由、DNS 查询和保护规则。连续两次通过，间隔 2 秒。镜像准备好之后的启动总超时为 90 秒，超时进入失败清理。IP 查询服务不参与此门槛。
4. **启动浏览器**。按登录偏好决定是否创建认证文件，再启动 browser。核对网络命名空间、实际解析配置、认证和 HTTPS 可用性。再次校验保护策略及同一代次的三份容器身份，提交 `RUNNING`。应用入口只在全部验证通过后返回。
5. **运行**。Docker 健康检查负责提供观测，guard 检查表与接口，Gluetun 负责隧道重连。状态查询综合实时结果。保护仍有效而 VPN 暂不可用时为 `BLOCKED`，拒绝新开窗口。规则异常时 guard 按预置拒绝策略封闭数据出口，命令发现异常时停应用并标记 `FAILED`。这类事后动作不能替代持续生效的出站限制。
6. **停止**。记录期望停止和取消标记，先要求浏览器正常退出，等待最多 20 秒以写回资料。确认其已退出后依次移除 browser、vpn、guard、网络与临时认证文件。任一步无法确认时保留后续保护资源并记录原因。启动失败按相同逆序回收，保留资料卷和有效配置。
7. **永久删除**。只能对已停止或待配置的环境发起删除。预览生成校验值，绑定安装、Engine、环境 ID、版本与受管资源清单。提交时在锁内重新计算并核对名称、校验值、引用关系及归属。删除受管卷、密钥副本与残余文件，最后移除数据库记录。删除中断保留进度，重试时只使用原操作记录中尚未完成的资源列表。禁止用旧确认删除同名新环境。

### 4.3 数据模型

每个本机用户有独立数据根目录。Windows 采用 `%LOCALAPPDATA%\NetEnv`，Linux 采用 `$XDG_DATA_HOME/netenv`，未设置时使用 `~/.local/share/netenv`。路径均通过系统 API 解析。数据库开启外键，迁移前保存受限权限的元数据备份。

| 表 | 关键字段 | 约束 |
| --- | --- | --- |
| `installations` | id, engine_id, schema_version | 记录本机身份与迁移版本。Engine 变化时暂停写操作 |
| `environments` | id, name, template, desired, phase, generation, config_ref, revision, last_error_code | 名称唯一，更新带版本条件。desired 仅表达停止、运行、删除意图 |
| `configs` | id, env_id, version, type, client_fingerprint, peer_fingerprint, file_ref | 保存不透明文件引用和公钥指纹，禁止保存私钥和文件原文 |
| `resources` | env_id, role, generation, docker_id, name, created_at, owner_token | 容器、网络用真实 ID，卷用名称、创建标识和所有者标签联合核对。持久卷跨代复用 |
| `operations` | id, env_id, kind, stage, status, cancel_requested, started_at, error_code | 每环境最多一个活跃变更。完成删除后仅保留脱敏操作摘要 |

**同一环境串行变更。** 使用跨进程文件锁与数据库唯一约束，查询不持有长事务。运行中的 `start` 再次收到启动请求时返回已有操作。`stop` 可先在短事务中提交取消标记，启动流程每步检查并交给同一清理逻辑。不同环境可并发，预留客户端身份时用数据库事务防止重复使用。Docker 调用不在 SQLite 写事务内等待。

**崩溃后先核对资源归属。** 每次操作先记录意图，Docker 资源写入相同操作标签，再登记真实 ID。新进程取得锁后对照标签、Engine、本地记录与代次。容器完整且检查通过时重新识别，同代部分创建时回滚。资源缺失、重复、外部占用或所有权存疑时拒绝自动删除。Docker 重启后若资源已停止，按已停止处理，不自动重新联网。禁止按名称前缀批量清理或执行全局 prune。

<a id="interfaces"></a>

## 5. 对外接口

### 5.1 CLI 契约

所有命令支持 `--json`，标准输出只有一个结果对象，进度写入标准错误。设备凭据和用户配置不进入任何结构化结果。下表中的 `NAME` 表示环境名。

| 命令 | 结果与约束 |
| --- | --- |
| `netenv doctor` | 分项返回平台、Docker、挂载、设备、规则和本地回环端口检查结果 |
| `netenv prepare` | 预先拉取缺失的固定摘要镜像，进度写入标准错误，不启动任何环境 |
| `netenv create NAME` | 创建待配置记录，默认模板 chromium，重名报冲突 |
| `netenv network import NAME FILE` | 仅在待配置或已停止时导入 WireGuard 配置。返回字段校验结果和配置版本 |
| `netenv clash import URL_OR_FILE` | 读取订阅链接或本机 YAML/节点文件，把节点列表缓存到本机数据目录。只返回序号、节点名和协议 |
| `netenv clash list`、`netenv clash clear` | 查看或清除本机缓存的节点列表。已选线路保存在各环境中，不受影响 |
| `netenv clash use NAME INDEX_OR_NODE` | 仅在待配置或已停止时，为该环境选择缓存中的一个节点。按序号或名称匹配，越界或不存在的名称报错 |
| `netenv prefs NAME [--login on\|off]` | 查看或设置桌面登录认证，默认关闭。运行中的环境拒绝修改。`open --show-password` 在认证关闭时直接提示无需口令 |
| `netenv start NAME` | 同步等待成功或超时。健康实例重复启动不新建资源 |
| `netenv list`、`netenv status NAME` | 返回状态、观察时间、隧道、浏览器与保护检查结果，不自动查询公网 IP |
| `netenv open NAME` | 仅运行中允许。交互模式可请求查看本次桌面口令，JSON 模式只返回本地 URL 与指纹 |
| `netenv check NAME --endpoint URL [--compare-host]` | 按需从应用所在网络检测出口，可显式附加宿主机对照。结果标记来源和时间 |
| `netenv stop NAME` | 停止环境并保留配置、卷。重复操作返回当前状态 |
| `netenv recover NAME --dry-run` | 在环境锁内核对当前资源，返回 `preview=true` 和 `recovery=ADOPT/CLEANUP/NONE`。不启动、停止或移除资源，不提交环境状态变更 |
| `netenv recover NAME` | 重新核验已有实例或回收当前代次的运行资源。不拉取镜像、不创建容器、不删除命名卷。归属冲突、已有资料卷缺失、Docker 失联时拒绝变更 |
| `netenv remove NAME` | 预览受影响资源并返回校验值 PLAN，不执行删除。若删除已中断，返回原操作 ID |
| `netenv remove NAME --purge --confirm NAME --plan PLAN` | 核对确认名、预览校验值和状态，执行永久删除。目标变更后旧预览失效 |
| `netenv remove NAME --resume OP_ID` | 只继续同一环境已确认且尚未完成的删除操作。环境 ID 或资源归属不匹配时拒绝 |
| `netenv diagnose NAME` | 仅输出白名单字段，包括版本、组件健康、最近失败阶段和修复建议 |

状态响应示意，时间为 UTC，数据为虚构示例。

```json
{
  "ok": true,
  "data": {
    "name": "work-a",
    "state": "BLOCKED",
    "generation": 3,
    "observed_at": "2026-12-13T09:30:00Z",
    "tunnel": "unhealthy",
    "guard": "verified",
    "browser": "running",
    "exit_ip": null,
    "reason": "VPN_UNHEALTHY"
  }
}
```

`ok` 表示查询命令执行成功。调用方应读取 `state` 和各组件状态决定是否可用。

### 5.2 检测服务和错误

出口检测使用受控探测程序，在 browser 的网络上下文中以应用用户发起 HTTPS GET，请求不带 Cookie、凭据或环境标识。探测器必须随固定模板提供并校验摘要，禁止拼接 shell 命令。只接受无用户信息的 HTTPS URL，校验证书，拒绝重定向，每路检测设置 12 秒超时，响应上限 1 KiB。宿主机与 WireGuard 路径解析并固定公网地址。Clash 路径使用代理解析域名，需信任所选节点及检测服务。

服务须返回 HTTP 200。面板默认的 Cloudflare Trace 服务按 ip、loc 解析，兼容远端代理的公网 IPv6 出口。自定义服务只接受单一公网 IPv4 文本。检测失败只使对应结果未知，不改变隧道健康结论。两端 IP 相同标记 `SAME_EXIT` 并提示复核。该结果只证明该请求的路径，无法替代实际浏览器、DNS 和断线测试。默认不持久化公网 IP。

| 退出码 | 代表错误 | 处理方式 |
| --- | --- | --- |
| 0 | 操作成功 | 状态查询仍需判断返回的环境状态 |
| 2 | `INVALID_CONFIG`、`INVALID_NAME` | 指出字段和行号，避免回显值 |
| 3 | `ENGINE_UNAVAILABLE`、`UNSUPPORTED_RUNTIME` | 提示运行预检，无法确认时返回 `UNKNOWN` |
| 4 | `NOT_FOUND`、`STATE_CONFLICT`、`IDENTITY_IN_USE` | 返回冲突阶段和允许的下一步 |
| 5 | `VPN_TIMEOUT`、`APP_NOT_READY`、`PROBE_FAILED` | 区分启动失败与观测失败，保留必要诊断 |
| 6 | `POLICY_UNVERIFIED`、`OWNER_MISMATCH`、`PROFILE_MISSING` | 拒绝开放入口、接管或自动重建丢失的资料卷，提示人工核对 |
| 7 | `CLEANUP_INCOMPLETE`、`STORE_ERROR` | 保留可恢复记录，提示核对存储和重试 |

错误对象包含 `ok=false`、`error.code`、`error.stage`、`error.message`、`error.retryable` 与可选的 `operation_id`。禁止直接返回 Docker Inspect、容器原始日志或用户文件内容。诊断输出不包含用户名、绝对路径、IP、端点、凭据或浏览器访问记录。

### 5.3 本机 Web 面板与后续模板接口

0.3.0-alpha.2 使用 Go 提供本机 Web 服务，React + TypeScript 渲染列表、创建表单和详情。仅监听 `127.0.0.1` 的随机端口。网页用 URL 片段中的一次性票据交换当前标签页的会话，随后移除片段。初始票据有效 5 分钟，已认证会话在 8 小时无请求后过期，面板进程退出时失效。使用专用请求头，限制 Host、Origin 和跨站请求，响应禁止缓存或嵌入其他网页。请只在受信任的本机用户和浏览器配置中使用。

接口前缀为 `/api/v1`。平台检查和操作共用 CLI 引擎，不接受任意命令、宿主文件路径和远程 Docker 连接参数。操作返回的临时任务 ID 只在当前服务进程内有效，永久删除的恢复 ID 则保存在 SQLite 中。

| Web 接口 | 行为 |
| --- | --- |
| `POST /session`、`POST /quit` | 一次性登录和退出面板，存在未完成任务时拒绝退出 |
| `GET /runtime`、`POST /runtime/actions` | 查询 Docker 与镜像缓存状态。显式触发运行检查、准备镜像或启动 Windows Docker Desktop |
| `GET /environments`、`GET /environments/{name}` | 与 CLI 一致的状态快照，不含认证口令 |
| `POST /environments`、`PUT /environments/{name}/network` | 先创建，再通过二进制请求体上传最多 64 KiB 的 WireGuard 配置。解析成功后才替换原配置 |
| `POST /environments/{name}/actions` | 启动、停止、检测出口、预览恢复或确认恢复。返回 202 和任务 ID。使用幂等键抑制重复提交 |
| `GET /operations`、`GET /operations/{id}`、`POST /operations/{id}/cancel` | 查询进行中的任务、读取进度、取消独立镜像下载。启动过程的取消统一使用停止操作 |
| `POST /environments/{name}/desktop`、`POST /environments/{name}/password` | 加锁复核运行状态、代次和证书指纹。仅在用户主动点击显示口令后，专用接口以不可缓存的纯文本返回当前桌面口令。口令不进入 JSON、URL 或持久化的网页存储 |
| `GET /subscriptions`、`POST /subscriptions` | GET 从磁盘读取保存的列表。POST 在面板进程中预览一份新列表，不覆盖磁盘。`POST` 的 JSON 体带订阅地址，二进制体为本机 YAML。只返回节点序号、名称和协议，以及本次预览的随机 ID |
| `PUT /subscriptions`、`DELETE /subscriptions` | 面板用 `PUT {id, previous}` 保存当前预览，并用 `DELETE {id}` 清除本机列表。跨进程文件锁内校验已保存版本，冲突时返回 409。保留直接 PUT 文件或 URL 的导入方式。已选线路不随列表变更 |
| `POST /subscriptions/probe` | 在一次性 guard 和代理中检测选中节点的 HTTPS 连通性、出口和用时，结束后回收 |
| `POST /subscriptions/protect` | Windows 用户确认后加密旧列表与已导入的 Clash 节点。按文件持锁处理，可重复执行，未完成时允许重试 |
| `POST /environments/{name}/clone` | 复制登录偏好和已选 Clash 线路，分配新身份。资料和 WireGuard 密钥均不复制 |
| `GET /environments/{name}/usage` | 详情面板按运行代次读取 Docker Stats。合计应用、代理与 guard 的 CPU 和内存，外部接口流量只记一次 |
| `PUT /environments/{name}/clash` | 使用当前临时预览或已保存列表的 ID 和原始节点序号。筛选不改变序号。环境运行中返回冲突。响应与状态接口一样不含节点凭据 |
| `PUT /environments/{name}/prefs` | 设置 `login` 为 `on` 或 `off`。可独立提交布尔值 `tun`，仅已停止的 Clash 环境接受。运行、启动、停止和受阻状态返回冲突，改动在下次启动生效 |
| `POST /environments/{name}/remove-preview`、`DELETE /environments/{name}` | 校验预览版本、名称确认和停止状态，永久删除或继续原操作 |

Windows 的 Clash 文件以 `NetEnv:DPAPI:1` 和换行标识密文。读取失败时返回保护错误，禁止回退为明文。仅兼容无来源链接的旧 JSON。`POST /subscriptions` 可指定 `remember` 或提交带本机列表 ID 的 `refresh`。临时预览最多保留 30 分钟，后续新预览、保存或清除会使它失效。刷新返回预览，`PUT` 会在文件锁内重新核对版本。响应只提供展示字段及存储和刷新能力，不回传 URL。

首次启动或准备镜像时，若本机缺少 guard 镜像，程序把内嵌 Dockerfile 和脚本打包后交给本机 Docker CLI 构建，不传递用户目录。面板批量启停以两个并行任务处理。运行中的 Clash 换线走 `actions` 的 `switch`，核对代次、列表版本及节点序号，预先检查新节点地址，然后停止、换配置、重新启动。失败且已安全停止时尝试恢复旧配置，保留停止状态。

Chromium 通过策略限制非代理 WebRTC UDP 并关闭内置安全 DNS。停止时在网络保护仍运行的情况下，先请求 Chromium 关闭窗口，短暂等待写入资料卷，再停止容器。遇到表单确认、异常退出或断电，未保存的状态可能丢失。

免登录模式在点击时预先打开空标签，断开 opener 并清除该标签复制的面板会话。桌面接口重新验证运行状态后，前端核对环境名、代次、回环地址、认证状态与指纹，匹配才跳转。弹窗被拦截时仍提供经核验的手动链接。

后续规划中的可分享模板示意如下。网络引用在接收者本机绑定。模板先按版本校验，再生成权限差异预览。未知字段、任意挂载、宿主网络、额外能力及命令插值默认拒绝。

```yaml
version: 1
name: work-a
template: chromium
network:
  type: wireguard
  profile_ref: local-profile-a
  kill_switch: true
resources:
  cpus: 2
  memory_mib: 2048
storage:
  persistent: true
```

<a id="tests"></a>

## 6. 验证用例与发布条件

### 6.1 测试装置

准备两个互相独立、能单独中断的受控 WireGuard 对端和一个可记录请求的 HTTPS 服务。分别确认宿主机、A、B 的已知出口 H、A1、B1。测试服务的域名、证书和路由由测试者控制，密钥每轮单独生成并在测试结束后销毁。公共 CI 使用隔离的测试设施和专用测试配置，禁止依赖贡献者的个人 VPN 账号。

使用带随机标识的页面请求、受控权威 DNS 记录、隧道内外抓包和容器检查四类证据。外层观察点为每个环境的 bridge 接口或 Docker Desktop 内相应的 Linux 网络接口。记录请求时间、故障起止点、预期与实际出口，避免在报告中泄露真实配置。仅检查宿主机物理网卡上的加密包不能区分所有环境。

### 6.2 测试矩阵

| 用例 | 操作 | 通过条件 |
| --- | --- | --- |
| T01 运行条件 | 分别模拟 Docker 不可用、远程上下文、缺少 TUN、缺少 nftables、挂载失败、旧版 Engine | 准确报告阻断原因，无宿主网络设置变更，无未登记的临时资源 |
| T02 并发与幂等 | 并发创建同名环境，重复启动、停止，在启动期间取消 | 至多一套有效资源，其他请求复用操作或返回冲突，无重复端口和孤立容器 |
| T03 配置 | 先导入有效配置，再导入错误密钥、脚本、多对端、域名端点和过大文件。重复使用同一身份并行启动 | 错误输入不生效，原配置仍能启动，脚本未执行，相同身份并发被拒绝 |
| T04 启动顺序 | 对端不可达、隧道未就绪、策略校验失败、桌面认证与环境偏好不符 | 未通过网络条件时不启动应用。桌面不符合要求时关闭并清理，不返回可用入口 |
| T05 三路对照 | 执行 PRD 第 6 节主流程，对比默认路由、DNS、代理和服务端记录 | H、A1、B1 符合预期。宿主网络设置保持基线，启停 A 不影响 B |
| T06 断线保护 | 持续发起新请求并维持已有连接，分别中断 A 对端、停止 vpn、强制退出 vpn、终止 guard、触发重连 | 故障期间 A 无明文外发或其他出口请求。B 和宿主机继续可用。异常退出后需重新校验再启动 |
| T07 访问边界 | 从本机未认证会话、同局域网另一台设备、B 容器及 VPN 侧测试预先指定的 A 桌面入口和管理端口 | 仅本机可访问桌面，开启认证后还需口令。面板操作始终需要认证。无额外端口发布，控制请求未经授权不能改变 VPN |
| T08 数据卷 | A 保存书签和测试 Cookie，重启 A，查看 B，再以同名重新创建已删除的 A | 原 A 重启后保留资料，B 和重建后的 A 均无旧数据 |
| T09 出口检测 | 使用有效响应、相同出口、超时、畸形 IP、重定向及解析到私网的测试 URL | 不越权访问。未选宿主对照时无宿主请求，失败显示未知且不复用旧值 |
| T10 DNS 与 IPv6 | 隧道正常和断开时分别访问唯一域名、IPv6 字面地址，向 Docker 内嵌解析地址发送测试查询 | 无经宿主解析器发出的环境查询，无隧道外 IPv6，无 DNS 故障回退。允许预先声明的 VPN 封装流量 |
| T11 异常恢复 | 在创建、写记录、启动、停止之间终止 CLI，重启 Docker，切换 Engine，并放置同名非受管容器 | 只能恢复匹配资源，不自动重连已停止环境，不误接管其他资源。失联时标记未知 |
| T12 删除保护 | 预览删除、输入错误确认名、模拟卷被占用、中断并重试删除，再用旧预览和操作 ID 请求删除同名新环境 | 预览和错误确认无副作用。恢复后仅目标受管资源消失，原始文件、同名新环境、B 和非受管资源仍在 |
| T13 凭据与诊断 | 用专用测试密钥和随机标记检查输出、进程参数、数据库、Inspect、日志、诊断包和示例仓库 | 无密钥、口令和浏览资料泄漏。凭据文件按组件分离，其他普通用户无法读取 |
| T14 性能与复现 | 按 PRD 第 5.2 节分别在两种目标平台进行计时、10 轮故障测试、并发运行及首次使用演练 | 每个平台单独报告 20 次样本、P95、10 分钟连续请求结果、故障证据及复现记录 |

### 6.3 实施顺序与发布门槛

1. **先验证网络原型**。使用固定版本的三容器最小组合，在两个目标平台先跑 T04、T05、T06、T07 和 T10。重点验证 guard 规则能否在 Gluetun 初始化与重连后保持有效，以及 DNS 文件、端口映射、浏览器权限是否兼容。
2. **再实现管理能力**。完成导入、状态机、CLI、持久化、清理和诊断。为解析器、状态转换、标签核验、删除和错误脱敏编写单元测试，覆盖 T01–T03、T08、T09、T11–T13。
3. **最后做发布复测**。对候选二进制与固定镜像摘要运行全部用例。每次记录主机系统、内核、Engine、Desktop、架构、镜像摘要、测试日期和结果。未验证的组合标为未验证。任何泄漏、误删、权限越界或凭据暴露均阻止发布。

普通拉取请求只执行无密钥的单元测试和受限检查。需要 Docker 高权限、网络设备和抓包的测试在一次性、隔离、受信任的执行环境运行。发布清单还应包含依赖与镜像许可检查、镜像来源与摘要、二进制校验值、升级回退步骤及安全问题报告入口。升级失败时保留旧数据和模板版本，恢复前核对数据库迁移兼容性。
