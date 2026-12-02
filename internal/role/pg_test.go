package role

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/jackc/pgx/v5/pgconn"
)

func openTestPool(t *testing.T) *db.Pool {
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
		t.Skipf("local PG unavailable: %v", err)
	}
	if err := pool.Migrate(ctx); err != nil {
		pool.Close()
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// T2.5: a non-unique-constraint DB error must not be mapped to ErrCodeExists.
// Before fix: Create wraps any INSERT error as ErrCodeExists → 409/4093.
// After fix: only 23505 maps to ErrCodeExists; other errors pass through.
func TestRoleCreateGenericDBErrorIs500(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc := NewService(pool, nil)
	longName := strings.Repeat("a", 65)
	_, err := svc.Create(ctx, longName, "t25-longname", "", "")
	if err == nil {
		t.Fatal("expected error for name exceeding VARCHAR(64)")
	}
	if errors.Is(err, ErrCodeExists) {
		t.Errorf("generic DB error wrapped as ErrCodeExists: %v", err)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Errorf("expected pgconn.PgError, got: %v", err)
	} else if pgErr.Code == "23505" {
		t.Errorf("expected non-23505 error, got 23505: %v", err)
	}
}

// T2.5: duplicate code must still return ErrCodeExists (409/4093).
func TestRoleCreateDuplicateCodeIs409(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc := NewService(pool, nil)
	_, err := svc.Create(ctx, "T25 Dup", "admin", "", "")
	if !errors.Is(err, ErrCodeExists) {
		t.Errorf("duplicate code 'admin' = %v, want ErrCodeExists", err)
	}
}

// T2.4: SetPerms must reject unknown permission keys (not in the registry).
// 超级管理员角色（code=admin）的权限矩阵不可修改（422/4226）：admin 恒有全部
// 注册权限点，SetPerms / SetPermsAndScope 都必须拒绝且不改变现有权限。
func TestAdminPermsLocked(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc := NewService(pool, nil)
	var adminID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE code='admin'`).Scan(&adminID); err != nil {
		t.Fatalf("get admin role: %v", err)
	}

	original, err := svc.GetPerms(ctx, adminID)
	if err != nil {
		t.Fatalf("get original perms: %v", err)
	}

	if err := svc.SetPerms(ctx, adminID, []string{"nodes:view"}); !errors.Is(err, ErrAdminPermsLocked) {
		t.Errorf("SetPerms(admin) = %v, want ErrAdminPermsLocked", err)
	}
	if err := svc.SetPermsAndScope(ctx, adminID, []string{"nodes:view"}, "all"); !errors.Is(err, ErrAdminPermsLocked) {
		t.Errorf("SetPermsAndScope(admin) = %v, want ErrAdminPermsLocked", err)
	}

	after, _ := svc.GetPerms(ctx, adminID)
	if !sameSet(after, original) {
		t.Errorf("admin perms changed after rejection: got %v, want %v", after, original)
	}
}

func TestSetPermsRejectsUnknownPerm(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc := NewService(pool, nil)
	var roleID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name='只读访客'`).Scan(&roleID); err != nil {
		t.Fatalf("get role: %v", err)
	}

	original, err := svc.GetPerms(ctx, roleID)
	if err != nil {
		t.Fatalf("get original perms: %v", err)
	}

	err = svc.SetPerms(ctx, roleID, []string{"nodes:view", "unknown:perm"})
	if !errors.Is(err, ErrUnknownPerm) {
		t.Errorf("SetPerms with unknown perm = %v, want ErrUnknownPerm", err)
	}

	after, _ := svc.GetPerms(ctx, roleID)
	if !sameSet(after, original) {
		t.Errorf("perms changed after rejection: got %v, want %v", after, original)
	}
}

