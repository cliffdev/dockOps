package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// AuditRecord represents a single audit log entry.
type AuditRecord struct {
	OccurredAt time.Time       `json:"occurred_at"`
	UserID     int64           `json:"user_id,omitempty"`
	ActorName  string          `json:"actor_name,omitempty"`
	NodeName   string          `json:"node_name,omitempty"`
	ObjectType string          `json:"object_type,omitempty"`
	Action     string          `json:"action,omitempty"`
	Result     string          `json:"result"`
	Params     json.RawMessage `json:"params,omitempty"`
	ClientIP   string          `json:"client_ip,omitempty"`
	DurationMs int64           `json:"duration_ms,omitempty"`
}

// AuditWriter is the interface for persisting audit records.
type AuditWriter interface {
	Write(ctx context.Context, rec AuditRecord) error
}

// AuditMiddleware wraps a handler and records an audit entry after it completes.
type AuditMiddleware struct {
	writer AuditWriter
	mu     sync.Mutex
	// clientIPFn resolves the audit client IP. nil means "use the direct
	// peer only" — X-Forwarded-For is attacker-controlled unless the request
	// arrived through a configured trusted proxy (L8).
	clientIPFn func(*http.Request) string
}

// NewAuditMiddleware creates middleware with the given writer.
func NewAuditMiddleware(writer AuditWriter) *AuditMiddleware {
	return &AuditMiddleware{writer: writer}
}

// SetClientIPFunc injects the trusted-proxy aware resolver from the router.
// Without it the middleware records the TCP peer address.
func (a *AuditMiddleware) SetClientIPFunc(fn func(*http.Request) string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.clientIPFn = fn
	a.mu.Unlock()
}

func (a *AuditMiddleware) resolveClientIP(r *http.Request) string {
	a.mu.Lock()
	fn := a.clientIPFn
	a.mu.Unlock()
	if fn != nil {
		if ip := fn(r); ip != "" {
			return ip
		}
	}
	return peerHost(r.RemoteAddr)
}

// peerHost strips the port from a host:port RemoteAddr. IPv6 literals arrive
// bracketed ("[::1]:443") — strip the brackets too, PostgreSQL's inet column
// rejects them (SQLSTATE 22P02).
func peerHost(addr string) string {
	if i := strings.LastIndex(addr, ":"); i > 0 {
		host := addr[:i]
		if len(host) > 1 && strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			return host[1 : len(host)-1]
		}
		return host
	}
	return addr
}

// maxCapturedBody caps how much of a request body is kept for audit params.
const maxCapturedBody = 64 << 10

// Route returns real HTTP middleware for a route: it runs after auth/RBAC
// (router-level middleware) and before the handler, so it measures the whole
// business call, captures the request body as params and records failures as
// well as successes (H9). action resolves the description per request.
func (a *AuditMiddleware) Route(objectType string, action func(*http.Request) string) func(http.Handler) http.Handler {
	if a == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return a.wrap(objectType, action)
}

// RecordDenial writes an audit record for a request rejected before reaching
// any business handler — currently the RBAC middleware's 403. Authorization
// probes are exactly what a compliance audit must surface; without this the
// middleware chain only ever records what got through. Client IP, actor and
// duration are resolved the same way as Route records.
func (a *AuditMiddleware) RecordDenial(r *http.Request, perm, reason string) {
	if a == nil {
		return
	}
	rec := AuditRecord{
		OccurredAt: time.Now(),
		ObjectType: "系统",
		Action:     "越权拒绝 " + perm + "（需要 " + perm + "，已拒绝）",
		Result:     "error",
		Params:     json.RawMessage(`{"perm":"` + perm + `","reason":"` + reason + `"}`),
		ClientIP:   a.resolveClientIP(r),
	}
	if uid, ok := r.Context().Value(userIDKey).(int64); ok {
		rec.UserID = uid
	}
	if name, ok := r.Context().Value(actorNameKey).(string); ok {
		rec.ActorName = name
	}
	if a.writer != nil {
		go func() {
			if err := a.writer.Write(context.Background(), rec); err != nil {
				log.Printf("audit write failed: %v (action=%s actor=%s)", err, rec.Action, rec.ActorName)
			}
		}()
	}
}

// Middleware returns an http middleware that audits the request.
// objectType and actionTemplate describe the audit entry.
// actionArgs are substituted into the template (e.g. fmt.Sprintf).
//
// Request parameters are captured automatically: the body is teed into a
// buffer so handlers can still decode it, and the captured JSON (masked)
// becomes the audit params. StoreParams still wins when a handler wants to
// record different data explicitly.
func (a *AuditMiddleware) Middleware(objectType, actionTemplate string, actionArgs ...interface{}) func(http.Handler) http.Handler {
	if a == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return a.wrap(objectType, func(*http.Request) string {
		if len(actionArgs) == 0 {
			return actionTemplate
		}
		return formatAction(actionTemplate, actionArgs)
	})
}

