package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/api"
	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/image"
	"github.com/cliffdev/dockops/internal/monitor"
	nw "github.com/cliffdev/dockops/internal/network"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/cliffdev/dockops/internal/volume"
	"golang.org/x/crypto/bcrypt"
)

// fakeUserRepo is an in-memory auth.UserRepository for wiring tests.
type fakeUserRepo struct {
	email string
	user  *auth.UserRecord
}

func (r *fakeUserRepo) GetByEmail(ctx context.Context, email string) (*auth.UserRecord, error) {
	if email != r.email {
		return nil, nil
	}
	return r.user, nil
}

func (r *fakeUserRepo) GetByID(ctx context.Context, id int64) (*auth.UserRecord, error) {
	if r.user == nil || r.user.ID != id {
		return nil, nil
	}
	return r.user, nil
}

func newFakeRepo(t *testing.T) *fakeUserRepo {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeUserRepo{
		email: "ops@dockops.local",
		user: &auth.UserRecord{
			ID:           42,
			Name:         "运维甲",
			Email:        "ops@dockops.local",
			Role:         "运维工程师",
			PasswordHash: string(hash),
			Enabled:      true,
		},
	}
}

// wiringRouter builds the real API router over the production auth wiring
// (single shared RefreshStore) with nil-gateway domain services.
func wiringRouter(t *testing.T) (http.Handler, *auth.JWTManager) {
	t.Helper()
	matrix := rbac.NewRolePermMatrix()
	matrix.SeedDefaultMatrix()
	jwtMgr, sessions, loginSvc := buildAuthServices(newFakeRepo(t), make([]byte, 32),
		15*time.Minute, 7*24*time.Hour, nil)
	return api.NewRouter(api.Deps{
		JWT:          jwtMgr,
		Login:        loginSvc,
		Session:      sessions,
		Confirm:      auth.NewConfirmService(5 * time.Minute),
		Matrix:       matrix,
		AuditMW:      audit.NewAuditMiddleware(nil),
		ContainerSvc: container.NewService(nil, nil, nil),
		ImageSvc:     image.NewService(nil, nil),
		VolumeSvc:    volume.NewService(nil, nil),
		NetworkSvc:   nw.NewService(nil, nil),
		MonitorSvc:   monitor.NewService(16),
	}), jwtMgr
}

func doJSON(t *testing.T, h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return out
}

// C6 (WS side): the ws auth func must reject refresh tokens used as access.
func TestWSAuthRequiresAccessToken(t *testing.T) {
	jwtMgr, sessions, _ := buildAuthServices(newFakeRepo(t), make([]byte, 32),
		15*time.Minute, 7*24*time.Hour, nil)
	authFn := wsAuthFunc(jwtMgr, sessions)

	access, err := jwtMgr.IssueAccessToken(42, "运维甲", "运维工程师")
	if err != nil {
		t.Fatal(err)
	}
	uid, role, err := authFn(access)
	if err != nil || uid != 42 || role != "运维工程师" {
		t.Fatalf("access token rejected by ws auth: uid=%d role=%q err=%v", uid, role, err)
	}

	refresh, err := jwtMgr.IssueRefreshToken(42, "运维甲", "运维工程师")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := authFn(refresh); !errors.Is(err, auth.ErrAccessTokenRequired) {
		t.Fatalf("refresh token at /ws: err = %v, want ErrAccessTokenRequired (C6)", err)
	}
}

// 阶段十八：登出后的 access token 不能经 /ws 重新建立会话。
func TestWSAuthRejectsRevokedAccessToken(t *testing.T) {
	jwtMgr, sessions, _ := buildAuthServices(newFakeRepo(t), make([]byte, 32),
		15*time.Minute, 7*24*time.Hour, nil)
	authFn := wsAuthFunc(jwtMgr, sessions)

	access, err := jwtMgr.IssueAccessToken(42, "运维甲", "运维工程师")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := jwtMgr.Verify(access)
	if err != nil {
		t.Fatal(err)
	}
	sessions.RevokeAccess(claims.ID, claims.ExpiresAt.Time)
	if _, _, err := authFn(access); err == nil {
		t.Fatal("revoked access token should be rejected by ws auth")
	}
}

// C1: login → refresh → old refresh single-use → new access works → logout
// revokes access. This drives the production wiring helper, so the two-store
// bug cannot reappear unnoticed.
func TestLoginRefreshLogoutWiring(t *testing.T) {
	router, _ := wiringRouter(t)

	// 1. login
	rec := doJSON(t, router, "POST", "/api/v1/auth/login",
		`{"email":"ops@dockops.local","password":"secret123"}`, "")
	if rec.Code != 200 {
		t.Fatalf("login status = %d, body %s", rec.Code, rec.Body.String())
	}
	login := decodeBody(t, rec)
	access, _ := login["access_token"].(string)
	refresh, _ := login["refresh_token"].(string)
	if access == "" || refresh == "" {
		t.Fatalf("login tokens missing: %v", login)
	}

	// 2. refresh must accept the login-issued token and rotate the pair.
	rec = doJSON(t, router, "POST", "/api/v1/auth/refresh",
		`{"refresh_token":"`+refresh+`"}`, "")
	if rec.Code != 200 {
		t.Fatalf("refresh status = %d, want 200 (C1: shared RefreshStore), body %s",
			rec.Code, rec.Body.String())
	}
	rotated := decodeBody(t, rec)
	newAccess, _ := rotated["access_token"].(string)
	newRefresh, _ := rotated["refresh_token"].(string)
	if newAccess == "" || newRefresh == "" || newRefresh == refresh {
		t.Fatalf("refresh must rotate both tokens: %v", rotated)
	}

	// 2.5. the rotated pair must itself be refreshable: the newly issued
	// refresh token must be registered in the shared store, or the second
	// rotation (≈30 min after login) 401s and kicks the user back to login.
	rec = doJSON(t, router, "POST", "/api/v1/auth/refresh",
		`{"refresh_token": "`+newRefresh+`"}`, "")
	if rec.Code != 200 {
		t.Errorf("second refresh (rotated token) status = %d, want 200 "+
			"(rotation must register the new pair in RefreshStore), body %s",
			rec.Code, rec.Body.String())
	}
	second := decodeBody(t, rec)
	secondRefresh, _ := second["refresh_token"].(string)
	if secondRefresh == "" || secondRefresh == newRefresh {
		t.Errorf("second refresh must rotate the pair again: %v", second)
	}

	// 3. the presented refresh token is single-use.
	rec = doJSON(t, router, "POST", "/api/v1/auth/refresh",
		`{"refresh_token":"`+refresh+`"}`, "")
	if rec.Code != 401 {
		t.Errorf("reused refresh status = %d, want 401", rec.Code)
	}

	// 4. the fresh access token works on a protected route.
	rec = doJSON(t, router, "GET", "/api/v1/containers", "", newAccess)
	if rec.Code == 401 {
		t.Errorf("fresh access token rejected: %d %s", rec.Code, rec.Body.String())
	}

	// 5. logout revokes the access token.
	rec = doJSON(t, router, "POST", "/api/v1/auth/logout",
		`{"refresh_token":"`+newRefresh+`"}`, newAccess)
	if rec.Code != 200 {
		t.Fatalf("logout status = %d", rec.Code)
	}
	rec = doJSON(t, router, "GET", "/api/v1/containers", "", newAccess)
	if rec.Code != 401 {
		t.Errorf("access token after logout = %d, want 401", rec.Code)
	}
}
