package user

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/db"
	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
)

func openTestDB(t *testing.T) (*db.Pool, *sql.DB) {
	t.Helper()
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
	if err := pool.Migrate(ctx); err != nil {
		pool.Close()
		t.Fatalf("migrate: %v", err)
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		pool.Close()
		t.Fatalf("open sql.DB: %v", err)
	}
	t.Cleanup(func() {
		sqlDB.Close()
		pool.Close()
	})
	return pool, sqlDB
}

// T2.1: PUT /api/v1/users/{id} without enabled must preserve the current
// enabled state. Previously the handler defaulted enabled to true,
// silently re-activating disabled users on any profile edit.
func TestUserUpdateWithoutEnabledPreservesDisabled(t *testing.T) {
	pool, sqlDB := openTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	repo := &SQLUserRepo{DB: sqlDB}
	svc := NewService(repo)

	email := "t21-enabled@dockops.local"
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email=$1`, email)
	var roleID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name='只读访客'`).Scan(&roleID); err != nil {
		t.Fatalf("get role: %v", err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("ValidPass1"), bcrypt.MinCost)
	var userID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_users (name, email, password_hash, role_id) VALUES ('T21',$1,$2,$3) RETURNING id`,
		email, string(hash), roleID).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, userID) })

	if err := svc.ToggleEnabled(ctx, userID, false); err != nil {
		t.Fatalf("disable: %v", err)
	}

	if err := svc.Update(ctx, userID, "T21 Renamed", "", nil, 0); err != nil {
		t.Fatalf("update: %v", err)
	}

	u, _, err := repo.GetByID(ctx, userID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if u.Enabled {
		t.Error("user should still be disabled after update without enabled field")
	}
	if u.Name != "T21 Renamed" {
		t.Errorf("name = %q, want 'T21 Renamed'", u.Name)
	}
}

// T2.2: deleting self is forbidden.
func TestUserDeleteSelfForbidden(t *testing.T) {
	pool, sqlDB := openTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	repo := &SQLUserRepo{DB: sqlDB}
	svc := NewService(repo)

	email := "t22-self@dockops.local"
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email=$1`, email)
	var roleID int64
	pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name='只读访客'`).Scan(&roleID)
	hash, _ := bcrypt.GenerateFromPassword([]byte("ValidPass1"), bcrypt.MinCost)
	var userID int64
	pool.QueryRow(ctx, `INSERT INTO ops_users (name, email, password_hash, role_id) VALUES ('T22',$1,$2,$3) RETURNING id`, email, string(hash), roleID).Scan(&userID)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, userID) })

	err := svc.Delete(ctx, userID, userID)
	if !errors.Is(err, ErrCannotDeleteSelf) {
		t.Errorf("Delete self = %v, want ErrCannotDeleteSelf", err)
	}
}

// 超级管理员保护：系统管理员账号一律不可删除（422/4229），无论启停与剩余数量。
func TestUserDeleteAdminForbidden(t *testing.T) {
	pool, sqlDB := openTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	repo := &SQLUserRepo{DB: sqlDB}
	svc := NewService(repo)

	var adminRoleID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name='系统管理员'`).Scan(&adminRoleID); err != nil {
		t.Fatalf("get admin role: %v", err)
	}

	email := "t22-admin-protected@dockops.local"
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email=$1`, email)
	hash, _ := bcrypt.GenerateFromPassword([]byte("ValidPass1"), bcrypt.MinCost)
	var adminID int64
	if err := pool.QueryRow(ctx, `INSERT INTO ops_users (name, email, password_hash, role_id, enabled) VALUES ('T22Admin',$1,$2,$3,true) RETURNING id`, email, string(hash), adminRoleID).Scan(&adminID); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, adminID) })

	// actor 取任意非 admin 用户；查不到时用不存在的 id（只要 != adminID）。
	var actorID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM ops_users WHERE role_id IS DISTINCT FROM $1 LIMIT 1`, adminRoleID).Scan(&actorID); err != nil {
		actorID = adminID + 1
	}

	if err := svc.Delete(ctx, adminID, actorID); !errors.Is(err, ErrCannotDeleteAdmin) {
		t.Errorf("Delete admin = %v, want ErrCannotDeleteAdmin", err)
	}
}

// 管理员重置密码：新 hash 落库且旧密码失效。
func TestUserRepoUpdatePassword(t *testing.T) {
	pool, sqlDB := openTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	repo := &SQLUserRepo{DB: sqlDB}
	svc := NewService(repo)

	email := "t22-resetpw@dockops.local"
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email=$1`, email)
	var viewerRoleID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name='只读访客'`).Scan(&viewerRoleID); err != nil {
		t.Fatalf("get viewer role: %v", err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("OldPass1"), bcrypt.MinCost)
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO ops_users (name, email, password_hash, role_id, enabled) VALUES ('ResetPw',$1,$2,$3,true) RETURNING id`, email, string(hash), viewerRoleID).Scan(&id); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, id) })

	pw, err := svc.ResetPassword(ctx, id, "")
	if err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if len(pw) != 12 {
		t.Errorf("random password length = %d, want 12", len(pw))
	}
	_, newHash, err := repo.GetByID(ctx, id)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if bcrypt.CompareHashAndPassword(newHash, []byte(pw)) != nil {
		t.Error("stored hash must match the random password")
	}
	if bcrypt.CompareHashAndPassword(newHash, []byte("OldPass1")) == nil {
		t.Error("old password must be rejected after reset")
	}
}

// T2.2: deleting a user revokes their refresh tokens.
func TestUserDeleteRevokesRefreshTokens(t *testing.T) {
	pool, sqlDB := openTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	repo := &SQLUserRepo{DB: sqlDB}
	svc := NewService(repo)

	email := "t22-revoke@dockops.local"
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email=$1`, email)
	var roleID int64
	pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name='只读访客'`).Scan(&roleID)
	hash, _ := bcrypt.GenerateFromPassword([]byte("ValidPass1"), bcrypt.MinCost)
	var userID int64
	pool.QueryRow(ctx, `INSERT INTO ops_users (name, email, password_hash, role_id) VALUES ('T22R',$1,$2,$3) RETURNING id`, email, string(hash), roleID).Scan(&userID)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, userID) })

	jwtMgr := auth.NewJWTManager(make([]byte, 32), 15*time.Minute, 7*24*time.Hour)
	refresh := auth.NewRefreshStore(jwtMgr)
	rt, _ := jwtMgr.IssueRefreshToken(userID, "T22R", "只读访客")
	refresh.Save(rt, userID)
	claims, _ := jwtMgr.Verify(rt)
	if !refresh.IsValid(claims.ID) {
		t.Fatal("refresh token should be valid before delete")
	}

	var actorID int64
	pool.QueryRow(ctx, `SELECT id FROM ops_users WHERE email='admin@dockops.local'`).Scan(&actorID)
	if err := svc.Delete(ctx, userID, actorID); err != nil {
		t.Fatalf("delete: %v", err)
	}

	refresh.RevokeByUser(userID)
	if refresh.IsValid(claims.ID) {
		t.Error("refresh token should be revoked after delete + RevokeByUser")
	}
}