// T2.4: SetPerms must be atomic — a mid-operation failure must not leave
// half-applied permissions. We trigger a DB-level failure with a key
// exceeding VARCHAR(64); the transaction must roll back so the original
// permissions are preserved.
func TestSetPermsRollbackOnInsertFailure(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc := NewService(pool, nil)
	var roleID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM ops_roles WHERE name='只读访客'`).Scan(&roleID); err != nil {
		t.Fatalf("get role: %v", err)
	}
	// 共享测试库：本用例会改写内置角色权限，必须恢复，否则后续测试/包
	// 看到的 viewer 只剩两项（曾导致矩阵装载用例误报）。
	originalPerms, err := svc.GetPerms(ctx, roleID)
	if err != nil {
		t.Fatalf("get original perms: %v", err)
	}
	t.Cleanup(func() {
		_ = svc.SetPerms(context.Background(), roleID, originalPerms)
	})

	if err := svc.SetPerms(ctx, roleID, []string{"nodes:view", "containers:view"}); err != nil {
		t.Fatalf("set initial perms: %v", err)
	}

	longKey := strings.Repeat("x", 65)
	err = svc.SetPerms(ctx, roleID, []string{"nodes:view", longKey})
	if err == nil {
		t.Fatal("expected error for key exceeding VARCHAR(64)")
	}

	after, _ := svc.GetPerms(ctx, roleID)
	if !sameSet(after, []string{"nodes:view", "containers:view"}) {
		t.Errorf("perms not rolled back: got %v, want [nodes:view containers:view]", after)
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]bool, len(b))
	for _, s := range b {
		m[s] = true
	}
	for _, s := range a {
		if !m[s] {
			return false
		}
	}
	return true
}

// T2.4 Part B: renaming a role must not invalidate existing sessions.
// The JWT carries the immutable role code; reloadMatrix populates a
// parallel code→perms map so HasByCode stays valid after a rename.
func TestRoleRenameKeepsMatrixByCode(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	matrix := rbac.NewRolePermMatrix()
	svc := NewService(pool, matrix)

	// Create a custom role with a known code.
	roleID, err := svc.Create(ctx, "T24重命名原", "t24rename", "", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_roles WHERE id=$1`, roleID)
	})

	// Assign permissions — SetPerms triggers reloadMatrix.
	if err := svc.SetPerms(ctx, roleID, []string{"nodes:view", "containers:view"}); err != nil {
		t.Fatalf("set perms: %v", err)
	}

	// Verify the code→perms map is populated.
	if !matrix.HasByCode("t24rename", "nodes:view") {
		t.Fatal("HasByCode(t24rename, nodes:view) = false before rename")
	}

	// Rename the role (code stays "t24rename").
	if err := svc.Update(ctx, roleID, "T24重命名新", "", ""); err != nil {
		t.Fatalf("rename role: %v", err)
	}

	// Trigger reloadMatrix again (e.g. via SetPerms with the same perms).
	if err := svc.SetPerms(ctx, roleID, []string{"nodes:view", "containers:view"}); err != nil {
		t.Fatalf("set perms after rename: %v", err)
	}

	// The code→perms map must still be valid — existing sessions survive.
	if !matrix.HasByCode("t24rename", "nodes:view") {
		t.Error("HasByCode(t24rename, nodes:view) = false after rename, want true")
	}
	if !matrix.HasByCode("t24rename", "containers:view") {
		t.Error("HasByCode(t24rename, containers:view) = false after rename, want true")
	}
	if matrix.HasByCode("t24rename", "settings:admin") {
		t.Error("HasByCode(t24rename, settings:admin) = true, want false")
	}

	// The old name must no longer grant perms via the name→perms map
	// (it was replaced by the new name during reloadMatrix).
	if matrix.Has("T24重命名原", "nodes:view") {
		t.Error("old role name still in matrix after rename")
	}
	// The new name must grant perms via the name→perms map.
	if !matrix.Has("T24重命名新", "nodes:view") {
		t.Error("new role name not in matrix after rename")
	}
}

// 启动时矩阵必须从数据库装载 code→perms 与 env_scope。WS 通道鉴权只拿得到
// JWT 里的稳定角色代码（admin/ops/dev/viewer），SeedDefaultMatrix 只填充
// name→perms；缺了这次装载，所有 WS 通道（metrics/logs/term/images）都会
// 403 forbidden: insufficient permissions。
func TestReloadMatrixPopulatesCodeMaps(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	matrix := rbac.NewRolePermMatrix()
	matrix.SeedDefaultMatrix()
	if err := NewService(pool, matrix).ReloadMatrix(ctx); err != nil {
		t.Fatalf("ReloadMatrix: %v", err)
	}
	for _, tc := range []struct{ code, perm string }{
		{"admin", "images:pull"},
		{"admin", "settings:admin"},
		{"ops", "nodes:term"},
		{"dev", "containers:view"},
		{"viewer", "monitor:view"},
	} {
		if !matrix.HasByCode(tc.code, tc.perm) {
			t.Errorf("HasByCode(%s, %s) = false after ReloadMatrix", tc.code, tc.perm)
		}
	}
	if got := matrix.RoleEnvByCode("dev"); got != "dev" {
		t.Errorf("RoleEnvByCode(dev) = %q, want dev", got)
	}
	if got := matrix.RoleEnvByCode("admin"); got != "" {
		t.Errorf("RoleEnvByCode(admin) = %q, want empty (all)", got)
	}
}
