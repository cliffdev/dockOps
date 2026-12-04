package notify

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十八：规则定向渠道的真实 PG 往返（027 迁移）。无 DSN 时跳过。
func TestRuleChannelIDsRoundTripPG(t *testing.T) {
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
	repo := &SQLRepo{Pool: pool}

	name := fmt.Sprintf("it_route_%d", time.Now().UnixNano())
	rule := &Rule{
		Name: name, Type: "disk_watermark", Op: ">=", Threshold: 80,
		Severity: "warning", SilenceMinutes: 60, Enabled: true,
		ChannelIDs: []int64{7, 9},
	}
	if err := repo.CreateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM ops_alert_rules WHERE id=$1", rule.ID)

	find := func(rules []Rule) *Rule {
		for i := range rules {
			if rules[i].ID == rule.ID {
				return &rules[i]
			}
		}
		return nil
	}
	rules, err := repo.ListRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := find(rules)
	if got == nil || len(got.ChannelIDs) != 2 || got.ChannelIDs[0] != 7 || got.ChannelIDs[1] != 9 {
		t.Fatalf("ListRules channel_ids = %+v", got)
	}

	enabled, err := repo.ListEnabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := find(enabled); got == nil || len(got.ChannelIDs) != 2 {
		t.Fatalf("ListEnabled channel_ids = %+v", got)
	}

	rule.ChannelIDs = []int64{9}
	rule.Name = name // 同一行更新
	if err := repo.UpdateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	rules, _ = repo.ListRules(ctx)
	if got := find(rules); got == nil || len(got.ChannelIDs) != 1 || got.ChannelIDs[0] != 9 {
		t.Fatalf("updated channel_ids = %+v", got)
	}
}
