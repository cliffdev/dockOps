package stats

import (
	"context"
	"log"
	"time"
)

// SnapshotInterval is the default cadence: 15 minutes gives a fine enough
// baseline for "yesterday" without hammering every node's docker API.
const SnapshotInterval = 15 * time.Minute

// StartLoop records a snapshot immediately and then on every tick until ctx
// is done. Failures are logged; a missed sample just means no baseline for
// that window.
func StartLoop(ctx context.Context, svc *Service, interval time.Duration, logf func(string, ...any)) {
	if svc == nil {
		return
	}
	if interval <= 0 {
		interval = SnapshotInterval
	}
	if logf == nil {
		logf = log.Printf
	}
	go func() {
		run := func() {
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if err := svc.Snapshot(cctx); err != nil && ctx.Err() == nil {
				logf("stats: snapshot: %v", err)
			}
		}
		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	}()
}
