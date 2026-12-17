# <img src="cmd/netenv/web/logo.svg" width="36" alt=""> NetEnv

**中文** · [English](README.en.md) · [下载预览版](https://github.com/Jinhui1129/NetEnv/releases) · [报告问题](https://github.com/Jinhui1129/NetEnv/issues) · [参与贡献](CONTRIBUTING.md)

[![Build and test](https://github.com/Jinhui1129/NetEnv/actions/workflows/ci.yml/badge.svg)](https://github.com/Jinhui1129/NetEnv/actions/workflows/ci.yml) [![MIT](https://img.shields.io/badge/license-MIT-177460)](LICENSE)

**在一台电脑上同时打开多个 Chromium 浏览器，给每个浏览器选择独立的网络线路。**

例如，让 `work-a` 使用 Clash 订阅中的一个节点，让 `work-b` 连接 WireGuard。两个环境分别保存 Cookie、登录状态和书签。本机的其他应用继续使用原来的网络，NetEnv 不修改系统代理或默认路由。

- **选线路**　粘贴 Clash 订阅链接、导入 YAML 或 WireGuard 配置。Clash 环境可单独开启 TUN。
- **管环境**　在本地网页里批量启停、切换节点、复制设置。复制的环境使用空白浏览器资料。
- **查出口**　按需查看出口 IP 和地区，与本机对照。检测服务会看到请求来源。

**[下载 v0.3.0-alpha.2 预览版](https://github.com/Jinhui1129/NetEnv/releases/tag/v0.3.0-alpha.2)**　支持 Windows 11 和 Linux（x86-64），需要本机 Docker 和自备线路。

![使用两个示例节点的环境列表](docs/environments.png)

## 用网页管理环境

**Windows 11**　安装 Docker Desktop 并切换到 Linux 容器。在 [Releases](https://github.com/Jinhui1129/NetEnv/releases) 下载以 `windows-amd64.zip` 结尾的运行包，完整解压后双击 **[NetEnv.cmd](NetEnv.cmd)**。保留启动窗口，默认浏览器会打开本机面板。

**Linux**　安装本地 Docker Engine 28 或更高版本及 Docker CLI。下载 `netenv-linux-amd64`，对照 `SHA256SUMS` 校验后，执行 `chmod +x netenv-linux-amd64` 和 `./netenv-linux-amd64 web`。

首次启动会自动构建网络保护镜像并下载缺少的组件，无需安装 Node.js。**桌面登录认证默认关闭**，共享电脑请在启动环境前进入详情开启认证。

> 当前为开发预览版。已在 Windows 和 Docker Desktop 上验证双线路出口、单侧断线和浏览器资料恢复。DNS、IPv6 和 WebRTC 测试仅覆盖部分场景，避免用于敏感业务。[查看测试范围](docs/DEVELOPMENT.md) · [产品需求](docs/PRD.md) · [技术设计](docs/TECHNICAL_DESIGN.md)

![NetEnv 管理面板首页](docs/panel.png)

1. 点击 **新建环境**，输入名称，如 `work-a`，再选择接入方式。
   - **Clash 订阅**。粘贴服务商的 HTTPS 订阅链接，点 **读取节点** 或按回车。也可以点 **导入 YAML** 选择本地文件。按名称或协议搜索，选择节点后点 **创建并导入**。面板会遮挡输入并在提交读取时清空链接。
   - **WireGuard**：选择服务商提供的 `.conf` 文件。

   也可以先创建空环境，稍后再导入线路。
2. 点击 **启动**。Windows 上未连接 Docker 时，可点击 **启动 Docker 和环境**。首次下载镜像需要等待，也可在 **运行检查** 中提前准备。启动 Docker Desktop 可能让其自动重启策略下的其他容器一起启动。
3. 卡片显示 VPN、网络保护和 Chromium 的状态。全部就绪后点 **打开浏览器**，打开新标签页。**默认不需要输入用户名和密码**，点开即用；需要时可以按下面的方法开启。
4. 进入 **详情 → 检测出口**，默认用 Cloudflare 查询出口 IP、地区和 HTTPS 用时。也能填写自己的 HTTPS 检测地址。勾选对比选项后本机会额外请求同一服务。检测服务会看到请求来源，列表刷新不会触发公网检测。
5. 点击 **停止** 保留配置和浏览器资料。更换线路、恢复中断操作、预览并确认删除都可在网页完成。缓存节点可用 **清除本机缓存** 移除；已选线路保存在各自环境里，不受影响。**退出面板** 关闭本机服务，已启动的环境继续运行。

### 如何复用和更新 Clash 订阅

- **只用一个节点**。选好节点后直接确认。NetEnv 只把选中的线路写入环境，临时预览不会覆盖本机列表。
- **在多个环境使用**。点击 **保存到本机** 后，其他环境可从同一列表选节点。列表包含节点凭据，请勿分享。未保存的预览会在 30 分钟后、读取下一份预览或退出面板时失效。
- **更新订阅**。默认不保存链接。Windows 用户在粘贴链接时可勾选加密保存链接，读取节点后点 **保存到本机**。下次打开已保存列表，点 **更新订阅并预览**，核对后点 **替换本机列表**。更新失败仍可用原列表。没有保存链接时用 **更换订阅** 重新粘贴或导入文件。没有定时刷新。
- **先测再切换**。选中节点后点 **测试所选节点**，临时容器会通过该节点请求 Cloudflare。HTTPS 用时包含建立连接和传输时间，受当时网络影响。运行中的 Clash 环境可点 **切换节点 → 切换并重启**，只重启该环境。先保存网页中的工作，完成后重新打开浏览器。
- **确认实际使用的线路**。在首页搜索环境名、节点或协议。替换或清除列表不会改变已选线路。要更新某个环境的凭据，需要再次选中节点并确认导入。代理内核就绪只代表环境内的代理已启动，公网出口可在详情中另行检测。

### 为单个环境开启虚拟网卡（TUN）

1. 给环境选择 Clash 节点。如果已经启动，请先保存工作并停止这个环境。
2. 进入 **详情**，勾选 **启用虚拟网卡（TUN）**。设置自动保存，默认关闭。
3. 启动环境，在 **详情 → 检测出口** 验证这条线路。要恢复浏览器代理，停止后取消勾选再启动。

开启后，环境内未设置代理的应用也能通过所选节点访问公网 IPv4。支持 TCP，UDP 取决于节点。DNS 由环境内的 Mihomo 处理，直接访问外部 DNS 端口 53、私网和 IPv6 仍受限制。本机与其他环境保持原设置。WireGuard 自带隧道，无需此开关。

换 Clash 节点和复制环境时会保留 TUN 偏好。改用 WireGuard 时会清除此偏好。若启动失败，请在运行检查中确认 Docker 支持 `/dev/net/tun`，也可以停止后取消勾选再启动。程序不会在 TUN 失败后自动改走直连。

### 管理多个环境

- 在列表中勾选环境，核对名称后批量启动或停止。最多同时处理两个，出现失败时查看单独的错误提示。
- 进入 **详情 → 复制环境**。新环境沿用登录偏好和当前 Clash 节点，使用空白浏览器资料。WireGuard 需要另外导入配置。
- 运行中在 **详情** 查看 CPU、内存及本次启动以来的收发流量。流量包含桌面连接，和服务商的计费统计会有差异。顶部月亮或太阳按钮可切换深浅色。
- 使用 **停止** 让 Chromium 有机会保存资料。强制结束进程、未保存表单或网站的会话过期规则都可能导致状态丢失。

### 桌面登录认证（默认关闭）

关闭认证时，点击 **打开浏览器** 会在核验当前入口后直接打开新标签页。若弹窗被拦截，使用面板显示的链接。首次访问可能仍有浏览器证书提示，请在详情中核对指纹。桌面仅监听本机回环地址，其他本机用户和程序也能访问。共用电脑建议开启认证。

- **网页**：停止环境后，在 **详情** 中勾选「打开浏览器时要求登录」。运行时不能修改，改完需重新启动生效。
- **命令行**：`netenv prefs work-a --login on`，关闭用 `--login off`，只查看则省略该参数。

开启后每次启动生成一份新口令，用户名 `netenv`。在打开浏览器的窗口中可显示或复制口令，口令在 30 秒后或切换标签页时隐藏，已复制的副本仍会留在系统剪贴板。请先核对证书 SHA-256 指纹再输入。

### 默认搜索引擎

新建的浏览器资料默认使用 **Google**，由 Chromium 托管策略设定，每次启动都会生效。早期版本会打开 DuckDuckGo，原因是 Chromium 的预置搜索引擎列表把 DuckDuckGo 排在第一位，新资料会默认选中它。现在 NetEnv 通过策略文件固定为 Google，手动在浏览器里改动也会在下次启动时回到 Google。

面板只监听 `127.0.0.1` 上的随机端口。启动窗口的登录链接仅可使用一次，5 分钟内有效，请勿分享或截图。若误关面板标签页，请结束原面板进程并重新双击启动。Linux 使用 `./bin/netenv-linux-amd64 web`，不自动打开浏览器时加 `--no-open`。

## 运行条件

- x86-64 Windows 11 + Docker Desktop（Linux 容器）或 x86-64 Linux + 本地 Docker Engine 28 以上。Docker 集成测试在 Windows 上运行，Linux 可执行文件及普通测试在 WSL Ubuntu 中验证。
- 本机 Docker CLI、TUN 设备、支持 nftables 的 Linux 内核，以及管理本地 Docker 的权限。不要将 Docker socket 暴露给不可信用户。
- 从源码编译需要 Go 1.26 以上。仅运行已构建的 CLI 不需要安装 Go。只使用创建、导入、列出和删除空环境等本机功能时可以不启动 Docker。

## 从源码安装及使用命令行

在项目根目录打开 PowerShell。已有 `bin\netenv.exe` 可跳过编译。

Windows 构建脚本将 Go 模块、编译缓存和测试临时文件放在项目的 `.local\` 下。系统盘空间紧张时，可把项目放在其他盘，并在首次运行 CLI 前指定独立的[数据目录](#本地数据与故障)。Docker 镜像和卷的位置由 Docker 单独管理。

```powershell
.\scripts\build.ps1
.\bin\netenv.exe prepare
.\bin\netenv.exe doctor
.\bin\netenv.exe create work-a
.\bin\netenv.exe list
```

在 Linux 上执行 `go build -trimpath -o bin/netenv ./cmd/netenv`，将命令前缀替换为 `./bin/netenv`。

`doctor` 会创建并回收临时网络与检测容器。结果中的 `browser_cached` 和 `vpn_cached` 表示镜像是否已缓存。可提前执行 `.\bin\netenv.exe prepare` 从 Docker Hub 按固定摘要下载缺少的应用镜像，也可以留到第一次启动时下载。网络检查通过不代表 VPN 已连接。

### 使用 Clash 订阅

命令行导入的节点列表缓存在本机数据目录，命令行不保留订阅地址。Windows 网页面板可按上面的步骤选择加密保存地址。

```powershell
.\bin\netenv.exe clash import E:\private\provider.yaml
.\bin\netenv.exe clash list
.\bin\netenv.exe create work-a
.\bin\netenv.exe clash use work-a 0
.\bin\netenv.exe create work-b
.\bin\netenv.exe clash use work-b "香港 01"
```

- 支持 SS、VMess、VLESS、Trojan、Hysteria2、TUIC、AnyTLS、HTTP 和 SOCKS5 节点，以及 Clash/Mihomo 的 `proxies` 订阅和常见的 Base64 节点列表。服务商的规则、DNS、监听端口和脚本不会执行，只有所选节点会写入该环境。
- 订阅地址须为公网 HTTPS，支持自定义端口。节点域名会被解析成公网 IPv4 后再固定给代理内核。
- **本机开着 Clash 等 TUN / Fake-IP 模式也能用。** 这类工具会把本机所有 DNS 回答换成 `198.18.x.x` 假地址，连容器里的解析也会被劫持。遇到这种情况 NetEnv 会改用加密 DNS 重新解析，并把结果固定到节点配置里；启动时再把环境内的解析器指向回环，避免代理内核拿到假地址去拨号。若加密 DNS 也不可达，会提示需要确认外网连通，而不是静默失败。
- 证书与地址不匹配时，可先从 Clash 导出 YAML，再用 `netenv clash import FILE` 导入。
- `clash use` 接受序号或节点名称。多个节点同名时请指定序号。每个环境独立保存自己的节点，两个环境可以同时使用同一份订阅的不同线路。
- 不要把真实订阅地址或节点密码写入命令行历史、截图或工单。`clash list` 只显示序号、名称和协议。

### 使用自己的测试线路

将下例中的文件路径替换为本机私有目录中的配置路径。不要把真实配置上传到 GitHub、粘贴进命令行或提交到工单。

```powershell
.\bin\netenv.exe network import work-a E:\private\a.conf
.\bin\netenv.exe start work-a
.\bin\netenv.exe status work-a
.\bin\netenv.exe open work-a --show-password
```

- 配置只允许一个 `[Interface]` 和一个 `[Peer]`。需要 `PrivateKey`、单个 IPv4 CIDR 的 `Address`、`PublicKey`、公网 IPv4 数字地址和 UDP 端口的 `Endpoint`、`AllowedIPs = 0.0.0.0/0`。可选 `PresharedKey`、`PersistentKeepalive`。自定义 DNS、IPv6 路由、域名端点和脚本会被拒绝。
- 仅在自己信任的交互终端使用 `--show-password`。用户名为 `netenv`。口令每次启动轮换，终端历史画面可能保留它。检查浏览器显示的自签名证书 SHA-256 指纹，若与 CLI 不符，请停止使用该入口。
- 第二个环境使用新名称和另一组客户端密钥。服务商须允许并发，不同配置可能共享同一个公网出口。
- 桌面使用本机回环 HTTPS 入口。容器共享内核和部分网络服务，不能作为运行恶意程序的沙箱。

### 检测、停止和清理

面板默认使用 [Cloudflare Trace](https://developers.cloudflare.com/fundamentals/reference/cdn-cgi-endpoint/)，可识别远端代理的公网 IPv4 或 IPv6 出口。也可以使用返回单个公网 IPv4 文本的 HTTPS 服务。添加 `--compare-host` 会额外发送本机对照请求。如果宿主机已启用 TUN，本机请求仍可能经过它。

```powershell
.\bin\netenv.exe check work-a --endpoint https://www.cloudflare.com/cdn-cgi/trace --compare-host
.\bin\netenv.exe diagnose work-a --json
.\bin\netenv.exe stop work-a
.\bin\netenv.exe remove work-a
```

关闭本机浏览器窗口不会停止环境。`stop` 保留卷和已导入配置。`remove NAME` 只预览，确认清单后使用 `remove NAME --purge --confirm NAME --plan PLAN`，将 PLAN 替换为本次预览的值。若中断，重新预览并用 `remove NAME --resume OP_ID` 继续。源文件始终由用户管理。

### 命令行意外退出后

如果启动仍在进行，可以在另一个终端执行 `netenv stop work-a` 请求取消，用 `status` 查看回收进度。如果启动进程已退出，或者 Docker 重启后实例异常，先预览恢复操作。

```powershell
.\bin\netenv.exe status work-a
.\bin\netenv.exe recover work-a --dry-run
```

| 预览结果 | 执行 `recover work-a` 后的行为 |
| --- | --- |
| `ADOPT` | 重新验证已有的浏览器、隧道、保护规则和认证，再将原实例登记为运行中 |
| `CLEANUP` | 停止并移除该次启动的残留容器和网络，清除桌面临时口令，保留配置与浏览器资料卷 |
| `NONE` | 无需变更 |

确认预览后运行 `.\bin\netenv.exe recover work-a`。执行时会重新核对当前资源。恢复不会启动新容器或自动重连 VPN。回收后需要继续使用时，请手动执行 `start work-a`。如果完整实例尚未通过健康检查，恢复会保留它并报告原因。正在永久删除的环境只能通过 `remove --resume` 继续处理。

## 本地数据与故障

Windows 默认目录为 `%LOCALAPPDATA%\NetEnv`，Linux 为 `$XDG_DATA_HOME/netenv` 或 `~/.local/share/netenv`。可用 `NETENV_HOME` 选择一个空的本机专用绝对路径。不要在环境仍运行时切换数据目录或 Docker 上下文。

例如，首次使用时可在 PowerShell 中将当前用户的 NetEnv 数据放到 E 盘。第一行对当前窗口生效，第二行保存到用户环境变量。已打开的编辑器和终端可能需要重启。切换路径不会自动搬迁已有数据库、配置或 Docker 卷。

```powershell
$env:NETENV_HOME = "E:\Users\$env:USERNAME\AppData\Local\NetEnv"
[Environment]::SetEnvironmentVariable('NETENV_HOME', $env:NETENV_HOME, 'User')
```

Windows 新保存的 Clash 列表和环境节点使用[当前用户的 DPAPI](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) 加密。请保留原始订阅，换电脑或账户后可能需要重新导入。旧版文件保持原状。备份后可在 **运行检查 → 加密旧配置** 主动升级，升级后旧程序无法读取。清除列表同时移除其中保存的链接，已导入的环境节点独立保留。

Linux 的 Clash 配置、各平台的 WireGuard 配置仍是受权限保护的明文文件。浏览器资料放在 Docker 命名卷中。同账户程序、主机管理员及 Docker 管理员在信任范围内。发布问题时只附 `diagnose NAME --json` 的脱敏结果，不附原始容器日志、凭据文件或数据库。

升级前请退出旧版 CLI。首次打开含有环境记录的旧版数据库时，程序会在数据目录中生成 `before-recovery-*.db` 元数据快照。配置文件和 Docker 资料卷需要另行备份。不要同时使用新旧版 CLI 操作同一数据目录。

| 现象 | 处理方法 |
| --- | --- |
| `GUARD_MISSING` | 检查 Docker CLI、Linux 容器和镜像仓库连通性，再用 `prepare` 重试 |
| `UNSUPPORTED_RUNTIME` | 确认是本机 Linux 容器、架构和版本符合要求，未选择远程上下文 |
| `STATE_CONFLICT` | 检查名称和当前阶段。运行中的配置只能先停止再替换 |
| `BLOCKED` 或 `FAILED` | 查看 `status` 和 `diagnose`，检查 VPN 提供方，必要时先 `stop` 再 `start`。不要关闭保护规则 |
| `UNKNOWN` | 先恢复 Docker 连接，现有容器可能仍在运行 |
| `RECOVERY_REQUIRED`、`GUARD_EXITED`、`VPN_EXITED` | 执行 `recover NAME --dry-run` 预览，核对后恢复 |
| `PROFILE_MISSING` | 已登记的资料卷缺失。核对 Docker 的数据盘和卷备份，程序不会用空卷覆盖该记录 |
| `CATALOG_CHANGED` | 其他面板或命令行更改了本机列表。重新打开导入窗口，再确认要使用的节点 |
| `CLASH_NODE` | 所选节点信息无效。重新读取订阅并选择其他节点 |
| `CLASH_RESOLVE` | 节点域名得不到真实公网地址。NetEnv 已用加密 DNS 重试仍失败，请确认外网可达，或从 Clash 导出 YAML 再导入 |
| `SUBSCRIPTION_TLS` | 订阅证书校验未通过。从 Clash 导出 YAML 后导入 |
| `OWNER_MISMATCH` | 核实原始 Engine 和数据目录。避免手工批量清理 Docker 资源 |

## 许可证与安全反馈

项目代码采用 [MIT 协议](LICENSE)。[Go 依赖声明](THIRD_PARTY_NOTICES.txt)与[前端依赖声明](cmd/netenv/web/app.js.LEGAL.txt)随运行包提供。运行时单独下载的 Docker 镜像遵循各自许可证。反馈安全问题前请阅读 [SECURITY.md](SECURITY.md)。
