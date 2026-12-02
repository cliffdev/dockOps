package notify

import (
	"context"
	"testing"
	"time"
)

// ─── mock repo ─────────────────────────────────────────────────

type memRepo struct {
	items   []*Notification
	nextID  int64
	readSet map[int64]bool
}

func newMemRepo() *memRepo {
	return &memRepo{readSet: make(map[int64]bool)}
}

func (r *memRepo) Create(ctx context.Context, n *Notification) error {
	r.nextID++
	n.ID = r.nextID
	n.CreatedAt = time.Now()
	n.Read = false
	r.items = append(r.items, n)
	return nil
}

func (r *memRepo) List(ctx context.Context, unreadOnly bool, limit int) ([]*Notification, error) {
	out := []*Notification{}
	for _, n := range r.items {
		if unreadOnly && n.Read {
			continue
		}
		out = append(out, n)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *memRepo) MarkRead(ctx context.Context, id int64) error {
	r.readSet[id] = true
	for _, n := range r.items {
		if n.ID == id {
			n.Read = true
			now := time.Now()
			n.ReadAt = &now
		}
	}
	return nil
}

func (r *memRepo) MarkAllRead(ctx context.Context) error {
	for _, n := range r.items {
		if !n.Read {
			n.Read = true
			now := time.Now()
			n.ReadAt = &now
		}
	}
	return nil
}

func (r *memRepo) CountUnread(ctx context.Context) (int, error) {
	c := 0
	for _, n := range r.items {
		if !n.Read {
			c++
		}
	}
	return c, nil
}

func (r *memRepo) LastTrigger(ctx context.Context, ruleName string) (*Notification, error) {
	return nil, nil
}

// ─── EvaluateRule ─────────────────────────────────────────────

func TestEvaluateRuleOffline(t *testing.T) {
	rule := Rule{Name: "node_offline_24h", Type: "node_offline", Threshold: 24}
	n := EvaluateRule(rule, "prod-node-01", 30, 50)
	if n == nil {
		t.Fatal("expected notification for 30h offline")
	}
	if n.Type != "node_offline" {
		t.Errorf("type = %q, want node_offline", n.Type)
	}
	if n.Severity != "critical" {
		t.Errorf("severity = %q, want critical", n.Severity)
	}
	if n.Title == "" {
		t.Error("title should not be empty")
	}
}

func TestEvaluateRuleOfflineBelowThreshold(t *testing.T) {
	rule := Rule{Name: "node_offline_24h", Type: "node_offline", Threshold: 24}
	n := EvaluateRule(rule, "prod-node-01", 10, 50)
	if n != nil {
		t.Error("10h offline should not fire (threshold 24h)")
	}
}

func TestEvaluateRuleDiskWatermark(t *testing.T) {
	rule := Rule{Name: "disk_watermark_80", Type: "disk_watermark", Threshold: 80}
	n := EvaluateRule(rule, "prod-node-01", 0, 85)
	if n == nil {
		t.Fatal("expected notification for 85% disk")
	}
	if n.Severity != "warning" {
		t.Errorf("severity = %q, want warning", n.Severity)
	}
}

func TestEvaluateRuleDiskBelowThreshold(t *testing.T) {
	rule := Rule{Name: "disk_watermark_80", Type: "disk_watermark", Threshold: 80}
	n := EvaluateRule(rule, "prod-node-01", 0, 60)
	if n != nil {
		t.Error("60% disk should not fire")
	}
}

// ─── Fire + once-per-cycle ────────────────────────────────────

func TestFireOncePerCycle(t *testing.T) {
	repo := newMemRepo()
	svc := NewService(repo, nil)

	n := &Notification{Type: "node_offline", NodeName: "prod-node-01", Title: "离线", Severity: "critical"}
	if err := svc.Fire(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	// second fire same key → skipped
	if err := svc.Fire(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	if len(repo.items) != 1 {
		t.Errorf("items = %d, want 1 (once per cycle)", len(repo.items))
	}

	// clear + fire again → new notification
	svc.ClearFired("node_offline", "prod-node-01")
	if err := svc.Fire(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	if len(repo.items) != 2 {
		t.Errorf("items = %d after clear+fire, want 2", len(repo.items))
	}
}

// ─── List + MarkRead ───────────────────────────────────────────

func TestListMarkRead(t *testing.T) {
	repo := newMemRepo()
	svc := NewService(repo, nil)

	svc.Fire(context.Background(), &Notification{Type: "disk_watermark", NodeName: "n1", Title: "t1", Severity: "warning"})
	svc.Fire(context.Background(), &Notification{Type: "node_offline", NodeName: "n2", Title: "t2", Severity: "critical"})

	all, _ := svc.List(context.Background(), false, 10)
	if len(all) != 2 {
		t.Fatalf("List = %d, want 2", len(all))
	}

	unread, _ := svc.List(context.Background(), true, 10)
	if len(unread) != 2 {
		t.Fatalf("unread = %d, want 2", len(unread))
	}

	if err := svc.MarkRead(context.Background(), all[0].ID); err != nil {
		t.Fatal(err)
	}
	unread2, _ := svc.List(context.Background(), true, 10)
	if len(unread2) != 1 {
		t.Errorf("after MarkRead unread = %d, want 1", len(unread2))
	}

	count, _ := svc.CountUnread(context.Background())
	if count != 1 {
		t.Errorf("CountUnread = %d, want 1", count)
	}

	if err := svc.MarkAllRead(context.Background()); err != nil {
		t.Fatal(err)
	}
	count2, _ := svc.CountUnread(context.Background())
	if count2 != 0 {
		t.Errorf("after MarkAllRead count = %d, want 0", count2)
	}
}

// ─── BuiltinRules ─────────────────────────────────────────────

func TestBuiltinRules(t *testing.T) {
	if len(BuiltinRules) != 2 {
		t.Fatalf("BuiltinRules = %d, want 2", len(BuiltinRules))
	}
	types := map[string]bool{}
	for _, r := range BuiltinRules {
		types[r.Type] = true
	}
	if !types["node_offline"] || !types["disk_watermark"] {
		t.Error("must include both node_offline and disk_watermark rules")
	}
}
