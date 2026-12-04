// Command dockops-agent runs on each managed Docker node. It reports host
// metrics every 15 seconds and holds a persistent outbound websocket tunnel
// to the platform: all Docker control traffic (container/image/volume/
// network operations, terminals, logs) is forwarded over this tunnel to the
// node's local docker.sock. No inbound ports and no SSH access are needed.
//
// Configuration comes from flags or environment variables (flags win):
//
//	DOCKOPS_PLATFORM_URL / -platform
//	DOCKOPS_NODE_ID      / -node-id
//	DOCKOPS_TOKEN        / -token  (or the token file)
//	DOCKOPS_TOKEN_FILE   / -token-file
//	DOCKOPS_DOCKER_SOCK  / -sock
//	DOCKOPS_INTERVAL     / -interval
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
	// 把 IANA 时区库嵌入二进制（约 450KB）：agent 运行镜像不安装 tzdata，
	// TZ=Asia/Shanghai 才能真正生效（否则 Go 找不到 zoneinfo 回退 UTC）。
	_ "time/tzdata"

	"github.com/cliffdev/dockops/internal/agent"
)

const defaultSock = "/var/run/docker.sock"

func main() {
	var (
		platformURL string
		nodeID      int64
		token       string
		tokenFile   string
		sockPath    string
		interval    time.Duration
	)
	flag.StringVar(&platformURL, "platform", envOr("DOCKOPS_PLATFORM_URL", ""), "Platform URL (e.g. https://dockops.internal)")
	flag.Int64Var(&nodeID, "node-id", envInt64("DOCKOPS_NODE_ID", 0), "Node ID assigned by the platform")
	flag.StringVar(&token, "token", envOr("DOCKOPS_TOKEN", ""), "Bearer token (overrides the token file)")
	flag.StringVar(&tokenFile, "token-file", envOr("DOCKOPS_TOKEN_FILE", "/etc/dockops-agent/token"), "Token file path")
	flag.StringVar(&sockPath, "sock", envOr("DOCKOPS_DOCKER_SOCK", defaultSock), "Local docker socket path")
	flag.DurationVar(&interval, "interval", envDuration("DOCKOPS_INTERVAL", 15*time.Second), "Reporting interval")
	flag.Parse()

	if platformURL == "" {
		log.Fatal("-platform is required")
	}
	if nodeID == 0 {
		log.Fatal("-node-id is required")
	}

	// Token: flag overrides the token file
	if token == "" {
		b, err := os.ReadFile(tokenFile)
		if err != nil {
			log.Fatalf("read token file: %v (pass -token or mount the token at %s)", err, tokenFile)
		}
		token = string(b)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	// Version negotiation on first connect (best-effort, informational).
	reporter := agent.NewReporter(platformURL, nodeID, token)
	if cap, err := reporter.Negotiate(ctx); err != nil {
		log.Printf("negotiation failed (continuing anyway): %v", err)
	} else {
		log.Printf("platform capability: mode=%s", cap.Mode)
	}

	// Metrics heartbeat loop (also the platform's liveness signal).
	collect := func(prev *agent.CpuSample) (*agent.MetricsSnapshot, *agent.CpuSample, error) {
		snap, prevOut, err := agent.Collect(prev)
		return snap, &prevOut, err
	}
	go reporter.HeartbeatLoop(ctx, interval, collect)

	// Control-plane tunnel: persistent WS, streams bridged to docker.sock.
	tunnel := &agent.TunnelClient{
		PlatformURL: platformURL,
		NodeID:      nodeID,
		Token:       token,
		SockPath:    sockPath,
	}
	go func() {
		if err := tunnel.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("agent tunnel stopped: %v", err)
		}
	}()

	log.Printf("dockops-agent v%s started: node=%d platform=%s sock=%s interval=%s",
		agent.AgentVersion, nodeID, platformURL, sockPath, interval)

	<-ctx.Done()
	log.Println("shutting down...")
	fmt.Fprintln(os.Stderr, "bye")
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt64(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}
