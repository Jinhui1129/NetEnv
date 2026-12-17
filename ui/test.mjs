// End-to-end checks use a private data directory and a deliberately unsupported
// Docker endpoint. No user profile or external VPN service is required.
import { chromium } from "playwright-core"
import { spawn } from "node:child_process"
import { mkdtemp, readFile, readdir, mkdir, rm } from "node:fs/promises"
import { randomBytes } from "node:crypto"
import { resolve, join } from "node:path"
import { once } from "node:events"
import assert from "node:assert/strict"

const exe = resolve(
  process.env.NETENV_TEST_EXE ||
    (process.platform === "win32" ? "../bin/netenv.exe" : "../bin/netenv-linux-amd64"),
)
const tmp = resolve("../.local/tmp")
await mkdir(tmp, { recursive: true })
const home = await mkdtemp(join(tmp, "panel-e2e-"))
const server = spawn(exe, ["web", "--no-open"], {
  windowsHide: true,
  env: { ...process.env, NETENV_HOME: home, DOCKER_CONTEXT: "", DOCKER_HOST: "tcp://remote.invalid:2375" },
})
const exited = once(server, "exit")
let browser
try {
  const link = await new Promise((ok, fail) => {
    let text = ""
    const timer = setTimeout(() => fail(Error("No panel link")), 12000)
    server.on("error", fail)
    server.stdout.on("data", (data) => {
      text += data
      const url = text.match(/http:\/\/127\.0\.0\.1:\d+\/#\w{64}/)
      if (url) {
        clearTimeout(timer)
        ok(url[0])
      }
    })
  })
  browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL || "chrome", headless: true })
  const page = await browser.newPage({ viewport: { width: 1360, height: 900 } })
  page.setDefaultTimeout(7500)
  const errors = [],
    calls = []
  page.on("pageerror", (e) => errors.push(e.message))
  page.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) errors.push(m.text())
  })
  page.on("request", (r) => {
    calls.push(new URL(r.url()).origin)
  })
  const text = (s) => page.getByText(s, { exact: true })
  const button = (s) => page.getByRole("button", { name: s, exact: true })
  const inside = (s) => page.locator("dialog[open]").getByRole("button", { name: s, exact: true })
  // Route entries are tabs, not buttons, so the dialog keeps its button list.
  const openTabs = (s) => page.locator("dialog[open]").getByRole("tab", { name: s, exact: true }).click()
  const shot = async (name) => {
    if (process.env.NETENV_SCREENSHOTS) {
      await page.screenshot({ path: join(tmp, name + ".png"), fullPage: true, animations: "disabled" })
    }
  }
  const show = async (s) => text(s).first().waitFor({ state: "visible" })
  const overflow = async () => {
    assert.ok(
      await page.evaluate(
        () =>
          document.documentElement.scrollWidth <= innerWidth &&
          [...document.querySelectorAll("dialog[open]")].every((d) => d.scrollWidth <= d.clientWidth + 1),
      ),
    )
  }
  await page.goto(link)
  await show("创建第一个网络环境")
  await show("Docker 未连接")
  assert.ok(!page.url().includes("#"))
  await shot("panel-home")
  await button("切换深色模式").click()
  await shot("panel-dark")
  await page.reload()
  await button("切换浅色模式").click()
  await button("开始创建").click()
  await page.getByPlaceholder("例如 work-a").fill("work-a")
  // WireGuard stays a visible choice; the Clash tab is the default route.
  await openTabs("WireGuard")
  await openTabs("Clash 订阅")
  await shot("panel-create")
  await inside("创建环境").click()
  await show("work-a")
  await page.reload()
  await show("work-a")
  await button("新建环境").click()
  await page.getByPlaceholder("例如 work-a").fill("work-a")
  await openTabs("WireGuard")
  await openTabs("Clash 订阅")
  await inside("创建环境").click()
  await show("环境名称已存在，请换一个名称。")
  await inside("取消").click()
  const secret = randomBytes(32).toString("base64")
  const data = Buffer.from(
    "[Interface]\nAddress=10.0.0.2/32\nPrivateKey=" +
      secret +
      "\n[Peer]\nPublicKey=" +
      randomBytes(32).toString("base64") +
      "\nAllowedIPs=0.0.0.0/0\nEndpoint=1.1.1.1:51820\n",
  )
  const choose = async (buffer) =>
    page
      .locator('dialog[open] input[type="file"][accept=".conf"]')
      .setInputFiles({ name: "test.conf", mimeType: "text/plain", buffer })
  await button("导入线路").click()
  assert.equal(await inside("确认导入").isEnabled(), false)
  await openTabs("WireGuard")
  await choose(data)
  await inside("确认导入").click()
  await page.locator("article .badge").filter({ hasText: "已停止" }).waitFor()
  const file = join(
    home,
    (await readdir(home)).find((x) => x.endsWith(".conf")),
  )
  const old = await readFile(file, "utf8")
  await button("详情").click()
  await inside("更换线路").click()
  await openTabs("WireGuard")
  await choose(Buffer.from("[Interface]\nPrivateKey=" + secret + "!"))
  await inside("确认导入").click()
  await page.getByRole("alert").waitFor()
  assert.equal(await readFile(file, "utf8"), old)
  assert.ok(!(await page.locator("body").innerText()).includes(secret))
  await inside("取消").click()
  // A Clash catalog import replaces the WireGuard route in the same environment.
  const yaml = Buffer.from(
    "proxies:\n" +
      "  - name: JP-A\n    type: ss\n    server: 8.8.4.4\n    port: 8388\n    cipher: aes-256-gcm\n    password: " +
      secret +
      "\n" +
      "  - name: SG-B\n    type: trojan\n    server: sg.example.org\n    port: 443\n    password: " +
      secret +
      "\n" +
      "  - name: 不支持\n    type: wireguard\n    server: 8.8.8.8\n    port: 51820\n",
  )
  await button("详情").click()
  await inside("更换线路").click()
  await page.getByLabel("选择 Clash YAML 文件").setInputFiles({
    name: "provider.yaml",
    mimeType: "text/yaml",
    buffer: yaml,
  })
  await page
    .locator("dialog[open]")
    .getByText(/共 2 个可用节点，1 个不支持的节点已跳过/)
    .waitFor()
  const pick = page.getByLabel("线路节点", { exact: true })
  const search = page.getByLabel("搜索节点", { exact: true })
  assert.equal(await inside("确认导入").isEnabled(), false)
  await search.fill("troj")
  await pick.selectOption({ label: "SG-B · Trojan" })
  await inside("确认导入").click()
  await page.locator("article .metrics").filter({ hasText: "SG-B" }).waitFor()
  assert.ok(!(await readdir(home)).includes("clash-nodes.json"))
  await button("详情").click()
  await inside("更换线路").click()
  const input = page.getByLabel("订阅链接", { exact: true })
  assert.equal(await input.getAttribute("type"), "password")
  const linkValue = "https://provider.invalid:5443/sub?key=" + randomBytes(12).toString("hex")
  // Intercept only the provider download. The actual server still parses,
  // saves and applies the sample via its normal file path.
  await page.route("**/api/v1/subscriptions", async (r) => {
    if (r.request().method() !== "POST") return r.continue()
    assert.equal(r.request().postDataJSON().url, linkValue)
    await r.continue({
      headers: { ...r.request().headers(), "content-type": "application/octet-stream" },
      postData: yaml,
    })
  })
  await input.fill(linkValue)
  await input.press("Enter")
  await pick.waitFor()
  await page.unroute("**/api/v1/subscriptions")
  await pick.selectOption({ label: "JP-A · Shadowsocks" })
  await page.route("**/api/v1/subscriptions/probe", (r) =>
    r.fulfill({
      json: {
        ok: true,
        data: { country: "JP", exit_ip: "192.0.2.1", latency_ms: 123, observed_at: new Date().toISOString() },
      },
    }),
  )
  await inside("测试所选节点").click()
  await page.getByText(/192.0.2.1 · 日本/).waitFor()
  await page.unroute("**/api/v1/subscriptions/probe")
  await inside("保存到本机").click()
  await page
    .locator("dialog[open]")
    .getByText(/节点列表已保存在本机/)
    .waitFor()
  await inside("确认导入").click()
  await page.locator("article .metrics").filter({ hasText: "JP-A" }).waitFor()
  assert.ok(!(await page.locator("body").innerText()).includes(secret))
  await button("启动").click()
  await page.getByRole("status").filter({ hasText: "本机 x86-64" }).waitFor()
  // Simulate an opted-in link without storing a provider URL. Let the panel
  // issue both revision IDs and handle the real preview and replacement.
  const catalogPattern = "**/api/v1/subscriptions"
  const revisionFile = join(home, "clash-nodes.id")
  const readRevision = async () => (await readFile(revisionFile, "utf8")).trim()
  const before = await readRevision()
  let refreshRequest
  await page.route(catalogPattern, async (r) => {
    if (r.request().method() === "GET") {
      const response = await r.fetch()
      const json = await response.json()
      json.data.refreshable = true
      return r.fulfill({ response, json })
    }
    if (r.request().method() !== "POST") return r.continue()
    refreshRequest = r.request().postDataJSON()
    await r.continue({
      headers: { ...r.request().headers(), "content-type": "application/octet-stream" },
      postData: yaml,
    })
  })
  await button("新建环境").click()
  await page.getByPlaceholder("例如 work-a").fill("work-b")
  await openTabs("Clash 订阅")
  // The saved catalog is reused, so a second environment can pick another node
  // without contacting the provider again.
  await page
    .locator("dialog[open]")
    .getByText(/节点列表已保存在本机/)
    .waitFor()
  await inside("更新订阅并预览").click()
  await inside("替换本机列表").waitFor()
  assert.deepEqual(refreshRequest, { refresh: true, id: before })
  assert.equal(await readRevision(), before)
  page.once("dialog", (d) => d.dismiss())
  await inside("替换本机列表").click()
  assert.equal(await readRevision(), before)
  page.once("dialog", (d) => d.accept())
  await inside("替换本机列表").click()
  await inside("清除本机缓存").waitFor()
  assert.notEqual(await readRevision(), before)
  await page.unroute(catalogPattern)
  await inside("更换订阅").click()
  await input.fill("http://example.invalid/")
  await inside("读取节点").click()
  await page.getByRole("alert").waitFor()
  await inside("返回已保存的列表").click()
  await search.fill("nonsense")
  assert.equal(await pick.isDisabled(), true)
  await search.fill("sg")
  await pick.selectOption({ label: "SG-B · Trojan" })
  await shot("panel-nodes")
  await inside("创建并导入").click()
  await show("work-b")
  await button("关闭消息").click()
  await shot("panel-list")
  await button("全选当前列表").click()
  await button("批量启动 2").waitFor()
  page.once("dialog", (d) => d.accept())
  await button("批量启动 2").click()
  await page.getByText(/成功 0 \/ 2/).waitFor()
  await button("切换深色模式").click()
  await shot("panel-list-dark")
  await button("切换浅色模式").click()
  if (!(await page.locator("article").filter({ hasText: "SG-B" }).count())) {
    throw Error("second environment did not keep its own node")
  }
  await page.getByRole("searchbox").fill("sg-b")
  assert.equal(await page.locator("article").count(), 1)
  await page.getByRole("searchbox").fill("work-a")
  assert.equal(await page.locator("article").count(), 1)
  await page.getByRole("searchbox").fill("")
  // Both environments now have a route, so no row is unconfigured.
  await page.getByLabel("按状态筛选").selectOption("UNCONFIGURED")
  assert.equal(await page.locator("article").count(), 0)
  await page.getByLabel("按状态筛选").selectOption("all")
  await page.setViewportSize({ width: 360, height: 800 })
  await overflow()
  await shot("panel-mobile")
  await page.locator("article").filter({ hasText: "work-b" }).getByRole("button", { name: "详情" }).click()
  await inside("更换线路").click()
  await pick.waitFor()
  await overflow()
  await shot("panel-nodes-mobile")
  await inside("取消").click()
  await page.locator("article").filter({ hasText: "work-b" }).getByRole("button", { name: "详情" }).click()
  await inside("删除环境").click()
  await page.getByLabel("输入 work-b 确认删除").fill("work-a")
  assert.equal(await inside("永久删除").isEnabled(), false)
  await page.getByLabel("输入 work-b 确认删除").fill("work-b")
  await inside("永久删除").click()
  await page.getByRole("heading", { name: "work-b" }).waitFor({ state: "hidden" })
  await page.locator("dialog[open]").waitFor({ state: "hidden" })
  await show("work-a")
  await button("详情").click()
  const tun = page.getByLabel("启用虚拟网卡（TUN）")
  assert.equal(await tun.isChecked(), false)
  await tun.click()
  await page.getByText(/通过虚拟网卡将本环境/).waitFor()
  const login = page.getByLabel("打开浏览器时要求登录")
  assert.equal(await login.isChecked(), false)
  await login.click()
  await login.and(page.locator(":checked")).waitFor()
  await inside("关闭").last().click()
  await page.reload()
  await show("work-a")
  await button("详情").click()
  assert.equal(await tun.isChecked(), true)
  assert.equal(await login.isChecked(), true)
  await login.click()
  await login.and(page.locator(":not(:checked)")).waitFor()
  assert.equal(await tun.isChecked(), true)
  await tun.click()
  await page.getByText(/当前使用浏览器代理/).waitFor()
  await inside("关闭").last().click()
  await button("详情").click()
  await inside("复制环境").click()
  await page.getByPlaceholder("例如 work-copy").fill("work-copy")
  await inside("确认复制").click()
  await page.locator("article").filter({ hasText: "work-copy" }).filter({ hasText: "JP-A" }).waitFor()
  await page
    .locator("article")
    .filter({ hasText: "work-copy" })
    .getByRole("button", { name: "切换节点" })
    .click()
  await pick.selectOption({ label: "SG-B · Trojan" })
  await inside("确认导入").click()
  await page.locator("article").filter({ hasText: "work-copy" }).filter({ hasText: "SG-B" }).waitFor()
  await page.locator("article").filter({ hasText: "work-a" }).filter({ hasText: "JP-A" }).waitFor()
  // Test only the browser-side presentation of a healthy desktop. These
  // synthetic responses are not present in the application bundle.
  const row = {
    name: "work-a",
    generation: 2,
    network: "clash",
    tun: true,
    state: "RUNNING",
    guard: "verified",
    tunnel: "healthy",
    browser: "ready",
    certificate_sha256: "b".repeat(64),
    url: "https://127.0.0.1:34123/",
    observed_at: new Date().toISOString(),
  }
  const password = randomBytes(16).toString("hex")
  const respond = (data) => (r) => r.fulfill({ json: { ok: true, data } })
  await page.route("**/api/v1/environments", respond([row]))
  await page.route("**/api/v1/environments/work-a/desktop", respond(row))
  await page.route("**/api/v1/environments/work-a/password", (r) =>
    r.fulfill({ contentType: "text/plain", body: password }),
  )
  await button("刷新状态").click()
  await button("打开浏览器").waitFor()
  await page.route(
    "**/api/v1/environments/work-a/usage",
    respond({ cpu: 12.4, rx: 4096, tx: 1024, memory: 67108864, generation: 2 }),
  )
  await button("详情").click()
  await show("12.4%")
  assert.equal(await tun.isDisabled(), true)
  assert.equal(await tun.isChecked(), true)
  await overflow()
  await inside("关闭").last().click()
  // Only a checked loopback URL is navigated. Intercept before any socket opens.
  await page
    .context()
    .route(row.url, (r) => r.fulfill({ contentType: "text/html", body: "<title>Test desktop</title>" }))
  const popped = page.context().waitForEvent("page", { timeout: 7500 })
  await button("打开浏览器").click()
  const tab = await popped
  await tab.waitForURL(row.url, { timeout: 7500 })
  assert.equal(await tab.evaluate(() => window.opener === null), true)
  await tab.close()
  assert.equal(await page.locator("dialog[open]").count(), 0)
  // A changed fingerprint must never be navigated to.
  await page.route(
    "**/api/v1/environments/work-a/desktop",
    respond({ ...row, certificate_sha256: "c".repeat(64) }),
    { times: 1 },
  )
  await button("打开浏览器").click()
  await page.getByText(/桌面入口已变化/).waitFor()
  assert.equal(page.context().pages().length, 1)
  // A blocked popup still has an explicit link.
  await page.evaluate(() => {
    window.originalOpen = window.open
    window.open = () => null
  })
  await button("打开浏览器").click()
  const linkToDesktop = page.getByRole("link", { name: "打开浏览器" })
  await linkToDesktop.waitFor()
  assert.equal(await linkToDesktop.getAttribute("href"), row.url)
  assert.equal(await linkToDesktop.getAttribute("target"), "_blank")
  assert.equal(await page.locator("dialog code").innerText(), row.certificate_sha256)
  await page.getByText(/已关闭登录认证/).waitFor()
  assert.equal(await inside("显示口令").count(), 0)
  assert.ok(!(await page.locator("body").innerText()).includes(password))
  await overflow()
  await inside("取消").click()
  await page.evaluate(() => {
    window.open = window.originalOpen
  })
  // With login on, the per-run password flow is available again.
  await page.route("**/api/v1/environments", respond([{ ...row, login: "on" }]))
  await page.route("**/api/v1/environments/work-a/desktop", respond({ ...row, login: "on" }))
  await button("刷新状态").click()
  await button("打开浏览器").click()
  await linkToDesktop.waitFor()
  assert.ok(!(await page.locator("body").innerText()).includes(password))
  await inside("显示口令").click()
  await show(password)
  await overflow()
  await inside("隐藏口令").click()
  assert.ok(!(await page.locator("body").innerText()).includes(password))
  await inside("取消").click()
  await page.unrouteAll({ behavior: "wait" })
  await button("打开导航").click()
  await page.locator("nav").getByText("运行检查").click()
  await show("网络保护")
  await overflow()
  assert.deepEqual(errors, [])
  assert.ok(calls.every((o) => o === new URL(link).origin))
  await button("打开导航").click()
  await page.locator("aside .logout").click()
  await inside("退出面板").click()
  await show("管理面板已退出")
  assert.equal((await exited)[0], 0)
  console.log(
    "PASS: login, reload, create, duplicate, import, protected replacement, dark theme, batch, clone and switch, usage, Clash preview, confirmed subscription refresh, masked link, saved catalog and filtered node choice, TUN and login toggles, one-click desktop, stale fingerprint, blocked popup, startup failure, search, filter, narrow layout, confirmed deletion, shutdown",
  )
} finally {
  await browser?.close()
  if (server.exitCode === null) server.kill()
  await exited
  await rm(home, { recursive: true, force: true, maxRetries: 3 })
}
