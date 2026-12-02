package node

import (
	"context"
	"errors"
	"testing"
)

// fakeFactsCollector implements FactsCollector for the service tests.
type fakeFactsCollector struct {
	facts map[int64]Facts
	err   error
	calls int
}

func (c *fakeFactsCollector) NodeFacts(ctx context.Context, id int64) (Facts, error) {
	c.calls++
	if c.err != nil {
		return Facts{}, c.err
	}
	return c.facts[id], nil
}

func TestRefreshFactsPersistsSnapshot(t *testing.T) {
	repo := newMockNodeRepo()
	repo.nodes[1] = &Node{ID: 1, Name: "prod-01"}
	svc := NewService(repo)
	svc.SetFactsCollector(&fakeFactsCollector{facts: map[int64]Facts{
		1: {DockerVersion: "24.0.7", OSName: "Ubuntu 22.04", CPUCores: 8, MemTotal: 16 << 30},
	}})

	if err := svc.RefreshFacts(context.Background(), 1); err != nil {
		t.Fatalf("RefreshFacts: %v", err)
	}
	got := repo.facts[1]
	if got.DockerVersion != "24.0.7" || got.OSName != "Ubuntu 22.04" || got.CPUCores != 8 || got.MemTotal != 16<<30 {
		t.Errorf("saved facts = %+v, want docker 24.0.7 / Ubuntu 22.04 / 8C / 16GiB", got)
	}
	if repo.nodes[1].DockerVersion != "24.0.7" {
		t.Errorf("node snapshot not updated: %+v", repo.nodes[1])
	}
}

// 采集不到任何字段时不得落库（避免把空快照写成“已知为空”）。
func TestRefreshFactsSkipsEmptySnapshot(t *testing.T) {
	repo := newMockNodeRepo()
	repo.nodes[1] = &Node{ID: 1, Name: "prod-01"}
	svc := NewService(repo)
	svc.SetFactsCollector(&fakeFactsCollector{facts: map[int64]Facts{}})

	if err := svc.RefreshFacts(context.Background(), 1); err != nil {
		t.Fatalf("RefreshFacts: %v", err)
	}
	if len(repo.savedFacts) != 0 {
		t.Errorf("saved %d snapshots, want 0", len(repo.savedFacts))
	}
}

func TestRefreshFactsWithoutCollector(t *testing.T) {
	svc := NewService(newMockNodeRepo())
	err := svc.RefreshFacts(context.Background(), 1)
	if !errors.Is(err, ErrFactsUnavailable) {
		t.Fatalf("err = %v, want ErrFactsUnavailable", err)
	}
}

// 采集失败必须冒泡给调用方（连接测试/补采循环据此记日志），且不写库。
func TestRefreshFactsPropagatesCollectorError(t *testing.T) {
	repo := newMockNodeRepo()
	repo.nodes[1] = &Node{ID: 1, Name: "prod-01"}
	svc := NewService(repo)
	boom := errors.New("tunnel offline")
	svc.SetFactsCollector(&fakeFactsCollector{err: boom})

	if err := svc.RefreshFacts(context.Background(), 1); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want tunnel offline", err)
	}
	if len(repo.savedFacts) != 0 {
		t.Errorf("saved %d snapshots on failure, want 0", len(repo.savedFacts))
	}
}

// SaveFacts 对不存在的节点返回 ErrNodeNotFound（不静默成功）。
func TestSaveFactsUnknownNode(t *testing.T) {
	repo := newMockNodeRepo()
	if err := repo.SaveFacts(context.Background(), 42, Facts{DockerVersion: "24.0.7"}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("err = %v, want ErrNodeNotFound", err)
	}
}
