package monitor

import (
	"context"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P0-1：历史指标查询。
// 内存环形缓冲只覆盖 maxPoints×15s（默认 4h）；监控页的 24h/7d 选择器需要
// 从持久化的 ops_metric_samples 读（019 迁移，15s 粒度，按月分区）。
// 查询在 SQL 侧按时间桶聚合，保证返回点数有界（图表性能）。

// HistoryStore queries persisted host metric samples beyond the in-memory
// window. Implementations must return points ordered by timestamp ascending.
type HistoryStore interface {
	QueryBucketed(ctx context.Context, nodeID int64, from, to time.Time, bucket time.Duration) ([]Point, error)
}

// SetHistory wires the persistent history store (nil = memory-only behavior).
func (s *Service) SetHistory(h HistoryStore) {
	s.mu.Lock()
	s.history = h
	s.mu.Unlock()
}

// historyBucket picks the SQL aggregation step for a requested range so the
// chart receives a bounded number of points (~120–360 per series).
func historyBucket(d time.Duration) time.Duration {
	switch {
	case d <= time.Hour:
		return 15 * time.Second // 240 points
	case d <= 6*time.Hour:
		return time.Minute // 360 points
	case d <= 24*time.Hour:
		return 5 * time.Minute // 288 points
	default:
		return time.Hour // 7d → 168 points
	}
}

// PgHistory queries ops_metric_samples with SQL-side time-bucket aggregation.
type PgHistory struct {
	Pool *db.Pool
}

// Compile-time assertion.
var _ HistoryStore = (*PgHistory)(nil)

// QueryBucketed aggregates samples in [from, to] into fixed bucket_seconds
// windows. Averages are used for rates and usage; totals take max (they are
// constant per node, max avoids under-reporting when a bucket mixes frames).
func (h *PgHistory) QueryBucketed(ctx context.Context, nodeID int64, from, to time.Time, bucket time.Duration) ([]Point, error) {
	secs := int64(bucket / time.Second)
	if secs <= 0 {
		secs = 15
	}
	rows, err := h.Pool.Query(ctx, `
		SELECT (floor(extract(epoch FROM ts) / $3) * $3)::bigint AS bts,
		       avg(cpu)::real,
		       avg(mem_used)::bigint,  max(mem_total)::bigint,
		       avg(disk_used)::bigint, max(disk_total)::bigint,
		       avg(disk_read)::bigint, avg(disk_write)::bigint,
		       avg(net_rx)::bigint,    avg(net_tx)::bigint
		  FROM ops_metric_samples
		 WHERE node_id = $1 AND ts >= $2 AND ts <= $4
		 GROUP BY bts
		 ORDER BY bts`, nodeID, from, secs, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Point, 0, 360)
	for rows.Next() {
		var bts int64
		var p Point
		if err := rows.Scan(&bts, &p.CPU,
			&p.MemUsed, &p.MemTotal,
			&p.DiskUsed, &p.DiskTotal,
			&p.DiskRead, &p.DiskWrite,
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
