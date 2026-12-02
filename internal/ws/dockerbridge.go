package ws

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/dockershim"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/gorilla/websocket"
)

// ProductionResolver implements Resolver against node service + docker engine checks.
type ProductionResolver struct {
	nodeSvc *node.Service
	shim    *dockershim.AgentNodeClient
}

// NewResolver wires production resolution.
func NewResolver(nodeSvc *node.Service, shim *dockershim.AgentNodeClient) *ProductionResolver {
	return &ProductionResolver{nodeSvc: nodeSvc, shim: shim}
}

// NodeID maps node name → id.
func (r *ProductionResolver) NodeID(ctx context.Context, name string) (int64, error) {
	nodes, err := r.nodeSvc.List(ctx, "", "")
	if err != nil {
		return 0, err
	}
	for _, n := range nodes {
		if n.Name == name {
			return n.ID, nil
		}
	}
	return 0, fmt.Errorf("node %q not found", name)
}

// ContainerRunning checks a container's state via docker inspect.
func (r *ProductionResolver) ContainerRunning(ctx context.Context, nodeID int64, container string) (bool, error) {
	// container may be a full id or short id — docker tolerates both via API
	ins, err := r.shim.ContainerInspect(ctx, nodeID, container)
	if err != nil {
		return false, err
	}
	state, _ := ins["State"].(map[string]any)
	if state == nil {
		return false, nil
	}
	status, _ := state["Status"].(string)
	running, _ := state["Running"].(bool)
	return running || strings.HasPrefix(status, "Up"), nil
}

// NewDockerExecFactory bridges dockershim exec sessions into ws.ExecSession.
func NewDockerExecFactory(shim *dockershim.AgentNodeClient) func(ctx context.Context, nodeID int64, container string, cols, rows int) (ExecSession, error) {
	return func(ctx context.Context, nodeID int64, container string, cols, rows int) (ExecSession, error) {
		s, err := shim.ExecAttach(ctx, nodeID, container, cols, rows)
		if err != nil {
			return nil, err
		}
		return &dockExecSession{s: s}, nil
	}
}

type dockExecSession struct {
	mu sync.Mutex
	s  *dockershim.ExecSessionImpl
}

func (d *dockExecSession) Read(buf []byte) (int, error) { return d.s.Read(buf) }
func (d *dockExecSession) Write(b []byte) error         { return d.s.Write(b) }
func (d *dockExecSession) Resize(cols, rows int) error  { return d.s.Resize(cols, rows) }
func (d *dockExecSession) Close() error                 { return d.s.Close() }

// DockerLogsSource bridges docker logs into ws log frames.
type DockerLogsSource struct {
	shim *dockershim.AgentNodeClient
}

// NewLogsSource wires docker log streaming.
func NewLogsSource(shim *dockershim.AgentNodeClient) DockerLogsSource {
	return DockerLogsSource{shim: shim}
}

// Source satisfies the LogsSource func signature: (ctx, nodeID, container, tail) → chan.
func (l DockerLogsSource) Source(ctx context.Context, nodeID int64, container string, tail int) (chan []byte, error) {
	ch := make(chan []byte, 64)
	rc, err := l.shim.ContainerLogs(ctx, nodeID, container, tail, true) // follow
	if err != nil {
		return nil, err
	}
	go func() {
		defer close(ch)
		defer rc.Close()
		buf := make([]byte, 8192)
		demux := &logDemuxer{}
		emit := func(lines [][]byte) {
			for _, line := range lines {
				select {
				case <-ctx.Done():
					return
				case ch <- line:
				}
			}
		}
		for {
			n, err := rc.Read(buf)
			if n > 0 {
				emit(demux.Feed(buf[:n]))
			}
			if err != nil {
				emit(demux.Flush())
				return
			}
		}
	}()
	return ch, nil
}

// WSHandler is the HTTP handler for the /ws upgrade route.
type WSHandler struct {
	Hub *Hub
	// AllowedOrigins is an optional cross-origin allowlist (M27). Same-origin
	// requests are always accepted; requests without Origin (CLI/agent) pass.
	AllowedOrigins []string
}

// ServeHTTP upgrades to a websocket and runs the hub.
// M27: the browser sends a one-time ticket in ?ticket=; ?token= remains for
// CLI/legacy clients. Both are passed to the hub as the handshake credential.
func (h *WSHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cred := r.URL.Query().Get("ticket")
	if cred == "" {
		cred = r.URL.Query().Get("token")
	}
	// M27: Origin is validated per request instead of accepting every source.
	up := websocket.Upgrader{CheckOrigin: func(req *http.Request) bool {
		return originAllowed(req, h.AllowedOrigins)
	}}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // upgrade failure already written by gorilla
	}
	wrapped := &gorillaConn{c: conn}
	if err := h.Hub.Serve(r.Context(), wrapped, cred); err != nil {
		// The hub only closes the socket on its normal path. A rejected
		// handshake must not leave an unauthenticated connection open.
		_ = conn.Close()
	}
}

// gorillaConn adapts gorilla/websocket to WSConn.
type gorillaConn struct {
	c *websocket.Conn
}

func (g *gorillaConn) ReadMessage() (int, []byte, error) {
	mt, data, err := g.c.ReadMessage()
	if err != nil {
		return 0, nil, err
	}
	return mt, data, nil
}

func (g *gorillaConn) WriteMessage(msgType int, data []byte) error {
	return g.c.WriteMessage(msgType, data)
}

func (g *gorillaConn) Close() error { return g.c.Close() }

// SetReadLimit bounds client frames (H15/M27).
func (g *gorillaConn) SetReadLimit(limit int64) { g.c.SetReadLimit(limit) }

// SetReadDeadline bounds connection silence (M27).
func (g *gorillaConn) SetReadDeadline(t time.Time) error { return g.c.SetReadDeadline(t) }
