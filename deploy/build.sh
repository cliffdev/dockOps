#!/usr/bin/env bash
# =============================================================================
# dockops 镜像构建与打包脚本（适用于 Linux / macOS / Git Bash）
# 用法：./build.sh [选项]   （详见 --help 或 README.md）
# =============================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

# 默认值（tag 默认取构建时刻时间戳，格式 v+yyyyMMddHH，如 v2026092719）
TAG="v$(date +%Y%m%d%H)"
REGISTRY="swr.cn-south-1.myhuaweicloud.com/cliffdev"
PLATFORM=""
NO_CACHE=""
DO_PUSH=0
LOCAL_BUILD=0
BACKEND_IMAGE="dockops-server"
FRONTEND_IMAGE="dockops-frontend"
AGENT_IMAGE="dockops-agent"
FRONTEND_DIR="frontend"
BUILD_BACKEND=0
BUILD_FRONTEND=0
BUILD_AGENT=0

BACKEND_DOCKERFILE="Dockerfile.backend"
FRONTEND_DOCKERFILE="Dockerfile.frontend"
AGENT_DOCKERFILE="agent/Dockerfile"

info()  { printf '[INFO] %s\n' "$*"; }
warn()  { printf '[WARN] %s\n' "$*"; }
error() { printf '[ERROR] %s\n' "$*" >&2; }

# --provenance 仅 BuildKit/buildx 支持；legacy builder 本就不产出 attestation，省略即可
if docker build --help 2>/dev/null | grep -q -- --provenance; then
  PROVENANCE_ARGS=(--provenance=false)
else
  PROVENANCE_ARGS=()
fi

usage() {
  cat <<'EOF'
用法: ./build.sh [选项]

目标（默认构建后端 + 前端 + agent 三个镜像）:
  --backend              仅构建后端镜像（dockops-server，API + 内嵌前端 SPA）
  --frontend             仅构建前端镜像（dockops-frontend，nginx 独立托管）
  --agent                仅构建节点 agent 镜像（dockops-agent）
  --all                  构建全部三个镜像（默认）

镜像参数:
  -t, --tag TAG          镜像标签（默认 v+yyyyMMddHH，即构建时刻时间戳，如 v2026092719）
  -r, --registry URL     镜像仓库前缀，如 registry.cn-hangzhou.aliyuncs.com/ns
      --backend-image    后端镜像名（默认 dockops-server）
      --frontend-image   前端镜像名（默认 dockops-frontend）
      --agent-image      agent 镜像名（默认 dockops-agent）
      --frontend-dir DIR 前端工程目录（默认 frontend）
      --platform P       目标平台，如 linux/amd64（默认宿主原生架构）

打包并上传:
  -p, --push, --upload   构建后推送到镜像仓库（需 -r 指定仓库并先 docker login）

构建选项:
      --local, --prebuilt  本地产物模式：前端直接复制本机 dist，后端复制本机交叉编译的二进制，
                           跳过 node/golang 大镜像与镜像内编译，显著加速打包
      --no-cache           构建时不使用缓存
  -h, --help               显示帮助

示例:
  ./build.sh                                  # 源码模式构建后端 + 前端 + agent 镜像
  ./build.sh --local                           # 本地产物模式：复用 dist / 本地二进制，加速打包
  ./build.sh --backend -t v1.0.0              # 仅构建后端
  ./build.sh --frontend --local                # 仅构建前端镜像（复用本地 dist）
  ./build.sh --agent                           # 仅构建 agent 镜像
  ./build.sh -r harbor.example.com/cc -p      # 构建并推送到私有仓库
  ./build.sh --platform linux/amd64 --no-cache
EOF
}

# 需要参数值的选项统一在此取值，避免 set -u 下取空 $2 报错难懂
need_value() {
  if [[ $# -lt 2 || -z "$2" ]]; then
    error "选项 $1 需要一个非空参数值。"
    exit 1
  fi
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --backend)  BUILD_BACKEND=1; shift ;;
    --frontend) BUILD_FRONTEND=1; shift ;;
    --agent)    BUILD_AGENT=1; shift ;;
    --all)      BUILD_BACKEND=1; BUILD_FRONTEND=1; BUILD_AGENT=1; shift ;;
    -t|--tag)   need_value "$@"; TAG="$2"; shift 2 ;;
    -r|--registry) need_value "$@"; REGISTRY="$2"; shift 2 ;;
    --backend-image)  need_value "$@"; BACKEND_IMAGE="$2"; shift 2 ;;
    --frontend-image) need_value "$@"; FRONTEND_IMAGE="$2"; shift 2 ;;
    --agent-image)    need_value "$@"; AGENT_IMAGE="$2"; shift 2 ;;
    --frontend-dir)   need_value "$@"; FRONTEND_DIR="$2"; shift 2 ;;
    --platform) need_value "$@"; PLATFORM="$2"; shift 2 ;;
    --local|--prebuilt) LOCAL_BUILD=1; shift ;;
    --no-cache) NO_CACHE="--no-cache"; shift ;;
    -p|--push|--upload) DO_PUSH=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) error "未知参数: $1"; usage; exit 1 ;;
  esac
