package container

import (
	"context"
	"errors"
	"testing"

	"github.com/cliffdev/dockops/internal/rbac"
)

// H17: a dev-scoped caller cannot operate on prod nodes (5031 at the API)
// and only sees dev rows in lists.
func TestEnvScopeEnforcedOnNodeOperations(t *testing.T) {
	gw := newFakeGateway() // node 1 = prod, node 2 = dev
	svc := NewService(gw, nil, func() []int64 { return []int64{1, 2} })
	ctx := rbac.WithEnvScope(context.Background(), "dev")

	if err := svc.Action(ctx, 1, "aaa", "stop"); !errors.Is(err, rbac.ErrEnvIsolated) {
		t.Fatalf("prod action from dev scope = %v, want ErrEnvIsolated", err)
	}
	if err := svc.Action(ctx, 2, "bbb", "stop"); err != nil {
		t.Fatalf("dev action from dev scope = %v, want nil", err)
	}
	if err := svc.Remove(ctx, 1, "aaa", true); !errors.Is(err, rbac.ErrEnvIsolated) {
		t.Fatalf("prod remove from dev scope = %v, want ErrEnvIsolated", err)
	}

	res, err := svc.List(ctx, ListFilter{Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range res.Items {
		if row.Env != "dev" {
			t.Errorf("list leaked %s row %s (H17)", row.Env, row.ID)
		}
	}
	if len(res.Items) == 0 {
		t.Error("dev-scoped list should still contain dev containers")
	}
}

// H17: deploying a draft that targets a prod node is refused for dev scope.
func TestEnvScopeEnforcedOnCreate(t *testing.T) {
	gw := newFakeGateway()
	store := &memStore{drafts: map[int64]*Draft{
		1: {ID: 1, UserID: 100, Name: "web", Payload: payloadJSON("web", "nginx:1.25", 1, nil, nil, Network{})},
	}}
	svc := NewService(gw, store, func() []int64 { return []int64{1, 2} })
	ctx := rbac.WithEnvScope(context.Background(), "dev")

	if _, _, err := svc.Create(ctx, 1, 100); !errors.Is(err, rbac.ErrEnvIsolated) {
		t.Fatalf("create on prod from dev scope = %v, want ErrEnvIsolated", err)
	}
	if gw.created != "" {
		t.Error("cross-env create must not reach the docker gateway")
	}
}
