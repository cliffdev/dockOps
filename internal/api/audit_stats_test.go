package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/audit"
)

// fakeAuditRepo 支持按页返回记录，并可选实现 ResultCounts（M26）。
type fakeAuditRepo struct {
	items      []audit.Record
	total      int
	success    int
	lastFilter audit.Filter
}

func (r *fakeAuditRepo) List(ctx context.Context, f audit.Filter) ([]audit.Record, int, error) {
	r.lastFilter = f
	return r.items, r.total, nil
}

func (r *fakeAuditRepo) ResultCounts(ctx context.Context, f audit.Filter) (int, int, error) {
	return r.success, r.total, nil
}

// 只实现 List 的仓储，用于验证降级路径。
type listOnlyAuditRepo struct{}

func (listOnlyAuditRepo) List(ctx context.Context, f audit.Filter) ([]audit.Record, int, error) {
	return []audit.Record{{ID: 1, Result: "success"}}, 1, nil
}

// M26：成功率必须按筛选条件下的全量结果计算，而不是当前页。
func TestAuditListSuccessRateUsesTotals(t *testing.T) {
	// 当前页 2 条全是 success，但全量 200 条里只有 90 条成功 → 45%。
	repo := &fakeAuditRepo{
		items: []audit.Record{
			{ID: 1, Result: "success", OccurredAt: time.Now()},
			{ID: 2, Result: "success", OccurredAt: time.Now()},
		},
		total:   200,
		success: 90,
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/audit?page=1&per_page=2", nil)
	rec := httptest.NewRecorder()
	auditListHandler(repo).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		SuccessRate *float64 `json:"success_rate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body.SuccessRate == nil {
		t.Fatal("success_rate 不应为 null")
	}
	if got := *body.SuccessRate; got != 45.0 {
		t.Errorf("success_rate = %v, want 45.0（全量 90/200）", got)
	}
}

// 仓储不具备全量统计能力时，不展示页内拼出来的假成功率。
func TestAuditListSuccessRateNilWhenStatsUnsupported(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/audit", nil)
	rec := httptest.NewRecorder()
	auditListHandler(listOnlyAuditRepo{}).ServeHTTP(rec, req)

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body["success_rate"] != nil {
		t.Errorf("success_rate = %v, want null（无全量统计能力时不得用页内数据推算）", body["success_rate"])
	}
}
