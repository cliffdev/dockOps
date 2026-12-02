package db

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestNewAndMigrate(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pgC, err := postgres.Run(ctx,
		"postgres:15-alpine",
		postgres.WithDatabase("dockops"),
		postgres.WithUsername("dockops"),
		postgres.WithPassword("dockops"),
	)
	if err != nil {
		t.Skipf("testcontainers unavailable (Docker not running?): %v", err)
	}
	defer pgC.Terminate(ctx)

	connStr, err := pgC.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("ConnectionString: %v", err)
	}

	pool, err := New(ctx, connStr)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("Migrate() error: %v", err)
	}

	// Verify tables exist
	for _, table := range []string{"ops_nodes", "ops_users", "ops_roles", "ops_role_perm", "ops_registries", "ops_audit_records", "ops_container_drafts"} {
		var exists bool
		err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name=$1)", table).Scan(&exists)
		if err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("table %s should exist after migration", table)
		}
	}

	// Verify seed data: 4 roles
	var roleCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM ops_roles").Scan(&roleCount)
	if err != nil {
		t.Fatalf("count roles: %v", err)
	}
	if roleCount != 4 {
		t.Errorf("role count = %d, want 4", roleCount)
	}

	// Verify seed data: 22 permission points for system admin
	var adminPerms int
	err = pool.QueryRow(ctx, `
		SELECT count(*) FROM ops_role_perm rp
		JOIN ops_roles r ON r.id = rp.role_id
		WHERE r.name = '系统管理员'`).Scan(&adminPerms)
	if err != nil {
		t.Fatalf("count admin perms: %v", err)
	}
	if adminPerms != 22 {
		t.Errorf("system admin perm count = %d, want 22", adminPerms)
	}

	// Verify admin user exists
	var userCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM ops_users WHERE email='admin@dockops.local'").Scan(&userCount)
	if err != nil {
		t.Fatalf("count admin user: %v", err)
	}
	if userCount != 1 {
		t.Errorf("admin user count = %d, want 1", userCount)
	}

	// Verify audit table is partitioned
	var isPartitioned bool
	err = pool.QueryRow(ctx, "SELECT relkind = 'p' FROM pg_class WHERE relname='ops_audit_records'").Scan(&isPartitioned)
	if err != nil {
		t.Fatalf("check partitioned: %v", err)
	}
	if !isPartitioned {
		t.Error("ops_audit_records should be partitioned")
	}
}

func TestMigrateIdempotent(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pgC, err := postgres.Run(ctx,
		"postgres:15-alpine",
		postgres.WithDatabase("dockops"),
		postgres.WithUsername("dockops"),
		postgres.WithPassword("dockops"),
	)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}
	defer pgC.Terminate(ctx)

	connStr, _ := pgC.ConnectionString(ctx, "sslmode=disable")
	pool, err := New(ctx, connStr)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("first Migrate() error: %v", err)
	}
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate() error: %v", err)
	}
}
// 基线种子必须按环境范围赋角色：开发工程师 env_scope='dev'，其余内置角色
// 'all'（历史增量 012 引入该列，已并入 1.0.0 基线）。
func TestSeedRoleEnvScope(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pgC, err := postgres.Run(ctx,
		"postgres:15-alpine",
		postgres.WithDatabase("dockops"),
		postgres.WithUsername("dockops"),
		postgres.WithPassword("dockops"),
	)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}
	defer pgC.Terminate(ctx)

	connStr, _ := pgC.ConnectionString(ctx, "sslmode=disable")
	pool, err := New(ctx, connStr)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("Migrate() error: %v", err)
	}

	// env_scope column exists, NOT NULL, default 'all'.
	var dataType, isNullable, columnDefault string
	err = pool.QueryRow(ctx, `
		SELECT data_type, is_nullable, column_default
		FROM information_schema.columns
		WHERE table_name='ops_roles' AND column_name='env_scope'`).Scan(&dataType, &isNullable, &columnDefault)
	if err != nil {
		t.Fatalf("query env_scope column: %v", err)
	}
	if dataType != "character varying" {
		t.Errorf("env_scope data_type = %q, want character varying", dataType)
	}
	if isNullable != "NO" {
		t.Errorf("env_scope is_nullable = %q, want NO", isNullable)
	}
	if columnDefault != "'all'::character varying" {
		t.Errorf("env_scope column_default = %q, want 'all'::character varying", columnDefault)
	}

	// CHECK constraint exists.
	var constraintExists bool
	err = pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM pg_constraint
			WHERE conname='ops_roles_env_scope_check'
			  AND conrelid='ops_roles'::regclass
		)`).Scan(&constraintExists)
	if err != nil {
		t.Fatalf("query constraint: %v", err)
	}
	if !constraintExists {
		t.Error("ops_roles_env_scope_check constraint should exist")
	}

	// 开发工程师 (code='dev') backfilled to 'dev'.
	var devScope string
	err = pool.QueryRow(ctx, `SELECT env_scope FROM ops_roles WHERE code='dev'`).Scan(&devScope)
	if err != nil {
		t.Fatalf("query dev role scope: %v", err)
	}
	if devScope != "dev" {
		t.Errorf("dev role env_scope = %q, want 'dev'", devScope)
	}

	// All other roles default to 'all'.
	var allCount int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM ops_roles WHERE code!='dev' AND env_scope!='all'`).Scan(&allCount)
	if err != nil {
		t.Fatalf("query non-dev scopes: %v", err)
	}
	if allCount != 0 {
		t.Errorf("non-dev roles with env_scope!='all' count = %d, want 0", allCount)
	}

	// Idempotent: running Migrate again must not error and must not flip dev back to 'all'.
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate() error: %v", err)
	}
	err = pool.QueryRow(ctx, `SELECT env_scope FROM ops_roles WHERE code='dev'`).Scan(&devScope)
	if err != nil {
		t.Fatalf("re-query dev role scope: %v", err)
	}
	if devScope != "dev" {
		t.Errorf("dev role env_scope after re-migrate = %q, want 'dev'", devScope)
	}
}

