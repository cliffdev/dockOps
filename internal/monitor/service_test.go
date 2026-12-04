package monitor

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/agent"
)

func TestIngestAgent(t *testing.T) {
	svc := NewService(100)
	snap := &agent.MetricsSnapshot{
		Version: "1.0.0", CPU: 42.5, MemTotal: 8 << 30, MemUsed: 4 << 30,
		MemAvail: 4 << 30, DiskTotal: 100 << 30, DiskUsed: 50 << 30,
		DiskRead: 1024, DiskWrite: 512, NetRX: 2048, NetTX: 1024,
		Timestamp: 1700000000000,
	}

	if err := svc.IngestAgent(context.Background(), 1, snap); err != nil {
		t.Fatalf("IngestAgent() error: %v", err)
	}

	// second ingest overwrites latest slot (same timestamp → same point)
	snap2 := *snap
	snap2.CPU = 55
	if err := svc.IngestAgent(context.Background(), 1, &snap2); err != nil {
		t.Fatal(err)
	}

	latest := svc.buffers[1].Latest()
	if latest.CPU != 55 {
		t.Errorf("CPU = %v, want 55 (overwritten)", latest.CPU)
	}
}

func TestIngestContainer(t *testing.T) {
	svc := NewService(100)
	svc.IngestContainer(context.Background(), ContainerStat{
		NodeID: 1, Container: "abc", Name: "web", CPU: 30, MemUsage: 1000, NetRX: 500, NetTX: 200, Timestamp: 100,
	})
	svc.IngestContainer(context.Background(), ContainerStat{
		NodeID: 1, Container: "abc", Name: "web", CPU: 40, MemUsage: 1200, NetRX: 600, NetTX: 250, Timestamp: 115,
	})
	svc.IngestContainer(context.Background(), ContainerStat{
		NodeID: 1, Container: "db", Name: "mysql", CPU: 60, MemUsage: 5000, NetRX: 300, NetTX: 100, Timestamp: 100,
	})

	list := svc.containers[1]
	if len(list) != 2 {
		t.Fatalf("containers = %d, want 2 (unique by container id)", len(list))
	}
	for _, c := range list {
		if c.CPU == 30 {
			t.Error("stale 'web' entry should have been replaced, not kept")
		}
	}
}

func TestGetMetrics(t *testing.T) {
	svc := NewService(100)
	now := time.Now().UnixMilli()
	for i := 0; i < 10; i++ {
		svc.IngestAgent(context.Background(), 1, &agent.MetricsSnapshot{
			Version: "1.0.0", CPU: float64(i * 5), MemTotal: 8 << 30, MemUsed: uint64(i * 100),
			Timestamp: now - int64((10-i)*15*1000),
		})
	}

	res, err := svc.GetMetrics(context.Background(), 1, "1h")
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasData {
		t.Error("HasData should be true")
	}
	if len(res.CPU) != 10 {
		t.Errorf("CPU series len = %d, want 10", len(res.CPU))
	}
	if len(res.Labels) != 10 {
		t.Errorf("labels len = %d, want 10", len(res.Labels))
	}
	if res.CPU[0] != 0 {
		t.Errorf("oldest CPU = %v, want 0", res.CPU[0])
	}
}

func TestGetMetricsEmptyNode(t *testing.T) {
	svc := NewService(100)
	res, err := svc.GetMetrics(context.Background(), 99, "1h")
	if err != nil {
		t.Fatal(err)
	}
	if res.HasData {
		t.Error("unknown node should have HasData=false")
	}
}

func TestGetMetricsRange7d(t *testing.T) {
	svc := NewService(960)
	now := time.Now().UnixMilli()
	// push a sample from 5 days ago
	svc.IngestAgent(context.Background(), 1, &agent.MetricsSnapshot{
		Version: "1.0.0", CPU: 10, MemTotal: 1 << 30, Timestamp: now - 5*24*int64(time.Hour/time.Millisecond),
	})
	// push a sample now
	svc.IngestAgent(context.Background(), 1, &agent.MetricsSnapshot{
		Version: "1.0.0", CPU: 50, MemTotal: 1 << 30, Timestamp: now,
	})

	res, _ := svc.GetMetrics(context.Background(), 1, "7d")
	if len(res.CPU) != 2 {
		t.Errorf("7d range should include both, got %d", len(res.CPU))
	}
}

func TestTopContainersSort(t *testing.T) {
	svc := NewService(100)
	base := int64(1000)
	svc.IngestContainer(context.Background(), ContainerStat{NodeID: 1, Container: "a", Name: "web", CPU: 10, MemUsage: 500, NetRX: 100, NetTX: 50, Timestamp: base})
	svc.IngestContainer(context.Background(), ContainerStat{NodeID: 1, Container: "b", Name: "db", CPU: 90, MemUsage: 500, NetRX: 100, NetTX: 50, Timestamp: base})
	svc.IngestContainer(context.Background(), ContainerStat{NodeID: 1, Container: "c", Name: "cache", CPU: 50, MemUsage: 900, NetRX: 100, NetTX: 50, Timestamp: base})

	top := svc.TopContainers(context.Background(), 1, "cpu", 2)
	if len(top) != 2 {
		t.Fatalf("top = %d, want 2", len(top))
	}
	if top[0].Name != "db" {
		t.Errorf("top by CPU = %s, want db", top[0].Name)
	}

	topMem := svc.TopContainers(context.Background(), 1, "mem", 2)
	if topMem[0].Name != "cache" {
		t.Errorf("top by mem = %s, want cache", topMem[0].Name)
	}
}

