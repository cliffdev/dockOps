package monitor

import (
	"context"
)

// 阶段十七 P0-1：监控指标落库。
// SampleSink 是可选的持久化出口：IngestAgent 在更新内存缓冲的同时把样本
// 异步交给 sink（批量落库由实现方负责）。nil sink = 纯内存行为，与 v1 一致，
// 单测无需数据库。

// SampleSink receives host metric samples for persistence. Append must not
// block the ingest path; implementations buffer internally.
type SampleSink interface {
	Append(ctx context.Context, nodeID int64, p Point) error
}

// SetSink wires the persistence sink (server wiring; nil = memory only).
func (s *Service) SetSink(sink SampleSink) {
	s.mu.Lock()
	s.sink = sink
	s.mu.Unlock()
}
