package dockershim

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/node"
)

// countingRepo only implements GetByID; any other call would panic, which is
// exactly what we want: the cache must prevent extra lookups.
type countingRepo struct {
	node.NodeRepo
	nodes map[int64]*node.Node
	calls int
	err   error
}

func (r *countingRepo) GetByID(ctx context.Context, id int64) (*node.Node, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	n, ok := r.nodes[id]
	if !ok {
		return nil, node.ErrNodeNotFound
	}
	return n, nil
}

// Container/image/volume/network lists call NodeName+NodeEnv once per row.
// Before the cache that was two SELECTs per container per refresh, i.e. a
// node with 50 containers produced 100 extra queries every poll.
func TestNodeInfoCachedPerNode(t *testing.T) {
	repo := &countingRepo{nodes: map[int64]*node.Node{
		1: {ID: 1, Name: "prod-01", Env: "prod"},
		2: {ID: 2, Name: "dev-01", Env: "dev"},
	}}
	c := &AgentNodeClient{repo: repo}
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		if got := c.NodeName(ctx, 1); got != "prod-01" {
			t.Fatalf("NodeName = %q, want prod-01", got)
		}
		if got := c.NodeEnv(ctx, 1); got != "prod" {
			t.Fatalf("NodeEnv = %q, want prod", got)
		}
	}
	if repo.calls != 1 {
		t.Fatalf("GetByID calls = %d, want 1 (cached per node)", repo.calls)
	}

	if got := c.NodeName(ctx, 2); got != "dev-01" {
		t.Fatalf("NodeName(node 2) = %q, want dev-01", got)
	}
	if repo.calls != 2 {
		t.Fatalf("GetByID calls = %d, want 2 (one per distinct node)", repo.calls)
	}
}

// A rename must become visible once the short TTL expires; the cache is a
// performance optimisation, not a second source of truth.
func TestNodeInfoCacheExpires(t *testing.T) {
	repo := &countingRepo{nodes: map[int64]*node.Node{
		1: {ID: 1, Name: "old-name", Env: "prod"},
	}}
	c := &AgentNodeClient{repo: repo, nodeInfoTTL: 5 * time.Millisecond}
	ctx := context.Background()

	if got := c.NodeName(ctx, 1); got != "old-name" {
		t.Fatalf("NodeName = %q, want old-name", got)
	}
	repo.nodes[1].Name = "new-name"
	time.Sleep(10 * time.Millisecond)
	if got := c.NodeName(ctx, 1); got != "new-name" {
		t.Fatalf("NodeName after TTL = %q, want new-name", got)
	}
}

// A lookup failure must not poison the cache with a permanent empty value.
func TestNodeInfoLookupErrorReturnsEmpty(t *testing.T) {
	repo := &countingRepo{err: errors.New("db down")}
	c := &AgentNodeClient{repo: repo}
	ctx := context.Background()

	if got := c.NodeName(ctx, 1); got != "" {
		t.Fatalf("NodeName on error = %q, want empty", got)
	}
	if got := c.NodeEnv(ctx, 1); got != "" {
		t.Fatalf("NodeEnv on error = %q, want empty", got)
	}
}
