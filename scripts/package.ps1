# Package only reviewed paths. Refuse to publish if a Go source is missing.
[CmdletBinding()]
param([string]$Version)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$out = Join-Path $root 'bin'
$exe = Join-Path $out 'netenv.exe'
$linux = Join-Path $out 'netenv-linux-amd64'
$actual = (& $exe version --json | ConvertFrom-Json).data
if ($LASTEXITCODE -ne 0 -or $actual -notmatch '^\d+\.\d+\.\d+(-[a-zA-Z0-9.-]+)?$') { throw 'invalid executable version' }
if ($Version -and $Version -cne $actual) { throw 'version does not match bin/netenv.exe' }
$Version = $actual
$web = @(
    'cmd/netenv/web/app.css',
    'cmd/netenv/web/app.js',
    'cmd/netenv/web/app.js.LEGAL.txt',
    'cmd/netenv/web/index.html',
    'cmd/netenv/web/logo.svg'
)
$cmd = @(
    'cmd/netenv/main.go',
    'cmd/netenv/main_test.go',
    'cmd/netenv/panel.go',
    'cmd/netenv/panel_jobs.go',
    'cmd/netenv/panel_test.go',
    'cmd/netenv/status.go',
    'cmd/netenv/status_test.go',
    'cmd/netenv/subscriptions.go',
    'cmd/netenv/clash.go',
    'cmd/netenv/switch_test.go',
    'cmd/netenv/clash_test.go'
) + $web
$docs = @('docs/DEVELOPMENT.md', 'docs/panel.png', 'docs/PRD.md', 'docs/TECHNICAL_DESIGN.md')
$guard = @('guard/Dockerfile', 'guard/guard.sh', 'guard/script.go')
$engine = @(
    'internal/engine/clash.go',
    'internal/engine/tools.go',
    'internal/engine/profile_test.go',
    'internal/engine/public_test.go',
    'internal/engine/login_test.go',
    'internal/engine/search_test.go',
    'internal/engine/clash_test.go',
    'internal/engine/desktop_test.go',
    'internal/engine/docker_test.go',
    'internal/engine/engine.go',
    'internal/engine/probe.go',
    'internal/engine/recovery.go',
    'internal/engine/recovery_docker_test.go',
    'internal/engine/recovery_test.go',
    'internal/engine/runtime.go',
    'internal/engine/runtime_test.go',
    'internal/engine/startup.go',
    'internal/engine/startup_test.go',
    'internal/engine/tunnels_test.go',
    'internal/engine/vpn_test.go'
)
$network = @(
    'internal/network/config.go',
    'internal/network/config_test.go',
    'internal/network/dns.go',
    'internal/network/subscription.go',
    'internal/network/subscription_test.go'
)
$store = @(
    'internal/store/clash.go',
    'internal/store/protect_windows.go',
    'internal/store/protect_linux.go',
    'internal/store/files.go',
    'internal/store/files_linux.go',
    'internal/store/files_windows.go',
    'internal/store/store.go',
    'internal/store/store_test.go'
)
$shared = @(
    '.gitattributes',
    '.gitignore',
    'go.mod',
    'go.sum',
    'NetEnv.cmd',
    'README.md',
    'scripts/build.ps1',
    'scripts/package.ps1',
    'tests/peer/Dockerfile',
    'tests/peer/peer.sh'
)
$ui = @(
    'ui/api.ts',
    'ui/Tools.tsx',
    'ui/Art.tsx',
    'ui/Dialogs.tsx',
    'ui/licenses.mjs',
    'ui/main.tsx',
    'ui/package-lock.json',
    'ui/package.json',
    'ui/style.css',
    'ui/test.mjs',
    'ui/tsconfig.json'
)
$legal = @('LICENSE', 'THIRD_PARTY_NOTICES.txt', 'SECURITY.md', 'CONTRIBUTING.md', 'README.en.md', 'docs/environments.png')
$community = @('.github/workflows/ci.yml', '.github/ISSUE_TEMPLATE/bug.md', '.github/ISSUE_TEMPLATE/feature.md', '.github/pull_request_template.md')
$source = $legal + $community + $shared + $cmd + $docs + $guard + $engine + $network + $store + $ui
$runnable = $legal + @('cmd/netenv/web/logo.svg', 'cmd/netenv/web/app.js.LEGAL.txt', 'docs/DEVELOPMENT.md', 'docs/panel.png', 'docs/PRD.md', 'docs/TECHNICAL_DESIGN.md', 'guard/Dockerfile', 'guard/guard.sh', 'NetEnv.cmd', 'README.md')

foreach ($dir in 'cmd','internal','guard') {
    foreach ($file in Get-ChildItem -LiteralPath (Join-Path $root $dir) -File -Filter '*.go' -Recurse) {
        $relative = $file.FullName.Substring($root.Length + 1).Replace('\','/')
        if ($source -cnotcontains $relative) { throw "review and add missing file to source manifest: $relative" }
    }
}
Add-Type -AssemblyName System.IO.Compression.FileSystem
Add-Type -AssemblyName System.IO.Compression
function Write-NetEnvBundle([string]$target, [string]$prefix, [string[]]$files) {
    $tmp = Join-Path $out ([IO.Path]::GetRandomFileName())
    try {
        $archive = [IO.Compression.ZipFile]::Open($tmp, [IO.Compression.ZipArchiveMode]::Create)
        try {
            foreach ($path in $files) {
                $from = Join-Path $root $path
                $item = Get-Item -LiteralPath $from -Force
                if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "invalid source $path" }
                [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($archive, $from, "$prefix/$path") | Out-Null
            }
        } finally { $archive.Dispose() }
        Move-Item -LiteralPath $tmp -Destination $target -Force
    } finally {
        if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force }
    }
    Write-Output $target
}
$win = Join-Path $out "netenv-$Version-windows-amd64.zip"
$src = Join-Path $out "netenv-$Version-source.zip"
if (-not (Test-Path -LiteralPath $linux -PathType Leaf)) { throw 'build Linux binary first' }
Write-NetEnvBundle $win 'run' ($runnable + 'bin/netenv.exe')
Write-NetEnvBundle $src 'src' $source
$checks = foreach ($path in $exe,$linux,$win,$src) {
    (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLowerInvariant() + ' *' + [IO.Path]::GetFileName($path)
}
[IO.File]::WriteAllText((Join-Path $out 'SHA256SUMS'), ($checks -join "`n") + "`n", [Text.Encoding]::ASCII)
