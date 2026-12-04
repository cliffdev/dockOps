package monitor

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/agent"
)

// ContainerStat is one container-level stats sample from Docker ContainerStats.
type ContainerStat struct {
	NodeID    int64   `json:"node_id"`
	Container string  `json:"container"`
	Name      string  `json:"name"`
	CPU       float64 `json:"cpu"`
	MemUsage  uint64  `json:"mem_usage"`
	MemLimit  uint64  `json:"mem_limit"`
	NetRX     uint64  `json:"net_rx"`
	NetTX     uint64  `json:"net_tx"`
	Timestamp int64   `json:"t"`
}

// Service manages per-node ring buffers + container stats cache.
type Service struct {
	mu         sync.RWMutex
	buffers    map[int64]*RingBuffer     // nodeID → ring buffer
	containers map[int64][]ContainerStat // nodeID → latest container stats (TOP N cache)
	counters   map[int64]counterSample   // nodeID → previous cumulative counters (M22)
	maxPoints int
	sink      SampleSink   // 阶段十七 P0-1：可选持久化出口；nil = 纯内存
	history   HistoryStore // 阶段十七 P0-1：超缓冲窗口的查询走 PG
	// 阶段十八：容器级样本的持久化出口与历史查询（nil = 仅实时快照）。
	containerSink    ContainerSink
	containerHistory ContainerHistoryStore
}

// counterSample 保存上一帧的累计计数，用于换算每秒速率。
type counterSample struct {
	ts                                int64
	diskRead, diskWrite, netRX, netTX uint64
}

// CounterRate 计算两次累计计数之间的每秒速率（取整）。
// 计数器回绕（cur < prev）或时间未前进时返回 0，避免出现负值/天文数字。
func CounterRate(prev, cur uint64, seconds float64) uint64 {
	if seconds <= 0 || cur < prev {
		return 0
	}
	return uint64(float64(cur-prev) / seconds)
}

// NewService creates a monitor service.
func NewService(maxPoints int) *Service {
	if maxPoints <= 0 {
		maxPoints = 960 // 4h @ 15s
	}
	return &Service{
		buffers:    make(map[int64]*RingBuffer),
		containers: make(map[int64][]ContainerStat),
		counters:   make(map[int64]counterSample),
		maxPoints:  maxPoints,
	}
}

// IngestAgent accepts an agent MetricsSnapshot and writes it to the node's ring buffer.
// Idempotent: a duplicate frame simply overwrites the latest slot.
//
// M22: the agent reports cumulative counters (bytes since boot) for disk IO and
// network. The platform converts them into per-second rates here, so the ring
// buffer and every chart consuming it see rates rather than ever-growing totals.
func (s *Service) IngestAgent(ctx context.Context, nodeID int64, snap *agent.MetricsSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rb, ok := s.buffers[nodeID]
	if !ok {
		rb = NewRingBuffer(s.maxPoints)
		s.buffers[nodeID] = rb
	}

	var diskRead, diskWrite, netRX, netTX uint64
	if prev, ok := s.counters[nodeID]; ok && snap.Timestamp > prev.ts {
		secs := float64(snap.Timestamp-prev.ts) / 1000
		diskRead = CounterRate(prev.diskRead, snap.DiskRead, secs)
		diskWrite = CounterRate(prev.diskWrite, snap.DiskWrite, secs)
		netRX = CounterRate(prev.netRX, snap.NetRX, secs)
		netTX = CounterRate(prev.netTX, snap.NetTX, secs)
	}
	s.counters[nodeID] = counterSample{
		ts:        snap.Timestamp,
		diskRead:  snap.DiskRead,
		diskWrite: snap.DiskWrite,
		netRX:     snap.NetRX,
		netTX:     snap.NetTX,
	}

	// RingBuffer has its own mutex; we hold Service.mu for map access.
	// Lock ordering: Service.mu → RingBuffer.mu (consistent, no deadlock).
	rb.Push(Point{
		Timestamp: snap.Timestamp,
		CPU:       snap.CPU,
		MemUsed:   snap.MemUsed,
		MemTotal:  snap.MemTotal,
		DiskUsed:  snap.DiskUsed,
		DiskTotal: snap.DiskTotal,
		DiskRead:  diskRead,
		DiskWrite: diskWrite,
		NetRX:     netRX,
		NetTX:     netTX,
	})
	// 阶段十七 P0-1：同一样本交给持久化 sink（若已接线）。持有 s.mu 的
	// 情况下调用 sinkPoint 会造成锁重入——sinkPoint 只读 s.sink，需要锁；
	// 因此先解锁再投递：用 goroutine 投递，避免阻塞采集循环。
	if sink := s.sink; sink != nil {
		pt := Point{
			Timestamp: snap.Timestamp,
			CPU:       snap.CPU,
			MemUsed:   snap.MemUsed,
			MemTotal:  snap.MemTotal,
			DiskUsed:  snap.DiskUsed,
			DiskTotal: snap.DiskTotal,
			DiskRead:  diskRead,
			DiskWrite: diskWrite,
			NetRX:     netRX,
			NetTX:     netTX,
		}
		go func() {
			if err := sink.Append(context.Background(), nodeID, pt); err != nil {
				log.Printf("monitor sink append failed (node %d): %v", nodeID, err)
			}
		}()
	}
	return nil
}

