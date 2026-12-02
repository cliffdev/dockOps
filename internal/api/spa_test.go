package api

import (
	"net/http/httptest"
	"testing"
)

// H18: the SPA root is public (the browser must load the app before login);
// API routes still require auth separately.
func TestSPAIndexIsPublic(t *testing.T) {
	router := NewRouter(testDeps())

	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET / = %d, want 200 SPA index (H18)", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct == "" {
		t.Error("missing content type")
	}
}
