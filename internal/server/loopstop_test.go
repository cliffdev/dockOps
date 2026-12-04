package server

import (
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/monitor"
)

// Both background loops used to loop on `for range ticker.C` with a
// context.Background() inside, so they could never be stopped: tests leaked
// goroutines and a graceful shutdown left them hitting the DB.
func TestContainerStatsLoopStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := &fakeStatsSource{}
	nodes := fakeNodeSource{nodes: nil}
	svc := monitor.NewService(10)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runContainerStatsLoop(ctx, 5*time.Millisecond, src, nodes, svc, nil)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("容器统计循环未响应停机信号")
	}
}

func TestOfflineAlertLoopStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	repo := &fakeStatusStore{}

	done := make(chan struct{})
	go func() {
		defer close(done)
		runOfflineAlertLoop(ctx, 5*time.Millisecond, repo, nil)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("离线告警循环未响应停机信号")
	}
}