done

# 未指定目标时默认构建全部
if [[ "$BUILD_BACKEND" -eq 0 && "$BUILD_FRONTEND" -eq 0 && "$BUILD_AGENT" -eq 0 ]]; then
  BUILD_BACKEND=1
  BUILD_FRONTEND=1
  BUILD_AGENT=1
fi

# 去掉 registry 末尾斜杠，避免生成双斜杠
REGISTRY="${REGISTRY%/}"

if [[ -z "$TAG" ]]; then
  error "镜像标签不能为空（-t/--tag）。"
  exit 1
fi

# 前置检查
if ! command -v docker >/dev/null 2>&1; then
  error "未检测到 docker 命令，请先安装 Docker Desktop / Docker Engine。"
  exit 1
fi

if ! docker info >/dev/null 2>&1; then
  error "docker daemon 不可达，请确认 Docker Desktop / Docker Engine 已启动。"
  exit 1
fi

# 源码模式 Dockerfile 使用 BuildKit 缓存挂载语法（RUN --mount=type=cache），
# legacy builder 无法解析会报晦涩语法错，故预检 buildx 插件；
# --local 模式 Dockerfile 无该语法，缺失时仅告警仍可构建
if ! docker buildx version >/dev/null 2>&1; then
  if [[ "$LOCAL_BUILD" -eq 1 ]]; then
    warn "buildx 插件不可用；--local 模式不受影响（Dockerfile 未用缓存挂载语法）。"
  else
    error "buildx 插件不可用：源码模式 Dockerfile 需要 BuildKit（RUN --mount=type=cache）。"
    error "修复（Docker Desktop，无需联网下载）："
    error '  mkdir -p ~/.docker/cli-plugins && cp "/c/Program Files/Docker/Docker/resources/cli-plugins/docker-buildx.exe" ~/.docker/cli-plugins/'
    exit 1
  fi
fi

if [[ "$DO_PUSH" -eq 1 && -z "$REGISTRY" ]]; then
  warn "未指定 -r/--registry，将推送到镜像名默认仓库（请确认已执行 docker login）。"
fi

# 本地产物模式：切换轻量 Dockerfile，跳过镜像内编译
if [[ "$LOCAL_BUILD" -eq 1 ]]; then
  BACKEND_DOCKERFILE="Dockerfile.backend.prebuild"
  FRONTEND_DOCKERFILE="Dockerfile.frontend.prebuild"
  # 本地二进制固定交叉编译为 linux/amd64，与显式指定的其他目标平台冲突
  if [[ -n "$PLATFORM" && "$PLATFORM" != "linux/amd64" ]]; then
    error "--local 模式后端二进制固定为 linux/amd64，与 --platform $PLATFORM 不一致；如需其他平台请用源码模式。"
    exit 1
  fi
fi

if [[ "$BUILD_FRONTEND" -eq 1 && ! -d "${REPO_ROOT}/${FRONTEND_DIR}" ]]; then
  error "前端工程目录不存在: ${FRONTEND_DIR}（可用 --frontend-dir 指定）。"
  exit 1
fi

# 准备后端本地二进制：先构建前端 dist，再嵌入到 internal/webui/dist，最后交叉编译 Go 二进制
prepare_backend_local() {
  info "本地交叉编译后端（GOOS=linux GOARCH=amd64，确保目标平台一致）..."
  if ! command -v go >/dev/null 2>&1; then
    error "缺少 go 命令，无法本地编译后端；请安装 Go 或改用源码模式（去掉 --local）。"
    exit 1
  fi

  # 确保前端 dist 存在（go:embed 需要）
  local frontend_dist="${REPO_ROOT}/${FRONTEND_DIR}/dist"
  if [[ ! -d "$frontend_dist" ]]; then
    info "前端 dist 不存在，先本地构建前端..."
    if ! command -v npm >/dev/null 2>&1; then
      error "缺少 npm 命令，无法本地构建前端；请安装 Node 或改用源码模式（去掉 --local）。"
      exit 1
    fi
    (
      cd "${REPO_ROOT}/${FRONTEND_DIR}"
      if [[ ! -d node_modules ]]; then
        info "node_modules 缺失，先执行 npm ci..."
        npm ci
      fi
      info "本地构建前端（npm run build）..."
      npm run build
    )
  fi

  # 将前端 dist 复制到 go:embed 路径
  local embed_dir="${REPO_ROOT}/internal/webui/dist"
  info "将前端 dist 复制到嵌入路径: internal/webui/dist"
  rm -rf "$embed_dir"
  cp -r "$frontend_dist" "$embed_dir"

  # GOCACHE 兑底：部分机器未定义 %LocalAppData% 或 GOCACHE=off，go build 直接报
  # "build cache is required"——仅当无可用值时指到临时目录，不改用户既有配置
  if [[ -z "${GOCACHE:-}" || "${GOCACHE}" == "off" ]]; then
    export GOCACHE="${TMPDIR:-/tmp}/go-build-cache"
    mkdir -p "$GOCACHE"
  fi

  (
    cd "${REPO_ROOT}"
    GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
      go build -trimpath -buildvcs=false -ldflags "-s -w" -o bin/dockops ./cmd/dockops
  )
  info "后端二进制已生成（linux/amd64）: bin/dockops"
}

