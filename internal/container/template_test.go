package container

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P1-3：模板存储。PG 集成（025 迁移），无 DSN 时跳过。

func TestTemplateSaveListDeletePG(t *testing.T) {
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
	store := &PgTemplateStore{Pool: pool}

	payload := json.RawMessage(`{"name":"web","image":"nginx:1.25","node_id":1,"cpu_limit":1.5,"mem_limit_mb":512,"ports":[{"host":8080,"container":80,"protocol":"tcp"}]}`)
	tpl, err := store.Save(ctx, "web-std-十七", payload, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Delete(ctx, tpl.ID)
	if tpl.ID == 0 {
		t.Fatal("Save 未回填 ID")
	}

	list, err := store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range list {
		if x.ID == tpl.ID {
			found = true
			var p DraftPayload
			if err := json.Unmarshal(x.Payload, &p); err != nil {
				t.Fatalf("payload 不是合法 DraftPayload: %v", err)
			}
			if p.Image != "nginx:1.25" || p.CPULimit != 1.5 || p.MemLimit != 512 {
				t.Errorf("payload = %+v", p)
			}
		}
	}
	if !found {
		t.Error("List 未返回新建模板")
	}

	// 同名 upsert 更新 payload 且不新增行
	payload2 := json.RawMessage(`{"name":"web2","image":"nginx:1.26","node_id":1}`)
	tpl2, err := store.Save(ctx, "web-std-十七", payload2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if tpl2.ID != tpl.ID {
		t.Errorf("同名 upsert 应复用 ID（%d != %d）", tpl2.ID, tpl.ID)
	}

	// 缺 image 拒绝
	if _, err := store.Save(ctx, "bad-tpl", json.RawMessage(`{"name":"x"}`), 0); err == nil {
		t.Error("缺少 image 的模板应被拒绝")
	}

	// 删除不存在的模板 → sentinel
	if err := store.Delete(ctx, 99999999); err != ErrTemplateNotFound {
		t.Errorf("delete missing = %v, want ErrTemplateNotFound", err)
	}
}
