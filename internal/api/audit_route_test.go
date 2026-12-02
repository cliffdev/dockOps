package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/node"
)

// H9: the audit middleware must wrap the business call, not just writeJSON —
// start before the handler, capture params, record failures, real duration.
func TestAuditRouteMeasuresHandlerDurationAndParams(t *testing.T) {
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 4)}
	mw := audit.NewAuditMiddleware(writer)

	h := mw.Route("节点", func(*http.Request) string { return "耗时动作" })(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(30 * time.Millisecond)
			w.WriteHeader(200)
		}))

	req := httptest.NewRequest("POST", "/anything", strings.NewReader(`{"name":"n1"}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), req)

	select {
	case rec := <-writer.ch:
		if rec.Result != "success" || rec.Action != "耗时动作" {
			t.Errorf("record = %+v", rec)
		}
		if rec.DurationMs < 20 {
			t.Errorf("duration_ms = %d, want >= 20 (start must precede handler)", rec.DurationMs)
		}
		if !strings.Contains(string(rec.Params), `"name":"n1"`) {
			t.Errorf("params = %s, want request body", rec.Params)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no audit record")
	}
}

// H9: validation failures are business failures and must be audited with the
// request params (previously the wrapper only ran after success).
func TestAuditRouteRecordsFailureWithParams(t *testing.T) {
	deps := testDeps()
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 4)}
	deps.AuditMW = audit.NewAuditMiddleware(writer)
	deps.NodeService = node.NewService(newFakeNodeRepoAPI())
	router := NewRouter(deps)

	token, _ := deps.JWT.IssueAccessToken(9, "alice", "系统管理员")
	req := httptest.NewRequest("POST", "/api/v1/nodes",
		strings.NewReader(`{"name":"bad node","env":"prod"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Fatalf("status = %d, want 422", rec.Code)
	}

	select {
	case got := <-writer.ch:
		if got.Result != "error" {
			t.Errorf("result = %q, want error (H9: failures audited)", got.Result)
		}
		if got.ObjectType != "节点" || got.Action != "接入节点" {
			t.Errorf("object/action = %s/%s", got.ObjectType, got.Action)
		}
		if !strings.Contains(string(got.Params), "bad node") {
			t.Errorf("params = %s, want request body", got.Params)
		}
		if got.UserID != 9 {
			t.Errorf("user_id = %d, want 9", got.UserID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("failed request was not audited")
	}
}

// H9: container actions and batch were not audited at all. Both the action
// path (here failing because no gateway is wired) and batch must produce
// records.
func TestAuditRouteCoversContainerActionsAndBatch(t *testing.T) {
	deps := testDeps()
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 8)}
	deps.AuditMW = audit.NewAuditMiddleware(writer)
	router := NewRouter(deps)

	admin, _ := deps.JWT.IssueAccessToken(1, "admin", "系统管理员")

	req := httptest.NewRequest("POST", "/api/v1/containers/1/aaa/stop", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	req = httptest.NewRequest("POST", "/api/v1/containers/batch",
		strings.NewReader(`{"ids":[{"node_id":1,"id":"aaa"}],"action":"stop"}`))
	req.Header.Set("Authorization", "Bearer "+admin)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	seen := map[string]audit.AuditRecord{}
	deadline := time.After(3 * time.Second)
	for len(seen) < 2 {
		select {
		case got := <-writer.ch:
			if got.ObjectType == "容器" {
				seen[got.Action] = got
			}
		case <-deadline:
			t.Fatalf("audit records = %v, want action + batch", seen)
		}
	}

	actionRec, ok := seen["stop 容器 aaa"]
	if !ok {
		t.Fatalf("missing action record, got %v", seen)
	}
	if actionRec.Result != "error" {
		t.Errorf("failed action result = %q, want error (H9)", actionRec.Result)
	}
	batchRec, ok := seen["批量操作容器"]
	if !ok {
		t.Fatalf("missing batch record, got %v", seen)
	}
	if !strings.Contains(string(batchRec.Params), `"action":"stop"`) {
		t.Errorf("batch params = %s, want body", batchRec.Params)
	}
}

// H9: content that is not valid JSON (truncated/oversized) must not break the
// audit write; it is stored as a JSON string.
func TestAuditRouteNonJSONBodyIsSafe(t *testing.T) {
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 4)}
	mw := audit.NewAuditMiddleware(writer)
	h := mw.Route("容器", func(*http.Request) string { return "x" })(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))

	req := httptest.NewRequest("POST", "/x", strings.NewReader("not-json"))
	h.ServeHTTP(httptest.NewRecorder(), req)

	select {
	case rec := <-writer.ch:
		// Non-JSON bodies are dropped (jsonb column); the record itself must
		// still be written safely.
		if len(rec.Params) != 0 && string(rec.Params) != "null" {
			t.Errorf("params = %q, want empty for non-JSON body", rec.Params)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no record")
	}
}
