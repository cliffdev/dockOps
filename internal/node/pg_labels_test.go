package node

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P1-2：标签持久化往返（023 迁移）。无 DSN 时跳过。
func TestNodeLabelsPersistRoundTrip(t *testing.T) {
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
	repo := &PgxNodeRepo{Pool: pool}

	name := "label-test-" + time.Now().Format("150405.000000")
	n := &Node{Name: name, Env: "dev", Labels: []string{"web", "mysql"}}
	if err := repo.Create(ctx, n); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM ops_nodes WHERE id=$1", n.ID)

	got, err := repo.GetByID(ctx, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Labels) != 2 || got.Labels[0] != "web" || got.Labels[1] != "mysql" {
		t.Fatalf("labels = %v, want [web mysql]", got.Labels)
	}

	// 编辑替换标签
	got.Labels = []string{"cache"}
	if err := repo.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, err := repo.GetByID(ctx, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Labels) != 1 || again.Labels[0] != "cache" {
		t.Errorf("updated labels = %v, want [cache]", again.Labels)
	}

	// 列表同样回读
	list, err := repo.List(ctx, "dev", name)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range list {
		if x.ID == n.ID && len(x.Labels) == 1 && x.Labels[0] == "cache" {
			found = true
		}
	}
	if !found {
		t.Error("List 未回读标签")
	}
}
