package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/agent"
	"github.com/cliffdev/dockops/internal/monitor"
	"github.com/cliffdev/dockops/internal/node"
)

// 概览「节点资源状态」直接读节点列表的 cpu/memu：handler 必须把监控环形
// 缓冲区的最新点合并进响应，否则前端环图恒为 0%（节点本身不带实时指标）。
func TestNodeListIncludesLatestMetrics(t *testing.T) {
	repo := newFakeNodeRepoAPI()
	repo.next = 1
	repo.nodes[1] = &node.Node{ID: 1, Name: "dev-01", Host: "10.0.0.5", Env: "dev", Status: "online"}

	mon := monitor.NewService(16)
	if err := mon.IngestAgent(context.Background(), 1, &agent.MetricsSnapshot{
		Version: "1.0.0", CPU: 42.5, MemTotal: 16 << 30, MemUsed: 4 << 30,
		DiskTotal: 100 << 30, DiskUsed: 50 << 30, Timestamp: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	deps := testDeps()
	deps.NodeService = node.NewService(repo)
	deps.MonitorSvc = mon
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(1, "admin", "系统管理员")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var items []struct {
		ID   int64   `json:"id"`
		CPU  float64 `json:"cpu"`
		Memu float64 `json:"memu"`
		Disk float64 `json:"disk"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	got := items[0]
	if got.CPU != 42.5 {
		t.Errorf("cpu = %v, want 42.5", got.CPU)
	}
	if got.Memu != 25 {
		t.Errorf("memu = %v, want 25", got.Memu)
	}
	if got.Disk != 50 {
		t.Errorf("disk = %v, want 50", got.Disk)
	}
}

// 没有上报过的节点：字段返回 0 而不是缺省，前端按 0% 渲染（灰色环图）。
func TestNodeListMetricsZeroWhenNoData(t *testing.T) {
	repo := newFakeNodeRepoAPI()
	repo.next = 1
	repo.nodes[1] = &node.Node{ID: 1, Name: "dev-01", Env: "dev", Status: "offline"}

	deps := testDeps()
	deps.NodeService = node.NewService(repo)
	deps.MonitorSvc = monitor.NewService(16)
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(1, "admin", "系统管理员")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var items []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	for _, key := range []string{"cpu", "memu", "disk"} {
		if _, ok := items[0][key]; !ok {
			t.Errorf("response missing %q for a node without metrics", key)
		}
	}
}
