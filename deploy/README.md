# dockops 镜像构建与打包脚本

本目录提供 dockops **前后端拆分**的 Docker 镜像本地构建与打包能力，脚本兼容 **Windows / Linux / macOS**，并支持「仅打包」与「打包并上传（push）」两种模式。

## 目录结构

```
deploy/
├── Dockerfile.backend            # 后端镜像（源码模式）：前端构建 + Go 编译 → alpine（dockops-server，API + 内嵌 SPA）
├── Dockerfile.frontend            # 前端镜像（源码模式）：node 构建 dist → nginx 托管（dockops-frontend）
├── Dockerfile.backend.prebuild   # 后端镜像（本地产物模式）：直接复制本机交叉编译的 dockops 二进制
├── Dockerfile.frontend.prebuild  # 前端镜像（本地产物模式）：直接复制本机 dist
├── agent/
│   ├── Dockerfile                # 节点 agent 镜像（dockops-agent，节点以容器方式接入）
│   └── docker-compose.agent.yml   # 节点 agent 接入示例
├── build.sh                      # Linux / macOS / Git Bash 构建脚本
├── build.bat                     # Windows cmd 入口（转发到 build.ps1）
├── build.ps1                     # Windows PowerShell 构建脚本
└── README.md
```

> 构建上下文为仓库根目录，根目录 `.dockerignore` 排除了 `.git`、`frontend/node_modules` 等，减小构建上下文并防止泄露。注意 `bin/dockops`（`--local` 模式后端产物）、`frontend/dist`（`--local` 模式前端产物）、`internal/webui/dist`（go:embed 路径）与 `deploy/agent/` 必须能被 COPY，不可加入排除清单。

## 前置要求

- Docker Desktop（Win/mac）或 Docker Engine（Linux），且 daemon 已启动（脚本会预检）
- 源码模式需 buildx 插件（BuildKit）：Docker Desktop 自带 `resources\cli-plugins\docker-buildx.exe`，若 `docker buildx version` 报 unknown command，复制到用户级插件目录即可（无需联网下载、无需管理员权限）：
  ```powershell
  # Windows
  mkdir -Force "$env:USERPROFILE\.docker\cli-plugins" | Out-Null
  Copy-Item "C:\Program Files\Docker\Docker\resources\cli-plugins\docker-buildx.exe" `
            "$env:USERPROFILE\.docker\cli-plugins\"
  ```
  ```bash
  # Git Bash
  mkdir -p ~/.docker/cli-plugins
  cp "/c/Program Files/Docker/Docker/resources/cli-plugins/docker-buildx.exe" ~/.docker/cli-plugins/
  ```
- 打包并上传前，先登录私有仓库：`docker login <registry>`

## 构建缓存与加速

源码模式 Dockerfile 使用 BuildKit 缓存挂载（`RUN --mount=type=cache`），依赖下载与编译缓存放 daemon 侧持久卷，跨构建复用：

- 后端：`/go/pkg/mod`（Go 模块）+ `/root/.cache/go-build`（编译缓存）。**改源码或 go.sum 变更后不会重新联网下载模块**，且增量编译只重编受影响包
- 前端：`/root/.npm`（npm 缓存，配合 `--prefer-offline`）。lock 文件变更重装时优先用本地缓存包

缓存由 `docker builder prune` 管理（层缓存 + cache mount 卷一并清理）；日常无需手动干预。`--local` 模式不涉及上述语法，buildx 缺失时仍可构建。

> 基础镜像（golang/node/alpine/nginx）本地已有即不会重复拉取；若 docker.io 直连超时，可经国内加速源手动拉取后 retag，例如：
> `docker pull docker.1ms.run/library/nginx:1.31.2-alpine && docker tag docker.1ms.run/library/nginx:1.31.2-alpine nginx:1.31.2-alpine`

## 快速开始

### Linux / macOS / Git Bash

```bash
cd deploy
chmod +x build.sh
./build.sh                 # 构建后端 + 前端 + agent 三个镜像（tag=v+yyyyMMddHH）
```

### Windows（PowerShell，推荐）

```powershell
cd deploy
.\build.ps1                # 构建后端 + 前端 + agent 三个镜像（tag=v+yyyyMMddHH）
```

### Windows（cmd）

```bat
cd deploy
build.bat                  # 等价于调用 build.ps1
```

## 参数说明

三种脚本参数语义一致，仅语法略有差异（bash 用 `--tag`，PowerShell 用 `-Tag`）。

| 参数 | bash | PowerShell | 说明 |
|------|------|------------|------|
| 目标 | `--backend` / `--frontend` / `--agent` / `--all` | `-Backend` / `-Frontend` / `-Agent` / `-All` | 默认构建后端 + 前端 + agent 三个镜像 |
| 标签 | `-t, --tag` | `-Tag` | 镜像 tag，默认构建时刻时间戳 `v+yyyyMMddHH`（如 `v2026092719`） |
| 仓库前缀 | `-r, --registry` | `-Registry` | 如 `harbor.example.com/cc` |
| 上传 | `-p, --push, --upload` | `-Push` | 构建后 push 到仓库 |
| 平台 | `--platform` | `-Platform` | 如 `linux/amd64`，默认宿主架构 |
| 前端目录 | `--frontend-dir` | `-FrontendDir` | 前端工程目录，默认 `frontend` |
| 本地产物 | `--local, --prebuilt` | `-Local`（别名 `-Prebuilt`） | 复用本机 dist / 二进制直接打镜像，跳过镜像内编译，加速 |
| 无缓存 | `--no-cache` | `-NoCache` | 构建时不使用缓存 |
| 镜像名 | `--backend-image` / `--frontend-image` / `--agent-image` | `-BackendImage` / `-FrontendImage` / `-AgentImage` | 默认 `dockops-server` / `dockops-frontend` / `dockops-agent` |

## 常用示例

```bash
# 仅构建后端（指定版本）
./build.sh --backend -t v1.0.0

