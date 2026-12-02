package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// H18: the embedded SPA is served without auth; unknown non-API paths fall
// back to index.html; API paths stay 404.
func TestSPAHandler(t *testing.T) {
	h := Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "DockOps") {
		t.Errorf("GET / = %d %q, want index", rec.Code, rec.Body.String()[:min(60, rec.Body.Len())])
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/containers", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("SPA fallback = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/missing", nil))
	if rec.Code != 404 {
		t.Errorf("GET /api/v1/missing = %d, want 404", rec.Code)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
