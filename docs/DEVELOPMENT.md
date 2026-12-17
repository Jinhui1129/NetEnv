# NetEnv 开发与验证记录

## 0.3.0-alpha.2 · 2026-12-17

`go test -tags integration -count=1 -run '^TestClash(TUN|Desktop)$' ./internal/engine` 通过本地 HTTP CONNECT 测试节点对照 TUN 与显式代理。检查应用容器内 DNS 与路由、访问测试域名、桌面认证、直连阻断及中断后不可用。无需服务商凭据。Chrome 端到端测试覆盖开关默认值、刷新、关闭和运行时禁用。此轮未测公网节点及 UDP 转发。

**0.3.0-alpha.1 · 2026-12-16**。规划与验收标准见 [PRD](PRD.md) 和[技术设计](TECHNICAL_DESIGN.md)。本轮实测平台为 Windows x86-64、Docker Desktop 的 Linux 容器、Engine 29.5.2、WSL2 内核 6.6.114.1。Linux 版本完成交叉编译。

## 本轮实测和边界

| 范围 | 结果 |
| --- | --- |
| 本机与双出口 | `TestPublicPair` 在一次性环境启动两条真实 Clash 线路，使用浏览器容器的应用账户经指定代理请求 Cloudflare Trace。与本机对照共三个不同 IP。远端 IPv6 出口能正确显示。测试未更改系统代理或路由，宿主已有 TUN 仍可能影响本机路径 |
| 断线 | 强制移除 A 的代理后，A 经代理的请求与直接 HTTPS 请求均失败，防护仍在，B 仍可访问公网。断线前后 A 直连公网 IPv6 的 TCP 请求、直连公网 DNS 的 TCP 请求，以及发往 Docker DNS 和公网 DNS 的 UDP 查询均未成功。未做全流量抓包 |
| 资料 | `TestProfileRoundTrip` 通过真实 Chromium 打开本机测试页。A 写入限时模拟登录 Cookie、书签和站点存储，B 看到空白状态，A 停止并重新启动后恢复三项。WebRTC 在无 ICE 服务器时未返回本地候选地址。公网 STUN、TURN、断电和网站主动注销未覆盖 |
| 换线和资源 | `TestSwitchRealPair` 换线后验证资料卷、认证偏好和过期请求。节点探测、Docker 统计和单侧断线分别使用临时实例。节点实测会联系第三方，延迟随网络变化 |
| 本机凭据 | 测试 Windows 用户加密、密文损坏、旧明文升级和重复升级、拒绝未加密链接、过期列表版本和接口脱敏。未对真实用户目录运行升级 |
| 启动与操作 | 从内嵌文件构建临时 guard 镜像。验证两种桌面认证模式、Google 搜索策略、双隧道和中断恢复。Chrome 面板测试覆盖窄屏、主题、批量操作、复制和切换，使用本地样本和模拟状态，不需要个人账号 |

## 如何复测

默认运行 `.\scripts\build.ps1 -Integration`。需要本机 Docker 和测试镜像，首次构建可能联网。公网双出口和真实换线单独授权，默认跳过。公开测试记录请隐藏 IP、节点名称和凭据。

选择已经保存的两条不同出口的测试线路，必须允许并发。仅在愿意向 Cloudflare 暴露本机和节点出口时，在项目根目录的独立 PowerShell 窗口执行下列命令。示例目录和从零开始的序号需要替换。程序只读取指定目录中的列表，测试实例使用临时数据库。不要传入订阅链接或私钥。

```powershell
$env:NETENV_TEST_CATALOG_HOME = 'E:\private\test-netenv'
$env:NETENV_TEST_PAIR = '0,1'
$env:NETENV_TEST_PUBLIC = 'yes'
try {
    go test -tags integration -count=1 -timeout 10m -run '^TestPublicPair$' ./internal/engine
    if ($LASTEXITCODE) { throw 'public test failed' }
    go test -tags integration -count=1 -timeout 10m -run '^TestSwitchRealPair$' ./cmd/netenv
    if ($LASTEXITCODE) { throw 'switch test failed' }
} finally {
    Remove-Item Env:NETENV_TEST_PUBLIC,Env:NETENV_TEST_PAIR,Env:NETENV_TEST_CATALOG_HOME
}
```

若三方出口相同，先检查服务商共享出口和宿主机 TUN。相同地址本身无法判定直连。以下各节保留早期版本的验证范围。