func (a *AuditMiddleware) wrap(objectType string, action func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := &statusWriter{ResponseWriter: w, status: 200}

			// Tee the body so the handler reads normally while we keep a
			// bounded copy (multipart uploads are not captured).
			var captured []byte
			capture := shouldCaptureBody(r)
			if capture {
				r.Body = &teeReadCloser{Reader: r.Body, buf: &captured, limit: maxCapturedBody}
			}

			next.ServeHTTP(ww, r)

			// Handlers that ignore the body still need to be audited with
			// their params: drain whatever is left through the tee.
			if capture {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
			}

			result := "success"
			if ww.status >= 400 {
				result = "error"
			}

			// Params: explicit StoreParams wins, else use captured JSON body.
			var params json.RawMessage
			if p, ok := r.Context().Value(paramsKey).(json.RawMessage); ok && len(p) > 0 {
				params = p
			} else {
				params = validParams(captured)
			}
			params = MaskParams(params)

			rec := AuditRecord{
				OccurredAt: start,
				Result:     result,
				Params:     params,
				ClientIP:   a.resolveClientIP(r),
				DurationMs: time.Since(start).Milliseconds(),
			}
			if uid, ok := r.Context().Value(userIDKey).(int64); ok {
				rec.UserID = uid
			}
			if name, ok := r.Context().Value(actorNameKey).(string); ok {
				rec.ActorName = name
			}
			if node, ok := r.Context().Value(nodeNameKey).(string); ok {
				rec.NodeName = node
			}
			rec.ObjectType = objectType
			if action != nil {
				rec.Action = action(r)
			}

			// Async write; a nil writer (e.g. tests) is skipped, never panics.
			if a.writer != nil {
				rec := rec
				go func() {
					if err := a.writer.Write(context.Background(), rec); err != nil {
						log.Printf("audit write failed: %v (action=%s actor=%s)", err, rec.Action, rec.ActorName)
					}
				}()
			}
		})
	}
}

// shouldCaptureBody skips multipart uploads (large binaries) and bodies that
// are not JSON-ish (we still capture, but validParams normalizes them).
func shouldCaptureBody(r *http.Request) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return false
	}
	return !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/")
}

// validParams returns valid JSON for the audit jsonb column. Non-JSON or
// truncated bodies are dropped (the column is jsonb; never store garbage).
func validParams(raw []byte) json.RawMessage {
	if len(raw) == 0 || !json.Valid(raw) {
		return nil
	}
	return json.RawMessage(raw)
}

// teeReadCloser wraps a request body, copying up to limit bytes into buf.
type teeReadCloser struct {
	io.Reader
	buf   *[]byte
	limit int
}

func (t *teeReadCloser) Read(p []byte) (int, error) {
	n, err := t.Reader.Read(p)
	if n > 0 {
		if remain := t.limit - len(*t.buf); remain > 0 {
			if n > remain {
				*t.buf = append(*t.buf, p[:remain]...)
			} else {
				*t.buf = append(*t.buf, p[:n]...)
			}
		}
	}
	return n, err
}

func (t *teeReadCloser) Close() error {
	if c, ok := t.Reader.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (sw *statusWriter) WriteHeader(code int) {
	sw.status = code
	sw.ResponseWriter.WriteHeader(code)
}

func (sw *statusWriter) Write(b []byte) (int, error) {
	return sw.ResponseWriter.Write(b)
}

// Context keys for passing values through the request pipeline.
type ctxKey string

const (
	paramsKey    ctxKey = "audit_params"
	userIDKey    ctxKey = "user_id"
	actorNameKey ctxKey = "actor_name"
	nodeNameKey  ctxKey = "node_name"
)

// StoreParams stores request body params in context for audit.
func StoreParams(r *http.Request, params json.RawMessage) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), paramsKey, params))
}

// SetActor publishes the authenticated identity into the request context so
// AuditMiddleware can stamp user_id/actor_name on the record (H8). Called by
// the auth middleware after the token is verified.
func SetActor(ctx context.Context, userID int64, actorName string) context.Context {
	ctx = context.WithValue(ctx, userIDKey, userID)
	if actorName != "" {
		ctx = context.WithValue(ctx, actorNameKey, actorName)
	}
	return ctx
}

// SetNodeName publishes the target node name for audit records.
func SetNodeName(ctx context.Context, nodeName string) context.Context {
	if nodeName == "" {
		return ctx
	}
	return context.WithValue(ctx, nodeNameKey, nodeName)
}

func formatAction(template string, args []interface{}) string {
	if len(args) == 0 {
		return template
	}
	return fmt.Sprintf(template, args...)
}
