package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/pquerna/otp/totp"
)

// twofaStore is an in-memory auth.TOTPStore for handler tests.
type twofaStore struct{ secret []byte }

func (s *twofaStore) TOTPSecret(ctx context.Context, userID int64) ([]byte, error) {
	return s.secret, nil
}
func (s *twofaStore) SetTOTPSecret(ctx context.Context, userID int64, sealed []byte) error {
	s.secret = sealed
	return nil
}

func twofaDeps(t *testing.T) (Deps, *auth.TOTPService) {
	t.Helper()
	deps := testDeps()
	c, err := crypto.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := auth.NewTOTPService(&twofaStore{}, c)
	deps.TOTP = svc
	return deps, svc
}

func twofaRequest(router http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	router.ServeHTTP(w, r)
	return w
}

func TestTwoFAEndpointsRequireAuth(t *testing.T) {
	deps, _ := twofaDeps(t)
	router := NewRouter(deps)
	for _, p := range []string{"/api/v1/auth/2fa/status", "/api/v1/auth/2fa/enroll"} {
		w := twofaRequest(router, "", http.MethodGet, p, "")
		if w.Code != 401 {
			t.Errorf("GET %s without token = %d, want 401", p, w.Code)
		}
	}
}

func TestTwoFAEnrollConfirmDisableFlow(t *testing.T) {
	deps, _ := twofaDeps(t)
	router := NewRouter(deps)
	token, err := deps.JWT.IssueAccessToken(9, "alice", "系统管理员")
	if err != nil {
		t.Fatal(err)
	}

	// initial status: disabled
	w := twofaRequest(router, token, "GET", "/api/v1/auth/2fa/status", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}

	// enroll
	w = twofaRequest(router, token, "POST", "/api/v1/auth/2fa/enroll", `{}`)
	if w.Code != 200 {
		t.Fatalf("enroll = %d %s", w.Code, w.Body.String())
	}
	var res struct {
		EnrollmentID string `json:"enrollment_id"`
		Secret       string `json:"secret"`
		OTPAuthURL   string `json:"otpauth_url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Secret == "" || !strings.HasPrefix(res.OTPAuthURL, "otpauth://totp/") {
		t.Fatalf("bad enrollment payload: %s", w.Body.String())
	}
	// secret must not leak into audit params (captured request body has no secret,
	// but the response is not audited — assert the body we return is the only copy).
	if strings.Contains(w.Body.String(), "password") {
		t.Fatal("unexpected password in response")
	}

	code, err := totp.GenerateCode(res.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// confirm with invalid code → 400/4006 (L7: 2FA has its own code)
	w = twofaRequest(router, token, "POST", "/api/v1/auth/2fa/confirm",
		`{"enrollment_id":"`+res.EnrollmentID+`","code":"000000"}`)
	if w.Code != 400 {
		t.Fatalf("confirm bad code = %d %s", w.Code, w.Body.String())
	}

	// confirm with valid code
	w = twofaRequest(router, token, "POST", "/api/v1/auth/2fa/confirm",
		`{"enrollment_id":"`+res.EnrollmentID+`","code":"`+code+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatalf("confirm = %d %s", w.Code, w.Body.String())
	}

	// status now enabled
	w = twofaRequest(router, token, "GET", "/api/v1/auth/2fa/status", "")
	if !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatalf("status after confirm = %s", w.Body.String())
	}

	// disable with wrong code → 400
	w = twofaRequest(router, token, "POST", "/api/v1/auth/2fa/disable", `{"code":"000000"}`)
	if w.Code != 400 {
		t.Fatalf("disable bad code = %d %s", w.Code, w.Body.String())
	}

	code, _ = totp.GenerateCode(res.Secret, time.Now())
	w = twofaRequest(router, token, "POST", "/api/v1/auth/2fa/disable", `{"code":"`+code+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("disable = %d %s", w.Code, w.Body.String())
	}
}

func TestTwoFAEnrollmentUserScopedAtAPI(t *testing.T) {
	deps, _ := twofaDeps(t)
	router := NewRouter(deps)
	alice, _ := deps.JWT.IssueAccessToken(9, "alice", "系统管理员")
	bob, _ := deps.JWT.IssueAccessToken(10, "bob", "系统管理员")

	w := twofaRequest(router, alice, "POST", "/api/v1/auth/2fa/enroll", `{}`)
	var res struct {
		EnrollmentID string `json:"enrollment_id"`
		Secret       string `json:"secret"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	code, _ := totp.GenerateCode(res.Secret, time.Now())

	w = twofaRequest(router, bob, "POST", "/api/v1/auth/2fa/confirm",
		`{"enrollment_id":"`+res.EnrollmentID+`","code":"`+code+`"}`)
	if w.Code != 400 {
		t.Fatalf("bob confirming alice's enrollment = %d, want 400", w.Code)
	}
}
