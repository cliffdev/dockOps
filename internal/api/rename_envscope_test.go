package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/cliffdev/dockops/internal/node"
)

// T4.5: a role rename must not invalidate existing sessions. The JWT
// carries the immutable rcode; rbacMiddleware resolves perms by code
// first, so a renamed role still grants access.
func TestRoleRenameKeepsExistingSessionAuthorized(t *testing.T) {
	deps := testDeps()
	// Matrix state after reloadMatrix: code "renamed-role" has perms
	// under the NEW name "新名称" but the code is unchanged.
	deps.Matrix.SetRolePermsByCode("renamed-role", []string{"nodes:view"})
	deps.Matrix.SetRolePerms("新名称", []string{"nodes:view"})

	repo := newFakeNodeRepoAPI()
	deps.NodeService = node.NewService(repo)
	router := NewRouter(deps)

	// Token was issued before the rename — it carries rcode="renamed-role"
	// and the old display name "旧名称".
	token, _ := deps.JWT.IssueAccessTokenWithCode(7, "user", "旧名称", "renamed-role")
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code == 403 {
		t.Fatalf("renamed role's existing session got 403; body %s", rec.Body.String())
	}
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
}

// T4.5: a legacy token without rcode falls back to the role name for
// permission lookup. This covers the name alias fallback path.
func TestLegacyTokenFallsBackToRoleName(t *testing.T) {
	deps := testDeps()
	deps.Matrix.SetRolePerms("legacy-role", []string{"nodes:view"})

	repo := newFakeNodeRepoAPI()
	deps.NodeService = node.NewService(repo)
	router := NewRouter(deps)

	// IssueAccessToken (no code) — rcode is empty, must fall back to name.
	token, _ := deps.JWT.IssueAccessToken(7, "user", "legacy-role")
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("legacy token status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
}

// T4.5: env scope change takes effect for subsequent requests from
// existing sessions (the matrix is hot-reloaded, so the next request
// reads the new scope).
func TestEnvScopeChangeTakesEffectImmediately(t *testing.T) {
	repo := newFakeNodeRepoAPI()
	repo.next = 2
	repo.nodes[1] = &node.Node{ID: 1, Name: "prod-01", Host: "10.0.0.1", Env: "prod", Status: "online"}
	repo.nodes[2] = &node.Node{ID: 2, Name: "dev-01", Host: "10.0.0.2", Env: "dev", Status: "online"}

	deps := testDeps()
	deps.Matrix.SetRolePermsByCode("scope-change", []string{"nodes:view"})
	deps.Matrix.ReplaceAllWithEnv(
		map[string][]string{"scope-change": {"nodes:view"}},
		map[string]string{"scope-change": ""}, // initially "all"
	)
	deps.NodeService = node.NewService(repo)
	router := NewRouter(deps)

	token, _ := deps.JWT.IssueAccessTokenWithCode(8, "user", "Scope Change", "scope-change")

	// Initially "all" — sees both nodes.
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("initial status = %d; body %s", rec.Code, rec.Body.String())
	}
	var items []node.Node
	json.Unmarshal(rec.Body.Bytes(), &items)
	if len(items) != 2 {
		t.Fatalf("initial node count = %d, want 2 (all scope)", len(items))
	}

	// Simulate SetPermsAndScope → reloadMatrix: scope changes to "dev".
	deps.Matrix.ReplaceAllWithEnv(
		map[string][]string{"scope-change": {"nodes:view"}},
		map[string]string{"scope-change": "dev"},
	)

	// Same token, subsequent request — only dev nodes visible.
	req2 := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("after scope change status = %d; body %s", rec2.Code, rec2.Body.String())
	}
	var items2 []node.Node
	json.Unmarshal(rec2.Body.Bytes(), &items2)
	if len(items2) != 1 || items2[0].Env != "dev" {
		t.Fatalf("after scope change nodes = %+v, want only dev-01", items2)
	}
}
