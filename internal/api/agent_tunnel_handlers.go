package api

import (
	"context"
	"crypto/subtle"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/cliffdev/dockops/internal/agentmux"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

// pingInterval / readDeadline keep the agent tunnel alive through idle
// periods; both sides use the same values as the agent client.
const (
	agentPingInterval = 25 * time.Second
	agentReadDeadline = 60 * time.Second
)

// agentWSHandler upgrades the agent's persistent tunnel connection.
// Auth: Bearer agent token, checked against every stored node token with a
// constant-time compare (fail closed on lookup errors and unknown tokens).
// After a successful upgrade the session registers in the pool; the handler
// blocks until the connection ends. A freshly registered tunnel also counts
// as a heartbeat (H1).
func agentWSHandler(pool *agentmux.Pool, tokens func(ctx context.Context) (map[int64]string, error), heartbeat func(ctx context.Context, nodeID int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil || tokens == nil {
			writeErr(w, 503, 5001, "agent tunnel disabled")
			return
		}
		header := r.Header.Get("Authorization")
		if len(header) < 8 || header[:7] != "Bearer " {
			writeErr(w, 401, 4001, "agent token required")
			return
		}
		tok := header[7:]
		stored, err := tokens(r.Context())
		if err != nil {
			// Do not fail open on a transient DB error.
			log.Printf("agent tunnel auth lookup failed: %v", err)
			writeErr(w, 500, 5000, "agent token authentication unavailable")
			return
		}
		nodeID := int64(0)
		for id, t := range stored {
			if t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(tok)) == 1 {
				nodeID = id
				break
			}
		}
		if nodeID == 0 {
			writeErr(w, 401, 4001, "invalid agent token")
			return
		}

		// The agent is a non-browser client and sends no Origin header.
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return // upgrade failure already written by gorilla
		}

		conn.SetReadLimit(agentmux.MaxPayload + 32)
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(agentReadDeadline))
		})
		_ = conn.SetReadDeadline(time.Now().Add(agentReadDeadline))
		pingDone := make(chan struct{})
		defer close(pingDone)
		go func() {
			ticker := time.NewTicker(agentPingInterval)
			defer ticker.Stop()
			for {
				select {
				case <-pingDone:
					return
				case <-ticker.C:
					// WriteControl is the only write API gorilla allows
					// concurrently with mux data frames. WriteMessage here
					// timed out on the second tick and dropped the tunnel.
					if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
						log.Printf("agent tunnel ping write node=%d: %v", nodeID, err)
						_ = conn.Close()
						return
					}
				}
			}
		}()

		var sess *agentmux.Session
		sess = agentmux.NewSession(nodeID, conn, func() { pool.Unregister(nodeID, sess) })
		pool.Register(nodeID, sess)
		log.Printf("agent tunnel established: node=%d", nodeID)
		if heartbeat != nil {
			// A live tunnel is a liveness signal, same as a metric report.
			hbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := heartbeat(hbCtx, nodeID); err != nil {
				log.Printf("agent tunnel heartbeat node %d: %v", nodeID, err)
			}
			cancel()
		}
		<-sess.Done()
		log.Printf("agent tunnel closed: node=%d", nodeID)
	}
}

// nodeRotateTokenHandler regenerates the node's agent token and returns it
// once. Existing agents keep reporting until they are restarted with the new
// token, so rotation must be followed by redeploying the agent container.
func nodeRotateTokenHandler(svc *node.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		token, err := svc.RotateAgentToken(r.Context(), id)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"token": token})
	}
}
