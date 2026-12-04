package monitor

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/db"
	"github.com/jackc/pgx/v5"
)

// 阶段十八：容器指标批量落库 sink。
// 每 15s 一轮、每节点最多 200 个运行容器，单轮样本量可达数千行；
// 使用 CopyFrom 批量写入 ops_container_metric_samples（026），失败时把
// 未写入批次放回缓冲等待下一轮重试（缓冲有上限，防 DB 长期不可用膨胀）。

// PgContainerSink persists container stats samples.
type PgContainerSink struct {
	Pool *db.Pool

	mu     sync.Mutex
	buf    []ContainerStat
	maxBuf int
}

// NewPgContainerSink creates a sink with an internal buffer capped at maxBuf
// rows (default 30000 — 约 2000 个容器 × 15 轮，留出 DB 抖动余量).
func NewPgContainerSink(pool *db.Pool, maxBuf int) *PgContainerSink {
	if maxBuf <= 0 {
		maxBuf = 30000
	}
	return &PgContainerSink{Pool: pool, maxBuf: maxBuf}
}

// AppendContainer buffers one sample; never blocks on the database.
func (s *PgContainerSink) AppendContainer(_ context.Context, stat ContainerStat) error {
	if stat.Timestamp <= 0 {
		return nil // 无采样时刻的脏数据不落库（避免落到分区范围外）
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.buf) >= s.maxBuf {
		// 丢最旧的一半，保留近期样本。
		s.buf = s.buf[len(s.buf)/2:]
	}
	s.buf = append(s.buf, stat)
	return nil
}

// Flush writes buffered samples in one CopyFrom; returns the number of rows
// written. Called by StartFlushContainerSinkLoop; safe to call concurrently.
func (s *PgContainerSink) Flush(ctx context.Context) (int, error) {
	s.mu.Lock()
	if len(s.buf) == 0 {
		s.mu.Unlock()
		return 0, nil
	}
	batch := s.buf
	s.buf = nil
	s.mu.Unlock()

	rows := make([][]any, 0, len(batch))
	for _, st := range batch {
		rows = append(rows, []any{
			st.NodeID, st.Container, st.Name, time.UnixMilli(st.Timestamp),
			st.CPU,
			int64(st.MemUsage), int64(st.MemLimit),
			int64(st.NetRX), int64(st.NetTX),
		})
	}
	_, err := s.Pool.CopyFrom(ctx,
		pgx.Identifier{"ops_container_metric_samples"},
		[]string{"node_id", "container_id", "container_name", "ts", "cpu", "mem_usage", "mem_limit", "net_rx", "net_tx"},
		pgx.CopyFromRows(rows))
	if err != nil {
		// 未写入的样本放回缓冲头部，等待下一轮重试；重新合并后仍受 maxBuf
		// 约束，避免 DB 长时间不可用时缓冲无限增长。
		s.mu.Lock()
		merged := append(batch, s.buf...)
		if len(merged) > s.maxBuf {
			merged = merged[len(merged)-s.maxBuf:]
		}
		s.buf = merged
		s.mu.Unlock()
		log.Printf("container metric sink flush failed (%d rows): %v", len(batch), err)
		return 0, err
	}
	return len(batch), nil
}

// Pending returns the number of buffered rows (test/health helper).
func (s *PgContainerSink) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.buf)
}

// StartFlushContainerSinkLoop flushes every interval until ctx is cancelled.
func StartFlushContainerSinkLoop(ctx context.Context, sink *PgContainerSink, interval time.Duration) {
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
