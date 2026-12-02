# DockOps

DockOps 是面向企业内部多主机 Docker 集群的统一 Web 管理平台。它把 `docker` 命令行的日常操作收敛到浏览器：节点接入、容器全生命周期、镜像、数据卷、网络、实时监控、操作审计与 RBAC 权限控制。

连接模型采用 **Agent 单轨路线**：节点上运行 `dockops-agent` 容器，全部流量由节点出站连接平台——控制面经出站 WebSocket 隧道把平台的 Docker 操作桥接到本地 `docker.sock`，指标面由 Agent 主动上报宿主机指标。节点零入站端口、无 SSH。

## 功能特性

| 域 | 能力 |
|----|------|
| 节点 | Agent 容器接入、接入凭证轮换、连接测试、规格快照、编辑与删除 |
| 容器 | 列表/筛选/分页/CSV 导出、启停/重启/删除、批量操作、详情六页签、4 步创建向导（草稿持久化） |
| 日志/终端 | WebSocket 日志流（过滤/跟随/下载）、xterm.js 容器终端 |
| 镜像 | 跨节点列表、拉取（进度实时推送）、tar 上传、引用检查后删除 |
| 数据卷 | 列表、创建（local/nfs）、被引用时拒绝删除、卷数据只读打包导出（tar 下载） |
| 网络 | 列表、创建（bridge/macvlan/ipvlan）、有关联容器时拒绝删除 |
| 监控 | 宿主机与容器指标（15s 周期）、四类趋势图、容器 TOP 8、快照导出 |
| 通知 | 节点离线、磁盘水位等规则告警，通知中心与未读角标 |
| 审计 | 操作级 + 参数级留痕（脱敏后落库）、多维筛选、导出、按月分区滚删 |
| 系统设置 | 用户管理、角色与权限矩阵、环境范围、镜像仓库凭证（AES-256-GCM 加密） |

明确不做：Swarm/Kubernetes 编排、跨主机 overlay 网络、Compose 一键部署、多平台 Server 集群、公网 SaaS 化。

## 技术栈

- 后端：Go 1.27.4（标准库 `net/http` + chi 路由），`pgx/v5` 连接池
- 数据库：PostgreSQL 15（表统一 `ops_` 前缀，启动时自动执行迁移）
- Agent 隧道：WebSocket 上多路复用流，Agent 侧桥接本地 `docker.sock`
- 认证：JWT access + refresh（一次性轮换）、RSA-OAEP 登录密码传输加密、TOTP 两步验证、高危操作确认令牌
- 前端：Vue 3 + TypeScript + Vite + Pinia，手写 SVG 图表，xterm.js 终端
- 交付：多阶段 Docker 构建，前端产物 embed 进单一 Go 二进制

## 目录结构

```
cmd/dockops/          平台主程序
cmd/dockops-agent/    节点侧 Agent
internal/api/         路由、handler、RBAC 与审计接线
internal/server/      依赖装配、后台循环、优雅启停
internal/auth/        登录、JWT、限流、2FA、确认令牌
internal/rbac/        权限点注册表、角色矩阵、环境范围
internal/audit/       审计中间件、脱敏、写入与查询
internal/agentmux/    Agent WS 隧道多路复用与 docker.sock 桥接
internal/dockershim/  Docker Engine API 封装
internal/db/migrations/  数据库迁移（启动时自动执行）
frontend/             Vue 3 前端应用
deploy/               构建脚本与部署说明
```

## 快速开始

### 环境要求

- Go 1.27.4+、Node 22+（源码构建）
- PostgreSQL 15
- Docker（容器部署）与 buildx 插件

### 源码运行

```bash
# 1. 准备 PostgreSQL 15（迁移在应用启动时自动执行）
# 2. 构建前端
cd frontend && npm ci && npm run build

# 3. 构建（前端产物经 embed 打进单二进制）
cd .. && mkdir -p internal/webui/dist
cp -r frontend/dist/* internal/webui/dist/
go build -o dockops ./cmd/dockops

# 4. 启动（必须提供 32 字节主密钥与数据库连接串）
export DOCKOPS_MASTER_KEY=$(openssl rand -hex 32)
export DOCKOPS_DB_DSN='postgres://dockops:dockops@localhost:5432/dockops?sslmode=disable'
./dockops
# 访问 http://127.0.0.1:8080
```

