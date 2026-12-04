package api

import (
	"net/http"
	"strconv"

	"github.com/cliffdev/dockops/internal/monitor"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/go-chi/chi/v5"
)

// 阶段十八：容器级指标历史查询。
// GET /api/v1/containers/{nodeId}/{id}/metrics?range=1h|6h|24h|7d
// 只读路由，权限点 containers:view；历史库未接线时返回 has_data=false。
// 与其它容器端点一致做环境隔离：dev 作用域不能读取 prod 节点指标。
func containerMetricsHandler(svc *monitor.Service, nodeSvc *node.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeErr(w, 501, 5000, "monitor service not configured")
			return
		}
		nodeID, err := strconv.ParseInt(chi.URLParam(r, "nodeId"), 10, 64)
		if err != nil || nodeID <= 0 {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		id := chi.URLParam(r, "id")
		if id == "" {
			writeErr(w, 400, 4000, "container id required")
			return
		}
		// H17：环境范围隔离。节点服务未接线（测试）时跳过，与容器服务
		// assertNodeEnv 的 nil-gateway 语义一致。
		if nodeSvc != nil {
			n, err := nodeSvc.Get(r.Context(), nodeID)
			if err != nil || n == nil {
				writeErr(w, 404, 4004, "node not found")
				return
			}
			if scope := rbac.EnvScope(r.Context()); scope != "" && !rbac.EnvAllowed(scope, n.Env) {
				writeErr(w, 503, 5031, rbac.ErrEnvIsolated.Error())
				return
			}
		}
		res, err := svc.GetContainerMetrics(r.Context(), nodeID, id, r.URL.Query().Get("range"))
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, res)
	}
}