## 0.2.0-dev.3 回归范围

订阅测试覆盖未保存预览直接选用、重开面板后恢复列表、命令行清除缓存、多个面板提交过期版本、同名节点歧义。Chrome 测试用本地样本替代服务商下载，核对搜索筛选后的实际节点、登录开关持久化、免登录直达、弹窗拦截和指纹变化时拒绝跳转。此轮桌面状态由测试提供，真实容器测试记录见下方前一版说明。

在项目根目录执行 `scripts/build.ps1 -RebuildWeb` 后运行 `scripts/package.ps1`。打包脚本从 Windows 二进制读取版本号，检查 Go 文件是否均已列入清单，生成 Windows 包、源码包和 `bin/SHA256SUMS`。

## 本机 Web 面板

Go 从 `cmd/netenv/web` 嵌入前端，启动、停止、恢复和状态与 CLI 共用同一数据库和执行逻辑。React 和 TypeScript 源码位于 `ui`。普通 Go 构建使用随源码提供的静态文件。修改前端后须重新构建资源及可执行文件。Windows 可执行以下命令，前端依赖和缓存保留在项目盘。

```powershell
.\scripts\build.ps1 -RebuildWeb
Set-Location ui
npm.cmd run test:e2e
```

测试使用本机 Chrome，也可用环境变量 `BROWSER_CHANNEL=msedge` 改为 Edge。前端构建在 Node.js 24 下验证。单独构建前端可在 `ui` 下执行 `npm ci --ignore-scripts` 和 `npm run build`，再从项目根目录编译 Go。打包脚本会生成第三方许可清单。

本机已开启 FlClash 的 TUN / Fake-IP 模式（DNS 指向 `198.18.0.1`）时复测了全部 Clash 路径：解析层拒绝假地址并通过加密 DNS 拿到真实 IPv4，节点配置固定该地址，Docker 集成测试确认 Mihomo 能建立连接、代理流量可用且直连仍被拒绝。该场景同时暴露并修复了域名节点丢失 TLS 身份（SNI / WS Host 退化成数值地址）的问题。

桌面认证改为默认关闭后，用真实 Chromium 分别验证了关闭时匿名访问返回 200、开启时未认证返回 401 且一次性口令可用；默认搜索引擎用真实 Chromium 验证新资料启动后为 Google（托管策略），此前 Chromium 的预置列表会让新资料默认选中 DuckDuckGo。

浏览器自动化启动真实面板和临时数据库，验证一次性登录、刷新、创建、重名、配置导入、替换失败保留、Clash 节点导入与选择、启动报错、筛选、窄屏布局、删除确认与退出。桌面入口的 UI 测试使用模拟的健康状态和临时口令。真实 Docker 另测了从网页启动 Docker Desktop、执行运行检查及退出。服务端测试覆盖 Host、Origin、会话有效期、跨站请求、上传上限、操作白名单、幂等重试及脱敏输出。

以下为 0.1.0-dev.3 阶段的恢复实现与验证记录。

## 异常恢复与数据保留

`recover NAME --dry-run` 和 `recover NAME` 都会先尝试取得该环境的互斥锁。另一个命令仍在改动环境时返回冲突。可用 `stop NAME` 通知仍在执行的启动命令取消，由启动进程负责回收。失去锁持有者的启动或停止记录会在状态查询中显示 `RECOVERY_REQUIRED`。

- **核对资源**。创建网桥后、启动各容器前，把 Docker 返回的 ID 保存在 SQLite 的 `runtime` 字段。恢复和停止时同时检查 Engine、预期名称、安装和环境标签、操作 ID、代次、已登记的资源 ID。按环境标签列出的资源应与逐项检查结果一致。若有重命名、重复、外部网桥端点或冲突，停止处理。旧版记录或创建后尚未写入 ID 的资源仍须通过名称、标签和清单核对。
- **保留运行实例**。发现完整运行实例时，核验镜像引用、配置身份、资料卷、命名空间、保护规则、隧道、解析器、证书和桌面认证。验证通过后可复用同一代次。若只是暂时不健康，保留实例并报告问题。预览不会提交状态或启停容器，原有的保护规则检查仍然生效。
- **回收残留**。部分启动、已退出和中断停止的实例按 browser、vpn、guard、bridge 的顺序回收。只操作刚核对的实际 ID。停止浏览器失败时保留后续组件，允许重试。删除临时口令后才提交 `STOPPED`。恢复不会自动启动隧道，也不代替永久删除。
- **保护资料**。区分未交给浏览器的首次卷创建和已经使用过的卷。前者失败后可用原标识重试。后者丢失会返回 `PROFILE_MISSING`，不再创建同名空卷。升级有记录的旧版数据库时会先建立元数据快照，失败则终止升级。

