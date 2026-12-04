package server

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P1-4：ops_sessions 持久化的真实 PG 往返。无 DSN 时跳过。
func TestPgRefreshPersisterRoundTrip(t *testing.T) {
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
	p := &PgRefreshPersister{Pool: pool}
	jti := "test-jti-十七-" + time.Now().Format("150405.000000")
	expiry := time.Now().Add(time.Hour)
	defer pool.Exec(ctx, "DELETE FROM ops_sessions WHERE refresh_jti=$1", jti)

	if err := p.Upsert(ctx, jti, 42, expiry); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.Valid(ctx, jti); err != nil || !ok {
		t.Fatalf("Valid = %v/%v, want true", ok, err)
	}
	// 幂等 upsert（轮换重放）
	if err := p.Upsert(ctx, jti, 42, expiry); err != nil {
		t.Fatal(err)
	}
	if err := p.Revoke(ctx, jti); err != nil {
		t.Fatal(err)
	}
	if ok, _ := p.Valid(ctx, jti); ok {
		t.Error("吊销后 Valid 应为 false")
	}
	// 恢复列表不含已吊销行
	active, err := p.LoadActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range active {
		if r.TokenID == jti {
			t.Error("LoadActive 不应返回已吊销登记")
		}
	}
	// Sweep 删除过期行
	if _, err := pool.Exec(ctx, "UPDATE ops_sessions SET expires_at=now()-interval '1 hour' WHERE refresh_jti=$1", jti); err != nil {
		t.Fatal(err)
	}
	if err := p.Sweep(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = pool.QueryRow(ctx, "SELECT count(*) FROM ops_sessions WHERE refresh_jti=$1", jti).Scan(&n)
	if n != 0 {
		t.Error("Sweep 未删除过期行")
	}
}
