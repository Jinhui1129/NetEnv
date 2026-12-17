# <img src="cmd/netenv/web/logo.svg" width="36" alt=""> NetEnv

[中文](README.md) · **English** · [Downloads](https://github.com/Jinhui1129/NetEnv/releases) · [Contributing](CONTRIBUTING.md)

**Run multiple Chromium browsers on one computer, each with its own network connection and profile.**

For example, send `work-a` through a Clash node and `work-b` through a WireGuard tunnel. Each environment keeps its own cookies, sign-ins and bookmarks. NetEnv leaves the host's system proxy and default route unchanged.

- **Choose a route.** Import a Clash subscription, YAML file or WireGuard configuration. Enable TUN separately for each Clash environment.
- **Manage sessions.** Start or stop several environments, switch nodes or copy settings into a fresh profile from a local dashboard.
- **Check an exit.** Compare a session's public IP and region with the host on demand. The check service sees the source IP.

**[Download v0.3.0-alpha.2](https://github.com/Jinhui1129/NetEnv/releases/tag/v0.3.0-alpha.2)** for Windows 11 or Linux (x86-64). Bring your own connection details and a local Docker installation. The dashboard currently uses Simplified Chinese.

![Two stopped environments with example nodes](docs/environments.png)

## Try the alpha

Use x86-64 Windows 11 with Docker Desktop in Linux container mode or x86-64 Linux with a local Docker Engine 28 or newer. You need Docker CLI, TUN and nftables. Allow time and space for the first image downloads.

1. Download the Windows ZIP from [Releases](https://github.com/Jinhui1129/NetEnv/releases), extract the whole archive and run **NetEnv.cmd**. Keep the terminal open. On Linux verify `netenv-linux-amd64` against `SHA256SUMS`, then run `chmod +x netenv-linux-amd64` and `./netenv-linux-amd64 web`.
2. Select **新建环境** (New environment) and name it `work-a`. Paste a trusted HTTPS Clash subscription and press **读取节点** (Load nodes), or import YAML. Select a node and confirm. Alternatively import a WireGuard `.conf` with one IPv4 peer and a full IPv4 route. Custom scripts and DNS directives are rejected.
3. Press **启动** (Start), then **打开浏览器** (Open browser). Create `work-b` with another node. Stopping an environment preserves its profile. Copying settings creates a fresh profile.
4. In **详情** (Details), use **检测出口** (Check exit) to query Cloudflare or your own HTTPS IPv4 service. The service sees the source IP. Host comparison sends a second request. An existing host VPN can affect the result.

## Network model

```mermaid
flowchart LR
    Host[Host apps] --> OS[Existing host network]
    subgraph A[Environment A]
      CA[Chromium A] --> GA[Guard and Mihomo]
    end
    subgraph B[Environment B]
      CB[Chromium B] --> GB[Guard and WireGuard]
    end
    GA --> Node[Clash node]
    GB --> Peer[WireGuard peer]
```

Clash uses an explicit browser proxy by default. Stop that environment and select **详情 → 启用虚拟网卡（TUN）** to route application IPv4 traffic through a virtual interface. UDP depends on the node. WireGuard already uses a tunnel. Save work before switching nodes.

## Privacy and limits

- Desktop authentication is **off by default**. Other local users or processes can reach the desktop. On shared machines enable **打开浏览器时要求登录** while stopped. Verify the certificate fingerprint in Details.
- Windows encrypts newly saved Clash credentials for the current user. Saving a refresh URL is optional. Older credentials can be migrated explicitly. Linux Clash files and WireGuard files use filesystem access controls.
- Set `NETENV_HOME` to a dedicated local absolute path before first use to choose a data directory. Docker stores profiles and images separately. Changing the path does not migrate data.
- Host and Docker administrators remain trusted. This alpha is unsuitable for hostile workloads or sensitive browsing. Public STUN/TURN paths and all provider combinations have not been verified.

See [build instructions](CONTRIBUTING.md), [security](SECURITY.md) and [validation notes](docs/DEVELOPMENT.md).

NetEnv uses the [MIT License](LICENSE). See [third-party notices](THIRD_PARTY_NOTICES.txt) and [web licenses](cmd/netenv/web/app.js.LEGAL.txt). External Docker images retain their own licenses and are downloaded separately.