func TestExportSnapshot(t *testing.T) {
	svc := NewService(100)
	svc.IngestAgent(context.Background(), 1, &agent.MetricsSnapshot{
		Version: "1.0.0", CPU: 33, MemTotal: 8 << 30, MemUsed: 4 << 30,
		Timestamp: 1700000000000,
	})
	svc.IngestAgent(context.Background(), 2, &agent.MetricsSnapshot{
		Version: "1.0.0", CPU: 66, MemTotal: 16 << 30, MemUsed: 8 << 30,
		Timestamp: 1700000000001,
	})

	var buf bytes.Buffer
	if err := svc.ExportSnapshot(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !bytes.Contains(buf.Bytes(), []byte("node_id,timestamp,cpu_pct")) {
		t.Errorf("CSV header missing: %s", out)
	}
	if !bytes.Contains(buf.Bytes(), []byte("33.0")) {
		t.Errorf("node 1 CPU value missing")
	}
	if !bytes.Contains(buf.Bytes(), []byte("66.0")) {
		t.Errorf("node 2 CPU value missing")
	}
}

// 仪表盘「全局资源负载」不带 node 查询：必须把可见节点的序列聚合成一条，
// 否则页面永远显示「暂无监控数据」。CPU 取节点均值，内存/磁盘/网络取合计。
func TestGetMetricsAllAggregates(t *testing.T) {
	svc := NewService(100)
	now := time.Now().UnixMilli()
	seed := func(id int64, cpu float64, used, total, disk, net uint64) {
		svc.mu.Lock()
		rb := NewRingBuffer(10)
		rb.Push(Point{Timestamp: now - 30000, CPU: cpu, MemUsed: used, MemTotal: total, DiskRead: disk, NetRX: net})
		rb.Push(Point{Timestamp: now - 15000, CPU: cpu, MemUsed: used, MemTotal: total, DiskRead: disk, NetRX: net})
		svc.buffers[id] = rb
		svc.mu.Unlock()
	}
	seed(1, 10, 100, 400, 10, 5)
	seed(2, 30, 300, 600, 20, 7)

	res := svc.GetMetricsAll(context.Background(), []int64{1, 2, 99}, "1h")
	if !res.HasData {
		t.Fatal("HasData = false, want aggregated series")
	}
	if len(res.CPU) != 2 || res.CPU[0] != 20 || res.CPU[1] != 20 {
		t.Errorf("CPU = %v, want mean 20 per bucket", res.CPU)
	}
	if len(res.Memory) != 2 || res.Memory[0].Used != 400 || res.Memory[0].Total != 1000 {
		t.Errorf("Mem = %v, want summed 400/1000", res.Memory)
	}
	if len(res.DiskIO) != 2 || res.DiskIO[0].Read != 30 {
		t.Errorf("DiskIO = %v, want summed read 30", res.DiskIO)
	}
	if len(res.Network) != 2 || res.Network[0].RX != 12 {
		t.Errorf("Network = %v, want summed rx 12", res.Network)
	}
	if len(res.Labels) != 2 {
		t.Errorf("Labels = %v, want 2 buckets", res.Labels)
	}
	if empty := svc.GetMetricsAll(context.Background(), nil, "1h"); empty.HasData {
		t.Error("no visible nodes must return HasData=false")
	}
}

// 采集轮次必须整体替换节点快照：容器删除后不能继续出现在 TOP（曾出现
// 已删除容器 3648e47f9bf9 长期留在 TOP8）。
func TestReplaceContainersDropsDeleted(t *testing.T) {
	svc := NewService(100)
	ctx := context.Background()
	_ = svc.IngestContainer(ctx, ContainerStat{NodeID: 1, Container: "aaa", Name: "a", CPU: 1})
	_ = svc.IngestContainer(ctx, ContainerStat{NodeID: 1, Container: "bbb", Name: "b", CPU: 2})

	svc.ReplaceContainers(1, []ContainerStat{{NodeID: 1, Container: "bbb", Name: "b", CPU: 2}})
	if _, ok := svc.LatestContainerStat(1, "aaa"); ok {
		t.Error("deleted container aaa still in snapshot")
	}
	top := svc.TopContainers(ctx, 1, "cpu", 8)
	if len(top) != 1 || top[0].Container != "bbb" {
		t.Errorf("Top = %+v, want only bbb", top)
	}
}

// Latest 供节点列表合并实时 CPU/内存使用率（概览「节点资源状态」环图），
// 未知节点必须返回 false，避免把零值当成真实样本。
func TestLatest(t *testing.T) {
	svc := NewService(10)
	if _, ok := svc.Latest(1); ok {
		t.Fatal("Latest(unknown node) should report no data")
	}
	if err := svc.IngestAgent(context.Background(), 1, &agent.MetricsSnapshot{
		Version: "1.0.0", CPU: 12.5, MemTotal: 2048, MemUsed: 512,
		Timestamp: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	p, ok := svc.Latest(1)
	if !ok || p.CPU != 12.5 || p.MemUsed != 512 || p.MemTotal != 2048 {
		t.Fatalf("Latest = %+v, %v; want cpu=12.5 mem=512/2048", p, ok)
	}
}
