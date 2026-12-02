package dockershim

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/cliffdev/dockops/internal/agentmux"
	"github.com/moby/moby/client"
)

// ConnDialer produces one net.Conn to a node's docker.sock. The agent-tunnel
// implementation opens a multiplexed stream; tests use in-memory pipes.
type ConnDialer interface {
	DialConn(ctx context.Context) (net.Conn, error)
}

// EngineForwarder creates a Docker SDK client whose HTTP connections are
// dialed through a ConnDialer (agent tunnel stream). Replaces the former
// SSH-tunnel forwarder; the Docker-facing behaviour is identical.
type EngineForwarder struct {
	dialer     ConnDialer
	Docker     *client.Client
	httpClient *http.Client
}

// dialTimeout bounds one tunnel stream open (agent dial + ack).
const dialTimeout = 10 * time.Second

// NewEngineForwarder builds a Docker client that opens a fresh tunnel stream
// per HTTP connection — same one-connection-per-stream discipline the SSH
// forwarder had (H14): concurrent HTTP streams must never share a stream.
func NewEngineForwarder(dialer ConnDialer) (*EngineForwarder, error) {
	if dialer == nil {
		return nil, fmt.Errorf("tunnel dialer not available")
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dctx, cancel := context.WithTimeout(ctx, dialTimeout)
			defer cancel()
			return dialer.DialConn(dctx)
		},
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	httpClient := &http.Client{Transport: transport}

	dockerClient, err := client.NewClientWithOpts(
		// Order matters: WithHost rewrites the dialer of an *http.Transport
		// (sockets.ConfigureTransport) to dial the host over TCP. Passing the
		// tunnel HTTP client last keeps our DialContext in place; otherwise
		// every request resolves "dockops.local" via DNS and the tunnel is
		// never used.
		client.WithHost("http://dockops.local"),
		client.WithHTTPClient(httpClient),
		client.WithAPIVersionNegotiation(),
	)
	if err != nil {
		return nil, fmt.Errorf("create docker client: %w", err)
	}
	return &EngineForwarder{dialer: dialer, Docker: dockerClient, httpClient: httpClient}, nil
}

// Ping tests the Docker connection by pinging the engine.
func (f *EngineForwarder) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := f.Docker.Ping(ctx, client.PingOptions{})
	return err
}

// HTTPClient exposes the tunnel-forwarded HTTP client for raw REST calls
// (stable endpoint surface, decoupled from SDK type churn).
func (f *EngineForwarder) HTTPClient() *http.Client {
	return f.httpClient
}

// Close releases idle HTTP connections. The underlying agent session stays
// connected — it is shared across requests.
func (f *EngineForwarder) Close() {
	if f == nil {
		return
	}
	if f.httpClient != nil {
		f.httpClient.CloseIdleConnections()
	}
}

// tunnelDialer adapts one live agentmux session to ConnDialer.
type tunnelDialer struct {
	sess *agentmux.Session
}

func (t tunnelDialer) DialConn(ctx context.Context) (net.Conn, error) {
	return t.sess.Open(ctx)
}

// SessionDialer wraps an agent tunnel session as a ConnDialer.
func SessionDialer(sess *agentmux.Session) ConnDialer { return tunnelDialer{sess: sess} }
