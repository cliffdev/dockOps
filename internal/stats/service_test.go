package stats

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeRepo struct {
	at        time.Time
	saved     Counts
	inserts   int
	insertErr error

	// baseline
	base     Counts
	baseAt   time.Time
	baseOK   bool
	baseErr  error
	lastAt   time.Time
	pruneCut time.Time
	pruned   int64
}

func (r *fakeRepo) Insert(ctx context.Context, at time.Time, c Counts) error {
	r.inserts++
	if r.insertErr != nil {
		return r.insertErr
	}
	r.at = at
	r.saved = c
	return nil
}

func (r *fakeRepo) LatestAt(ctx context.Context, at time.Time) (Counts, time.Time, bool, error) {
	r.lastAt = at
	if r.baseErr != nil {
		return Counts{}, time.Time{}, false, r.baseErr
	}
	return r.base, r.baseAt, r.baseOK, nil
}

func (r *fakeRepo) PruneBefore(ctx context.Context, before time.Time) (int64, error) {
	r.pruneCut = before
	return r.pruned, nil
}

func testCounts() Counts {
	return Counts{
		NodesOnline: 3, NodesTotal: 4,
		ContainersRunning: 11, ContainersStopped: 2,
		Images: 7, Volumes: 5, Networks: 6,
	}
}

func TestSnapshotStoresAllMetricsAndPrunes(t *testing.T) {
	repo := &fakeRepo{pruned: 12}
	now := time.Date(2026, 12, 1, 15, 7, 42, 0, time.UTC)
	svc := NewService(repo, func(ctx context.Context) (Counts, error) { return testCounts(), nil })
	svc.SetClock(func() time.Time { return now })

	if err := svc.Snapshot(context.Background()); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if repo.inserts != 1 {
		t.Fatalf("inserts = %d, want 1", repo.inserts)
	}
	// 同一轮重复写入靠「截断到分钟」收敛到同一主键。
	if !repo.at.Equal(now.Truncate(time.Minute)) {
		t.Errorf("snapshot time = %v, want %v", repo.at, now.Truncate(time.Minute))
	}
	if repo.saved != testCounts() {
		t.Errorf("saved = %+v, want %+v", repo.saved, testCounts())
	}
	if !repo.pruneCut.Equal(now.Add(-DefaultRetention)) {
		t.Errorf("prune cutoff = %v, want now-7d", repo.pruneCut)
	}
}

// 采集失败时不得写入（否则节点整体不可达会被记成 0 个容器）。
func TestSnapshotSkipsOnCollectorError(t *testing.T) {
	repo := &fakeRepo{}
	svc := NewService(repo, func(ctx context.Context) (Counts, error) {
		return Counts{}, errors.New("docker unreachable")
	})
	if err := svc.Snapshot(context.Background()); err == nil {
		t.Fatal("Snapshot should propagate the collector error")
	}
	if repo.inserts != 0 {
		t.Errorf("inserts = %d on failure, want 0", repo.inserts)
	}
}

func TestSnapshotWithoutCollector(t *testing.T) {
	svc := NewService(&fakeRepo{}, nil)
	if err := svc.Snapshot(context.Background()); !errors.Is(err, ErrNoCollector) {
		t.Fatalf("err = %v, want ErrNoCollector", err)
	}
}

func TestOverviewUsesYesterdayBaseline(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	repo := &fakeRepo{
		base:   Counts{NodesOnline: 2, ContainersRunning: 9},
		baseAt: now.Add(-24*time.Hour - 10*time.Minute),
		baseOK: true,
	}
	svc := NewService(repo, func(ctx context.Context) (Counts, error) { return testCounts(), nil })
	svc.SetClock(func() time.Time { return now })

	ov, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.Previous == nil {
		t.Fatal("Previous should be set when a baseline exists")
	}
	if ov.Previous.NodesOnline != 2 || ov.Current.NodesOnline != 3 {
		t.Errorf("overview = %+v, want current 3 / previous 2 online nodes", ov)
	}
	if !repo.lastAt.Equal(now.Add(-24 * time.Hour)) {
		t.Errorf("baseline lookup at %v, want now-24h", repo.lastAt)
	}
}

// 没有历史（新装环境）时 Previous 必须为 nil，前端据此隐藏趋势行。
func TestOverviewWithoutHistory(t *testing.T) {
	svc := NewService(&fakeRepo{baseOK: false}, func(ctx context.Context) (Counts, error) { return testCounts(), nil })
	ov, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.Previous != nil {
		t.Errorf("Previous = %+v, want nil without history", ov.Previous)
	}
}

// 补采循环停了很久时，基线过旧会让同比失真，必须丢弃。
func TestOverviewDropsStaleBaseline(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	repo := &fakeRepo{
		base:   Counts{NodesOnline: 2},
		baseAt: now.Add(-24*time.Hour - CompareTolerance - time.Minute),
		baseOK: true,
	}
	svc := NewService(repo, func(ctx context.Context) (Counts, error) { return testCounts(), nil })
	svc.SetClock(func() time.Time { return now })

	ov, err := svc.Overview(context.Background())
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.Previous != nil {
		t.Errorf("Previous = %+v, want nil for a stale baseline", ov.Previous)
	}
}

func TestCountsValueRoundTrip(t *testing.T) {
	c := testCounts()
	for _, m := range Metrics {
		var got Counts
		got.Set(m, int64(c.Value(m)))
		if got.Value(m) != c.Value(m) {
			t.Errorf("metric %s round-trip = %d, want %d", m, got.Value(m), c.Value(m))
		}
	}
}
