package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/cliffdev/dockops/internal/stats"
)

// statsRepoStub serves a fixed baseline so the handler can be exercised
// without a database.
type statsRepoStub struct {
	base   stats.Counts
	baseAt time.Time
	ok     bool
}

func (s statsRepoStub) Insert(ctx context.Context, at time.Time, c stats.Counts) error { return nil }
func (s statsRepoStub) LatestAt(ctx context.Context, at time.Time) (stats.Counts, time.Time, bool, error) {
	return s.base, s.baseAt, s.ok, nil
}
func (s statsRepoStub) PruneBefore(ctx context.Context, before time.Time) (int64, error) {
	return 0, nil
}

func newStatsSvcForTest() *stats.Service {
	svc := stats.NewService(statsRepoStub{
		base:   stats.Counts{NodesOnline: 2, ContainersRunning: 9},
		baseAt: time.Now().Add(-24 * time.Hour),
		ok:     true,
	}, func(ctx context.Context) (stats.Counts, error) {
		return stats.Counts{NodesOnline: 3, ContainersRunning: 11}, nil
	})
	return svc
}

// 环境受限角色只看到过滤后的计数，拿它比全局快照会得出错误同比，
// 因此 previous 必须为 null（前端隐藏趋势行）。
func TestStatsOverviewDropsBaselineForScopedRole(t *testing.T) {
	h := statsOverviewHandler(newStatsSvcForTest())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stats/overview", nil)
	req = req.WithContext(rbac.WithEnvScope(req.Context(), "dev"))
	rec := httptest.NewRecorder()
	h(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got stats.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Previous != nil {
		t.Errorf("previous = %+v, want null for an env-scoped caller", got.Previous)
	}
	if got.Current.NodesOnline != 3 {
		t.Errorf("current.nodes_online = %d, want 3", got.Current.NodesOnline)
	}
}

func TestStatsOverviewReturnsBaselineForGlobalRole(t *testing.T) {
	h := statsOverviewHandler(newStatsSvcForTest())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stats/overview", nil)
	rec := httptest.NewRecorder()
	h(rec, req)

	var got stats.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Previous == nil || got.Previous.NodesOnline != 2 {
		t.Fatalf("previous = %+v, want baseline with 2 online nodes", got.Previous)
	}
}

// 服务未接线时必须报 501，不能 200 空对象让前端以为「没有基线」。
func TestStatsOverviewNilService(t *testing.T) {
	h := statsOverviewHandler(nil)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/v1/stats/overview", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501", rec.Code)
	}
}
