package api

import (
	"bytes"
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/image"
)

// captureResolver records which registry selection the pull handler resolved.
type captureResolver struct {
	mu  sync.Mutex
	id  int64
	ref string
}

func (r *captureResolver) AuthForRef(ctx context.Context, ref string) (string, error) {
	r.mu.Lock()
	r.ref = ref
	r.mu.Unlock()
	return "", nil
}
func (r *captureResolver) AuthForRegistry(ctx context.Context, id int64) (string, error) {
	r.mu.Lock()
	r.id = id
	r.mu.Unlock()
	return "", nil
}
func (r *captureResolver) snapshot() (int64, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.id, r.ref
}

// The pull handler must forward registry_id to the service so a private
// registry's stored credential is used instead of an anonymous pull.
func TestImagePullHandlerAcceptsRegistryID(t *testing.T) {
	gw := &fakePullGateway{}
	svc := image.NewService(gw, func() []int64 { return nil })
	resolver := &captureResolver{}
	svc.SetAuthResolver(resolver)

	body := `{"node_id":3,"ref":"private.example.com/app:v1","registry_id":7}`
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/v1/images/pull", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	imagePullHandler(svc, nil)(w, r)
	if w.Code != 202 && w.Code != 200 {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}

	// Pull runs in a goroutine; poll briefly for the resolver call.
	var id int64
	var ref string
	for i := 0; i < 100; i++ {
		id, ref = resolver.snapshot()
		if id != 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if id != 7 {
		t.Fatalf("resolved registry id = %d, want 7 (ref=%q)", id, ref)
	}
}
