package node

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// The agent-reported source address round-trips through SaveHost and is
// visible in List (keyword search includes it).
func TestNodeSourceAddressPersist(t *testing.T) {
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

	_, _ = pool.Exec(ctx, `DELETE FROM ops_nodes WHERE name='node-agent-addr'`)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_nodes WHERE name='node-agent-addr'`) })

	repo := &PgxNodeRepo{Pool: pool}
	n := &Node{Name: "node-agent-addr", Env: "dev"}
	if err := repo.Create(ctx, n); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.SaveHost(ctx, n.ID, "10.0.0.9:51234"); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	got, err := repo.GetByID(ctx, n.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.Host != "10.0.0.9:51234" {
		t.Errorf("host = %q, want agent-reported address", got.Host)
	}

	nodes, err := repo.List(ctx, "", "10.0.0.9")
	if err != nil {
		t.Fatalf("keyword search by source address: err=%v", err)
	}
	// 共享开发库里可能有其它历史的节点也匹配该地址，断言「命中集合包含
	// 本测试节点且每行都真正匹配关键字」，而非全库唯一性（脆弱）。
	found := false
	for _, x := range nodes {
		if x.ID == n.ID {
			found = true
		}
		if !strings.Contains(x.Host, "10.0.0.9") && !strings.Contains(x.Name, "10.0.0.9") {
			t.Errorf("keyword search returned unrelated node %q (host=%q)", x.Name, x.Host)
		}
	}
	if !found {
		t.Error("keyword search by source address did not return the created node")
	}
}

// Agent tokens persist and rotate independently of node metadata edits.
func TestNodeAgentTokenPersist(t *testing.T) {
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

	_, _ = pool.Exec(ctx, `DELETE FROM ops_nodes WHERE name='node-agent-token'`)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM ops_nodes WHERE name='node-agent-token'`) })

	repo := &PgxNodeRepo{Pool: pool}
	n := &Node{Name: "node-agent-token", Env: "prod", Note: "meta"}
	if err := repo.Create(ctx, n); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := repo.SaveAgentToken(ctx, n.ID, "token-a"); err != nil {
		t.Fatalf("SaveAgentToken: %v", err)
	}
	got, err := repo.AgentToken(ctx, n.ID)
	if err != nil || got != "token-a" {
		t.Fatalf("AgentToken = %q, err=%v", got, err)
	}
	// rotation overwrites
	if err := repo.SaveAgentToken(ctx, n.ID, "token-b"); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if got, _ = repo.AgentToken(ctx, n.ID); got != "token-b" {
		t.Errorf("token after rotation = %q, want token-b", got)
	}
	// metadata edit must not touch the token
	if err := repo.Update(ctx, &Node{ID: n.ID, Name: "node-agent-token", Env: "prod", Note: "edited"}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got, _ = repo.AgentToken(ctx, n.ID); got != "token-b" {
		t.Errorf("token after metadata edit = %q, want token-b", got)
	}
}
