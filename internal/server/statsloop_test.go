package server

import (
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/monitor"
	nodedomain "github.com/cliffdev/dockops/internal/node"
)

// fakeStatsSource 让指定节点的 ContainerList 一直阻塞到该节点的 ctx 超时，
// 用于验证“按节点独立超时”（M24）。
type fakeStatsSource struct {
	blockNode int64
	calls     []int64
}

func (f *fakeStatsSource) ContainerList(ctx context.Context, nodeID int64) ([]container.Row, error) {
	f.calls = append(f.calls, nodeID)
	if nodeID == f.blockNode {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []container.Row{{ID: "c1", Name: "web", Status: "Up 2 hours"}}, nil
}

func (f *fakeStatsSource) ContainerStats(ctx context.Context, nodeID int64, id string) (map[string]any, error) {
	return map[string]any{}, nil
}

type fakeNodeSource struct{ nodes []*nodedomain.Node }

func (f fakeNodeSource) List(ctx context.Context, env, keyword string) ([]*nodedomain.Node, error) {
	return f.nodes, nil
}

// M24：某个节点卡住时，不能耗尽共享 ctx 让后续节点全部跳过。
func TestCollectContainerStatsUsesPerNodeTimeout(t *testing.T) {
	src := &fakeStatsSource{blockNode: 1}
	nodes := fakeNodeSource{nodes: []*nodedomain.Node{{ID: 1, Name: "stuck"}, {ID: 2, Name: "healthy"}}}
	svc := monitor.NewService(10)

	start := time.Now()
	collectContainerStats(context.Background(), src, nodes, svc, nil, 100*time.Millisecond)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("采集耗时 %v，说明仍在共享超时", elapsed)
	}

	if len(src.calls) != 2 {
		t.Fatalf("节点采集次数 = %d, want 2（卡住的节点不应拖死后续节点）", len(src.calls))
	}
	if got := svc.TopContainers(context.Background(), 2, "cpu", 8); len(got) != 1 {
		t.Errorf("健康节点容器统计 = %d 条, want 1", len(got))
	}
}
