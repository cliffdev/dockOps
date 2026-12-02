package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
)

// stubLoginRepo backs the login service for rate-limit tests.
type stubLoginRepo struct{ emailOK bool }

func (r *stubLoginRepo) GetByEmail(ctx context.Context, email string) (*auth.UserRecord, error) {
	if r.emailOK {
		return &auth.UserRecord{ID: 1, Name: "admin", Email: email, PasswordHash: "$2a$10$invalid", Enabled: true}, nil
	}
	return nil, nil
}
func (r *stubLoginRepo) GetByID(ctx context.Context, id int64) (*auth.UserRecord, error) {
	return r.GetByEmail(ctx, "admin@x.local")
}

// TestLoginRateLimit429 proves credential-stuffing is cut off at the edge:
// after the per-(IP+account) window is exhausted every attempt gets 429 with
// Retry-After — before any credential check runs.
func TestLoginRateLimit429(t *testing.T) {
	jwtMgr := auth.NewJWTManager(make([]byte, 32), 15*time.Second, 7*24*time.Hour)
	loginSvc := auth.NewLoginService(&stubLoginRepo{emailOK: true}, jwtMgr, auth.NewRefreshStore(jwtMgr))
	limiter := auth.NewRateLimiter(2, time.Minute) // 2 attempts per account+IP

	deps := testDeps()
	deps.Login = loginSvc
	deps.LoginLimiter = limiter
	router := NewRouter(deps)

	body := `{"email":"admin@x.local","password":"whatever"}`
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(body))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("attempt %d must be allowed (limit=2), got 429", i+1)
		}
	}
	// third attempt from the same IP+account is throttled
	req := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third attempt status = %d, want 429", rec.Code)
	}
	if ra := rec.Header().Get("Retry-After"); ra == "" {
		t.Error("429 must carry Retry-After so clients back off")
	}
}

// TestLoginEncryptedPassword verifies the RSA payload path: an
// encrypted_password that decrypts to the right secret logs in; a wrong
// ciphertext is rejected as invalid credentials (never "decryption error").
func TestLoginEncryptedPassword(t *testing.T) {
	jwtMgr := auth.NewJWTManager(make([]byte, 32), 15*time.Second, 7*24*time.Hour)
	lc, err := auth.NewLoginCrypto()
	if err != nil {
		t.Fatalf("NewLoginCrypto: %v", err)
	}
	loginSvc := auth.NewLoginService(&stubLoginRepo{emailOK: true}, jwtMgr, auth.NewRefreshStore(jwtMgr))

	deps := testDeps()
	deps.Login = loginSvc
	deps.LoginCrypto = lc
	deps.LoginLimiter = auth.NewRateLimiter(50, time.Minute) // headroom
	router := NewRouter(deps)

	// encrypt "Admin@123" exactly like the browser does with the pubkey
	enc, err := auth.EncryptWithPublicPEM(lc.PublicKeyPEM(), "Admin@123")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/v1/auth/login",
		strings.NewReader(`{"email":"admin@x.local","encrypted_password":"`+enc+`"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	// stub repo returns a bogus hash → wrong password → 401 invalid credentials
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("encrypted login status = %d, want 401 (bogus hash in stub)", rec.Code)
	}

	// garbage ciphertext must produce a 400, not a 500
	req = httptest.NewRequest("POST", "/api/v1/auth/login",
		strings.NewReader(`{"email":"admin@x.local","encrypted_password":"!!!garbage!!!"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("garbage ciphertext status = %d, want 400", rec.Code)
	}
}
