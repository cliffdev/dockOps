# =============================================================================
# dockops image build & push script (Windows PowerShell)
# Usage: .\build.ps1 [options]   (see README.md)
# =============================================================================

param(
    [switch]$All,
    [switch]$Backend,
    [switch]$Frontend,
    [switch]$Agent,
    [string]$Tag = ("v" + (Get-Date -Format "yyyyMMddHH")),
    [string]$Registry = "swr.cn-south-1.myhuaweicloud.com/cliffdev",
    [string]$BackendImage = "dockops-server",
    [string]$FrontendImage = "dockops-frontend",
    [string]$AgentImage = "dockops-agent",
    [string]$FrontendDir = "frontend",
    [string]$Platform = "",
    [Alias("Prebuilt")]
    [switch]$Local,
    [switch]$Push,
    [switch]$NoCache,
    [switch]$Help
)

# Continue 而非 Stop：docker/go/npm 会向 stderr 写进度或告警（如 legacy builder 的
# DEPRECATED 提示），Stop 会在重定向场景（CI 日志、2>&1 | tee）把 stderr 包装成终止错误
# 中断脚本。所有失败路径均由下方显式的 $LASTEXITCODE 检查 + throw 兜底。
$ErrorActionPreference = "Continue"
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot  = Split-Path -Parent $ScriptDir

$BackendDockerfile  = "Dockerfile.backend"
$FrontendDockerfile = "Dockerfile.frontend"
$AgentDockerfile     = "agent/Dockerfile"

function Show-Usage {
    @"
Usage: build.ps1 [options]

Targets (default: build backend + frontend + agent):
  -Backend              Build backend image only (dockops-server, API + embedded SPA)
  -Frontend             Build frontend image only (dockops-frontend, nginx)
  -Agent                Build agent image only (dockops-agent, node agent)
  -All                  Build all three images (default)

Image options:
  -Tag TAG              Image tag (default: v+yyyyMMddHH timestamp, e.g. v2026092719)
  -Registry URL         Registry prefix, e.g. registry.cn-hangzhou.aliyuncs.com/ns
  -BackendImage NAME    Backend image name (default: dockops-server)
  -FrontendImage NAME   Frontend image name (default: dockops-frontend)
  -AgentImage NAME      Agent image name (default: dockops-agent)
  -FrontendDir DIR      Frontend project dir (default: frontend)
  -Platform P           Target platform, e.g. linux/amd64

Build and upload:
  -Push                 Build then push to registry (requires -Registry + docker login)

Build options:
  -Local (-Prebuilt)    Use local prebuilt artifacts (copy dist / local binary), skip in-image build
  -NoCache              Do not use build cache
  -Help                 Show this help

Examples:
  .\build.ps1                                      # source build, tag=timestamp
  .\build.ps1 -Local                               # local prebuilt mode (faster)
  .\build.ps1 -Backend -Tag v1.0.0
  .\build.ps1 -Frontend -Local                    # frontend image only (reuse local dist)
  .\build.ps1 -Agent                              # agent image only
  .\build.ps1 -Registry harbor.example.com/cc -Push
  .\build.ps1 -Platform linux/amd64 -NoCache
"@
}

if ($Help) { Show-Usage; exit 0 }

# default target: all three if none specified
if (-not $Backend -and -not $Frontend -and -not $Agent) {
    $Backend = $true
    $Frontend = $true
    $Agent = $true
}

if (-not $Tag) {
    Write-Host "[ERROR] image tag must not be empty (-Tag)." -ForegroundColor Red
    exit 1
}

# trim trailing slash of registry
if ($Registry) { $Registry = $Registry.TrimEnd('/') }

# precheck: docker cli + daemon reachable
if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
    Write-Host "[ERROR] docker not found. Install Docker Desktop / Docker Engine first." -ForegroundColor Red
    exit 1
}
& docker info *> $null
if ($LASTEXITCODE -ne 0) {
    Write-Host "[ERROR] docker daemon unreachable. Start Docker Desktop / Docker Engine first." -ForegroundColor Red
    exit 1
}

