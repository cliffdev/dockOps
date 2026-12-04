package dockershim

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

// execDialer records tunnel stream opens and serves a Docker daemon that
// answers the exec hijack (POST /exec/{id}/start → 101) plus a prior
// ExecCreate (POST /containers/{id}/exec → 201 + exec id).
type execDialer struct {
	calls int32
}

func (d *execDialer) DialConn(ctx context.Context) (net.Conn, error) {
	atomic.AddInt32(&d.calls, 1)
	client, server := net.Pipe()
	go serveDockerExec(server)
	return client, nil
}

// serveDockerExec answers hijack requests the way dockerd does: read the
// request, reply 101 Switching Protocols, then echo bytes back.
func serveDockerExec(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		_ = req.Body.Close()
		switch {
		case strings.HasSuffix(req.URL.Path, "/exec") && req.Method == http.MethodPost:
			_, _ = fmt.Fprintf(c, "HTTP/1.1 201 Created\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n{\"Id\":\"exec-1\"}", len(`{"Id":"exec-1"}`))
		case strings.Contains(req.URL.Path, "/exec/") && req.Header.Get("Upgrade") == "tcp":
			_, _ = fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nContent-Type: application/vnd.docker.raw-stream\r\n\r\n")
			// echo loop: stdin bytes come straight back (TTY mode)
			buf := make([]byte, 4096)
			for {
				n, rerr := br.Read(buf) // buffered leftovers first
				if n > 0 {
					if _, werr := c.Write(buf[:n]); werr != nil {
						return
					}
				}
				if rerr != nil {
					return
				}
			}
		default:
			_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nApi-Version: 1.51\r\nContent-Length: 0\r\n\r\n")
		}
	}
}

// 终端输入链路回归：ExecAttach 的 hijack 连接必须经过隧道 dialer，
// 且 stdin 字节能双向流动。此前 WithHost 在 WithHTTPClient 之后处理时
// 会把 transport 的 Dialer 覆盖为 TCP 直连 dockops.local，exec 一律失败。
func TestExecAttachStreamsThroughTunnel(t *testing.T) {
	d := &execDialer{}
	fwd, err := NewEngineForwarder(d)
	if err != nil {
		t.Fatalf("NewEngineForwarder: %v", err)
	}
	defer fwd.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	created, err := fwd.Docker.ExecCreate(ctx, "deadbeef", client.ExecCreateOptions{})
	if err != nil {
		t.Fatalf("ExecCreate: %v", err)
	}
	if created.ID != "exec-1" {
		t.Fatalf("ExecCreate ID = %q, want exec-1", created.ID)
	}

	attach, err := fwd.Docker.ExecAttach(ctx, created.ID, client.ExecAttachOptions{TTY: true})
	if err != nil {
		t.Fatalf("ExecAttach: %v (hijack did not stream through the tunnel)", err)
	}
	defer attach.Close()

	// stdin bytes must round-trip: write, then read the echo back.
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 2)
		if _, err := attach.Conn.Read(buf); err != nil {
			done <- err
			return
		}
		done <- nil
	}()
	if _, err := attach.Conn.Write([]byte("x\n")); err != nil {
		t.Fatalf("stdin write: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("echo read: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stdin byte never echoed back: exec stream is one-way or dead")
	}
}
