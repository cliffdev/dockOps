package role

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/rbac"
)

// T4.3: saving env_scope must persist to DB and reload the matrix.
func TestRoleEnvScopePersisted(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	matrix := rbac.NewRolePermMatrix()
	svc := NewService(pool, matrix)

	roleID, err := svc.Create(ctx, "T43范围测试", "t43scope", "", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_roles WHERE id=$1`, roleID)
	})

	if err := svc.SetPermsAndScope(ctx, roleID, []string{"nodes:view", "containers:view"}, "dev"); err != nil {
		t.Fatalf("SetPermsAndScope: %v", err)
	}

	var dbScope string
	if err := pool.QueryRow(ctx, `SELECT env_scope FROM ops_roles WHERE id=$1`, roleID).Scan(&dbScope); err != nil {
		t.Fatalf("query env_scope: %v", err)
	}
	if dbScope != "dev" {
		t.Errorf("persisted env_scope = %q, want 'dev'", dbScope)
	}

	if got := matrix.RoleEnvByCode("t43scope"); got != "dev" {
		t.Errorf("matrix RoleEnvByCode(t43scope) = %q, want 'dev'", got)
	}

	roles, err := svc.List(ctx)
	if err != nil {
		t.Fatalf("list roles: %v", err)
	}
	var found *RoleWithPerms
	for i := range roles {
		if roles[i].ID == roleID {
			found = &roles[i]
			break
		}
	}
	if found == nil {
		t.Fatal("created role not found in List")
	}
	if found.EnvScope != "dev" {
		t.Errorf("List env_scope = %q, want 'dev'", found.EnvScope)
	}
	if found.MemberCount != 0 {
		t.Errorf("List member_count = %d, want 0 for new role", found.MemberCount)
	}

	if err := svc.SetPermsAndScope(ctx, roleID, []string{"nodes:view"}, "prod"); err != nil {
		t.Fatalf("SetPermsAndScope prod: %v", err)
	}
	if got := matrix.RoleEnvByCode("t43scope"); got != "prod" {
		t.Errorf("matrix RoleEnvByCode after prod = %q, want 'prod'", got)
	}
}

// T4.3: invalid env_scope must be rejected with ErrInvalidEnvScope.
func TestSetPermsRejectsInvalidEnv(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svc := NewService(pool, nil)
	roleID, err := svc.Create(ctx, "T43非法范围", "t43invalid", "", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_roles WHERE id=$1`, roleID)
	})

	if err := svc.SetPermsAndScope(ctx, roleID, []string{"nodes:view"}, "production"); err == nil {
		t.Fatal("SetPermsAndScope with 'production' should fail")
	} else if !errors.Is(err, ErrInvalidEnvScope) {
		t.Errorf("SetPermsAndScope invalid env = %v, want ErrInvalidEnvScope", err)
	}

	if err := svc.SetPermsAndScope(ctx, roleID, []string{"nodes:view"}, ""); err == nil {
		t.Fatal("SetPermsAndScope with empty string should fail")
	} else if !errors.Is(err, ErrInvalidEnvScope) {
		t.Errorf("SetPermsAndScope empty env = %v, want ErrInvalidEnvScope", err)
	}

	var dbScope string
	if err := pool.QueryRow(ctx, `SELECT env_scope FROM ops_roles WHERE id=$1`, roleID).Scan(&dbScope); err != nil {
		t.Fatalf("query env_scope: %v", err)
	}
	if dbScope != "all" {
		t.Errorf("env_scope after rejected call = %q, want 'all' (default, unchanged)", dbScope)
	}
}

// T4.3: SetPermsAndScope must be atomic — a mid-transaction failure must
// not leave half-applied perms or env_scope.
func TestSetPermsAndScopeAtomicRollback(t *testing.T) {
	pool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	matrix := rbac.NewRolePermMatrix()
	svc := NewService(pool, matrix)

	roleID, err := svc.Create(ctx, "T43原子回滚", "t43rollback", "", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_roles WHERE id=$1`, roleID)
	})

	if err := svc.SetPermsAndScope(ctx, roleID, []string{"nodes:view", "containers:view"}, "dev"); err != nil {
		t.Fatalf("initial SetPermsAndScope: %v", err)
	}

	longKey := "x"
	for len(longKey) < 65 {
		longKey += "x"
	}
	err = svc.SetPermsAndScope(ctx, roleID, []string{"nodes:view", longKey}, "prod")
	if err == nil {
		t.Fatal("expected error for key exceeding VARCHAR(64)")
	}

	perms, _ := svc.GetPerms(ctx, roleID)
	if !sameSet(perms, []string{"nodes:view", "containers:view"}) {
		t.Errorf("perms not rolled back: got %v, want [nodes:view containers:view]", perms)
	}

	var dbScope string
	if err := pool.QueryRow(ctx, `SELECT env_scope FROM ops_roles WHERE id=$1`, roleID).Scan(&dbScope); err != nil {
		t.Fatalf("query env_scope: %v", err)
	}
	if dbScope != "dev" {
		t.Errorf("env_scope not rolled back: got %q, want 'dev'", dbScope)
	}

	if got := matrix.RoleEnvByCode("t43rollback"); got != "dev" {
		t.Errorf("matrix env not rolled back: got %q, want 'dev'", got)
	}
}
