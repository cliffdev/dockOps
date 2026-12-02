package monitor

import (
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/agent"
)

// M22：agent 上报的 disk/net 是自启动以来的累计字节，平台必须换算成
// 每秒速率再入环形缓冲，否则监控曲线显示的是不断增大的累计值。
func TestCounterRate(t *testing.T) {
	cases := []struct {
		name    string
		prev    uint64
		cur     uint64
		seconds float64
		want    uint64
	}{
		{"正常增量", 1000, 3000, 2, 1000},
		{"计数器回绕/重启", 5000, 100, 2, 0},
		{"零间隔", 1000, 2000, 0, 0},
		{"无变化", 1000, 1000, 2, 0},
	}
	for _, c := range cases {
		if got := CounterRate(c.prev, c.cur, c.seconds); got != c.want {
			t.Errorf("%s: CounterRate(%d,%d,%.1f) = %d, want %d", c.name, c.prev, c.cur, c.seconds, got, c.want)
		}
	}
}

func TestIngestAgentConvertsCumulativeCountersToRates(t *testing.T) {
	svc := NewService(10)
	ctx := context.Background()

	// 第一帧：累计值作为基线，速率为 0（没有上一帧可比）。
	base := time.Now().UnixMilli()
	if err := svc.IngestAgent(ctx, 1, &agent.MetricsSnapshot{
		Version: "1.0.0", MemTotal: 100, Timestamp: base,
		DiskRead: 10000, DiskWrite: 20000, NetRX: 5000, NetTX: 6000,
	}); err != nil {
		t.Fatalf("第一帧摄入失败: %v", err)
	}
	// 第二帧：间隔 2 秒，RX 增加 2000 → 1000 B/s。
	if err := svc.IngestAgent(ctx, 1, &agent.MetricsSnapshot{
		Version: "1.0.0", MemTotal: 100, Timestamp: base + 2000,
		DiskRead: 14000, DiskWrite: 22000, NetRX: 7000, NetTX: 8000,
	}); err != nil {
		t.Fatalf("第二帧摄入失败: %v", err)
	}

	res, err := svc.GetMetrics(ctx, 1, "1h")
	if err != nil {
		t.Fatalf("读取指标失败: %v", err)
	}
	if len(res.Network) != 2 {
		t.Fatalf("网络序列长度 = %d, want 2", len(res.Network))
	}
	if res.Network[0].RX != 0 {
		t.Errorf("首帧速率为 %d, want 0（无基线）", res.Network[0].RX)
	}
	if res.Network[1].RX != 1000 {
		t.Errorf("第二帧 RX 速率 = %d, want 1000 B/s", res.Network[1].RX)
	}
	if res.Network[1].TX != 1000 {
		t.Errorf("第二帧 TX 速率 = %d, want 1000 B/s", res.Network[1].TX)
	}
	if res.DiskIO[1].Read != 2000 {
		t.Errorf("第二帧磁盘读速率 = %d, want 2000 B/s", res.DiskIO[1].Read)
	}
	if res.DiskIO[1].Write != 1000 {
		t.Errorf("第二帧磁盘写速率 = %d, want 1000 B/s", res.DiskIO[1].Write)
	}
}
