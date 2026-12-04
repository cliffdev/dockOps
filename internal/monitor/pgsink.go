package monitor

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P0-1：PG 批量持久化 sink。
// Append 只入内存缓冲（非阻塞），FlushSinkLoop 周期性把缓冲批量写入
// ops_metric_samples（019 迁移）。失败记录日志并保留缓冲等待下轮重试，
// 缓冲有上限防止 DB 长时间不可用时无限增长（丢弃最旧的样本）。

// PgSink persists host metric samples to ops_metric_samples.
type PgSink struct {
	Pool *db.Pool

	mu     sync.Mutex
	buf    []sampleRow
	maxBuf int
}

type sampleRow struct {
	nodeID int64
	ts     time.Time
	p      Point
}

// NewPgSink creates a sink with an internal buffer capped at maxBuf rows
// (default 4096 — about 4 minutes of 50-node traffic at 15s).
func NewPgSink(pool *db.Pool, maxBuf int) *PgSink {
	if maxBuf <= 0 {
		maxBuf = 4096
	}
	return &PgSink{Pool: pool, maxBuf: maxBuf}
}

// Append buffers one sample; never blocks on the database.
func (s *PgSink) Append(_ context.Context, nodeID int64, p Point) error {
	ts := time.UnixMilli(p.Timestamp)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.buf) >= s.maxBuf {
		// 丢最旧的一半，保留近期样本（DB 长期不可用时的背压兜底）。
		s.buf = s.buf[len(s.buf)/2:]
	}
	s.buf = append(s.buf, sampleRow{nodeID: nodeID, ts: ts, p: p})
	return nil
}

// Flush writes buffered samples in one multi-row INSERT; returns the number
// of rows written. Called by FlushSinkLoop; safe to call concurrently.
func (s *PgSink) Flush(ctx context.Context) (int, error) {
	s.mu.Lock()
	if len(s.buf) == 0 {
		s.mu.Unlock()
		return 0, nil
	}
	batch := s.buf
	s.buf = nil
	s.mu.Unlock()

	n := 0
	for _, r := range batch {
		_, err := s.Pool.Exec(ctx,
			`INSERT INTO ops_metric_samples
			   (node_id, ts, cpu, mem_used, mem_total, disk_used, disk_total, disk_read, disk_write, net_rx, net_tx)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			r.nodeID, r.ts, r.p.CPU,
			int64(r.p.MemUsed), int64(r.p.MemTotal),
			int64(r.p.DiskUsed), int64(r.p.DiskTotal),
			int64(r.p.DiskRead), int64(r.p.DiskWrite),
			int64(r.p.NetRX), int64(r.p.NetTX))
		if err != nil {
			// 把未写入的样本放回缓冲头部，等待下一轮重试（有上限兜底）。
			s.mu.Lock()
			s.buf = append(batch[n:], s.buf...)
			s.mu.Unlock()
			log.Printf("metric sink flush failed after %d rows: %v", n, err)
			return n, err
		}
		n++
	}
	return n, nil
}

// Pending returns the number of buffered rows (test/health helper).
func (s *PgSink) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.buf)
}

// StartFlushSinkLoop flushes every interval until ctx is cancelled.
func StartFlushSinkLoop(ctx context.Context, sink *PgSink, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			// 停机前把剩余样本写完（尽力而为，限时 5s）。
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = sink.Flush(fctx)
			cancel()
			return
		case <-t.C:
			fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, _ = sink.Flush(fctx)
			cancel()
		}
	}
}