# 仅构建前端
./build.sh --frontend

# 仅构建节点 agent 镜像
./build.sh --agent

# 构建并推送到私有 Harbor
./build.sh -r harbor.example.com/cc -p

# 构建平台为 linux/amd64 且不使用缓存
./build.sh --platform linux/amd64 --no-cache
```

```powershell
# PowerShell 等价写法
.\build.ps1 -Backend -Tag v1.0.0
.\build.ps1 -Frontend
.\build.ps1 -Registry harbor.example.com/cc -Push
```

## 本地产物模式（加速打包）

默认源码模式会在镜像内执行 `go build` / `npm run build`，首次需拉取 `golang:1.27.4-alpine`、`node:22-alpine` 大镜像。若本地已有构建环境，用 `--local` 直接复用本机产物：

- 前端：复用 `frontend/dist`（不存在则自动 `npm ci`（node_modules 缺失时）+ `npm run build`）
- 后端：自动构建前端 dist → 复制到 `internal/webui/dist`（go:embed 需要）→ 交叉编译 `GOOS=linux GOARCH=amd64` 生成 `bin/dockops`（确保目标平台一致）

```bash
./build.sh --local            # 本地产物模式，只拉 alpine/nginx 轻量基础镜像
./build.sh --local -r harbor.example.com/cc -p
```

```powershell
.\build.ps1 -Local            # PowerShell 等价写法
```

> 后端每次交叉编译为 `linux/amd64`（避免误用本机架构旧产物），因此 `--local` 与 `--platform` 非 `linux/amd64` 组合会直接报错——如需其他平台请用源码模式；前端 `dist` 已存在则复用。构建默认附加 `--provenance=false` 以禁用 provenance attestation（该标志仅 BuildKit/buildx 环境支持，legacy builder 下自动省略，产物无差异）。
>
> 注意：后端 `--local` 模式会把 `frontend/dist` 复制到 `internal/webui/dist`（go:embed 路径），该目录下的产物是构建中间状态，不提交 git；如需还原，删除 `internal/webui/dist` 内的文件即可（仓库内仅保留开发占位 `index.html`）。

## 打包并上传

1. 登录仓库：
   ```bash
   docker login harbor.example.com
   ```
2. 构建并推送：
   ```bash
   ./build.sh -r harbor.example.com/cc -t v1.0.0 -p
   ```
   推送完成后镜像引用为：
   ```
   harbor.example.com/cc/dockops-server:v1.0.0
   harbor.example.com/cc/dockops-frontend:v1.0.0
   harbor.example.com/cc/dockops-agent:v1.0.0
   ```

## 运行与部署

后端通过环境变量配置（参考根目录 `.env.example`），无需挂载配置文件。前端镜像为独立 nginx 托管静态资源。

> 下方示例中的 `<tag>` 请替换为构建产出的实际标签（默认时间戳，如 `v2026092719`）。

### 容器手动运行

```bash
# 后端（API + 内嵌前端 SPA，单端口 8080）
# 必须设置 DOCKOPS_MASTER_KEY（AES-256 主密钥，openssl rand -hex 32 生成）
docker run -d --name dockops-server -p 8080:8080 \
  -e DOCKOPS_MASTER_KEY=<openssl-rand-hex-32> \
  -e DOCKOPS_DB_DSN=postgres://dockops:dockops@postgres:5432/dockops?sslmode=disable \
  dockops-server:<tag>