# 准备前端本地产物：已存在则复用，否则按需 npm ci + npm run build
prepare_frontend_local() {
  local dist="${REPO_ROOT}/${FRONTEND_DIR}/dist"
  if [[ -d "$dist" ]]; then
    info "前端 dist 已存在，直接复用: ${FRONTEND_DIR}/dist"
    return 0
  fi
  if ! command -v npm >/dev/null 2>&1; then
    error "缺少 npm 命令，无法本地构建前端；请安装 Node 或改用源码模式（去掉 --local）。"
    exit 1
  fi
  (
    cd "${REPO_ROOT}/${FRONTEND_DIR}"
    if [[ ! -d node_modules ]]; then
      info "node_modules 缺失，先执行 npm ci..."
      npm ci
    fi
    info "本地构建前端（npm run build）..."
    npm run build
  )
  info "前端产物已生成: ${FRONTEND_DIR}/dist"
}

image_ref() {
  local name="$1"
  if [[ -n "$REGISTRY" ]]; then
    printf '%s/%s:%s' "$REGISTRY" "$name" "$TAG"
  else
    printf '%s:%s' "$name" "$TAG"
  fi
}

build_image() {
  local dockerfile="$1" ref="$2"
  shift 2
  # ${arr[@]+...} 兼容 macOS bash 3.2：set -u 下展开空数组会报 unbound variable
  local -a args=(build ${PROVENANCE_ARGS[@]+"${PROVENANCE_ARGS[@]}"} --file "${SCRIPT_DIR}/${dockerfile}" --tag "$ref" --load)
  [[ -n "$NO_CACHE" ]] && args+=(--no-cache)
  [[ -n "$PLATFORM" ]] && args+=(--platform "$PLATFORM")
  args+=("$@")
  args+=("$REPO_ROOT")
  info "构建镜像: $ref"
  docker "${args[@]}"
}

push_image() {
  local ref="$1"
  info "推送镜像: $ref"
  docker push "$ref"
}

if [[ "$LOCAL_BUILD" -eq 1 ]]; then
  if [[ "$BUILD_BACKEND" -eq 1 ]]; then prepare_backend_local; fi
  if [[ "$BUILD_FRONTEND" -eq 1 ]]; then prepare_frontend_local; fi
fi

BACKEND_REF="$(image_ref "$BACKEND_IMAGE")"
FRONTEND_REF="$(image_ref "$FRONTEND_IMAGE")"
AGENT_REF="$(image_ref "$AGENT_IMAGE")"

if [[ "$BUILD_BACKEND" -eq 1 ]]; then
  build_image "$BACKEND_DOCKERFILE" "$BACKEND_REF"
fi

if [[ "$BUILD_FRONTEND" -eq 1 ]]; then
  build_image "$FRONTEND_DOCKERFILE" "$FRONTEND_REF"
fi

if [[ "$BUILD_AGENT" -eq 1 ]]; then
  build_image "$AGENT_DOCKERFILE" "$AGENT_REF"
fi

if [[ "$DO_PUSH" -eq 1 ]]; then
  if [[ "$BUILD_BACKEND" -eq 1 ]]; then push_image "$BACKEND_REF"; fi
  if [[ "$BUILD_FRONTEND" -eq 1 ]]; then push_image "$FRONTEND_REF"; fi
  if [[ "$BUILD_AGENT" -eq 1 ]]; then push_image "$AGENT_REF"; fi
fi

echo ""
info "完成。"
if [[ "$BUILD_BACKEND" -eq 1 ]]; then printf '  后端镜像 : %s\n' "$BACKEND_REF"; fi
if [[ "$BUILD_FRONTEND" -eq 1 ]]; then printf '  前端镜像 : %s\n' "$FRONTEND_REF"; fi
if [[ "$BUILD_AGENT" -eq 1 ]]; then printf '  Agent镜像 : %s\n' "$AGENT_REF"; fi
exit 0