if ($Push -and -not $Registry) {
    Write-Host "[WARN] -Registry not set; will push to default registry (ensure you ran 'docker login')." -ForegroundColor Yellow
}

# 源码模式 Dockerfile 使用 BuildKit 缓存挂载语法（RUN --mount=type=cache），
# legacy builder 无法解析会报晦涩语法错，故预检 buildx 插件并给出修复指引；
# -Local 模式 Dockerfile 无该语法，缺失时仅告警仍可构建
& docker buildx version *> $null
if ($LASTEXITCODE -ne 0) {
    if ($Local) {
        Write-Host "[WARN] buildx plugin missing; -Local mode still works (no cache-mount syntax used)." -ForegroundColor Yellow
    }
    else {
        Write-Host "[ERROR] buildx plugin not available: source-mode Dockerfiles require BuildKit (RUN --mount=type=cache)." -ForegroundColor Red
        Write-Host "        Fix (Docker Desktop, no download needed):" -ForegroundColor Red
        Write-Host '        Copy-Item "C:\Program Files\Docker\Docker\resources\cli-plugins\docker-buildx.exe" "$env:USERPROFILE\.docker\cli-plugins\"' -ForegroundColor Red
        exit 1
    }
}

# local mode: switch to lightweight Dockerfiles; local binary is always linux/amd64
if ($Local) {
    $BackendDockerfile  = "Dockerfile.backend.prebuild"
    $FrontendDockerfile = "Dockerfile.frontend.prebuild"
    if ($Platform -and $Platform -ne "linux/amd64") {
        Write-Host "[ERROR] -Local builds a linux/amd64 binary, conflicts with -Platform $Platform; use source mode for other platforms." -ForegroundColor Red
        exit 1
    }
}

if ($Frontend -and -not (Test-Path (Join-Path $RepoRoot $FrontendDir) -PathType Container)) {
    Write-Host "[ERROR] frontend project dir not found: $FrontendDir (use -FrontendDir)." -ForegroundColor Red
    exit 1
}

function Invoke-PrepareBackendLocal {
    Write-Host "[INFO] Building backend locally (GOOS=linux GOARCH=amd64)..."
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        Write-Host "[ERROR] go not found; install Go or drop -Local." -ForegroundColor Red
        exit 1
    }

    # Ensure frontend dist exists (required by go:embed)
    $frontendDist = Join-Path (Join-Path $RepoRoot $FrontendDir) 'dist'
    if (-not (Test-Path $frontendDist -PathType Container)) {
        Write-Host "[INFO] frontend dist not found, building frontend locally..."
        if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
            Write-Host "[ERROR] npm not found; install Node or drop -Local." -ForegroundColor Red
            exit 1
        }
        Push-Location (Join-Path $RepoRoot $FrontendDir)
        try {
            if (-not (Test-Path (Join-Path (Get-Location) 'node_modules'))) {
                Write-Host "[INFO] node_modules missing, running npm ci..."
                & npm ci
                if ($LASTEXITCODE -ne 0) { throw "npm ci failed" }
            }
            Write-Host "[INFO] Building frontend locally (npm run build)..."
            & npm run build
            if ($LASTEXITCODE -ne 0) { throw "npm build failed" }
        }
        finally { Pop-Location }
    }

    # Copy frontend dist to embed path
    $embedDir = Join-Path (Join-Path $RepoRoot 'internal') 'webui\dist'
    Write-Host "[INFO] Copying frontend dist to embed path: internal\webui\dist"
    if (Test-Path $embedDir) { Remove-Item $embedDir -Recurse -Force }
    Copy-Item $frontendDist $embedDir -Recurse

    # GOCACHE 兜底
    if (-not $env:GOCACHE -or $env:GOCACHE -eq "off") {
        $env:GOCACHE = Join-Path $env:TEMP "go-build-cache"
        New-Item -ItemType Directory -Force -Path $env:GOCACHE | Out-Null
    }

    Push-Location $RepoRoot
    try {
        $env:GOOS = "linux"; $env:GOARCH = "amd64"; $env:CGO_ENABLED = "0"
        & go build -trimpath -buildvcs=false -ldflags "-s -w" -o bin/dockops ./cmd/dockops
        if ($LASTEXITCODE -ne 0) { throw "go build failed" }
    }
    finally {
        Pop-Location
        Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
    }
    Write-Host "[INFO] backend binary generated (linux/amd64): bin\dockops"
}

