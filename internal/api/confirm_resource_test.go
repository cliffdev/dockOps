package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// T5.3: image/volume/network delete without X-Confirm-Token must return
// 403/4032 — table-driven across the three resource types.
func TestResourceDeleteRequiresConfirmToken(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"image", "DELETE", "/api/v1/images/nginx:1.25", `{"node_id":1}`},
		{"volume", "DELETE", "/api/v1/volumes/web-data", `{"node_id":1}`},
		{"network", "DELETE", "/api/v1/networks/app-net", `{"node_id":1}`},
		{"user", "DELETE", "/api/v1/users/2", ""},
		{"role", "DELETE", "/api/v1/roles/3", ""},
		{"registry", "DELETE", "/api/v1/registries/1", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			deps := testDeps()
			router := NewRouter(deps)

			token, err := deps.JWT.IssueAccessToken(1, "admin", "系统管理员")
			if err != nil {
				t.Fatal(err)
			}

			req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != 403 {
				t.Errorf("%s delete: status = %d, want 403 (confirm token required)", c.name, rec.Code)
			}
		})
	}
}
