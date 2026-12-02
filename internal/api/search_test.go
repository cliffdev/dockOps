package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/image"
	nw "github.com/cliffdev/dockops/internal/network"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/cliffdev/dockops/internal/volume"
)

// mockNodeRepo satisfies node.NodeRepo with zero values (search tests don't
// need real node data — they verify group presence/absence).
type mockNodeRepo struct{}

func (mockNodeRepo) Create(context.Context, *node.Node) error                   { return nil }
func (mockNodeRepo) GetByID(context.Context, int64) (*node.Node, error)         { return nil, nil }
func (mockNodeRepo) GetByName(context.Context, string) (*node.Node, error)      { return nil, nil }
func (mockNodeRepo) List(context.Context, string, string) ([]*node.Node, error) { return nil, nil }
func (mockNodeRepo) Update(context.Context, *node.Node) error                   { return nil }
func (mockNodeRepo) Delete(context.Context, int64) error                        { return nil }
func (mockNodeRepo) SaveHost(context.Context, int64, string) error              { return nil }
func (mockNodeRepo) SaveAgentToken(context.Context, int64, string) error        { return nil }
func (mockNodeRepo) AgentToken(context.Context, int64) (string, error)          { return "", nil }
func (mockNodeRepo) Heartbeat(context.Context, int64, time.Time) error          { return nil }
func (mockNodeRepo) MarkOffline(context.Context, int64) error                   { return nil }
func (mockNodeRepo) MarkOfflineStale(context.Context, time.Time) (int64, error) { return 0, nil }
func (mockNodeRepo) SaveFacts(context.Context, int64, node.Facts) error         { return nil }
func (mockNodeRepo) NodeIDsNeedingFacts(context.Context, time.Time) ([]int64, error) {
	return nil, nil
}

func searchTestDeps() Deps {
	matrix := rbac.NewRolePermMatrix()
	matrix.SeedDefaultMatrix()
	jwtMgr := auth.NewJWTManager(make([]byte, 32), 15*60*1e9, 7*24*60*60*1e9)
	return Deps{
		JWT:          jwtMgr,
		Session:      auth.NewSessionStore(auth.NewRefreshStore(jwtMgr)),
		Matrix:       matrix,
		NodeService:  node.NewService(mockNodeRepo{}),
		ContainerSvc: container.NewService(nil, nil, nil),
		ImageSvc:     image.NewService(nil, nil),
		VolumeSvc:    volume.NewService(nil, nil),
		NetworkSvc:   nw.NewService(nil, nil),
	}
}

func searchRequest(claims *auth.Claims, kw string) *http.Request {
	r := httptest.NewRequest("GET", "/api/v1/search?kw="+kw, nil)
	r = r.WithContext(context.WithValue(r.Context(), auth.UserContextKey, claims))
	return r
}

func searchGroups(t *testing.T, rec *httptest.ResponseRecorder) map[string][]interface{} {
	t.Helper()
	var body map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	out := make(map[string][]interface{})
	for _, k := range []string{"pages", "nodes", "containers", "images"} {
		if v, ok := body[k]; ok {
			if arr, ok := v.([]interface{}); ok {
				out[k] = arr
			}
		}
	}
	return out
}

// T3.1: searchHandler must filter result groups by the caller's permissions.
func TestSearchFiltersGroupsByPermission(t *testing.T) {
	deps := searchTestDeps()
	handler := searchHandler(deps.Matrix, deps.NodeService, deps.ContainerSvc, deps.ImageSvc)

	cases := []struct {
		name           string
		role           string
		roleCode       string
		wantNodes      bool
		wantContainers bool
		wantImages     bool
	}{
		{"系统管理员 has all", "系统管理员", "admin", true, true, true},
		{"只读访客 has view perms", "只读访客", "readonly", true, true, true},
		{"开发工程师 lacks nodes:view", "开发工程师", "dev", false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			claims := &auth.Claims{UserID: 1, Username: "u", Role: tc.role, RoleCode: tc.roleCode}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, searchRequest(claims, "test"))
			if rec.Code != 200 {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			groups := searchGroups(t, rec)
			if _, ok := groups["nodes"]; ok != tc.wantNodes {
				t.Errorf("nodes group present=%v, want %v", ok, tc.wantNodes)
			}
			if _, ok := groups["containers"]; ok != tc.wantContainers {
				t.Errorf("containers group present=%v, want %v", ok, tc.wantContainers)
			}
			if _, ok := groups["images"]; ok != tc.wantImages {
				t.Errorf("images group present=%v, want %v", ok, tc.wantImages)
			}
		})
	}
}

