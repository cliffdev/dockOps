package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/node"
)

// fakeNodeRepoAPI is a minimal in-memory NodeRepo for handler wiring tests.
type fakeNodeRepoAPI struct {
	nodes map[int64]*node.Node
	next  int64
}

func newFakeNodeRepoAPI() *fakeNodeRepoAPI {
	return &fakeNodeRepoAPI{nodes: map[int64]*node.Node{}}
}

func (r *fakeNodeRepoAPI) Create(ctx context.Context, n *node.Node) error {
	r.next++
	n.ID = r.next
	r.nodes[n.ID] = n
	return nil
}
func (r *fakeNodeRepoAPI) GetByID(ctx context.Context, id int64) (*node.Node, error) {
	n, ok := r.nodes[id]
	if !ok {
		return nil, node.ErrNodeNotFound
	}
	return n, nil
}
func (r *fakeNodeRepoAPI) GetByName(ctx context.Context, name string) (*node.Node, error) {
	for _, n := range r.nodes {
		if n.Name == name {
			return n, nil
		}
	}
	return nil, nil
}
func (r *fakeNodeRepoAPI) List(ctx context.Context, env, keyword string) ([]*node.Node, error) {
	var out []*node.Node
	for _, n := range r.nodes {
		out = append(out, n)
	}
	return out, nil
}
func (r *fakeNodeRepoAPI) Update(ctx context.Context, n *node.Node) error {
	r.nodes[n.ID] = n
	return nil
}
func (r *fakeNodeRepoAPI) Delete(ctx context.Context, id int64) error { return nil }
func (r *fakeNodeRepoAPI) SaveHost(ctx context.Context, id int64, host string) error {
	return nil
}
func (r *fakeNodeRepoAPI) SaveAgentToken(ctx context.Context, id int64, token string) error {
	return nil
}
func (r *fakeNodeRepoAPI) AgentToken(ctx context.Context, id int64) (string, error) {
	return "", nil
}
func (r *fakeNodeRepoAPI) Heartbeat(ctx context.Context, id int64, at time.Time) error {
	return nil
}
func (r *fakeNodeRepoAPI) MarkOffline(ctx context.Context, id int64) error { return nil }
func (r *fakeNodeRepoAPI) MarkOfflineStale(ctx context.Context, before time.Time) (int64, error) {
	return 0, nil
}
func (r *fakeNodeRepoAPI) SaveFacts(ctx context.Context, id int64, f node.Facts) error { return nil }
func (r *fakeNodeRepoAPI) NodeIDsNeedingFacts(ctx context.Context, before time.Time) ([]int64, error) {
	return nil, nil
}

// recordingAuditWriter captures audit records written asynchronously.
type recordingAuditWriter struct{ ch chan audit.AuditRecord }

func (w *recordingAuditWriter) Write(ctx context.Context, rec audit.AuditRecord) error {
	select {
	case w.ch <- rec:
	default:
	}
	return nil
}

// H8: audit records must carry the authenticated actor (user id + name).
// The middleware reads its own context keys, so the auth middleware has to
// publish them (previously nobody did → every record had empty actor).
func TestAuditRecordsAuthenticatedActor(t *testing.T) {
	deps := testDeps()
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 4)}
	deps.AuditMW = audit.NewAuditMiddleware(writer)
	deps.NodeService = node.NewService(newFakeNodeRepoAPI())
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(9, "alice", "系统管理员")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"name":"audit-node","env":"prod"}`
	req := httptest.NewRequest("POST", "/api/v1/nodes", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create node status = %d, body %s", rec.Code, rec.Body.String())
	}

	select {
	case got := <-writer.ch:
		if got.UserID != 9 {
			t.Errorf("audit user_id = %d, want 9 (H8)", got.UserID)
		}
		if got.ActorName != "alice" {
			t.Errorf("audit actor_name = %q, want alice (H8)", got.ActorName)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no audit record written")
	}
}
