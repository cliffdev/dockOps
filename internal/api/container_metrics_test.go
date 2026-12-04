package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/monitor"
	"github.com/cliffdev/dockops/internal/node"
)

// 阶段十八：容器指标历史路由契约。

type fakeContainerHistory struct {
	points []monitor.ContainerPoint
	err    error
}

func (f *fakeContainerHistory) QueryContainerBucketed(context.Context, int64, string, time.Time, time.Time, time.Duration) ([]monitor.ContainerPoint, error) {
	return f.points, f.err
}

func TestContainerMetricsRoutePermMapping(t *testing.T) {
	perm, _, _, ok := routePerm("GET", "/api/v1/containers/7/abc123/metrics")
	if !ok || perm != "containers:view" {
		t.Errorf("perm = %q ok=%v, want containers:view", perm, ok)
	}
}

func TestContainerMetricsHandlerReturnsSeries(t *testing.T) {
	deps := testDeps()
	deps.MonitorSvc.SetContainerHistory(&fakeContainerHistory{points: []monitor.ContainerPoint{
		{Timestamp: time.Now().Add(-time.Minute).UnixMilli(), CPU: 12.5, MemUsage: 100, MemLimit: 200, NetRX: 10, NetTX: 5},
		{Timestamp: time.Now().UnixMilli(), CPU: 30, MemUsage: 150, MemLimit: 200, NetRX: 20, NetTX: 8},
	}})
	router := NewRouter(deps)

	req := httptest.NewRequest("GET", "/api/v1/containers/7/abc123/metrics?range=1h", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		NodeID      int64              `json:"node_id"`
		ContainerID string             `json:"container_id"`
		HasData     bool               `json:"has_data"`
		CPU         []float64          `json:"cpu"`
		Mem         []monitor.MemPoint `json:"mem"`
		Net         []monitor.NetPoint `json:"net"`
		Labels      []string           `json:"labels"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.HasData || resp.NodeID != 7 || resp.ContainerID != "abc123" {
		t.Fatalf("resp = %+v", resp)
	}
	if len(resp.CPU) != 2 || resp.CPU[1] != 30 {
		t.Errorf("cpu = %v", resp.CPU)
	}
	if len(resp.Mem) != 2 || resp.Mem[1].Used != 150 || resp.Mem[1].Total != 200 {
		t.Errorf("mem = %+v", resp.Mem)
	}
	if len(resp.Labels) != 2 {
		t.Errorf("labels = %v", resp.Labels)
	}
}

// 无历史样本：200 + has_data=false + 空数组（不得返回 null）。
func TestContainerMetricsHandlerEmpty(t *testing.T) {
	deps := testDeps()
	router := NewRouter(deps)
	req := httptest.NewRequest("GET", "/api/v1/containers/7/abc123/metrics?range=24h", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"has_data":false`, `"cpu":[]`, `"mem":[]`, `"net":[]`, `"labels":[]`} {
		if !strings.Contains(body, want) {
			t.Errorf("body %s missing %s", body, want)
		}
	}
}

func TestContainerMetricsHandlerInvalidNode(t *testing.T) {
	deps := testDeps()
	router := NewRouter(deps)
	req := httptest.NewRequest("GET", "/api/v1/containers/not-a-number/abc/metrics", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// 历史库故障：500 而不是伪装成空曲线。
func TestContainerMetricsHandlerSurfacesStoreError(t *testing.T) {
	deps := testDeps()
	deps.MonitorSvc.SetContainerHistory(&fakeContainerHistory{err: errors.New("db down")})
	router := NewRouter(deps)
	req := httptest.NewRequest("GET", "/api/v1/containers/7/abc/metrics?range=1h", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 500 {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// H17：dev 作用域不能读取 prod 节点的容器指标。
func TestContainerMetricsEnvIsolation(t *testing.T) {
	deps := testDeps()
	repo := newFakeNodeRepoAPI()
	repo.nodes[7] = &node.Node{ID: 7, Name: "prod-01", Env: "prod"}
	deps.NodeService = node.NewService(repo)
	deps.MonitorSvc.SetContainerHistory(&fakeContainerHistory{points: []monitor.ContainerPoint{
		{Timestamp: time.Now().UnixMilli(), CPU: 1},
	}})
	router := NewRouter(deps)

	req := httptest.NewRequest("GET", "/api/v1/containers/7/abc/metrics?range=1h", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "开发工程师", "developer"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 503 {
		t.Fatalf("dev scope status = %d, want 503 (env isolated)", rec.Code)
	}

	// 管理员不受环境限制。
	req = httptest.NewRequest("GET", "/api/v1/containers/7/abc/metrics?range=1h", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("admin status = %d, want 200", rec.Code)
	}
}