初始管理员由种子数据提供：`admin@dockops.local`，首次部署后请立即修改密码。

### Docker 构建与部署

```bash
# 构建（Linux / macOS / Git Bash；Windows 用 build.ps1 / build.bat）
cd deploy && chmod +x build.sh && ./build.sh            # 后端 + 前端 + agent 三个镜像
./build.sh --backend -t v1.0.0                          # 仅构建后端并指定 tag
./build.sh --local                                      # 本地产物模式，跳过镜像内编译，加速打包
```

```bash
# 后端（API + 内嵌前端 SPA，单端口 8080）
docker run -d --name dockops-server -p 8080:8080 \
  -e DOCKOPS_MASTER_KEY=$(openssl rand -hex 32) \
  -e DOCKOPS_DB_DSN='postgres://dockops:dockops@postgres:5432/dockops?sslmode=disable' \
  dockops-server:<tag>

# 前端（可选：独立 nginx 托管静态资源；不部署则直接用后端内嵌页面）
docker run -d --name dockops-frontend -p 80:80 \
  -e BACKEND_URL=http://dockops-server:8080 \
  dockops-frontend:<tag>
```

### 节点接入（Agent）

在平台上创建节点后会返回接入命令，节点侧只需运行一个 Agent 容器：

```bash
docker run -d --name dockops-agent --restart=unless-stopped \
  -v /var/run/docker.sock:/var/run/docker.sock:ro \
  -e DOCKOPS_PLATFORM_URL=https://your-platform:8080 \
  -e DOCKOPS_NODE_ID=<平台返回的节点 ID> \
  -e DOCKOPS_TOKEN=<平台返回的接入令牌> \
  dockops-agent:<tag>
```

Agent 只做出站连接，凭证可在平台「节点管理」中随时轮换。

## 环境变量

### 平台（dockops-server）

| 变量 | 说明 |
|------|------|
| `DOCKOPS_MASTER_KEY` | 必填。AES-256-GCM 主密钥（64 位 hex，`openssl rand -hex 32` 生成），用于加密仓库凭证与 TOTP 密钥 |
| `DOCKOPS_DB_DSN` | 必填。PostgreSQL 连接串 |
| `DOCKOPS_TRUSTED_PROXIES` | 可选。反代环境下的可信代理网段 |

### 节点（dockops-agent）

| 变量 | 说明 |
|------|------|
| `DOCKOPS_PLATFORM_URL` | 必填。平台地址，Agent 据此建立出站连接 |
| `DOCKOPS_NODE_ID` | 必填。平台创建节点时返回的节点 ID |
| `DOCKOPS_TOKEN` | 必填。平台创建节点时返回的接入令牌 |

## 安全设计

- 服务端 RBAC 是唯一安全边界：25 个权限点、4 个内置角色、按环境（prod/staging/dev）限定范围
- 仓库凭证、TOTP 密钥均经 AES-256-GCM 加密落库，主密钥只来自环境变量，不写入日志与审计
- 删除类操作二次确认（确认令牌）；被引用资源拒绝删除并说明原因
- 审计日志只追加，参数脱敏后留痕，按月分区、180 天滚删
- 登录限流、refresh 令牌一次性轮换、Agent 凭证可随时重置

## 开发与测试

```bash
go build ./...                      # 编译
go vet ./...                        # 静态检查
go test ./... -short -count=1       # 单元测试（不需要数据库）
cd frontend && npm run test         # 前端测试（vitest）
```

集成测试使用 testcontainers 自动拉起 PostgreSQL 15，需要本机 Docker 可用。

## 相关链接

- 使用文档：https://www.cnblogs.com/cliffdev/p/23850398
- GitHub：https://github.com/cliffdev/dockOps
- Gitee：https://gitee.com/cliffdev/dockOps
