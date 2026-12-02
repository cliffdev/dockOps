package server

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeFactsRefresher struct {
	ids      []int64
	listErr  error
	refresh  []int64
	failFor  map[int64]error
	listArgs []time.Time
}

func (f *fakeFactsRefresher) NodeIDsNeedingFacts(ctx context.Context, staleBefore time.Time) ([]int64, error) {
	f.listArgs = append(f.listArgs, staleBefore)
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.ids, nil
}

func (f *fakeFactsRefresher) RefreshFacts(ctx context.Context, id int64) error {
	f.refresh = append(f.refresh, id)
	if err, ok := f.failFor[id]; ok {
		return err
	}
	return nil
}

func TestRefreshStaleFactsRefreshesEveryNode(t *testing.T) {
	svc := &fakeFactsRefresher{ids: []int64{1, 2, 3}}
	refreshStaleFacts(context.Background(), svc, time.Now().Add(-time.Hour), func(string, ...any) {})

	if len(svc.refresh) != 3 {
		t.Fatalf("refreshed %d nodes, want 3", len(svc.refresh))
	}
	for i, want := range []int64{1, 2, 3} {
		if svc.refresh[i] != want {
			t.Errorf("refresh[%d] = %d, want %d", i, svc.refresh[i], want)
		}
	}
}

// 单个节点采集失败不能中断整轮补采。
func TestRefreshStaleFactsContinuesOnNodeError(t *testing.T) {
	svc := &fakeFactsRefresher{
		ids:     []int64{1, 2},
		failFor: map[int64]error{1: errors.New("ssh timeout")},
	}
	var logs int
	refreshStaleFacts(context.Background(), svc, time.Now(), func(string, ...any) { logs++ })

	if len(svc.refresh) != 2 {
		t.Errorf("refreshed %d nodes, want 2 (error must not abort the pass)", len(svc.refresh))
	}
	if logs != 1 {
		t.Errorf("logged %d failures, want 1", logs)
	}
}

func TestRefreshStaleFactsListErrorIsLogged(t *testing.T) {
	svc := &fakeFactsRefresher{listErr: errors.New("db down")}
	var logs int
	refreshStaleFacts(context.Background(), svc, time.Now(), func(string, ...any) { logs++ })
	if logs != 1 {
		t.Errorf("logged %d errors, want 1", logs)
	}
	if len(svc.refresh) != 0 {
		t.Errorf("refreshed %d nodes after list error, want 0", len(svc.refresh))
	}
}

// 停机时不得继续占用 SSH 隧道。
func TestRefreshStaleFactsStopsOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc := &fakeFactsRefresher{ids: []int64{1, 2}}
	refreshStaleFacts(ctx, svc, time.Now(), func(string, ...any) {})

	if len(svc.refresh) != 0 {
		t.Errorf("refreshed %d nodes on canceled context, want 0", len(svc.refresh))
	}
}
