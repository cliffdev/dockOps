package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/cliffdev/dockops/internal/rbac"
)

// H17: a role scoped to dev only sees dev nodes.
func TestNodeListFiltersByEnvScope(t *testing.T) {
	repo := newFakeNodeRepoAPI()
	repo.next = 2
	repo.nodes[1] = &node.Node{ID: 1, Name: "prod-01", Host: "10.0.0.1", Env: "prod", Status: "online"}
	repo.nodes[2] = &node.Node{ID: 2, Name: "dev-01", Host: "10.0.0.2", Env: "dev", Status: "online"}

	deps := testDeps()
	deps.Matrix.SetRolePerms("scoped-dev", []string{"nodes:view"})
	deps.Matrix.SetRoleEnv("scoped-dev", "dev")
	deps.NodeService = node.NewService(repo)
	router := NewRouter(deps)

	token, _ := deps.JWT.IssueAccessToken(9, "dev-scoped", "scoped-dev")
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var items []node.Node
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Env != "dev" {
		t.Fatalf("nodes = %+v, want only dev-01 (H17)", items)
	}
}

// H17: cross-env isolation maps to HTTP 503 / code 5031.
func TestErrEnvIsolatedMapping(t *testing.T) {
	st, code := errToStatus(errEnvIsolatedForTest())
	if st != 503 || code != 5031 {
		t.Errorf("errToStatus(env isolated) = %d/%d, want 503/5031", st, code)
	}
}

func errEnvIsolatedForTest() error {
	return rbac.ErrEnvIsolated
}

// T4.4: a custom role with persisted env_scope=dev (loaded via
// reloadMatrix → envsByCode) must only see dev nodes. The JWT carries
// rcode; auth middleware resolves env scope by code first.
func TestNodeListFiltersByPersistedEnvScope(t *testing.T) {
	repo := newFakeNodeRepoAPI()
	repo.next = 2
	repo.nodes[1] = &node.Node{ID: 1, Name: "prod-01", Host: "10.0.0.1", Env: "prod", Status: "online"}
	repo.nodes[2] = &node.Node{ID: 2, Name: "dev-01", Host: "10.0.0.2", Env: "dev", Status: "online"}

	deps := testDeps()
	// Simulate reloadMatrix after SetPermsAndScope(custom-dev, ..., "dev"):
	// permsByCode and envsByCode are populated by code.
	deps.Matrix.SetRolePermsByCode("custom-dev", []string{"nodes:view"})
	deps.Matrix.ReplaceAllWithEnv(
		map[string][]string{"custom-dev": {"nodes:view"}},
		map[string]string{"custom-dev": "dev"},
	)
	deps.NodeService = node.NewService(repo)
	router := NewRouter(deps)

	// Token carries rcode="custom-dev" (as IssueAccessTokenWithCode does).
	token, _ := deps.JWT.IssueAccessTokenWithCode(9, "custom-dev-user", "Custom Dev", "custom-dev")
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var items []node.Node
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Env != "dev" {
		t.Fatalf("nodes = %+v, want only dev-01 (persisted env_scope=dev by code)", items)
	}
}

// T4.4: a custom role with persisted env_scope=dev must be rejected
// with 503/5031 when attempting to operate on a prod node's containers.
func TestCustomRoleEnvScopeEnforcedOnContainerOps(t *testing.T) {
	deps := testDeps()
	deps.Matrix.SetRolePermsByCode("custom-dev", []string{"containers:view", "containers:start"})
	deps.Matrix.ReplaceAllWithEnv(
		map[string][]string{"custom-dev": {"containers:view", "containers:start"}},
		map[string]string{"custom-dev": "dev"},
	)

	deps.ContainerSvc = container.NewService(&minGateway{envs: map[int64]string{1: "prod"}}, nil, nil)
	router := NewRouter(deps)

	token, _ := deps.JWT.IssueAccessTokenWithCode(9, "custom-dev-user", "Custom Dev", "custom-dev")
	req := httptest.NewRequest("POST", "/api/v1/containers/1/abc/start", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 503 {
		t.Fatalf("status = %d, want 503 for cross-env container op; body %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if code, _ := resp["code"].(float64); int(code) != 5031 {
		t.Errorf("error code = %v, want 5031", resp["code"])
	}
}

// minGateway implements container.DockerGateway with only NodeEnv populated;
// all other methods return zero values. Sufficient for assertNodeEnv tests
// where the cross-env check fires before any Docker call.
type minGateway struct {
	envs map[int64]string
}

func (g *minGateway) NodeName(_ context.Context, _ int64) string     { return "" }
func (g *minGateway) NodeEnv(_ context.Context, nodeID int64) string { return g.envs[nodeID] }
func (g *minGateway) ContainerList(_ context.Context, _ int64) ([]container.Row, error) {
	return nil, nil
}
func (g *minGateway) ContainerInspect(_ context.Context, _ int64, _ string) (map[string]any, error) {
	return nil, nil
}
func (g *minGateway) ContainerAction(_ context.Context, _ int64, _ string, _ string) error {
	return nil
}
func (g *minGateway) ContainerRemove(_ context.Context, _ int64, _ string, _ bool) error { return nil }
func (g *minGateway) ContainerStats(_ context.Context, _ int64, _ string) (map[string]any, error) {
	return nil, nil
}
func (g *minGateway) ContainerPorts(_ context.Context, _ int64) ([]container.NodePorts, error) {
	return nil, nil
}
func (g *minGateway) ContainerCreate(_ context.Context, _ int64, _ map[string]any) (string, error) {
	return "", nil
}
func (g *minGateway) VolumeEnsure(_ context.Context, _ int64, _ string) error { return nil }

// 阶段十七 P0-4：文件传输桩（本测试只验证 env 闸门，不触达传输）。
func (g *minGateway) ContainerDownloadFile(_ context.Context, _ int64, _, _ string) (io.ReadCloser, error) {
	return nil, nil
}
func (g *minGateway) ContainerUploadFile(_ context.Context, _ int64, _, _ string, _ io.Reader) error {
	return nil
}
