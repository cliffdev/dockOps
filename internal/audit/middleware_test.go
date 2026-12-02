package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type mockWriter struct {
	mu   chan struct{}
	recs []AuditRecord
}

func newMockWriter() *mockWriter {
	return &mockWriter{}
}

func (m *mockWriter) Write(ctx context.Context, rec AuditRecord) error {
	m.recs = append(m.recs, rec)
	return nil
}

func TestAuditMiddlewareRecordsSuccess(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)

	handlerCalled := false
	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		handlerCalled = true
		rw.WriteHeader(200)
	})

	srv := mw.Middleware("节点", "接入节点 %s", "prod-node-01")(next)
	req, _ := http.NewRequest("POST", "/api/v1/nodes", nil)
	srv.ServeHTTP(httptest.NewRecorder(), req)

	if !handlerCalled {
		t.Error("handler should be called")
	}

	// Async write — wait a moment
	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("should have 1 audit record, got %d", len(w.recs))
	}
	rec := w.recs[0]
	if rec.Result != "success" {
		t.Errorf("Result = %q, want success", rec.Result)
	}
	if rec.ObjectType != "节点" {
		t.Errorf("ObjectType = %q, want 节点", rec.ObjectType)
	}
}

func TestAuditMiddlewareRecordsError(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)

	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(500)
	})

	srv := mw.Middleware("容器", "创建容器")(next)
	req, _ := http.NewRequest("POST", "/api/v1/containers", nil)
	srv.ServeHTTP(httptest.NewRecorder(), req)

	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("should have 1 audit record, got %d", len(w.recs))
	}
	if w.recs[0].Result != "error" {
		t.Errorf("Result = %q, want error", w.recs[0].Result)
	}
}

func TestAuditMiddlewareNilWriterDoesNotPanic(t *testing.T) {
	// P0-1: a nil writer must not panic the process (goroutine without recover).
	mw := NewAuditMiddleware(nil)
	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(200) })

	srv := mw.Middleware("容器", "创建容器 %s", "nginx")(next)
	req, _ := http.NewRequest("POST", "/api/v1/containers", nil)
	srv.ServeHTTP(httptest.NewRecorder(), req) // must not panic
}

func TestAuditMiddlewareFormatsActionTemplate(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)

	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(200) })
	srv := mw.Middleware("节点", "接入节点 %s", "prod-node-01")(next)
	req, _ := http.NewRequest("POST", "/test", nil)
	srv.ServeHTTP(httptest.NewRecorder(), req)

	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("should have 1 record, got %d", len(w.recs))
	}
	if w.recs[0].Action != "接入节点 prod-node-01" {
		t.Errorf("Action = %q, want formatted template", w.recs[0].Action)
	}
}

func TestAuditMiddlewareCapturesRequestBodyAsParams(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)

	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body) // handler still reads body normally
		if body["name"] != "web-01" {
			t.Errorf("handler saw wrong body: %v", body)
		}
		rw.WriteHeader(201)
	})
	srv := mw.Middleware("节点", "接入节点")(next)

	req := httptest.NewRequest("POST", "/test", strings.NewReader(`{"name":"web-01","password":"s3cret"}`))
	srv.ServeHTTP(httptest.NewRecorder(), req)

	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("should have 1 record, got %d", len(w.recs))
	}
	var m map[string]interface{}
	if err := json.Unmarshal(w.recs[0].Params, &m); err != nil {
		t.Fatalf("params not captured: %v", err)
	}
	if m["name"] != "web-01" {
		t.Errorf("params name = %v, want web-01", m["name"])
	}
	if m["password"] != "***" {
		t.Errorf("captured password must be masked, got %v", m["password"])
	}
}

func TestAuditMiddlewareSkipsCapturingWhenBodyNotJSON(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)

	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(200) })
	srv := mw.Middleware("容器", "创建")(next)

	req := httptest.NewRequest("POST", "/test", strings.NewReader(`not-json`))
	srv.ServeHTTP(httptest.NewRecorder(), req)

	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("should have 1 record, got %d", len(w.recs))
	}
	if string(w.recs[0].Params) != "" && string(w.recs[0].Params) != "null" {
		t.Errorf("non-JSON body should yield empty params, got %s", w.recs[0].Params)
	}
}

// L8: audit used to copy X-Forwarded-For verbatim, so any client could forge
// the recorded source address. Without a trusted-proxy resolver only the
// direct peer is trustworthy.
func TestAuditClientIPIgnoresSpoofedForwardedFor(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)
	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(200) })
	srv := mw.Middleware("节点", "测试")(next)

	req := httptest.NewRequest("POST", "/api/v1/nodes", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	srv.ServeHTTP(httptest.NewRecorder(), req)

	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("records = %d, want 1", len(w.recs))
	}
	if w.recs[0].ClientIP != "10.0.0.5" {
		t.Errorf("ClientIP = %q, want the direct peer 10.0.0.5", w.recs[0].ClientIP)
	}
}

// IPv6 RemoteAddr ("[::1]:443") must resolve to a bracket-free ::1 —
// bracketed literals made every audit write fail against the PG inet column.
func TestAuditClientIPStripsIPv6Brackets(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)
	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(200) })
	srv := mw.Middleware("节点", "测试")(next)

	req := httptest.NewRequest("POST", "/api/v1/nodes", nil)
	req.RemoteAddr = "[::1]:443"
	srv.ServeHTTP(httptest.NewRecorder(), req)

	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("records = %d, want 1", len(w.recs))
	}
	if w.recs[0].ClientIP != "::1" {
		t.Errorf("ClientIP = %q, want ::1", w.recs[0].ClientIP)
	}
}

// Behind a configured trusted proxy the router injects its realClientIP
// resolver, which walks the XFF chain right-to-left.
func TestAuditClientIPUsesInjectedResolver(t *testing.T) {
	w := newMockWriter()
	mw := NewAuditMiddleware(w)
	mw.SetClientIPFunc(func(r *http.Request) string { return "203.0.113.9" })
	next := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(200) })
	srv := mw.Middleware("节点", "测试")(next)

	req := httptest.NewRequest("POST", "/api/v1/nodes", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	srv.ServeHTTP(httptest.NewRecorder(), req)

	time.Sleep(10 * time.Millisecond)
	if len(w.recs) != 1 {
		t.Fatalf("records = %d, want 1", len(w.recs))
	}
	if w.recs[0].ClientIP != "203.0.113.9" {
		t.Errorf("ClientIP = %q, want the resolver result", w.recs[0].ClientIP)
	}
}
