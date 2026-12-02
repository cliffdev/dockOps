package api

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// M20：镜像 ref 常含 "/"（library/nginx、registry.example.com/team/app），
// chi 的 {ref} 路径参数无法匹配多段，因此改为 query 传 ref 并保留旧路径兼容。
func TestImageRefFromPrefersQuery(t *testing.T) {
	req := httptest.NewRequest("DELETE", "/api/v1/images?ref=registry.local/team/app:v1", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("ref", "registry.local")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	got := imageRefFrom(req)
	if got != "registry.local/team/app:v1" {
		t.Errorf("imageRefFrom = %q, want query 中的完整 ref", got)
	}
}

func TestImageRefFromFallsBackToPath(t *testing.T) {
	req := httptest.NewRequest("DELETE", "/api/v1/images/nginx:1.25", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("ref", "nginx:1.25")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	if got := imageRefFrom(req); got != "nginx:1.25" {
		t.Errorf("imageRefFrom = %q, want nginx:1.25", got)
	}
}

// M20: routePerm 必须认得新的 DELETE /api/v1/images（query 形式）。
func TestRoutePermCoversQueryStyleImageDelete(t *testing.T) {
	perm, _, _, ok := routePerm("DELETE", "/api/v1/images")
	if !ok || perm != "images:delete" {
		t.Errorf("routePerm(DELETE /api/v1/images) = %q, ok=%v, want images:delete", perm, ok)
	}
}
