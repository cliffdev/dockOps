package monitor

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十八：容器指标落库与桶聚合的真实 PG 往返。无 DSN 时跳过。
func TestPgContainerSinkAndHistoryRoundTrip(t *testing.T) {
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

	nodeID := time.Now().UnixNano() % 1_000_000_000
	containerID := "it-" + time.Now().Format("150405.000000")
	// 三个样本必须落在同一个整分钟桶内，否则桶聚合结果数与断言会随运行
	// 时刻漂移（避免 :59 之类边界造成假失败）。
	base := time.Now().Truncate(time.Minute).Add(-time.Minute)
	defer pool.Exec(ctx, "DELETE FROM ops_container_metric_samples WHERE node_id=$1 AND container_id=$2", nodeID, containerID)

	sink := NewPgContainerSink(pool, 0)
	for i, cpu := range []float64{10, 20, 30} {
		if err := sink.AppendContainer(ctx, ContainerStat{
			NodeID: nodeID, Container: containerID, Name: "it-web",
			CPU: cpu, MemUsage: uint64(100 + i*10), MemLimit: 200,
			NetRX: uint64(1000 + i*100), NetTX: 500,
			Timestamp: base.Add(time.Duration(i) * 15 * time.Second).UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if sink.Pending() != 3 {
		t.Fatalf("pending = %d, want 3", sink.Pending())
	}
	n, err := sink.Flush(ctx)
	if err != nil || n != 3 {
		t.Fatalf("flush n=%d err=%v", n, err)
	}
	if sink.Pending() != 0 {
		t.Errorf("pending after flush = %d", sink.Pending())
	}

	h := &PgHistory{Pool: pool}
	pts, err := h.QueryContainerBucketed(ctx, nodeID, containerID, base.Add(-time.Second), base.Add(time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 1 {
		t.Fatalf("points = %d, want 1 minute bucket", len(pts))
	}
	p := pts[0]
	// avg(10,20,30)=20；avg(mem_usage)=110；max(mem_limit)=200；avg(net_rx)=1100。
	if p.CPU != 20 {
		t.Errorf("cpu = %v, want 20", p.CPU)
	}
	if p.MemUsage != 110 || p.MemLimit != 200 {
		t.Errorf("mem = %d/%d, want 110/200", p.MemUsage, p.MemLimit)
	}
	if p.NetRX != 1100 || p.NetTX != 500 {
		t.Errorf("net = %d/%d, want 1100/500", p.NetRX, p.NetTX)
	}
}
