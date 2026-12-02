package dockershim

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// countingDialer counts tunnel stream opens and serves a minimal Docker
// engine over an in-memory pipe.
type countingDialer struct {
	calls int32
}

func (d *countingDialer) DialConn(ctx context.Context) (net.Conn, error) {
	atomic.AddInt32(&d.calls, 1)
	client, server := net.Pipe()
	go serveDockerPing(server)
	return client, nil
}

func serveDockerPing(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nApi-Version: 1.51\r\nContent-Length: 0\r\n\r\n")
		_ = req.Body.Close()
	}
}

// The Docker client is built with WithHost("http://dockops.local") so it has a
// stable URL host, while every HTTP connection must be dialed through the
// agent tunnel. moby's WithHost rewrites the transport's dialer when it sees
// an *http.Transport, so option order matters: passing WithHTTPClient after
// WithHost keeps the tunnel dialer. Regression: the tunnel client resolved
// dockops.local via DNS and every node operation failed with
// "lookup dockops.local ... no such host".
func TestEngineForwarderDialsThroughTunnel(t *testing.T) {
	d := &countingDialer{}
	fwd, err := NewEngineForwarder(d)
	if err != nil {
		t.Fatalf("NewEngineForwarder: %v", err)
	}
	defer fwd.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := fwd.Ping(ctx); err != nil {
		t.Fatalf("Ping over tunnel: %v (the transport dialed DNS instead of the tunnel)", err)
	}
	if got := atomic.LoadInt32(&d.calls); got != 1 {
		t.Fatalf("DialConn calls = %d, want 1", got)
	}
}
