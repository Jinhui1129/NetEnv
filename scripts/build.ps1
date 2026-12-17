[CmdletBinding(DefaultParameterSetName='Build')]
param(
    [Parameter(ParameterSetName='Build')][switch]$Integration,
    [Parameter(ParameterSetName='Check')][switch]$CheckOnly,
    [switch]$RebuildWeb
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$localDir = Join-Path $root '.local'
$tmpDir = Join-Path $localDir 'tmp'
$buildEnv = [ordered]@{
    GOPATH      = Join-Path $localDir 'gopath'
    GOMODCACHE  = Join-Path $localDir 'gopath\pkg\mod'
    GOCACHE     = Join-Path $localDir 'cache'
    GOTMPDIR    = $tmpDir
    TEMP        = $tmpDir
    TMP         = $tmpDir
    TMPDIR      = $tmpDir
    GOENV       = 'off'
    CGO_ENABLED = '0'
    GOOS        = 'windows'
    GOARCH      = 'amd64'
}
if (Test-Path -LiteralPath "$localDir\go\bin\go.exe" -PathType Leaf) {
    $buildEnv['PATH'] = "$localDir\go\bin;$env:PATH"
}
if ($RebuildWeb) {
    $buildEnv['npm_config_cache'] = Join-Path $localDir 'npm-cache'
}
$old = @{}
function Invoke-NetEnvGo {
    & go @args
    if ($LASTEXITCODE -ne 0) { throw "go failed ($LASTEXITCODE)" }
}
Push-Location -LiteralPath $root
try {
    [System.IO.Directory]::CreateDirectory($tmpDir) | Out-Null
    foreach ($k in $buildEnv.Keys) {
        $old[$k] = [Environment]::GetEnvironmentVariable($k, 'Process')
        [Environment]::SetEnvironmentVariable($k, $buildEnv[$k], 'Process')
    }
    if ($RebuildWeb) {
        Push-Location -LiteralPath 'ui'
        try {
            & npm.cmd ci --no-audit --no-fund --ignore-scripts
            if ($LASTEXITCODE -ne 0) { throw "npm ci failed" }
            & npm.cmd run build
            if ($LASTEXITCODE -ne 0) { throw "panel build failed" }
        } finally {
            Pop-Location
        }
    }
    if ($CheckOnly) {
        Invoke-NetEnvGo env -json GOPATH GOMODCACHE GOCACHE GOTMPDIR GOTELEMETRYDIR
    }
    Invoke-NetEnvGo mod verify
    Invoke-NetEnvGo test -count=1 ./...
    Invoke-NetEnvGo vet ./...
    if ($CheckOnly) { return }
    Invoke-NetEnvGo build -buildvcs=false -trimpath -o bin/netenv.exe ./cmd/netenv
    if ($Integration) {
        Invoke-NetEnvGo test -count=1 -tags=integration -v ./internal/engine
    }
    $env:GOOS = 'linux'
    Invoke-NetEnvGo build -buildvcs=false -trimpath -o bin/netenv-linux-amd64 ./cmd/netenv
    Get-FileHash -Algorithm SHA256 -LiteralPath 'bin\netenv.exe','bin\netenv-linux-amd64'
} finally {
    Pop-Location
    foreach ($k in $old.Keys) {
        [Environment]::SetEnvironmentVariable($k, $old[$k], 'Process')
    }
}
