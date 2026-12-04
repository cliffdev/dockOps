package server

import (
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/notify"
)

// 阶段十七 P1-5：容器异常退出侦测。

func TestParseExitCode(t *testing.T) {
	cases := []struct {
		status string
		code   int
		ok     bool
	}{
		{"Exited (137) 2 minutes ago", 137, true},
		{"Exited (0) 1 hour ago", 0, true},
		{"Up 3 hours", 0, false},
		{"Created", 0, false},
		{"Dead", 0, false},
	}
	for _, c := range cases {
		code, ok := parseExitCode(c.status)
		if code != c.code || ok != c.ok {
			t.Errorf("parseExitCode(%q) = %d/%v, want %d/%v", c.status, code, ok, c.code, c.ok)
		}
	}
}

// fakeNotifyRepo captures notifications for assertions.
type fakeNotifyRepo struct {
	items []*notify.Notification
}

func (f *fakeNotifyRepo) Create(_ context.Context, n *notify.Notification) error {
	n.ID = int64(len(f.items) + 1)
	n.CreatedAt = time.Now()
	f.items = append(f.items, n)
	return nil
}
func (f *fakeNotifyRepo) List(context.Context, bool, int) ([]*notify.Notification, error) {
	return f.items, nil
}
func (f *fakeNotifyRepo) MarkRead(context.Context, int64) error    { return nil }
func (f *fakeNotifyRepo) MarkAllRead(context.Context) error        { return nil }
func (f *fakeNotifyRepo) CountUnread(context.Context) (int, error) { return len(f.items), nil }
func (f *fakeNotifyRepo) LastTrigger(context.Context, string) (*notify.Notification, error) {
	return nil, nil
}

func TestContainerExitWatcherFiresOnAbnormalExit(t *testing.T) {
	repo := &fakeNotifyRepo{}
	svc := notify.NewService(repo, nil)
	w := newContainerExitWatcher(svc)
	ctx := context.Background()

	// 基线轮：只有运行中的容器，不产生通知。
	w.observe(ctx, 1, "prod-01", []container.Row{
		{ID: "aaa", Name: "web", Status: "Up 3 hours"},
		{ID: "bbb", Name: "api", Status: "Up 1 hour"},
	})
	if len(repo.items) != 0 {
		t.Fatalf("基线轮不应告警，got %d", len(repo.items))
	}

	// 第二轮：web 正常退出（0）不告警；api 被 OOM/强杀（137）告警。
	w.observe(ctx, 1, "prod-01", []container.Row{
		{ID: "aaa", Name: "web", Status: "Exited (0) 1 minute ago"},
		{ID: "bbb", Name: "api", Status: "Exited (137) 30 seconds ago"},
	})
	if len(repo.items) != 1 {
		t.Fatalf("notifications = %d, want 1（仅 api 137）", len(repo.items))
	}
	n := repo.items[0]
	if n.Type != "container_error" || n.Severity != "critical" {
		t.Errorf("notification = %+v", n)
	}
	if n.Title == "" || n.NodeName != "prod-01" {
		t.Errorf("title/node = %q/%q", n.Title, n.NodeName)
	}

	// 第三轮：状态不再变化 → 不重复告警。
	w.observe(ctx, 1, "prod-01", []container.Row{
		{ID: "aaa", Name: "web", Status: "Exited (0) 2 minutes ago"},
		{ID: "bbb", Name: "api", Status: "Exited (137) 1 minute ago"},
	})
	if len(repo.items) != 1 {
		t.Errorf("重复轮不应再告警，got %d", len(repo.items))
	}
}

// 容器被删除（从列表完全消失）不视为异常退出（删除操作本身有审计）。
func TestContainerExitWatcherIgnoresDeletion(t *testing.T) {
	repo := &fakeNotifyRepo{}
	svc := notify.NewService(repo, nil)
	w := newContainerExitWatcher(svc)
	ctx := context.Background()

	w.observe(ctx, 1, "prod-01", []container.Row{{ID: "aaa", Name: "web", Status: "Up 3 hours"}})
	w.observe(ctx, 1, "prod-01", []container.Row{}) // 被删除
	if len(repo.items) != 0 {
		t.Errorf("删除不应产生退出告警，got %d", len(repo.items))
	}
}

// 容器重启后再次异常退出 → 再次告警（基线随轮次更新）。
func TestContainerExitWatcherFiresAgainAfterRestart(t *testing.T) {
	repo := &fakeNotifyRepo{}
	svc := notify.NewService(repo, nil)
	w := newContainerExitWatcher(svc)
	ctx := context.Background()

	w.observe(ctx, 1, "n1", []container.Row{{ID: "aaa", Name: "web", Status: "Up 3 hours"}})
	w.observe(ctx, 1, "n1", []container.Row{{ID: "aaa", Name: "web", Status: "Exited (1) 1 minute ago"}})
	w.observe(ctx, 1, "n1", []container.Row{{ID: "aaa", Name: "web", Status: "Up 5 seconds"}}) // 重启
	w.observe(ctx, 1, "n1", []container.Row{{ID: "aaa", Name: "web", Status: "Exited (1) 5 seconds ago"}})
	if len(repo.items) != 2 {
		t.Errorf("notifications = %d, want 2（两次异常退出）", len(repo.items))
	}
}
