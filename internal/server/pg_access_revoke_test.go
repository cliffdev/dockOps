package server

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十八：ops_token_revocations 持久化的真实 PG 往返。无 DSN 时跳过。
func TestPgAccessRevokerRoundTrip(t *testing.T) {
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		t.Skip("DOCKOPS_DB_DSN not set; PG integration test")
	}
	ctx := context.Background()
	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	p := &PgAccessRevoker{Pool: pool}
	jti := "test-access-jti-" + time.Now().Format("150405.000000")
	defer pool.Exec(ctx, "DELETE FROM ops_token_revocations WHERE token_jti=$1", jti)

	if err := p.Revoke(ctx, jti, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	// 幂等：重复吊销取较晚的过期时间。
	if err := p.Revoke(ctx, jti, time.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.Revoked(ctx, jti); err != nil || !ok {
		t.Fatalf("Revoked = %v/%v, want true", ok, err)
	}

	// 过期后 Sweep 删除，查询变 false。
	if _, err := pool.Exec(ctx, "UPDATE ops_token_revocations SET expires_at=now()-interval '1 hour' WHERE token_jti=$1", jti); err != nil {
		t.Fatal(err)
	}
	if ok, _ := p.Revoked(ctx, jti); ok {
		t.Error("过期吊销记录不应生效")
	}
	if err := p.Sweep(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM ops_token_revocations WHERE token_jti=$1", jti).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("Sweep 后剩余 %d 行，want 0", count)
	}
}
