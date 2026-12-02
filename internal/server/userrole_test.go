package server

import (
	"context"

	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/api"
	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/db"
	"github.com/cliffdev/dockops/internal/image"
	"github.com/cliffdev/dockops/internal/monitor"
	nw "github.com/cliffdev/dockops/internal/network"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/cliffdev/dockops/internal/role"
	"github.com/cliffdev/dockops/internal/user"
	"github.com/cliffdev/dockops/internal/volume"
	"golang.org/x/crypto/bcrypt"
)

// H16: login/refresh join ops_users.role_id → ops_roles.name, and a role
// change is picked up on the next refresh (UserByID path).
func TestLoginRoleComesFromUserRoleAssignment(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		dsn = "postgres://dockops:dockops@localhost:5432/dockops?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Skipf("local PG unavailable, skipping: %v", err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	roleID := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name=$1`, name).Scan(&id); err != nil {
			t.Fatalf("role %s: %v", name, err)
		}
		return id
	}
	opsRole := roleID("运维工程师")
	devRole := roleID("开发工程师")

	hash, _ := bcrypt.GenerateFromPassword([]byte("ValidPass1"), bcrypt.MinCost)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email='h16-role@dockops.local'`)
	var userID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_users (name, email, password_hash, role_id)
		 VALUES ('H16 Role','h16-role@dockops.local',$1,$2) RETURNING id`, string(hash), opsRole).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, userID) })

	jwtMgr, _, loginSvc := buildAuthServices(pgxUserRepo{pool: pool}, make([]byte, 32),
		15*time.Minute, 7*24*time.Hour, nil)

	res, err := loginSvc.Login(ctx, "h16-role@dockops.local", "ValidPass1", "127.0.0.1")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if res.Role != "运维工程师" {
		t.Errorf("login role = %q, want 运维工程师 (H16)", res.Role)
	}
	claims, err := jwtMgr.Verify(res.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Role != "运维工程师" {
		t.Errorf("token role = %q, want 运维工程师", claims.Role)
	}

	// Admin changes the user's role; refresh re-derives identity from the DB.
	if _, err := pool.Exec(ctx, `UPDATE ops_users SET role_id=$2 WHERE id=$1`, userID, devRole); err != nil {
		t.Fatal(err)
	}
	u, err := loginSvc.UserByID(ctx, userID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}
	if u.Role != "开发工程师" {
		t.Errorf("role after reassignment = %q, want 开发工程师 (refresh must pick it up)", u.Role)
	}

	user, err := (pgxUserRepo{pool: pool}).GetByEmail(ctx, "h16-role@dockops.local")
	if err != nil || user.Role != "开发工程师" {
		t.Errorf("GetByEmail role = %+v, err=%v", user, err)
	}
}

// T4.1: changing a user's role must revoke their refresh tokens so that
// old tokens cannot be used with stale permissions.
func TestUserRoleAssignmentEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		dsn = "postgres://dockops:dockops@localhost:5432/dockops?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Skipf("local PG unavailable, skipping: %v", err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	roleID := func(name string) int64 {
		var id int64
		if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name=$1`, name).Scan(&id); err != nil {
			t.Fatalf("role %s: %v", name, err)
		}
		return id
	}
	opsRole := roleID("运维工程师")
	devRole := roleID("开发工程师")

	hash, _ := bcrypt.GenerateFromPassword([]byte("ValidPass1"), bcrypt.MinCost)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email='t41-role@dockops.local'`)
	var userID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_users (name, email, password_hash, role_id)
		 VALUES ('T41 Role','t41-role@dockops.local',$1,$2) RETURNING id`, string(hash), opsRole).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, userID) })

	matrix := rbac.NewRolePermMatrix()
	matrix.SeedDefaultMatrix()
	jwtMgr, sessions, loginSvc := buildAuthServices(pgxUserRepo{pool: pool}, make([]byte, 32),
		15*time.Minute, 7*24*time.Hour, nil)

	// Login → refresh token is valid.
	res, err := loginSvc.Login(ctx, "t41-role@dockops.local", "ValidPass1", "127.0.0.1")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !sessions.IsRefreshValid(res.RefreshToken) {
		t.Fatal("refresh token should be valid right after login")
	}

	// Build a full router with PG-backed UserSvc + RoleSvc.
	router := api.NewRouter(api.Deps{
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
		UserSvc:      user.NewService(&serverPgxUserRepo{Pool: pool}),
		RoleSvc:      role.NewService(pool, matrix),
	})

	// Issue an admin access token to call PUT /users/{id}.
	adminAccess, err := jwtMgr.IssueAccessTokenWithCode(999, "admin", "系统管理员", "admin")
	if err != nil {
		t.Fatal(err)
	}

	// Change role to 开发工程师.
	body := `{"role_id":` + strconv.FormatInt(devRole, 10) + `}`
	req := httptest.NewRequest("PUT", "/api/v1/users/"+strconv.FormatInt(userID, 10), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminAccess)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT /users/%d: status=%d body=%s", userID, rec.Code, rec.Body.String())
	}

	// The old refresh token must be revoked.
	if sessions.IsRefreshValid(res.RefreshToken) {
		t.Error("refresh token still valid after role change (should be revoked)")
	}
}
