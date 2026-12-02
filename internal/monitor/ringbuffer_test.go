package monitor

import (
	"testing"
	"time"
)

func TestRingBufferPushEvict(t *testing.T) {
	rb := NewRingBuffer(3)
	now := time.Now().UnixMilli()

	rb.Push(Point{Timestamp: now, CPU: 10})
	rb.Push(Point{Timestamp: now + 1, CPU: 20})
	rb.Push(Point{Timestamp: now + 2, CPU: 30})
	if rb.Len() != 3 {
		t.Fatalf("len = %d, want 3", rb.Len())
	}

	// overflow → oldest evicted
	rb.Push(Point{Timestamp: now + 3, CPU: 40})
	if rb.Len() != 3 {
		t.Fatalf("len = %d after overflow, want 3", rb.Len())
	}

	all := rb.All()
	if all[0].CPU != 20 {
		t.Errorf("oldest should be evicted, first = %v", all[0])
	}
	if all[2].CPU != 40 {
		t.Errorf("newest = %v, want cpu=40", all[2])
	}
}

func TestRingBufferLatest(t *testing.T) {
	rb := NewRingBuffer(10)
	if rb.Latest().CPU != 0 {
		t.Error("empty buffer Latest should be zero")
	}
	rb.Push(Point{CPU: 42})
	if rb.Latest().CPU != 42 {
		t.Errorf("Latest = %v, want 42", rb.Latest().CPU)
	}
}

func TestRingBufferSince(t *testing.T) {
	rb := NewRingBuffer(100)
	now := time.Now().UnixMilli()
	rb.Push(Point{Timestamp: now - 7200000, CPU: 1}) // 2h ago
	rb.Push(Point{Timestamp: now - 60000, CPU: 2})   // 1min ago
	rb.Push(Point{Timestamp: now - 30000, CPU: 3})   // 30s ago
	rb.Push(Point{Timestamp: now, CPU: 4})           // now

	// 1h window should include only the last 3
	since := rb.Since(1 * time.Hour)
	if len(since) != 3 {
		t.Fatalf("Since(1h) = %d points, want 3", len(since))
	}
	if since[0].CPU != 2 || since[2].CPU != 4 {
		t.Errorf("Since range wrong: %+v", since)
	}

	// all time
	all := rb.Since(24 * time.Hour)
	if len(all) != 4 {
		t.Errorf("Since(24h) = %d, want 4", len(all))
	}
}

func TestRingBufferAllCopy(t *testing.T) {
	rb := NewRingBuffer(10)
	rb.Push(Point{CPU: 1})
	rb.Push(Point{CPU: 2})

	all := rb.All()
	all[0].CPU = 999 // mutate copy
	if rb.All()[0].CPU != 1 {
		t.Error("All() must return a copy, not a reference")
	}
}
