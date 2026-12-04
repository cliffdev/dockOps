package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/node"
)

// 阶段十七 P1-2：节点标签。

func TestNodeCreateAcceptsLabels(t *testing.T) {
	deps := testDeps()
	repo := newFakeNodeRepoAPI()
	deps.NodeService = node.NewService(repo)
	router := NewRouter(deps)

	body := `{"name":"node-a","env":"prod","labels":["web","mysql"]}`
	req := httptest.NewRequest("POST", "/api/v1/nodes", strings.NewReader(body))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created *node.Node
	for _, n := range repo.nodes {
		if n.Name == "node-a" {
			created = n
		}
	}
	if created == nil || len(created.Labels) != 2 || created.Labels[0] != "web" {
		t.Fatalf("created labels = %+v", created)
	}
}

func TestNodeCreateRejectsBadLabels(t *testing.T) {
	deps := testDeps()
	deps.NodeService = node.NewService(newFakeNodeRepoAPI())
	router := NewRouter(deps)
	cases := []string{
		`{"name":"n1","env":"prod","labels":["ok","ok"]}`,                                   // 重复
		`{"name":"n1","env":"prod","labels":[""]}`,                                          // 空标签
		`{"name":"n1","env":"prod","labels":["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]}`,         // 33 字符
		`{"name":"n1","env":"prod","labels":["a","b","c","d","e","f","g","h","i","j","k"]}`, // 11 个
	}
	for _, body := range cases {
		req := httptest.NewRequest("POST", "/api/v1/nodes", strings.NewReader(body))
		req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 422 {
			t.Errorf("body %s status = %d, want 422", body, rec.Code)
		}
	}
}

func TestNodeListFiltersByLabel(t *testing.T) {
	deps := testDeps()
	repo := newFakeNodeRepoAPI()
	deps.NodeService = node.NewService(repo)
	router := NewRouter(deps)
	admin := authHeader(t, deps, "系统管理员", "admin")

	for _, body := range []string{
		`{"name":"web-01","env":"prod","labels":["web"]}`,
		`{"name":"db-01","env":"prod","labels":["mysql"]}`,
		`{"name":"web-02","env":"dev","labels":["web"]}`,
	} {
		req := httptest.NewRequest("POST", "/api/v1/nodes", strings.NewReader(body))
		req.Header.Set("Authorization", admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 201 {
			t.Fatalf("create %s status = %d", body, rec.Code)
		}
	}

	req := httptest.NewRequest("GET", "/api/v1/nodes?label=web", nil)
	req.Header.Set("Authorization", admin)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("list status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "web-01") || !strings.Contains(body, "web-02") {
		t.Errorf("label=web 应包含两个 web 节点: %s", body)
	}
	if strings.Contains(body, "db-01") {
		t.Errorf("label=web 不应包含 db-01: %s", body)
	}
}