// IngestContainer accepts a container stats sample from the Docker stats loop.
func (s *Service) IngestContainer(ctx context.Context, stat ContainerStat) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	list := s.containers[stat.NodeID]
	// replace if same container, else append
	found := false
	for i, c := range list {
		if c.Container == stat.Container {
			list[i] = stat
			found = true
			break
		}
	}
	if !found {
		list = append(list, stat)
	}
	// keep at most 200 per node
	if len(list) > 200 {
		list = list[len(list)-200:]
	}
	s.containers[stat.NodeID] = list
	return nil
}

// ReplaceContainers atomically replaces a node's container snapshot. The
// stats loop calls it once per round so containers deleted since the previous
// round disappear from TOP/list CPU instead of lingering as phantoms.
func (s *Service) ReplaceContainers(nodeID int64, stats []ContainerStat) {
	if len(stats) > 200 {
		stats = stats[len(stats)-200:]
	}
	s.mu.Lock()
	s.containers[nodeID] = stats
	sink := s.containerSink
	s.mu.Unlock()

	// 阶段十八：整表替换的同时把本轮样本交给持久化 sink。sink 只入内存
	// 缓冲（非阻塞），失败记日志，绝不影响采集循环与实时快照。
	if sink != nil {
		for _, stat := range stats {
			if err := sink.AppendContainer(context.Background(), stat); err != nil {
				log.Printf("container metric sink append failed (node %d, container %s): %v",
					nodeID, stat.Container, err)
			}
		}
	}
}

// Latest returns the newest sample for a node. ok=false means the node has
// never reported (or the buffer was reset), so callers must not treat the
// zero Point as a real 0% sample.
func (s *Service) Latest(nodeID int64) (Point, bool) {
	s.mu.RLock()
	rb, ok := s.buffers[nodeID]
	s.mu.RUnlock()
	if !ok {
		return Point{}, false
	}
	p := rb.Latest()
	if p.Timestamp == 0 {
		return Point{}, false
	}
	return p, true
}

// GetMetrics returns interpolated metric series for a node over a time range.
// rangeStr: "1h", "6h", "24h", "7d". Returns CPU, memory, disk IO, network series.
func (s *Service) GetMetrics(ctx context.Context, nodeID int64, rangeStr string) (*MetricsResult, error) {
	d := parseRange(rangeStr)

	s.mu.RLock()
	rb, ok := s.buffers[nodeID]
	history := s.history
	window := time.Duration(s.maxPoints) * 15 * time.Second
	s.mu.RUnlock()

	// 阶段十七 P0-1：超出内存窗口的范围优先读 PG 历史。v1 只有 4h 环形缓冲，
	// 24h/7d 选择器实际只能拿到最后 4h 的数据（假窗口）；有历史库后按桶聚合
	// 返回全范围数据。查询失败或无历史样本时回退内存，不伪造历史。
	if d > window && history != nil {
		to := time.Now()
		from := to.Add(-d)
		if pts, err := history.QueryBucketed(ctx, nodeID, from, to, historyBucket(d)); err == nil && len(pts) > 0 {
			return &MetricsResult{
				NodeID:  nodeID,
				HasData: true,
				CPU:     extractCPU(pts),
				Memory:  extractMemory(pts),
				DiskIO:  extractDiskIO(pts),
				Network: extractNetwork(pts),
				Labels:  extractLabels(pts),
			}, nil
		}
	}

	if !ok {
		return &MetricsResult{NodeID: nodeID, HasData: false}, nil
	}

	points := rb.Since(d)
	if len(points) == 0 {
		return &MetricsResult{NodeID: nodeID, HasData: false}, nil
	}

	return &MetricsResult{
		NodeID:  nodeID,
		HasData: true,
		CPU:     extractCPU(points),
		Memory:  extractMemory(points),
		DiskIO:  extractDiskIO(points),
		Network: extractNetwork(points),
		Labels:  extractLabels(points),
	}, nil
}

