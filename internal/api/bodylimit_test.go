package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// T1.2: decodeJSON maps a *http.MaxBytesError (raised by http.MaxBytesReader)
// to 413/4009, and malformed JSON to 400/4000.
func TestDecodeJSONBodyLimitAndMalformed(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		limit      int64
		wantStatus int
		wantCode   int
	}{
		{"too_large", `{"k":"` + strings.Repeat("a", 200) + `"}`, 64, 413, 4009},
		{"malformed", "{not json", 1 << 20, 400, 4000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/", bytes.NewReader([]byte(c.body)))
			r.Body = http.MaxBytesReader(w, r.Body, c.limit)
			var v map[string]any
			decodeJSON(w, r, &v)
			if w.Code != c.wantStatus {
				t.Fatalf("status = %d, want %d, body %s", w.Code, c.wantStatus, w.Body.String())
			}
			var resp map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &resp)
			if resp["code"] != float64(c.wantCode) {
				t.Fatalf("code = %v, want %d", resp["code"], c.wantCode)
			}
		})
	}
}

// T1.2: write routes enforce a request body limit; oversize bodies get 413/4009.
func TestRequestBodyLimits(t *testing.T) {
	deps := testDeps()
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(1, "admin", "系统管理员")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		method string
		path   string
		over   int  // bytes over the limit
		limit  int  // expected route limit
		auth   bool // needs bearer token
	}{
		{"login", "POST", "/api/v1/auth/login", 1, 64 << 10, false},
		{"draft", "PUT", "/api/v1/drafts/", 1, 1 << 20, true},
		{"container_create", "POST", "/api/v1/containers", 1, 1 << 20, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := `{"k":"` + strings.Repeat("a", c.limit+c.over) + `"}`
			req := httptest.NewRequest(c.method, c.path, bytes.NewReader([]byte(body)))
			if c.auth {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != 413 {
				t.Fatalf("%s status = %d, want 413, body %s", c.name, rec.Code, rec.Body.String())
			}
			var resp map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			if resp["code"] != float64(4009) {
				t.Fatalf("%s code = %v, want 4009", c.name, resp["code"])
			}
		})
	}
}
