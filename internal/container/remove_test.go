package container

import (
	"context"
	"errors"
	"testing"
)

// P0-2: Action must accept "remove" and delegate to Remove, so the
// batch path (which calls Action internally) and any direct action=remove
// call both work. Previously "remove" was rejected as "unsupported action".
func TestActionAcceptsRemove(t *testing.T) {
	gw := newFakeGateway()
	svc := NewService(gw, nil, nil)

	// start/stop/restart still work via ContainerAction
	if err := svc.Action(context.Background(), 1, "aaa", "start"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := svc.Action(context.Background(), 1, "aaa", "stop"); err != nil {
		t.Fatalf("stop: %v", err)
	}

	// remove must now work via Remove (not ContainerAction)
	if err := svc.Action(context.Background(), 1, "aaa", "remove"); err != nil {
		t.Fatalf("remove: %v, want nil (P0-2: Action must accept remove)", err)
	}

	// verify the gateway recorded a ContainerRemove, not a ContainerAction
	if len(gw.removeSeq) != 1 || gw.removeSeq[0] != "aaa" {
		t.Errorf("removeSeq = %v, want [aaa] (P0-2: remove must call ContainerRemove)", gw.removeSeq)
	}
}

// P0-2 batch: batch remove must succeed per-item via Action→Remove.
func TestBatchRemoveSucceeds(t *testing.T) {
	gw := newFakeGateway()
	svc := NewService(gw, nil, nil)

	results := svc.Batch(context.Background(), []BatchItem{
		{NodeID: 1, ID: "aaa"},
		{NodeID: 2, ID: "bbb"},
	}, "remove")

	for i, r := range results {
		if !r.OK {
			t.Errorf("batch[%d] remove: ok=false, err=%q (P0-2: batch remove must delegate to Remove)", i, r.Err)
		}
	}
	if len(gw.removeSeq) != 2 {
		t.Errorf("removeSeq len = %d, want 2 (P0-2: batch remove must call ContainerRemove per item)", len(gw.removeSeq))
	}
}

// P0-2: unsupported actions still rejected.
func TestActionRejectsUnknownAction(t *testing.T) {
	svc := NewService(newFakeGateway(), nil, nil)
	if err := svc.Action(context.Background(), 1, "aaa", "pause"); err == nil {
		t.Error("pause should be rejected as unsupported action")
	}
}

// H4 (IDOR): user B must not be able to deploy user A's draft by enumerating
// draft ids.
func TestCreateRejectsOtherUsersDraft(t *testing.T) {
	gw := newFakeGateway()
	store := &memStore{drafts: map[int64]*Draft{
		7: {ID: 7, UserID: 100, Name: "web", Payload: payloadJSON("web", "nginx:1.25", 1, nil, nil, Network{})},
	}}
	svc := NewService(gw, store, func() []int64 { return []int64{1} })

	_, _, err := svc.Create(context.Background(), 7, 200)
	if !errors.Is(err, ErrDraftForbidden) {
		t.Fatalf("Create with another user's draft = %v, want ErrDraftForbidden (H4)", err)
	}
	if gw.created != "" {
		t.Error("forbidden draft must not create a container")
	}
	if _, ok := store.drafts[7]; !ok {
		t.Error("forbidden deploy must not delete the owner's draft")
	}

	// owner can still deploy the same draft
	if _, _, err := svc.Create(context.Background(), 7, 100); err != nil {
		t.Fatalf("owner Create() = %v, want nil", err)
	}
}
