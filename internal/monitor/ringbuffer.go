package monitor

import (
	"sync"
	"time"
)

// Point is one timestamped metric sample.
type Point struct {
	Timestamp int64   `json:"t"` // unix ms
	CPU       float64 `json:"cpu"`
	MemUsed   uint64  `json:"mem_used"`
	MemTotal  uint64  `json:"mem_total"`
	DiskUsed  uint64  `json:"disk_used"`
	DiskTotal uint64  `json:"disk_total"`
	DiskRead  uint64  `json:"disk_read"`
	DiskWrite uint64  `json:"disk_write"`
	NetRX     uint64  `json:"net_rx"`
	NetTX     uint64  `json:"net_tx"`
}

// RingBuffer is a per-node sliding window of metric samples.
// Capacity = maxPoints (default 960 = 4h @ 15s).
type RingBuffer struct {
	mu        sync.Mutex
	points    []Point
	maxPoints int
}

// NewRingBuffer creates a buffer holding maxPoints samples.
func NewRingBuffer(maxPoints int) *RingBuffer {
	if maxPoints <= 0 {
		maxPoints = 960 // 4h @ 15s
	}
	return &RingBuffer{points: make([]Point, 0, maxPoints), maxPoints: maxPoints}
}

// Push appends a sample, evicting the oldest when full.
func (r *RingBuffer) Push(p Point) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.points = append(r.points, p)
	if len(r.points) > r.maxPoints {
		r.points = r.points[len(r.points)-r.maxPoints:]
	}
}

// Latest returns the most recent sample (zero Point if empty).
func (r *RingBuffer) Latest() Point {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.points) == 0 {
		return Point{}
	}
	return r.points[len(r.points)-1]
}

// Since returns samples within the last `d` duration, oldest-first.
func (r *RingBuffer) Since(d time.Duration) []Point {
	cutoff := time.Now().Add(-d).UnixMilli()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Point, 0, len(r.points))
	for _, p := range r.points {
		if p.Timestamp >= cutoff {
			out = append(out, p)
		}
	}
	return out
}

// All returns a copy of all buffered samples oldest-first.
func (r *RingBuffer) All() []Point {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Point, len(r.points))
	copy(out, r.points)
	return out
}

// Len returns the current sample count.
func (r *RingBuffer) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.points)
}
