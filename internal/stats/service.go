// Package stats 负责平台计数快照与「较昨日」对照。
//
// 背景：容器/镜像/卷/网络的数量只存在于各节点的 Docker 引擎上，平台如果不
// 定期落库，就无法回答「比昨天多还是少」。本包每 15 分钟写一行计数，
// dashboard 取 24 小时前最近的一条做对照；没有历史时返回 nil，由前端隐藏
// 趋势行，而不是显示假的「持平」。
package stats

import (
	"context"
	"errors"
	"time"
)

// Metric keys shared by the collector, the storage and the API payload.
const (
	MetricNodesOnline    = "nodes_online"
	MetricNodesTotal     = "nodes_total"
	MetricContainersRun  = "containers_running"
	MetricContainersStop = "containers_stopped"
	MetricImages         = "images"
	MetricVolumes        = "volumes"
	MetricNetworks       = "networks"
)

// Metrics lists every metric in a stable order (snapshot + payload).
var Metrics = []string{
	MetricNodesOnline, MetricNodesTotal,
	MetricContainersRun, MetricContainersStop,
	MetricImages, MetricVolumes, MetricNetworks,
}

// Counts is one point-in-time view of the platform counters.
type Counts struct {
	NodesOnline       int `json:"nodes_online"`
	NodesTotal        int `json:"nodes_total"`
	ContainersRunning int `json:"containers_running"`
	ContainersStopped int `json:"containers_stopped"`
	Images            int `json:"images"`
	Volumes           int `json:"volumes"`
	Networks          int `json:"networks"`
}

// Value returns one metric's value by key.
func (c Counts) Value(metric string) int {
	switch metric {
	case MetricNodesOnline:
		return c.NodesOnline
	case MetricNodesTotal:
		return c.NodesTotal
	case MetricContainersRun:
		return c.ContainersRunning
	case MetricContainersStop:
		return c.ContainersStopped
	case MetricImages:
		return c.Images
	case MetricVolumes:
		return c.Volumes
	case MetricNetworks:
		return c.Networks
	}
	return 0
}

// Set assigns one metric by key (used when reading a snapshot back).
func (c *Counts) Set(metric string, v int64) {
	switch metric {
	case MetricNodesOnline:
		c.NodesOnline = int(v)
	case MetricNodesTotal:
		c.NodesTotal = int(v)
	case MetricContainersRun:
		c.ContainersRunning = int(v)
	case MetricContainersStop:
		c.ContainersStopped = int(v)
	case MetricImages:
		c.Images = int(v)
	case MetricVolumes:
		c.Volumes = int(v)
	case MetricNetworks:
		c.Networks = int(v)
	}
}

// Repo stores snapshots and reads the last one before a point in time.
type Repo interface {
	// Insert writes all metrics of one snapshot atomically.
	Insert(ctx context.Context, at time.Time, c Counts) error
	// LatestAt reads the newest snapshot at or before at. ok=false means
	// there is no history yet (fresh install), which callers must treat as
	// "no baseline", not as zero.
	LatestAt(ctx context.Context, at time.Time) (Counts, time.Time, bool, error)
	// PruneBefore deletes snapshots older than before; returns rows removed.
	PruneBefore(ctx context.Context, before time.Time) (int64, error)
}

// Collector gathers the current counters (implemented in server over the
// domain services). A failing collector returns an error and nothing is
// written, so a node outage cannot be recorded as "0 containers".
type Collector func(ctx context.Context) (Counts, error)

// Service records snapshots and compares them with the previous day.
type Service struct {
	repo      Repo
	collect   Collector
	now       func() time.Time
	retention time.Duration
}

// DefaultRetention keeps a week of history: enough for "yesterday" with room
// for a few misfires, small enough to prune cheaply.
const DefaultRetention = 7 * 24 * time.Hour

// ErrNoCollector is returned when no collector is wired.
var ErrNoCollector = errors.New("stats: collector not configured")

// NewService wires the snapshot service.
func NewService(repo Repo, collect Collector) *Service {
	return &Service{repo: repo, collect: collect, now: time.Now, retention: DefaultRetention}
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// Snapshot collects and stores one sample. Long-lived loops call it on a
// ticker; a manual/startup run keeps a short-lived process useful too.
func (s *Service) Snapshot(ctx context.Context) error {
	if s.collect == nil {
		return ErrNoCollector
	}
	c, err := s.collect(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	// 截断到分钟，避免同一轮重复写入（主键是 metric+taken_at）。
	at := now.Truncate(time.Minute)
	if err := s.repo.Insert(ctx, at, c); err != nil {
		return err
	}
	_, err = s.repo.PruneBefore(ctx, now.Add(-s.retention))
	return err
}

// Overview is the dashboard payload: today's live numbers plus the newest
// snapshot from ~24h ago (nil when there is not enough history).
type Overview struct {
	Current    Counts     `json:"current"`
	Previous   *Counts    `json:"previous"`
	PreviousAt *time.Time `json:"previous_at"`
}

// CompareTolerance bounds how old the baseline may be: with a 15-minute
// snapshot cadence, a baseline older than 24h+tolerance means the loop was
// down and the comparison would be misleading, so it is dropped.
const CompareTolerance = 90 * time.Minute

// Overview collects live counts and looks up the baseline 24h earlier.
func (s *Service) Overview(ctx context.Context) (*Overview, error) {
	if s.collect == nil {
		return nil, ErrNoCollector
	}
	cur, err := s.collect(ctx)
	if err != nil {
		return nil, err
	}
	out := &Overview{Current: cur}
	now := s.now()
	base, at, ok, err := s.repo.LatestAt(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	if ok && !at.Before(now.Add(-24*time.Hour-CompareTolerance)) {
		out.Previous = &base
		atCopy := at
		out.PreviousAt = &atCopy
	}
	return out, nil
}