// L15: ops_roles.members 曾是无人维护的冗余列（历史增量 013 删除）。
// 1.0.0 基线（001–017 合并）直接不含该列；此处验证最终结构，并确认
// 重跑完整迁移幂等不报错。
func TestRolesMembersDropped(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pgC, err := postgres.Run(ctx,
		"postgres:15-alpine",
		postgres.WithDatabase("dockops"),
		postgres.WithUsername("dockops"),
		postgres.WithPassword("dockops"),
	)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}
	defer pgC.Terminate(ctx)

	connStr, _ := pgC.ConnectionString(ctx, "sslmode=disable")
	pool, err := New(ctx, connStr)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("Migrate() error: %v", err)
	}

	var exists bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM information_schema.columns
			WHERE table_name='ops_roles' AND column_name='members'
		)`).Scan(&exists); err != nil {
		t.Fatalf("query members column: %v", err)
	}
	if exists {
		t.Fatal("ops_roles should not carry a members column in the 1.0.0 baseline")
	}

	// The compensating count must still be accurate for the seeded roles.
	var mismatch int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM ops_roles r
		WHERE (SELECT count(*) FROM ops_users u WHERE u.role_id = r.id) = 0
		  AND r.code = 'admin'`).Scan(&mismatch); err != nil {
		t.Fatalf("query admin member count: %v", err)
	}
	if mismatch != 0 {
		t.Error("seeded admin role should have at least one member")
	}

	// 基线中不存在单独的删列迁移文件；重跑完整 Migrate 必须幂等不报错。
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("re-run Migrate: %v", err)
	}
}

// 基线种子必须给内置角色完整授权：管理员持注册表全部 25 个权限点，
// 运维工程师含 nodes:term（历史上 002 清单滞后曾靠增量 014 补齐，已并入基线）。
func TestSeedGrantsNodesTerm(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pgC, err := postgres.Run(ctx,
		"postgres:15-alpine",
		postgres.WithDatabase("dockops"),
		postgres.WithUsername("dockops"),
		postgres.WithPassword("dockops"),
	)
	if err != nil {
		t.Skipf("testcontainers unavailable: %v", err)
	}
	defer pgC.Terminate(ctx)

	connStr, _ := pgC.ConnectionString(ctx, "sslmode=disable")
	pool, err := New(ctx, connStr)
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	defer pool.Close()

	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("Migrate() error: %v", err)
	}

	for _, role := range []string{"系统管理员", "运维工程师"} {
		var has bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM ops_role_perm p JOIN ops_roles r ON r.id = p.role_id
				WHERE r.name = $1 AND p.perm_key = 'nodes:term'
			)`, role).Scan(&has); err != nil {
			t.Fatalf("query %s nodes:term: %v", role, err)
		}
		if !has {
			t.Errorf("role %s must hold nodes:term", role)
		}
	}

	// 管理员应持有注册表里的全部 25 个权限点。
	var count int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM ops_role_perm p JOIN ops_roles r ON r.id = p.role_id
		WHERE r.name = '系统管理员'`).Scan(&count); err != nil {
		t.Fatalf("count admin perms: %v", err)
	}
	if count != 25 {
		t.Errorf("admin permission count = %d, want 25", count)
	}
}

// TestMigrateConcurrent 验证多个进程/测试包同时执行迁移时不会因为
// schema_migrations 版本记录竞争而失败。多个 Go 测试包共享同一个
// DOCKOPS_DB_DSN 时（go test 默认并行编译/运行包）会同时调用 Migrate。
func TestMigrateConcurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		t.Skip("DOCKOPS_DB_DSN not set; concurrent migrate needs a real PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	admin, err := New(ctx, dsn)
	if err != nil {
		t.Skipf("local PG unavailable, skipping: %v", err)
	}
	defer admin.Close()

	name := fmt.Sprintf("dockops_mig_conc_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	defer func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dropCancel()
		if _, err := admin.Exec(dropCtx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Logf("drop test database %s: %v", name, err)
		}
	}()

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	u.Path = "/" + name
	target := u.String()

	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	wantVersions := 0
	for _, e := range entries {
		if !e.IsDir() && len(e.Name()) > 0 && e.Name()[0] != '.' {
			wantVersions++
		}
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			pool, err := New(ctx, target)
			if err == nil {
				err = pool.Migrate(ctx)
				pool.Close()
			}
			errs <- err
		}()
	}
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent Migrate: %v", err)
		}
	}

	pool, err := New(ctx, target)
	if err != nil {
		t.Fatalf("reopen migrated database: %v", err)
	}
	defer pool.Close()
	var got int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&got); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if got != wantVersions {
		t.Errorf("schema_migrations rows = %d, want %d", got, wantVersions)
	}
}
