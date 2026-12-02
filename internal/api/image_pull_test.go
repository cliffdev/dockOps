package api

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/image"
)

// fakePullGateway exercises ImagePull's context without any Docker/SSH.
type fakePullGateway struct {
	delay   time.Duration
	pullErr error
	result  chan error
}

func (g *fakePullGateway) NodeName(ctx context.Context, nodeID int64) string { return "node" }
func (g *fakePullGateway) NodeEnv(ctx context.Context, nodeID int64) string  { return "dev" }
func (g *fakePullGateway) ImageList(ctx context.Context, nodeID int64) ([]image.RawImage, error) {
	return nil, nil
}
func (g *fakePullGateway) ImagePull(ctx context.Context, nodeID int64, ref, registryAuth string, emit func(map[string]any)) error {
	var err error
	select {
	case <-time.After(g.delay):
		err = g.pullErr
	case <-ctx.Done():
		err = ctx.Err()
	}
	if g.result != nil {
		g.result <- err
	}
	return err
}
func (g *fakePullGateway) ImageLoad(ctx context.Context, nodeID int64, tar io.Reader, tag string) (string, error) {
	return "", nil
}
func (g *fakePullGateway) ImageRemove(ctx context.Context, nodeID int64, ref string) error {
	return nil
}

// frameRecorder captures image progress broadcasts.
type frameRecorder struct {
	mu     sync.Mutex
	frames []any
	ch     chan any
}

func newFrameRecorder() *frameRecorder {
	return &frameRecorder{ch: make(chan any, 16)}
}

func (r *frameRecorder) BroadcastImage(ref string, data any) {
	r.mu.Lock()
	r.frames = append(r.frames, data)
	r.mu.Unlock()
	select {
	case r.ch <- data:
	default:
	}
}

// C4: the pull context must outlive the HTTP request. The handler used to
// defer pullCancel(), so every pull was cancelled the moment 202 was written.
func TestImagePullContinuesAfterHandlerReturns(t *testing.T) {
	gw := &fakePullGateway{delay: 150 * time.Millisecond, result: make(chan error, 1)}
	h := imagePullHandler(image.NewService(gw, nil), newFrameRecorder())

	req := httptest.NewRequest("POST", "/api/v1/images/pull",
		strings.NewReader(`{"node_id":1,"ref":"nginx:1.25"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != 202 {
		t.Fatalf("status = %d, want 202", rec.Code)
	}

	// The HTTP response is already written; the pull must still complete.
	select {
	case err := <-gw.result:
		if err != nil {
			t.Fatalf("pull was aborted after handler returned: %v (C4)", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pull never completed")
	}
}

// C4: pull failures must reach the UI as an error frame, not be swallowed.
func TestImagePullFailureIsBroadcast(t *testing.T) {
	gw := &fakePullGateway{delay: 10 * time.Millisecond, pullErr: errors.New("manifest unknown")}
	recorder := newFrameRecorder()
	h := imagePullHandler(image.NewService(gw, nil), recorder)

	req := httptest.NewRequest("POST", "/api/v1/images/pull",
		strings.NewReader(`{"node_id":1,"ref":"ghost:9.9"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 202 {
		t.Fatalf("status = %d, want 202", rec.Code)
	}

	select {
	case frame := <-recorder.ch:
		pr, ok := frame.(image.PullResult)
		if !ok {
			t.Fatalf("frame type = %T, want image.PullResult", frame)
		}
		if pr.Stage != "Error" || !strings.Contains(pr.Message, "manifest unknown") {
			t.Errorf("error frame = %+v, want stage=Error with the cause", pr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pull failure must be broadcast as an error frame (C4)")
	}
}
