package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestAuthMiddlewareAllowsWSPublicPath verifies that /ws bypasses the
// header-based JWT middleware. Browsers cannot set Authorization on
// WebSocket upgrades; the token rides in ?token= and the WS hub's
// AuthFunc verifies it.
//
// P0-5: /ws was missing from the public-path allowlist, so every
// browser WebSocket died at upgrade with 401.
func TestAuthMiddlewareAllowsWSPublicPath(t *testing.T) {
	deps := testDeps()
	mw := authMiddleware(deps.JWT, deps.Session, deps.Matrix)

	// A dummy next handler that records whether it was called.
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	})

	handler := mw(next)

	// GET /ws without Authorization header — should pass through.
	req := httptest.NewRequest("GET", "/ws?token=some.jwt.token", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !called {
		t.Fatal("authMiddleware blocked /ws before reaching next handler (P0-5: /ws must be in public-path allowlist)")
	}
	if rec.Code == 401 {
		t.Errorf("authMiddleware returned 401 for /ws without Authorization header (P0-5: browsers can't set headers on WS upgrade)")
	}
}

// TestAuthMiddlewareStillBlocksNonPublicPaths ensures the allowlist
// addition for /ws doesn't weaken other routes.
func TestAuthMiddlewareStillBlocksNonPublicPaths(t *testing.T) {
	deps := testDeps()
	mw := authMiddleware(deps.JWT, deps.Session, deps.Matrix)

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	})
	handler := mw(next)

	req := httptest.NewRequest("GET", "/api/v1/containers", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Error("authMiddleware should block /api/v1/containers without Authorization header")
	}
	if rec.Code != 401 {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// TestAuthMiddlewareAllowsWSWithTokenParam verifies that even with a
// ?token= query param, /ws should not require the Authorization header.
func TestAuthMiddlewareAllowsWSWithTokenParam(t *testing.T) {
	deps := testDeps()
	mw := authMiddleware(deps.JWT, deps.Session, deps.Matrix)

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	})
	handler := mw(next)

	req := httptest.NewRequest("GET", "/ws?token=eyJhbGc.test", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !called {
		t.Fatal("authMiddleware should allow /ws with token query param (WS hub verifies token)")
	}
}

// Ensure login path still works (sanity check that allowlist didn't regress).
func TestAuthMiddlewareAllowsLogin(t *testing.T) {
	deps := testDeps()
	mw := authMiddleware(deps.JWT, deps.Session, deps.Matrix)

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	})
	handler := mw(next)

	req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !called {
		t.Error("authMiddleware should allow /api/v1/auth/login (public path)")
	}
}

// Ensure a real JWT still works on protected routes (sanity).
func TestAuthMiddlewareAcceptsValidBearerToken(t *testing.T) {
	deps := testDeps()
	mw := authMiddleware(deps.JWT, deps.Session, deps.Matrix)

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	})
	handler := mw(next)

	token, _ := deps.JWT.IssueAccessToken(1, "admin", "系统管理员")
	req := httptest.NewRequest("GET", "/api/v1/containers", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !called {
		t.Error("authMiddleware should accept valid Bearer token")
	}
}
