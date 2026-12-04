package monitor

import (
	"context"
	"time"
)

// 阶段十八：容器级指标历史。
// 实时快照仍在内存（TOP/列表用），历史曲线来自 026 迁移的
// ops_container_metric_samples：采集循环每轮把样本交给 ContainerSink，
// 查询时在 SQL 侧按时间桶聚合，返回点数有界（与宿主机历史同一套语义）。

// ContainerPoint is one aggregated container metric sample.
type ContainerPoint struct {
	Timestamp int64
	CPU       float64
	MemUsage  uint64
	MemLimit  uint64
	NetRX     uint64
	NetTX     uint64
}

// ContainerHistoryStore queries persisted container samples. Implementations
// must return points ordered by timestamp ascending.
type ContainerHistoryStore interface {
	QueryContainerBucketed(ctx context.Context, nodeID int64, containerID string, from, to time.Time, bucket time.Duration) ([]ContainerPoint, error)
}

// ContainerSink receives one sample per running container per stats round.
// Append must be non-blocking (buffer only); nil sink keeps memory-only mode.
type ContainerSink interface {
	AppendContainer(ctx context.Context, stat ContainerStat) error
}

// SetContainerSink wires the persistent container sample sink.
func (s *Service) SetContainerSink(sink ContainerSink) {
	s.mu.Lock()
	s.containerSink = sink
	s.mu.Unlock()
}

// SetContainerHistory wires the container history query backend.
func (s *Service) SetContainerHistory(h ContainerHistoryStore) {
	s.mu.Lock()
	s.containerHistory = h
	s.mu.Unlock()
}

// ContainerMetricsResult is the JSON response for
// GET /api/v1/containers/{nodeId}/{id}/metrics.
type ContainerMetricsResult struct {
	NodeID      int64      `json:"node_id"`
	ContainerID string     `json:"container_id"`
	HasData     bool       `json:"has_data"`
	CPU         []float64  `json:"cpu"`
	Memory      []MemPoint `json:"mem"`
	Network     []NetPoint `json:"net"`
	Labels      []string   `json:"labels"`
}

// GetContainerMetrics returns the persisted container series for a range.
// No history backend → empty (has_data=false), not an error: the feature is
// optional wiring and tests run without PG. A backend error is surfaced so
// the UI can distinguish “no samples yet” from “history store broken”.
func (s *Service) GetContainerMetrics(ctx context.Context, nodeID int64, containerID, rangeStr string) (*ContainerMetricsResult, error) {
	d := parseRange(rangeStr)
	out := &ContainerMetricsResult{
		NodeID:      nodeID,
		ContainerID: containerID,
		CPU:         []float64{},
		Memory:      []MemPoint{},
		Network:     []NetPoint{},
		Labels:      []string{},
	}

	s.mu.RLock()
	history := s.containerHistory
	s.mu.RUnlock()
	if history == nil || containerID == "" {
		return out, nil
	}

	to := time.Now()
	from := to.Add(-d)
	pts, err := history.QueryContainerBucketed(ctx, nodeID, containerID, from, to, historyBucket(d))
	if err != nil {
		return nil, err
	}
	if len(pts) == 0 {
		return out, nil
	}

	out.HasData = true
	out.CPU = make([]float64, 0, len(pts))
	out.Memory = make([]MemPoint, 0, len(pts))
	out.Network = make([]NetPoint, 0, len(pts))
	out.Labels = make([]string, 0, len(pts))
	for _, p := range pts {
		out.CPU = append(out.CPU, p.CPU)
		out.Memory = append(out.Memory, MemPoint{Used: p.MemUsage, Total: p.MemLimit})
		out.Network = append(out.Network, NetPoint{RX: p.NetRX, TX: p.NetTX})
		out.Labels = append(out.Labels, FormatClock(p.Timestamp))
	}
	return out, nil
}

// Compile-time assertion: PgHistory implements both host and container history.
var _ ContainerHistoryStore = (*PgHistory)(nil)

// QueryContainerBucketed aggregates container samples in [from, to] into
// fixed bucket windows. Usage/rates are averaged; mem_limit takes max (it is
// constant per sampling window).
func (h *PgHistory) QueryContainerBucketed(ctx context.Context, nodeID int64, containerID string, from, to time.Time, bucket time.Duration) ([]ContainerPoint, error) {
	secs := int64(bucket / time.Second)
	if secs <= 0 {
		secs = 15
	}
	rows, err := h.Pool.Query(ctx, `
		SELECT (floor(extract(epoch FROM ts) / $4) * $4)::bigint AS bts,
		       avg(cpu)::real,
		       avg(mem_usage)::bigint, max(mem_limit)::bigint,
		       avg(net_rx)::bigint,    avg(net_tx)::bigint
		  FROM ops_container_metric_samples
		 WHERE node_id = $1 AND container_id = $2 AND ts >= $3 AND ts <= $5
		 GROUP BY bts
		 ORDER BY bts`, nodeID, containerID, from, secs, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]ContainerPoint, 0, 360)
	for rows.Next() {
		var bts int64
		var p ContainerPoint
		if err := rows.Scan(&bts, &p.CPU,
			&p.MemUsage, &p.MemLimit,
			&p.NetRX, &p.NetTX); err != nil {
			return nil, err
		}
		p.Timestamp = bts * 1000
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