### 恢复功能验证范围

Windows 11 x86-64、Go 1.26.12、Docker Desktop Linux Engine 29.5.2。四个 Go 包的普通测试、模块校验、包含集成测试代码的 `go vet` 以及下方四组 Docker 测试通过。Windows 和 Linux amd64 构建完成。Linux 版本在 WSL Ubuntu 下通过版本查询及四个包的普通测试。通过临时目录模拟镜像准备阶段中断，使用 Windows 可执行文件验证了状态提示、预览、回收、重复执行、另一环境保留和旧删除预览失效。按标签检查未残留测试容器、网络或卷。

单元测试模拟了 Engine 切换、容器 ID 替换、重命名、重复资源、外部端点、卷丢失、Docker 失联、浏览器停止失败，以及健康复检结果与取消请求同时到达的情况。真实 Docker 测试使用临时应用和卷内标记文件。尚未验证真实 Chromium 端到端接管、书签恢复和宿主机重启。

### 首轮验证环境（2026-12-13）

Windows 11 x86-64，Docker Desktop Linux 容器，Engine 29.5.2，Go 1.26.12。Windows 直接运行与 Linux 容器内运行的四个包的普通测试均通过。模块校验和 `go vet` 通过。配置解析器额外完成 72,298 次短时模糊测试。三组 Docker 集成测试在 Windows 宿主机上通过。测试结束后按 NetEnv 标签核对，无残留的测试容器、网络或卷。

由于 Alpine 软件源下载慢，本轮验证使用了本机缓存的签名 APK 包，安装时由 Alpine 校验签名。仓库中的 Dockerfile 默认从 Alpine 软件源安装相同组件。网络条件、镜像版本及内核选项不同都可能影响复现结果。

## 首轮进度

| 功能 | 当前实现 | 验证范围 |
| --- | --- | --- |
| 配置与元数据 | SQLite、基于文件的互斥锁、版本检查、受限目录、私钥分离、删除预览校验 | 创建、重名、导入、替换、错误输入、删除及同名重建均有自动化测试 |
| 运行引擎 | Go SDK 连接本地 Docker。每个环境一张 bridge，guard 持有命名空间，Gluetun 与应用加入该命名空间 | 已在 Windows Docker Desktop 上创建并回收测试容器及网络 |
| 网络保护 | guard 使用独立 nftables 表。检查表内容指纹，检测变更后加装额外的拒绝出站表 | 验证受控服务能被普通容器访问、受保护的无隧道容器无法直接访问，以及规则变更检测 |
| WireGuard | 使用 Gluetun 用户态 WireGuard、只读配置文件、独立的临时测试对端 | 已在同一台电脑运行两条隧道，分别取回 A、B。移除 A 的 VPN 后 A 失败，B 仍取回 B |
| 浏览器与出口观测 | 已接入 Chromium 模板、私有资料卷、HTTPS 证书指纹核对、独立口令、按需 IP 查询 | 已测试输入校验和本机端口限制。尚未通过真实 Chromium 完整登录、重启与公网出口验收 |

## 从源码验证

Go 1.26 以上，运行目录为项目根目录。普通测试不需要 Docker 或真实凭据。

```sh
go mod verify
go test -count=1 ./...
go vet ./...
go build -trimpath -o bin/netenv ./cmd/netenv
```

Windows 可用 `./scripts/build.ps1` 运行上述检查并构建两个平台的可执行文件。只需检查时运行 `./scripts/build.ps1 -CheckOnly`，它会显示 Go 实际使用的目录，执行模块校验、普通测试和 `go vet`，保留 `bin/` 中已有的文件。

脚本优先使用 `.local/go` 下的便携工具链，也支持 PATH 中的 Go。两种方式都在项目内的 `.local/gopath/pkg/mod` 存放模块，在 `.local/cache` 存放编译缓存，在 `.local/tmp` 存放编译和测试临时文件。构建时使用 `.local/go-config` 作为进程的 `APPDATA`。退出时恢复调用方的环境变量，Windows 用户和系统的临时目录保持原值。直接运行 `go` 命令时使用当前终端的配置。

