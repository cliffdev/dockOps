package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/node"
)

// 阶段十七 1a：RBAC 拒绝（403/4003）必须留审计。
// 此前 rbacMiddleware 直接 writeJSON 返回，越权探测在审计页不可见，
// 与「全量审计」的合规承诺矛盾。拒绝记录应含 actor、路由对应的权限点
// 与动作（"越权拒绝 <PERM>"），result=error。

func TestRBACDenialWritesAuditRecord(t *testing.T) {
	deps := testDeps()
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 4)}
	deps.AuditMW = audit.NewAuditMiddleware(writer)
	deps.NodeService = node.NewService(newFakeNodeRepoAPI())
	router := NewRouter(deps)

	// viewer 角色调写接口 → 403
	token, err := deps.JWT.IssueAccessTokenWithCode(7, "mallory", "只读访客", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/v1/nodes", strings.NewReader(`{"name":"x","env":"prod"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("status = %d, want 403", rec.Code)
	}

	select {
	case got := <-writer.ch:
		if got.Result != "error" {
			t.Errorf("audit result = %q, want error", got.Result)
		}
		if got.UserID != 7 || got.ActorName != "mallory" {
			t.Errorf("audit actor = %d/%q, want 7/mallory", got.UserID, got.ActorName)
		}
		if !strings.Contains(got.Action, "nodes:edit") {
			t.Errorf("audit action = %q, want it to mention the required perm nodes:edit", got.Action)
		}
		if got.ObjectType == "" {
			t.Errorf("audit object_type empty")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no audit record for RBAC denial")
	}
}

// 权限放行的请求不得重复写"越权拒绝"记录（只写路由自身的业务审计）。
func TestRBACAllowedRequestWritesNoDenialRecord(t *testing.T) {
	deps := testDeps()
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 8)}
	deps.AuditMW = audit.NewAuditMiddleware(writer)
	deps.NodeService = node.NewService(newFakeNodeRepoAPI())
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessTokenWithCode(9, "alice", "系统管理员", "admin")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// GET /nodes 不挂路由审计，也不应出现拒绝记录
	select {
	case got := <-writer.ch:
		t.Errorf("unexpected audit record: %+v", got)
	case <-time.After(300 * time.Millisecond):
	}
}