# 前端（独立 nginx 托管，需后端地址经 BACKEND_URL 指定）
docker run -d --name dockops-frontend -p 80:80 \
  -e BACKEND_URL=http://dockops-server:8080 \
  dockops-frontend:<tag>

# 节点 agent（容器方式接入，无入站端口，仅做出站连接）
docker run -d --name dockops-agent --restart=unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -e DOCKOPS_PLATFORM_URL=https://dockops.internal \
  -e DOCKOPS_NODE_ID=1 \
  -e DOCKOPS_TOKEN=<平台创建节点时返回的 token> \
  dockops-agent:<tag>
```

### docker-compose 示例（后端 + 前端 + PostgreSQL）

```yaml
# compose.yml
services:
  postgres:
    image: postgres:15-alpine
    environment:
      POSTGRES_USER: dockops
      POSTGRES_PASSWORD: "${DB_PASSWORD:?请设置}"
      POSTGRES_DB: dockops
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U dockops"]
      interval: 5s
      timeout: 3s
      retries: 10

  api:
    image: dockops-server:${CC_TAG}
    depends_on:
      postgres:
        condition: service_healthy
    environment:
      DOCKOPS_HTTP_ADDR: ":8080"
      DOCKOPS_DB_DSN: "postgres://dockops:${DB_PASSWORD}@postgres:5432/dockops?sslmode=disable"
      DOCKOPS_MASTER_KEY: "${DOCKOPS_MASTER_KEY:?请设置}"
      DOCKOPS_AGENT_IMAGE: "dockops-agent:${CC_TAG}"
    ports:
      - "8080:8080"
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8080/health"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 10s

  frontend:
    image: dockops-frontend:${CC_TAG}
    environment:
      BACKEND_URL: "http://api:8080"
    ports:
      - "80:80"
    depends_on: [api]

volumes:
  pgdata:
```

> `CC_TAG` 与构建产出的 tag 保持一致，如 `export CC_TAG=v2026092719`。
> 完整环境变量清单见根目录 `.env.example`，数据库迁移入口为 `internal/db/migrations/`。

### 节点 agent 接入

节点上以容器方式运行 agent（无需 SSH、无需开放入站端口），详见 `deploy/agent/docker-compose.agent.yml` 示例。平台侧通过 `DOCKOPS_AGENT_IMAGE` 环境变量控制创建节点后展示的镜像名，须与构建产出的 agent 镜像一致。

## 常见问题

- **前端 `npm ci` 或后端 `go mod download` 卡住**：默认已走 npmmirror / goproxy.cn，海外环境按上文覆盖为官方源。
- **构建多架构（如 amd64）时本机为 arm**：需 `docker buildx` 与 QEMU，并在脚本加 `--platform linux/amd64`；注意 `--local` 模式仅支持 `linux/amd64`。
- **Windows 下 `.\build.ps1` 报执行策略错误**：改用 `build.bat`，或以 `powershell -ExecutionPolicy Bypass -File build.ps1` 运行。
- **`--local` 模式下后端二进制架构不对**：脚本每次都会交叉编译 `linux/amd64`，无需担心旧产物；前端如需重新构建，删除 `frontend/dist` 后重跑即可。
- **后端容器启动即退出**：确认 `DOCKOPS_MASTER_KEY` 已设置（64 个 hex 字符 = 32 字节 AES-256 主密钥），`DOCKOPS_DB_DSN` 可达，日志见 `docker logs dockops-server`。
- **后端健康检查失败**：健康检查请求容器内 `http://127.0.0.1:8080/health`，若 `DOCKOPS_HTTP_ADDR` 监听端口不是 8080 会失败，请保持一致或调整编排。
- **构建时 `docker.io` 拉取超时**：当前 Docker 未配置镜像加速。可按上文「构建缓存与加速」经国内源拉取后 retag，或在 `daemon.json` 加 `"registry-mirrors": ["https://docker.1ms.run"]` 后重启 Docker。
