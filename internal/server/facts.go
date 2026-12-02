package server

import (
	"context"
	"log"
	"time"

	"github.com/cliffdev/dockops/internal/node"
)

// 节点规格（Docker 版本 / 操作系统 / CPU 核数 / 内存）来自节点 Docker
// Engine 的 GET /info，无法从 agent 心跳得到。首次接入的节点由连接测试
// 立即采集，其余由本循环补采：每 tick 取 facts_updated_at 过期或为空的
// 节点，逐个刷新；单个节点失败只记日志，不影响其他节点。
const (
	factsRefreshInterval = 5 * time.Minute
	factsRefreshStale    = 30 * time.Minute
	factsRefreshTimeout  = 15 * time.Second
)

// factsRefresher is the subset of node.Service the loop needs.
type factsRefresher interface {
	NodeIDsNeedingFacts(ctx context.Context, staleBefore time.Time) ([]int64, error)
	RefreshFacts(ctx context.Context, id int64) error
}

func startNodeFactsLoop(ctx context.Context, svc factsRefresher, interval, staleAfter time.Duration, logf func(string, ...any)) {
	if svc == nil {
		return
	}
	if interval <= 0 {
		interval = factsRefreshInterval
	}
	if staleAfter <= 0 {
		staleAfter = factsRefreshStale
	}
	if logf == nil {
		logf = log.Printf
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refreshStaleFacts(ctx, svc, time.Now().Add(-staleAfter), logf)
			}
		}
	}()
}

// refreshStaleFacts performs one pass. Split out so tests can drive it
// without waiting for a ticker.
func refreshStaleFacts(ctx context.Context, svc factsRefresher, staleBefore time.Time, logf func(string, ...any)) {
	ids, err := svc.NodeIDsNeedingFacts(ctx, staleBefore)
	if err != nil {
		logf("node facts: list stale nodes: %v", err)
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		cctx, cancel := context.WithTimeout(ctx, factsRefreshTimeout)
		err := svc.RefreshFacts(cctx, id)
		cancel()
		if err != nil {
			logf("node facts: refresh node %d: %v", id, err)
		}
	}
}

// ensure node.Service satisfies the loop's interface at compile time.
var _ factsRefresher = (*node.Service)(nil)
