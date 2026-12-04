package monitor

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/agent"
	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P0-1：超缓冲窗口的监控查询走持久化历史。
// 内存窗口 = maxPoints × 15s；超出时优先读 HistoryStore，失败/空则回退内存。

type fakeHistory struct {
	points     []Point
	err        error
	calls      int
	lastID     int64
	lastBucket time.Duration
}

func (f *fakeHistory) QueryBucketed(_ context.Context, nodeID int64, _, _ time.Time, bucket time.Duration) ([]Point, error) {
	f.calls++
	f.lastID = nodeID
	f.lastBucket = bucket
	return f.points, f.err
}

func pushSample(t *testing.T, svc *Service, nodeID int64, cpu float64) {
	t.Helper()
	if err := svc.IngestAgent(context.Background(), nodeID, &agent.MetricsSnapshot{
		CPU:       cpu,
		MemUsed:   100,
		MemTotal:  200,
		DiskUsed:  10,
		DiskTotal: 100,
		Timestamp: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
}

// 24h 范围超出 2 分钟缓冲窗口 → 读历史（且桶步长为 5 分钟）。
func TestGetMetricsUsesHistoryBeyondBufferWindow(t *testing.T) {
	svc := NewService(8) // 窗口 = 8×15s = 2 分钟
	h := &fakeHistory{points: []Point{
		{Timestamp: time.Now().Add(-2 * time.Hour).UnixMilli(), CPU: 40, MemUsed: 1, MemTotal: 2},
		{Timestamp: time.Now().Add(-1 * time.Hour).UnixMilli(), CPU: 60, MemUsed: 1, MemTotal: 2},
	}}
	svc.SetHistory(h)

	res, err := svc.GetMetrics(context.Background(), 7, "24h")
	if err != nil {
		t.Fatal(err)
	}
	if h.calls != 1 || h.lastID != 7 {
		t.Fatalf("history calls = %d id = %d, want 1/7", h.calls, h.lastID)
	}
	if h.lastBucket != 5*time.Minute {
		t.Errorf("bucket = %v, want 5m (24h 范围)", h.lastBucket)
	}
	if !res.HasData || len(res.CPU) != 2 || res.CPU[0] != 40 || res.CPU[1] != 60 {
		t.Errorf("res = %+v, want history series", res)
	}
}

// 窗口内的范围仍走内存（不查历史）。
func TestGetMetricsWithinWindowUsesMemoryOnly(t *testing.T) {
	svc := NewService(960) // 4h 窗口
	h := &fakeHistory{points: []Point{{CPU: 99}}}
	svc.SetHistory(h)
	pushSample(t, svc, 1, 11)

	res, err := svc.GetMetrics(context.Background(), 1, "1h")
	if err != nil {
		t.Fatal(err)
	}
	if h.calls != 0 {
		t.Errorf("history calls = %d, want 0（1h 在内存窗口内）", h.calls)
	}
	if !res.HasData || len(res.CPU) == 0 || res.CPU[0] != 11 {
		t.Errorf("res = %+v, want memory series", res)
	}
}

// 历史为空/失败 → 回退内存，不伪装历史数据。
func TestGetMetricsFallsBackToMemoryWhenHistoryEmpty(t *testing.T) {
	svc := NewService(8)
	svc.SetHistory(&fakeHistory{err: errors.New("db down")})
	pushSample(t, svc, 1, 33)

	res, err := svc.GetMetrics(context.Background(), 1, "24h")
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasData || len(res.CPU) == 0 || res.CPU[0] != 33 {
		t.Errorf("res = %+v, want memory fallback", res)
	}
}

// GetMetricsAll 超窗口时同样聚合历史数据。
func TestGetMetricsAllUsesHistoryBeyondWindow(t *testing.T) {
	svc := NewService(8)
	now := time.Now().UnixMilli()
	// 两个节点各一个点，同一时刻 → 合并后 CPU 取平均 (20+40)/2=30。
	svc.SetHistory(&aggregatingHistory{
		perNode: map[int64][]Point{
			1: {{Timestamp: now - 3600_000, CPU: 20, MemUsed: 100, MemTotal: 200}},
			2: {{Timestamp: now - 3600_000, CPU: 40, MemUsed: 100, MemTotal: 200}},
		},
	})
	res := svc.GetMetricsAll(context.Background(), []int64{1, 2}, "1h")
	// NewService(8) 窗口 2 分钟，1h > 窗口 → 走历史
	if !res.HasData || len(res.CPU) != 1 || res.CPU[0] != 30 {
		t.Errorf("res = %+v, want merged cpu 30", res)
	}
}

type aggregatingHistory struct{ perNode map[int64][]Point }

func (a *aggregatingHistory) QueryBucketed(_ context.Context, nodeID int64, _, _ time.Time, _ time.Duration) ([]Point, error) {
	return a.perNode[nodeID], nil
}

// PgSink 缓冲有上限：DB 长时间不可用时丢最旧样本而不是无限增长。
func TestPgSinkBufferCapped(t *testing.T) {
	s := NewPgSink(nil, 4)
	now := time.Now().UnixMilli()
	for i := 0; i < 10; i++ {
		if err := s.Append(context.Background(), 1, Point{Timestamp: now + int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Pending(); got != 4 {
		t.Fatalf("Pending = %d, want 4（上限）", got)
	}
	// 最新样本必须保留
	if last := s.buf[len(s.buf)-1].p.Timestamp; last != now+9 {
		t.Errorf("最新样本丢失: %d", last)
	}
}

// 真实 PG：Flush 落库 + PgHistory 按桶读回。无 DSN 时跳过。
func TestPgSinkFlushAndQueryHistory(t *testing.T) {
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		t.Skip("DOCKOPS_DB_DSN not set; PG integration test")
	}
	ctx := context.Background()
	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	s := NewPgSink(pool, 16)
	base := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	for i := 0; i < 4; i++ {
		_ = s.Append(ctx, 424242, Point{
			Timestamp: base.Add(time.Duration(i) * 15 * time.Second).UnixMilli(),
			CPU:       float64(i * 10),
			MemUsed:   1000, MemTotal: 2000,
		})
	}
	if n, err := s.Flush(ctx); err != nil || n != 4 {
		t.Fatalf("Flush = %d/%v, want 4", n, err)
	}
	// 清理测试节点样本（测试库共享）
	defer pool.Exec(ctx, "DELETE FROM ops_metric_samples WHERE node_id=$1", int64(424242))

	h := &PgHistory{Pool: pool}
	pts, err := h.QueryBucketed(ctx, 424242, base.Add(-time.Second), base.Add(time.Minute), 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 4 {
		t.Fatalf("history points = %d, want 4", len(pts))
	}
	if pts[0].CPU != 0 || pts[3].CPU != 30 {
		t.Errorf("cpu series = %v/%v, want 0/30", pts[0].CPU, pts[3].CPU)
	}
	if pts[2].MemTotal != 2000 {
		t.Errorf("mem_total = %d, want 2000", pts[2].MemTotal)
	}
}
