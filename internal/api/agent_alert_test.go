package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/monitor"
	"github.com/cliffdev/dockops/internal/notify"
	"github.com/go-chi/chi/v5"
)

// captureNotifyRepo 记录 Fire 产生的通知，用于断言节点名已落库（M12）。
type captureNotifyRepo struct {
	created []*notify.Notification
}

func (r *captureNotifyRepo) Create(ctx context.Context, n *notify.Notification) error {
	r.created = append(r.created, n)
	return nil
}
func (r *captureNotifyRepo) List(ctx context.Context, unreadOnly bool, limit int) ([]*notify.Notification, error) {
	return nil, nil
}
func (r *captureNotifyRepo) MarkRead(ctx context.Context, id int64) error { return nil }
func (r *captureNotifyRepo) MarkAllRead(ctx context.Context) error        { return nil }
func (r *captureNotifyRepo) CountUnread(ctx context.Context) (int, error) { return 0, nil }
func (r *captureNotifyRepo) LastTrigger(ctx context.Context, n string) (*notify.Notification, error) {
	return nil, nil
}

// M12：磁盘水位告警必须带上节点名，否则去重键退化为 "disk_watermark:"，
// 多节点只告警一次，且通知列表无法定位节点。
func TestAgentMetricsAlertCarriesNodeName(t *testing.T) {
	repo := &captureNotifyRepo{}
	notifySvc := notify.NewService(repo, nil)

	handler := agentMetricsHandler(monitor.NewService(10), notifySvc, nil, nil,
		func(ctx context.Context, id int64) (string, error) { return "prod-01", nil }, nil)

	// 磁盘 90% > 80% 阈值，应触发 disk_watermark。
	body := fmt.Sprintf(`{"version":"1.0.0","cpu":12.5,"mem_total":1000,"mem_used":500,`+
		`"disk_total":1000,"disk_used":900,"timestamp":%d}`, time.Now().UnixMilli())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/7/metrics", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "7")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent metrics status = %d, body %s", rec.Code, rec.Body.String())
	}
	if len(repo.created) == 0 {
		t.Fatal("磁盘超阈值未产生告警通知")
	}
	for _, n := range repo.created {
		if n.NodeName != "prod-01" {
			t.Errorf("告警 NodeName = %q, want prod-01（M12）", n.NodeName)
		}
	}
}
