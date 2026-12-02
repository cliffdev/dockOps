package agent

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cliffdev/dockops/internal/agentmux"
	"github.com/gorilla/websocket"
)

// TunnelClient maintains a persistent outbound websocket connection to the
// platform's agent endpoint. Platform-initiated mux streams are bridged to
// the local unix socket (docker.sock), so all Docker control traffic flows
// through this single connection. Reconnects use exponential backoff.
type TunnelClient struct {
	PlatformURL string // e.g. "https://dockops.internal"
	NodeID      int64
	Token       string // Bearer token (same credential as metric reports)
	SockPath    string // local docker.sock, default /var/run/docker.sock

	// PingInterval and ReadDeadline default to 25s / 60s.
	PingInterval time.Duration
	ReadDeadline time.Duration
}

// wsProtocol converts an http(s) platform URL to the ws(s) agent endpoint.
func (t *TunnelClient) endpoint() (string, error) {
	u, err := url.Parse(strings.TrimSuffix(t.PlatformURL, "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid platform URL %q", t.PlatformURL)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("unsupported platform URL scheme %q", u.Scheme)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/api/v1/agent/ws"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// serveOnce dials, runs the mux dispatch loop until the connection dies.
func (t *TunnelClient) serveOnce(ctx context.Context) error {
	endpoint, err := t.endpoint()
	if err != nil {
		return err
	}
	header := http.Header{"Authorization": []string{"Bearer " + t.Token}}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, endpoint, header)
	if err != nil {
		return fmt.Errorf("dial %s: %w", endpoint, err)
	}
	defer conn.Close()

	pingInterval := t.PingInterval
	if pingInterval <= 0 {
		pingInterval = 25 * time.Second
	}
	readDeadline := t.ReadDeadline
	if readDeadline <= 0 {
		readDeadline = 60 * time.Second
	}

	conn.SetReadLimit(agentmux.MaxPayload + 32)
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(readDeadline))
	})
	_ = conn.SetReadDeadline(time.Now().Add(readDeadline))

	// keepalive: client pings; the server's pong resets the read deadline.
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// WriteControl is safe to call concurrently with the mux
				// data-frame writer; WriteMessage is not.
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
					_ = conn.Close() // unblock the read loop
					return
				}
			}
		}
	}()

	c := agentmux.NewClient(t.SockPath, conn)
	return c.Serve()
}

// Run keeps the tunnel connected until ctx is cancelled. Backoff doubles
// from 1s to 30s; a connection that lasted at least a minute resets it.
func (t *TunnelClient) Run(ctx context.Context) error {
	const (
		minBackoff = time.Second
		maxBackoff = 30 * time.Second
		resetAfter = time.Minute
	)
	backoff := minBackoff
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		start := time.Now()
		err := t.serveOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(start) >= resetAfter {
			backoff = minBackoff
		}
		log.Printf("agent tunnel disconnected: %v (retry in %s)", err, backoff)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return ctx.Err()
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}