function Invoke-PrepareFrontendLocal {
    $dist = Join-Path (Join-Path $RepoRoot $FrontendDir) 'dist'
    if (Test-Path $dist) {
        Write-Host "[INFO] frontend dist exists, reuse: $FrontendDir\dist"
        return
    }
    if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
        Write-Host "[ERROR] npm not found; install Node or drop -Local." -ForegroundColor Red
        exit 1
    }
    Push-Location (Join-Path $RepoRoot $FrontendDir)
    try {
        if (-not (Test-Path (Join-Path (Get-Location) 'node_modules'))) {
            Write-Host "[INFO] node_modules missing, running npm ci..."
            & npm ci
            if ($LASTEXITCODE -ne 0) { throw "npm ci failed" }
        }
        Write-Host "[INFO] Building frontend locally (npm run build)..."
        & npm run build
        if ($LASTEXITCODE -ne 0) { throw "npm build failed" }
    }
    finally { Pop-Location }
    Write-Host "[INFO] frontend dist generated: $FrontendDir\dist"
}

function Get-ImageRef([string]$Name) {
    if ($Registry) { return "$Registry/${Name}:$Tag" }
    return "${Name}:$Tag"
}

# --provenance only supported by BuildKit/buildx; legacy builder creates no attestation anyway
$script:HasProvenance = [bool](& docker build --help 2>$null | Select-String -Quiet '--provenance')

function Invoke-BuildImage([string]$Dockerfile, [string]$Ref, [string[]]$ExtraArgs = @()) {
    Write-Host "[INFO] Building image: $Ref"
    $dockerArgs = @("build")
    if ($script:HasProvenance) { $dockerArgs += "--provenance=false" }
    $dockerArgs += @("-f", (Join-Path $ScriptDir $Dockerfile), "-t", $Ref, "--load")
    if ($NoCache)  { $dockerArgs += "--no-cache" }
    if ($Platform) { $dockerArgs += @("--platform", $Platform) }
    $dockerArgs += $ExtraArgs
    $dockerArgs += $RepoRoot
    & docker @dockerArgs
    if ($LASTEXITCODE -ne 0) { throw "docker build failed: $Ref" }
}

function Invoke-PushImage([string]$Ref) {
    Write-Host "[INFO] Pushing image: $Ref"
    & docker push $Ref
    if ($LASTEXITCODE -ne 0) { throw "docker push failed: $Ref" }
}

if ($Local) {
    if ($Backend)  { Invoke-PrepareBackendLocal }
    if ($Frontend) { Invoke-PrepareFrontendLocal }
}

$BackendRef  = Get-ImageRef $BackendImage
$FrontendRef = Get-ImageRef $FrontendImage
$AgentRef    = Get-ImageRef $AgentImage

if ($Backend)  { Invoke-BuildImage $BackendDockerfile  $BackendRef }
if ($Frontend) { Invoke-BuildImage $FrontendDockerfile $FrontendRef }
if ($Agent)    { Invoke-BuildImage $AgentDockerfile    $AgentRef }

if ($Push) {
    if ($Backend)  { Invoke-PushImage $BackendRef }
    if ($Frontend) { Invoke-PushImage $FrontendRef }
    if ($Agent)    { Invoke-PushImage $AgentRef }
}

Write-Host ""
Write-Host "[INFO] Done."
if ($Backend)  { Write-Host "  backend : $BackendRef" }
if ($Frontend) { Write-Host "  frontend: $FrontendRef" }
if ($Agent)    { Write-Host "  agent   : $AgentRef" }
exit 0
