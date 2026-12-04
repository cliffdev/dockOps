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
	"github.com/go-chi/chi/v5"
)

// 新 Agent 上报 host_ips：平台按节点原样接收（去重/校验在 node.Service）。
func TestAgentMetricsReportsHostIPs(t *testing.T) {
	var gotNode int64
	var gotIPs []string
	handler := agentMetricsHandler(monitor.NewService(10), nil, nil, nil, nil,
		func(ctx context.Context, nodeID int64, ips []string) error {
			gotNode = nodeID
			gotIPs = append([]string(nil), ips...)
			return nil
		})

	body := fmt.Sprintf(`{"version":"1.0.0","cpu":12.5,"mem_total":1000,"mem_used":500,`+
		`"host_ips":["10.0.0.5","192.168.1.8"],"timestamp":%d}`, time.Now().UnixMilli())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/7/metrics", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "7")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if gotNode != 7 {
		t.Errorf("node id = %d, want 7", gotNode)
	}
	if len(gotIPs) != 2 || gotIPs[0] != "10.0.0.5" || gotIPs[1] != "192.168.1.8" {
		t.Errorf("host ips = %v, want [10.0.0.5 192.168.1.8]", gotIPs)
	}
}

// 旧 Agent 不带 host_ips：退回连接来源 IP，至少能显示一个主机地址，
// 避免升级前节点「主机 IP」列一直是空。
func TestAgentMetricsFallsBackToSourceIP(t *testing.T) {
	var gotIPs []string
	handler := agentMetricsHandler(monitor.NewService(10), nil, nil, nil, nil,
		func(ctx context.Context, nodeID int64, ips []string) error {
			gotIPs = append([]string(nil), ips...)
			return nil
		})

	body := fmt.Sprintf(`{"version":"1.0.0","cpu":1,"mem_total":1000,"mem_used":10,`+
		`"timestamp":%d}`, time.Now().UnixMilli())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/7/metrics", strings.NewReader(body))
	req.RemoteAddr = "203.0.113.5:34567"
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "7")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if len(gotIPs) != 1 || gotIPs[0] != "203.0.113.5" {
		t.Errorf("fallback host ips = %v, want [203.0.113.5]", gotIPs)
	}
}
