# ---- 1. frontend build (Vue 3 + vite) ----
FROM node:22-alpine AS frontend
WORKDIR /src/frontend
ARG NPM_REGISTRY=https://registry.npmmirror.com
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --registry=${NPM_REGISTRY} --prefer-offline
COPY frontend/ ./
RUN npm run build

# ---- 2. backend build (Go, SPA embedded) ----
FROM golang:1.27.4-alpine AS builder
# 国内网络默认走 goproxy.cn；海外构建可用 --build-arg GOPROXY=https://proxy.golang.org,direct 覆盖
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# H18: embed the real SPA build into the single binary.
COPY --from=frontend /src/frontend/dist ./internal/webui/dist
RUN CGO_ENABLED=0 go build -o /dockops ./cmd/dockops

# ---- 3. runtime ----
FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /dockops /dockops
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/health || exit 1
ENTRYPOINT ["/dockops"]