// aggregateBucket is the merge window for the global (all-node) series.
// Agent samples arrive every ~15s; exact-millisecond matching would produce
// one bucket per node instead of one merged series.
const aggregateBucket = int64(15000)

// GetMetricsAll merges the caller-visible nodes into one series for the
// dashboard's global load chart. CPU is averaged across nodes (each node's
// percentage is local); memory and IO rates are summed. nodeIDs must already
// be filtered by the caller's environment scope.
func (s *Service) GetMetricsAll(ctx context.Context, nodeIDs []int64, rangeStr string) *MetricsResult {
	d := parseRange(rangeStr)
	s.mu.RLock()
	history := s.history
	window := time.Duration(s.maxPoints) * 15 * time.Second
	s.mu.RUnlock()

	// 阶段十七 P0-1：超窗口范围优先从 PG 历史取各节点序列（已按桶聚合），
	// 再走同一套跨节点合并。查询失败或全空回退内存。
	var all []Point
	if d > window && history != nil {
		to := time.Now()
		from := to.Add(-d)
		for _, id := range nodeIDs {
			if pts, err := history.QueryBucketed(ctx, id, from, to, historyBucket(d)); err == nil {
				all = append(all, pts...)
			}
		}
	}
	if len(all) == 0 {
		s.mu.RLock()
		for _, id := range nodeIDs {
			if rb, ok := s.buffers[id]; ok {
				all = append(all, rb.Since(d)...)
			}
		}
		s.mu.RUnlock()
	}
	if len(all) == 0 {
		return &MetricsResult{HasData: false}
	}

	type bucket struct {
		n                                 int
		cpu                               float64
		memUsed, memTotal                 uint64
		diskRead, diskWrite, netRX, netTX uint64
	}
	buckets := make(map[int64]*bucket)
	for _, p := range all {
		key := p.Timestamp - p.Timestamp%aggregateBucket
		b := buckets[key]
		if b == nil {
			b = &bucket{}
			buckets[key] = b
		}
		b.n++
		b.cpu += p.CPU
		b.memUsed += p.MemUsed
		b.memTotal += p.MemTotal
		b.diskRead += p.DiskRead
		b.diskWrite += p.DiskWrite
		b.netRX += p.NetRX
		b.netTX += p.NetTX
	}

	keys := make([]int64, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	res := &MetricsResult{
		HasData: true,
		CPU:     make([]float64, 0, len(keys)),
		Memory:  make([]MemPoint, 0, len(keys)),
		DiskIO:  make([]DiskIOPoint, 0, len(keys)),
		Network: make([]NetPoint, 0, len(keys)),
		Labels:  make([]string, 0, len(keys)),
	}
	for _, k := range keys {
		b := buckets[k]
		res.CPU = append(res.CPU, b.cpu/float64(b.n))
		res.Memory = append(res.Memory, MemPoint{Used: b.memUsed, Total: b.memTotal})
		res.DiskIO = append(res.DiskIO, DiskIOPoint{Read: b.diskRead, Write: b.diskWrite})
		res.Network = append(res.Network, NetPoint{RX: b.netRX, TX: b.netTX})
		res.Labels = append(res.Labels, FormatClock(k))
	}
	return res
}

// MetricsResult is the JSON response for GET /monitor.
type MetricsResult struct {
	NodeID  int64         `json:"node_id"`
	HasData bool          `json:"has_data"`
	CPU     []float64     `json:"cpu"`
	Memory  []MemPoint    `json:"mem"`
	DiskIO  []DiskIOPoint `json:"disk_io"`
	Network []NetPoint    `json:"net"`
	Labels  []string      `json:"labels"`
}

type MemPoint struct {
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}

type DiskIOPoint struct {
	Read  uint64 `json:"read"`
	Write uint64 `json:"write"`
}

type NetPoint struct {
	RX uint64 `json:"rx"`
	TX uint64 `json:"tx"`
}

// TopContainers returns the top N containers by a sort key for a node.
func (s *Service) TopContainers(ctx context.Context, nodeID int64, sortKey string, limit int) []ContainerStat {
	s.mu.RLock()
	list := s.containers[nodeID]
	s.mu.RUnlock()

	if limit <= 0 {
		limit = 8
	}
	out := make([]ContainerStat, len(list))
	copy(out, list)

	sortFunc := func(i, j int) bool {
		switch sortKey {
		case "cpu":
			return out[i].CPU > out[j].CPU
		case "mem":
			return out[i].MemUsage > out[j].MemUsage
		case "net":
			return (out[i].NetRX + out[i].NetTX) > (out[j].NetRX + out[j].NetTX)
		default:
			return out[i].CPU > out[j].CPU
		}
	}
	sort.SliceStable(out, sortFunc)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// LatestContainerStat returns the most recent stats sample for one
// container — used by the container list to render real CPU/memory
// percentages (phase 4.2: previously always 0%).
func (s *Service) LatestContainerStat(nodeID int64, container string) (ContainerStat, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.containers[nodeID] {
		if c.Container == container {
			return c, true
		}
	}
	return ContainerStat{}, false
}

// ExportSnapshot writes all nodes' latest metrics as CSV.
func (s *Service) ExportSnapshot(ctx context.Context, w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"node_id", "timestamp", "cpu_pct", "mem_used", "mem_total", "disk_used", "disk_total", "net_rx", "net_tx"}); err != nil {
		return err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	for nodeID, rb := range s.buffers {
		latest := rb.Latest()
		if latest.Timestamp == 0 {
			continue
		}
		if err := cw.Write([]string{
			fmt.Sprintf("%d", nodeID),
			fmt.Sprintf("%d", latest.Timestamp),
			fmt.Sprintf("%.1f", latest.CPU),
			fmt.Sprintf("%d", latest.MemUsed),
			fmt.Sprintf("%d", latest.MemTotal),
			fmt.Sprintf("%d", latest.DiskUsed),
			fmt.Sprintf("%d", latest.DiskTotal),
			fmt.Sprintf("%d", latest.NetRX),
			fmt.Sprintf("%d", latest.NetTX),
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// parseRange converts "1h"/"6h"/"24h"/"7d" to a Duration.
func parseRange(s string) time.Duration {
	switch s {
	case "1h":
		return 1 * time.Hour
	case "6h":
		return 6 * time.Hour
	case "24h":
		return 24 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	default:
		return 1 * time.Hour
	}
}

// extractCPU pulls the CPU% series from points.
func extractCPU(points []Point) []float64 {
	out := make([]float64, len(points))
	for i, p := range points {
		out[i] = p.CPU
	}
	return out
}

// extractMemory returns parallel used/total arrays.
func extractMemory(points []Point) []MemPoint {
	out := make([]MemPoint, len(points))
	for i, p := range points {
		out[i] = MemPoint{Used: p.MemUsed, Total: p.MemTotal}
	}
	return out
}

// extractDiskIO returns read/write byte arrays.
func extractDiskIO(points []Point) []DiskIOPoint {
	out := make([]DiskIOPoint, len(points))
	for i, p := range points {
		out[i] = DiskIOPoint{Read: p.DiskRead, Write: p.DiskWrite}
	}
	return out
}

// extractNetwork returns rx/tx byte arrays.
func extractNetwork(points []Point) []NetPoint {
	out := make([]NetPoint, len(points))
	for i, p := range points {
		out[i] = NetPoint{RX: p.NetRX, TX: p.NetTX}
	}
	return out
}

// extractLabels formats HH:MM timestamps for chart x-axis（显示时区见 labels.go）。
func extractLabels(points []Point) []string {
	return ExtractLabels(points)
}
