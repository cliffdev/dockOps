package ws

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// newTicketTestHub returns a hub whose JWT auth always fails but whose
// one-time ticket auth accepts the literal "good-ticket".
func newTicketTestHub() *Hub {
	hub := NewHub(func(string) (int64, string, error) {
		return 0, "", ErrAuthFailed
	}, nil, nil, nil)
	hub.SetTicketAuth(func(cred string) (int64, string, error) {
		if cred == "good-ticket" {
			return 1, "系统管理员", nil
		}
		return 0, "", errors.New("invalid ticket")
	})
	return hub
}

func dialWS(t *testing.T, srv *httptest.Server, query string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?" + query
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", query, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	return conn
}

// M27 regression: the frontend hands the one-time ticket in ?ticket=. The
// handler forwarded only ?token=, so every ticket handshake reached the hub
// with an empty credential and silently hung after the upgrade.
func TestWSHandlerAcceptsTicketQueryParam(t *testing.T) {
	srv := httptest.NewServer(&WSHandler{Hub: newTicketTestHub()})
	defer srv.Close()

	conn := dialWS(t, srv, "ticket=good-ticket")
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"ch":"ping"}`)); err != nil {
		t.Fatalf("send ping: %v", err)
	}
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read pong: %v (ticket credential was not forwarded to the hub)", err)
	}
	if !strings.Contains(string(data), `"pong"`) {
		t.Fatalf("frame = %s, want pong", data)
	}
}

// A rejected handshake must close the socket. Otherwise an unauthenticated
// client keeps an open connection and a blocked goroutine until the 90s read
// timeout, which is a trivial resource exhaustion vector.
func TestWSHandlerClosesRejectedCredential(t *testing.T) {
	srv := httptest.NewServer(&WSHandler{Hub: newTicketTestHub()})
	defer srv.Close()

	conn := dialWS(t, srv, "ticket=bad-ticket")
	_, _, err := conn.ReadMessage()
	if err == nil {
		t.Fatal("expected the rejected connection to be closed")
	}
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) {
		t.Fatalf("read error = %T %v, want a close frame (connection left open)", err, err)
	}
}

// Compatibility: ?token= must keep working for CLI/agent-style clients.
func TestWSHandlerStillAcceptsTokenQueryParam(t *testing.T) {
	hub := NewHub(func(token string) (int64, string, error) {
		if token == "good-token" {
			return 1, "系统管理员", nil
		}
		return 0, "", ErrAuthFailed
	}, nil, nil, nil)
	srv := httptest.NewServer(&WSHandler{Hub: hub})
	defer srv.Close()

	conn := dialWS(t, srv, "token=good-token")
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"ch":"ping"}`)); err != nil {
		t.Fatalf("send ping: %v", err)
	}
	if _, data, err := conn.ReadMessage(); err != nil || !strings.Contains(string(data), `"pong"`) {
		t.Fatalf("token handshake failed: data=%s err=%v", data, err)
	}
}
