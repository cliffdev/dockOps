package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/rbac"
)

// withClaims builds a request whose context already carries the claims
// (authMiddleware has already run); rbacMiddleware reads them from ctx.
func withClaims(claims *auth.Claims, method, path string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r = r.WithContext(context.WithValue(r.Context(), auth.UserContextKey, claims))
	return r
}

func runRBAC(t *testing.T, matrix *rbac.RolePermMatrix, claims *auth.Claims, method, path string) (int, bool) {
	t.Helper()
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	})
	mw := rbacMiddleware(matrix, nil)
	mw(next).ServeHTTP(httptest.NewRecorder(), withClaims(claims, method, path))
	return 0, called
}

// T2.4 Part B: rbacMiddleware prefers the stable role code in claims.
func TestRBACMiddlewarePrefersRoleCode(t *testing.T) {
	matrix := rbac.NewRolePermMatrix()
	matrix.SetRolePermsByCode("ops", []string{"nodes:view"})
	matrix.SetRolePerms("旧名字", []string{}) // name has no perms

	claims := &auth.Claims{UserID: 1, Username: "u", Role: "旧名字", RoleCode: "ops"}
	_, called := runRBAC(t, matrix, claims, "GET", "/api/v1/nodes/")
	if !called {
		t.Error("rbacMiddleware blocked request with valid rcode (should pass via HasByCode)")
	}
}

// T2.4 Part B: legacy tokens without rcode fall back to the role name.
func TestRBACMiddlewareLegacyTokenFallsBackToName(t *testing.T) {
	matrix := rbac.NewRolePermMatrix()
	matrix.SetRolePerms("运维工程师", []string{"nodes:view"})

	claims := &auth.Claims{UserID: 1, Username: "u", Role: "运维工程师", RoleCode: ""}
	_, called := runRBAC(t, matrix, claims, "GET", "/api/v1/nodes/")
	if !called {
		t.Error("rbacMiddleware blocked legacy token (should pass via Has(name))")
	}
}

// T2.4 Part B: when rcode has no perms but the name does, fall back to name.
// This covers the window after a role is created but before reloadMatrix
// populates the code→perms map.
func TestRBACMiddlewareCodeMissFallsBackToName(t *testing.T) {
	matrix := rbac.NewRolePermMatrix()
	matrix.SetRolePermsByCode("ops", []string{}) // code has no perms
	matrix.SetRolePerms("运维工程师", []string{"nodes:view"})

	claims := &auth.Claims{UserID: 1, Username: "u", Role: "运维工程师", RoleCode: "ops"}
	_, called := runRBAC(t, matrix, claims, "GET", "/api/v1/nodes/")
	if !called {
		t.Error("rbacMiddleware should fall back to Has(name) when HasByCode misses")
	}
}

// T2.4 Part B: both code and name lack the perm → 403.
func TestRBACMiddlewareBothFail(t *testing.T) {
	matrix := rbac.NewRolePermMatrix()
	matrix.SetRolePermsByCode("ops", []string{})
	matrix.SetRolePerms("只读访客", []string{"nodes:view"})

	claims := &auth.Claims{UserID: 1, Username: "u", Role: "只读访客", RoleCode: "ops"}
	rec := httptest.NewRecorder()
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})
	mw := rbacMiddleware(matrix, nil)
	mw(next).ServeHTTP(rec, withClaims(claims, "POST", "/api/v1/nodes/"))
	if called {
		t.Error("rbacMiddleware should block when both code and name lack the perm")
	}
	if rec.Code != 403 {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}
