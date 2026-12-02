package dockershim

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// captureTripper records the outgoing request so the test can assert on the
// URL and on the context deadline.
type captureTripper struct {
	req      *http.Request
	deadline time.Time
	hasDL    bool
}

func (c *captureTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	c.req = req
	c.deadline, c.hasDL = req.Context().Deadline()
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("")),
		Header:     make(http.Header),
	}, nil
}

// A wedged tunnel used to block the websocket read/write loop forever,
// because the resize POST had no timeout (L16).
func TestResizeExecCarriesTimeoutAndDimensions(t *testing.T) {
	rt := &captureTripper{}
	client := &http.Client{Transport: rt}

	start := time.Now()
	if err := resizeExec(context.Background(), client, "abc123", 120, 40); err != nil {
		t.Fatalf("resizeExec: %v", err)
	}

	if rt.req == nil {
		t.Fatal("no request was sent")
	}
	if rt.req.Method != http.MethodPost {
		t.Errorf("method = %s, want POST", rt.req.Method)
	}
	if !strings.Contains(rt.req.URL.Path, "/exec/abc123/resize") {
		t.Errorf("path = %s, want /exec/abc123/resize", rt.req.URL.Path)
	}
	if got := rt.req.URL.Query().Get("h"); got != "40" {
		t.Errorf("h = %q, want 40", got)
	}
	if got := rt.req.URL.Query().Get("w"); got != "120" {
		t.Errorf("w = %q, want 120", got)
	}
	if !rt.hasDL {
		t.Fatal("resize request has no deadline: a stuck tunnel would hang the session")
	}
	if d := rt.deadline.Sub(start); d <= 0 || d > resizeTimeout+time.Second {
		t.Errorf("deadline in %v, want within (0, %v]", d, resizeTimeout)
	}
}

// A caller that already gave up must not trigger an outbound resize call.
func TestResizeExecHonoursCancelledContext(t *testing.T) {
	rt := &captureTripper{}
	client := &http.Client{Transport: rt}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := resizeExec(ctx, client, "abc123", 80, 24); err == nil {
		t.Fatal("expected error from cancelled context")
	}
	if rt.req != nil {
		t.Error("cancelled context should not reach the transport")
	}
}
