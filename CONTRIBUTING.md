# Contributing to NetEnv

欢迎使用中文或英文。请使用虚构的节点测试，勿提交订阅、密钥或个人资料。安全问题请先阅读 [SECURITY.md](SECURITY.md)。

Use Go 1.26+ on x86-64 Linux or Windows. Run `go test -count=1 ./...` and `go vet ./...`. Format Go files with `gofmt`. For UI changes use Node.js 24 and run `npm --prefix ui ci --ignore-scripts` and `npm --prefix ui run build`. Commit rebuilt assets in `cmd/netenv/web` with the UI sources.

On Windows run `.\scripts\build.ps1`. On Linux run `go build -trimpath -o bin/netenv-linux-amd64 ./cmd/netenv`. Then run `npm --prefix ui run test:e2e` with Chrome installed. Browser tests use temporary data and simulated Docker status.

The optional Docker integration suite needs a local daemon, images and TUN. See [test notes](docs/DEVELOPMENT.md). Do not enable public network tests on CI. Include expected behavior, relevant test evidence and any changes to network permissions or storage in pull requests.

Keep versions in the CLI and UI aligned. Update notices when dependencies change. After checking CI on main, push a version tag such as `v0.3.0-alpha.2` pointing to the reviewed commit. Tags containing a hyphen produce prereleases.
