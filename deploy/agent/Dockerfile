# dockops-agent 节点接入镜像
#
# 构建（在仓库根目录）：
#   docker build -f deploy/agent/Dockerfile -t <your-registry>/dockops-agent:latest .
#
# 节点上运行（无需 SSH、无需在平台输入任何连接信息；agent 只做出站连接）：
#   docker run -d --name dockops-agent --restart=unless-stopped \
#     -v /var/run/docker.sock:/var/run/docker.sock:ro \
#     -e DOCKOPS_PLATFORM_URL=<平台地址,如 https://dockops.internal> \
#     -e DOCKOPS_NODE_ID=<平台创建节点时返回的 ID> \
#     -e DOCKOPS_TOKEN=<平台创建节点时返回的 token> \
#     <your-registry>/dockops-agent:latest
#
# 平台侧用 DOCKOPS_AGENT_IMAGE 控制创建节点后展示的镜像名。

FROM golang:1.27.4-alpine AS build
# 国内网络默认走 goproxy.cn；海外构建可用 --build-arg GOPROXY=https://proxy.golang.org,direct 覆盖
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/dockops-agent ./cmd/dockops-agent
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/dockops-agent ./cmd/dockops-agent

FROM alpine:3.20
# 证书从构建阶段复制：运行阶段不再联网 apk add（受限网络中会因
# Alpine CDN 拒绝而构建失败）。golang:*-alpine 自带 ca-certificates。
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/dockops-agent /usr/local/bin/dockops-agent
# 以 root 运行：agent 必须打开宿主机的 /var/run/docker.sock，而 socket 的
# 属组在不同环境不同（Docker Desktop 为 root:root 0660，Linux 通常为
# root:docker 0660）。镜像内固定的 uid 1000 无权读取，会导致隧道已连接但
# 所有 Docker 操作返回 "Cannot connect to the Docker daemon"。
ENTRYPOINT ["/usr/local/bin/dockops-agent"]
