package monitor

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 阶段十八：容器级指标历史（026 迁移）。
// 采集侧把每轮快照交给 ContainerSink 落库；查询侧按时间桶聚合返回曲线。

type fakeContainerHistory struct {
	points []ContainerPoint
	err    error

	calls       int
	nodeID      int64
	containerID string
	bucket      time.Duration
}

func (f *fakeContainerHistory) QueryContainerBucketed(_ context.Context, nodeID int64, containerID string, _, _ time.Time, bucket time.Duration) ([]ContainerPoint, error) {
	f.calls++
	f.nodeID = nodeID
	f.containerID = containerID
	f.bucket = bucket
	return f.points, f.err
}

type recordingContainerSink struct {
	stats []ContainerStat
	err   error
}

func (s *recordingContainerSink) AppendContainer(_ context.Context, stat ContainerStat) error {
	s.stats = append(s.stats, stat)
	return s.err
}

// 每轮整表替换后，快照中的每个运行容器都应交给持久化 sink。
func TestReplaceContainersFeedsSink(t *testing.T) {
	svc := NewService(8)
	sink := &recordingContainerSink{}
	svc.SetContainerSink(sink)

	svc.ReplaceContainers(1, []ContainerStat{
		{NodeID: 1, Container: "aaa", Name: "web", CPU: 10, Timestamp: 1000},
		{NodeID: 1, Container: "bbb", Name: "db", CPU: 20, Timestamp: 1000},
	})
	if len(sink.stats) != 2 || sink.stats[0].Container != "aaa" || sink.stats[1].Container != "bbb" {
		t.Fatalf("sink stats = %+v, want 2 samples in order", sink.stats)
	}
	if got, ok := svc.LatestContainerStat(1, "aaa"); !ok || got.Name != "web" {
		t.Errorf("snapshot not replaced: %+v ok=%v", got, ok)
	}

	// 下一轮只保留仍在运行的容器：sink 只应收到新快照（不重发旧容器）。
	svc.ReplaceContainers(1, []ContainerStat{{NodeID: 1, Container: "bbb", Name: "db", CPU: 30, Timestamp: 15000}})
	if len(sink.stats) != 3 || sink.stats[2].Container != "bbb" || sink.stats[2].CPU != 30 {
		t.Errorf("second round sink stats = %+v", sink.stats)
	}
}

// 没有持久化 sink 时行为保持不变（纯内存快照）。
func TestReplaceContainersWithoutSink(t *testing.T) {
	svc := NewService(8)
	svc.ReplaceContainers(1, []ContainerStat{{NodeID: 1, Container: "aaa", Name: "web"}})
	if _, ok := svc.LatestContainerStat(1, "aaa"); !ok {
		t.Error("无 sink 时仍应更新内存快照")
	}
}

func TestGetContainerMetricsFromHistory(t *testing.T) {
	svc := NewService(8)
	h := &fakeContainerHistory{points: []ContainerPoint{
		{Timestamp: time.Now().Add(-2 * time.Minute).UnixMilli(), CPU: 12.5, MemUsage: 100, MemLimit: 200, NetRX: 10, NetTX: 5},
		{Timestamp: time.Now().Add(-time.Minute).UnixMilli(), CPU: 33.5, MemUsage: 150, MemLimit: 200, NetRX: 20, NetTX: 8},
	}}
	svc.SetContainerHistory(h)

	res, err := svc.GetContainerMetrics(context.Background(), 3, "abcdef123456", "1h")
	if err != nil {
		t.Fatal(err)
	}
	if h.calls != 1 || h.nodeID != 3 || h.containerID != "abcdef123456" {
		t.Fatalf("history params calls=%d node=%d container=%q", h.calls, h.nodeID, h.containerID)
	}
	if h.bucket != 15*time.Second {
		t.Errorf("bucket = %v, want 15s（1h 范围）", h.bucket)
	}
	if !res.HasData || res.NodeID != 3 || res.ContainerID != "abcdef123456" {
		t.Fatalf("res = %+v", res)
	}
	if len(res.CPU) != 2 || res.CPU[0] != 12.5 || res.CPU[1] != 33.5 {
		t.Errorf("cpu = %v", res.CPU)
	}
	if len(res.Memory) != 2 || res.Memory[1].Used != 150 || res.Memory[1].Total != 200 {
		t.Errorf("memory = %+v", res.Memory)
	}
	if len(res.Network) != 2 || res.Network[1].RX != 20 || res.Network[1].TX != 8 {
		t.Errorf("network = %+v", res.Network)
	}
	if len(res.Labels) != 2 {
		t.Errorf("labels = %v", res.Labels)
	}
}

// 时间范围到聚合桶步长的映射与宿主机历史保持一致。
func TestGetContainerMetricsBucketByRange(t *testing.T) {
	cases := []struct {
		rangeStr string
		want     time.Duration
	}{
		{"1h", 15 * time.Second},
		{"6h", time.Minute},
		{"24h", 5 * time.Minute},
		{"7d", time.Hour},
	}
	for _, c := range cases {
		svc := NewService(8)
		h := &fakeContainerHistory{points: []ContainerPoint{{Timestamp: time.Now().UnixMilli(), CPU: 1}}}
		svc.SetContainerHistory(h)
		if _, err := svc.GetContainerMetrics(context.Background(), 1, "aaa", c.rangeStr); err != nil {
			t.Fatalf("%s: %v", c.rangeStr, err)
		}
		if h.bucket != c.want {
			t.Errorf("%s bucket = %v, want %v", c.rangeStr, h.bucket, c.want)
		}
	}
}

// 未接线历史库时返回空数据而不是报错（前端显示“暂无历史样本”）。
func TestGetContainerMetricsWithoutHistory(t *testing.T) {
	svc := NewService(8)
	res, err := svc.GetContainerMetrics(context.Background(), 1, "aaa", "1h")
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.HasData {
		t.Errorf("res = %+v, want HasData=false", res)
	}
}

// 历史库故障必须显式上报（不能静默伪装成“无数据”）。
func TestGetContainerMetricsSurfacesHistoryError(t *testing.T) {
	svc := NewService(8)
	svc.SetContainerHistory(&fakeContainerHistory{err: errors.New("db down")})
	if _, err := svc.GetContainerMetrics(context.Background(), 1, "aaa", "1h"); err == nil {
		t.Error("历史库错误应返回 error")
	}
}

// 空历史 → HasData=false。
func TestGetContainerMetricsEmptyHistory(t *testing.T) {
	svc := NewService(8)
	svc.SetContainerHistory(&fakeContainerHistory{})
	res, err := svc.GetContainerMetrics(context.Background(), 1, "aaa", "1h")
	if err != nil {
		t.Fatal(err)
	}
	if res.HasData {
		t.Errorf("empty history should not claim data: %+v", res)
	}
}
