package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/container"
)

// 阶段十七 P1-3：容器模板 API。

type fakeTemplateStore struct {
	items   []*container.Template
	saved   *container.Template
	deleted int64
}

func (f *fakeTemplateStore) List(context.Context) ([]*container.Template, error) {
	out := f.items
	if f.saved != nil {
		out = append(out, f.saved)
	}
	return out, nil
}
func (f *fakeTemplateStore) Save(_ context.Context, name string, payload json.RawMessage, userID int64) (*container.Template, error) {
	// 与真实 store 相同的结构校验（模板名/image 必填），让 handler 校验路径
	// 在无数据库的单测中同样可验证。
	if len(strings.TrimSpace(name)) < 2 {
		return nil, fmt.Errorf("模板名长度必须为 2-64 个字符")
	}
	p, err := container.ParsePayload(payload)
	if err != nil || strings.TrimSpace(p.Image) == "" {
		return nil, fmt.Errorf("模板配置缺少镜像（image）")
	}
	tpl := &container.Template{ID: 11, Name: name, Payload: payload, CreatedBy: userID}
	f.saved = tpl
	return tpl, nil
}
func (f *fakeTemplateStore) Delete(_ context.Context, id int64) error { f.deleted = id; return nil }

func TestTemplateRoutesPerm(t *testing.T) {
	cases := []struct{ method, path, perm string }{
		{"GET", "/api/v1/templates", "containers:view"},
		{"POST", "/api/v1/templates", "containers:create"},
		{"DELETE", "/api/v1/templates/3", "containers:create"},
	}
	for _, c := range cases {
		perm, _, _, ok := routePerm(c.method, c.path)
		if !ok || perm != c.perm {
			t.Errorf("%s %s → %q, want %s", c.method, c.path, perm, c.perm)
		}
	}
}

func TestTemplateSaveAndList(t *testing.T) {
	deps := testDeps()
	store := &fakeTemplateStore{}
	deps.Templates = store
	router := NewRouter(deps)
	admin := authHeader(t, deps, "系统管理员", "admin")

	body := `{"name":"web-std","payload":{"name":"web","image":"nginx:1.25","node_id":1,"ports":[{"host":8080,"container":80,"protocol":"tcp"}]}}`
	req := httptest.NewRequest("POST", "/api/v1/templates", strings.NewReader(body))
	req.Header.Set("Authorization", admin)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("save status = %d body=%s", rec.Code, rec.Body.String())
	}
	if store.saved == nil || store.saved.Name != "web-std" || store.saved.CreatedBy != 9 {
		t.Errorf("saved = %+v", store.saved)
	}

	req = httptest.NewRequest("GET", "/api/v1/templates", nil)
	req.Header.Set("Authorization", admin)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("list status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "web-std") {
		t.Errorf("list body = %s", rec.Body.String())
	}
}

func TestTemplateSaveRejectsBadPayload(t *testing.T) {
	deps := testDeps()
	deps.Templates = &fakeTemplateStore{}
	router := NewRouter(deps)
	admin := authHeader(t, deps, "系统管理员", "admin")
	for _, body := range []string{
		`{"name":"x","payload":{}}`,                           // 无 image
		`{"name":"x","payload":[1,2,3]}`,                      // 非对象
		`{"name":"","payload":{"image":"nginx","node_id":1}}`, // 空名
	} {
		req := httptest.NewRequest("POST", "/api/v1/templates", strings.NewReader(body))
		req.Header.Set("Authorization", admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 422 {
			t.Errorf("body %s status = %d, want 422", body, rec.Code)
		}
	}
}

func TestTemplateDeleteRequiresConfirm(t *testing.T) {
	deps := testDeps()
	store := &fakeTemplateStore{}
	deps.Templates = store
	router := NewRouter(deps)
	req := httptest.NewRequest("DELETE", "/api/v1/templates/11", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("status = %d, want 403（确认令牌缺失）", rec.Code)
	}
	if store.deleted != 0 {
		t.Error("无确认令牌不应删除")
	}
}