### Docker 集成测试

需要本机 Docker Engine 28+、Linux 容器、TUN、nftables。双隧道测试另需内核 WireGuard 支持。测试容器获得各自网络命名空间所需的权限，只应在受信任的本机环境运行。测试镜像与普通浏览器环境分开，不会访问个人数据目录。

```sh
docker build -t netenv-guard:0.1.0-dev ./guard
docker build -t netenv-peer:test ./tests/peer
docker pull qmcgaw/gluetun@sha256:90cc66519b39d01d1c3e4a25e825a7eb58348173af5a985bab1a7074a91d6993
go test -count=1 -tags=integration -v ./internal/engine
```

Windows 也可在准备好以上镜像后执行 `./scripts/build.ps1 -Integration`。各测试只操作当轮创建的 Docker 资源。健康检查涉及的外部连接不会经测试对端转发。仅构建与拉取镜像需要访问软件仓库。

| 测试 | 证明了什么 | 不能据此推断的内容 |
| --- | --- | --- |
| `TestChromiumDesktop` | 实际 Chromium 镜像共享离线 guard 网络，在测试中指定本机解析器。核对 Docker 资料卷和证书指纹，未认证请求返回 401，带临时口令请求返回 200 | 未使用真实 VPN、未验证公网 DNS 或图形桌面中的站点登录。没有缓存 Chromium 镜像时跳过此项，可先运行 `netenv prepare` |
| `TestDockerGuard` | 在同一张临时网桥上先做可达性对照，再验证隔离和规则变更处理 | 无法覆盖所有地址、端口及既有长连接 |
| `TestDockerRecovery` | 第二个数据库连接读取持久化资源 ID，拒绝错误 ID，确认预览不改动容器，执行回收后重新挂载资料卷并读取原文件 | 使用临时应用模拟中断，尚未覆盖真实浏览器会话和 Docker 守护进程重启 |
| `TestHandshakeAttempt` | Gluetun 读取生成的配置，向本机测试接收器发送握手报文。未收到响应时不能通过就绪检查。移除 VPN 后 guard 仍有效 | 只检测报文长度与健康状态，不能证明公网可用 |
| `TestTwoTunnels` | 两组独立密钥、两张专用网桥、两个相同的隧道内地址。客户端以非特权 UID 请求同一地址，分别取得各自的响应。强制移除 A 的 VPN 后重试 A 和 B | 请求由共享命名空间中的 curl 发出，未覆盖 Chromium 浏览器。未使用真实公网出口或在线 DNS |

测试使用内部生成的配置把对端设为临时容器的私网地址，生产导入校验仍拒绝私网端点。双隧道用例关闭 Gluetun 的互联网健康检查自动重启和 DNS 列表更新，防止离线对端因无法访问互联网而被重启。普通启动路径保留健康检查。

### 实现边界

- 管理功能在 `cmd/netenv`，持久化在 `internal/store`，配置校验在 `internal/network`，Docker 与出口探测在 `internal/engine`。保护容器使用短小的 Shell 脚本调用 nftables，便于独立检查规则与镜像内容。
- 当前用一张环境表存储操作 ID、代次、阶段和运行资源。启动过程中可用 Ctrl+C 或另一个终端的 `stop` 取消。异常退出后由用户显式执行 `recover`。独立的操作日志和自动恢复仍在规划中。
- 固定摘要用于 Gluetun 与 Chromium。guard 和测试对端从源码在本机构建，当前使用本地标签。发布前需锁定全部依赖并验证供应链。
- 防护依赖 Linux 内核、Docker 配置及具备网络管理权限的可信容器。规则完整性检测有时间间隔。诊断应结合真实流量证据，不能以健康标记替代安全测试。

## 下一轮验收

1. 在受控公网对端上执行真实 Chromium 端到端流程，验证首次登录、书签持久化、跨环境站点数据隔离、重启和删除。
2. 使用受控域名和 HTTPS 出口服务，执行 PRD 三路出口对照，记录 IPv4、IPv6、DNS、隧道内外的请求和断线窗口。
3. 在隔离测试机上覆盖宿主机和 Docker 真实重启、启动各阶段强制结束进程、持久卷丢失和数据库写入故障，复核恢复和诊断结果。
4. 在两种目标平台上完成性能统计、十轮故障注入和局域网入口检查，再确定是否可发布。