// T3.1: a role with none of the three resource view perms gets 403/4003.
func TestSearchWithoutAnyResourcePermForbidden(t *testing.T) {
	deps := searchTestDeps()
	handler := searchHandler(deps.Matrix, deps.NodeService, deps.ContainerSvc, deps.ImageSvc)

	matrix := rbac.NewRolePermMatrix()
	matrix.SetRolePermsByCode("noresource", []string{"settings:admin"})
	matrix.SetRolePerms("无资源角色", []string{"settings:admin"})
	deps.Matrix = matrix

	claims := &auth.Claims{UserID: 1, Username: "u", Role: "无资源角色", RoleCode: "noresource"}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, searchRequest(claims, "test"))
	if rec.Code != 403 {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

// T3.1: empty keyword returns empty groups without hitting downstream services.
func TestSearchEmptyKeywordReturnsEmptyGroups(t *testing.T) {
	deps := searchTestDeps()
	handler := searchHandler(deps.Matrix, deps.NodeService, deps.ContainerSvc, deps.ImageSvc)

	claims := &auth.Claims{UserID: 1, Username: "u", Role: "系统管理员", RoleCode: "admin"}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, searchRequest(claims, ""))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	groups := searchGroups(t, rec)
	for _, k := range []string{"pages", "nodes", "containers", "images"} {
		if arr, ok := groups[k]; !ok || len(arr) != 0 {
			t.Errorf("group %s = %v, want empty []", k, arr)
		}
	}
}

// errNodeRepo returns an error from List to simulate a downstream failure.
type errNodeRepo struct{ mockNodeRepo }

func (errNodeRepo) List(context.Context, string, string) ([]*node.Node, error) {
	return nil, context.DeadlineExceeded
}

// T3.2: a single group failure must not break the whole search — the
// handler returns 200 with the remaining groups and omits the failed one.
func TestSearchPartialFailureDegrades(t *testing.T) {
	deps := searchTestDeps()
	deps.NodeService = node.NewService(errNodeRepo{})
	handler := searchHandler(deps.Matrix, deps.NodeService, deps.ContainerSvc, deps.ImageSvc)

	claims := &auth.Claims{UserID: 1, Username: "u", Role: "系统管理员", RoleCode: "admin"}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, searchRequest(claims, "test"))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (partial failure should degrade)", rec.Code)
	}
	groups := searchGroups(t, rec)
	if _, ok := groups["nodes"]; ok {
		t.Error("nodes group should be omitted on failure")
	}
	if _, ok := groups["containers"]; !ok {
		t.Error("containers group should still be present")
	}
}

// T3.2: when every permitted group fails, return 502/5001.
func TestSearchAllGroupsFailReturns502(t *testing.T) {
	deps := searchTestDeps()
	deps.NodeService = node.NewService(errNodeRepo{})

	matrix := rbac.NewRolePermMatrix()
	matrix.SetRolePermsByCode("nodesonly", []string{"nodes:view"})
	matrix.SetRolePerms("nodesonly", []string{"nodes:view"})
	deps.Matrix = matrix

	handler := searchHandler(deps.Matrix, deps.NodeService, deps.ContainerSvc, deps.ImageSvc)
	claims := &auth.Claims{UserID: 1, Username: "u", Role: "nodesonly", RoleCode: "nodesonly"}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, searchRequest(claims, "test"))
	if rec.Code != 502 {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}
