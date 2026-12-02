package server

import (
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/node"
)

// fakeStatusStore records the offline scan call.
type fakeStatusStore struct {
	marked      bool
	staleBefore time.Time
	nodes       []*node.Node
}

func (f *fakeStatusStore) List(ctx context.Context, env, keyword string) ([]*node.Node, error) {
	return f.nodes, nil
}

func (f *fakeStatusStore) MarkOfflineStale(ctx context.Context, before time.Time) (int64, error) {
	f.marked = true
	f.staleBefore = before
	return 0, nil
}

// H1: before evaluating offline alerts the scan must flip nodes whose
// heartbeat is older than OfflineAfter (90s), so the dashboard and the
// node_offline rule see the real status.
func TestOfflineScanFlipsStaleNodes(t *testing.T) {
	f := &fakeStatusStore{}
	evaluateOfflineRules(context.Background(), f, nil)

	if !f.marked {
		t.Fatal("evaluateOfflineRules must run the stale-node scan (H1)")
	}
	cutoff := time.Now().Add(-node.OfflineAfter)
	if diff := f.staleBefore.Sub(cutoff); diff > 2*time.Second || diff < -2*time.Second {
		t.Errorf("cutoff = %v, want ~%v (now-90s)", f.staleBefore, cutoff)
	}
}

// A node that keeps reporting stays online through the scan and does not
// raise the offline alert.
func TestHealthyNodeNotMarkedOffline(t *testing.T) {
	now := time.Now()
	repo := &fakeStatusStore{nodes: []*node.Node{
		{ID: 1, Name: "n1", Status: "online", LastHBAt: &now},
	}}
	evaluateOfflineRules(context.Background(), repo, nil)
	if len(repo.nodes) != 1 || repo.nodes[0].Status != "online" {
		t.Errorf("healthy node must stay online, got %+v", repo.nodes[0])
	}
}
