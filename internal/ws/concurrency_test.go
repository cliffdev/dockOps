package ws

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// strictConn fails when two goroutines write (or read) concurrently —
// gorilla/websocket panics with "concurrent write to websocket connection".
type strictConn struct {
	in         chan []byte
	out        chan []byte
	closeOnce  sync.Once
	writing    int32
	reading    int32
	writeRace  int32
	readRace   int32
	writeCount int32
}

func newStrictConn() *strictConn {
	return &strictConn{in: make(chan []byte, 64), out: make(chan []byte, 4096)}
}

func (c *strictConn) ReadMessage() (int, []byte, error) {
	if !atomic.CompareAndSwapInt32(&c.reading, 0, 1) {
		atomic.StoreInt32(&c.readRace, 1)
	}
	defer atomic.StoreInt32(&c.reading, 0)
	b, ok := <-c.in
	if !ok {
		return 0, nil, io.EOF
	}
	return 1, b, nil
}

func (c *strictConn) WriteMessage(_ int, data []byte) error {
	if !atomic.CompareAndSwapInt32(&c.writing, 0, 1) {
		atomic.StoreInt32(&c.writeRace, 1)
	}
	atomic.AddInt32(&c.writeCount, 1)
	time.Sleep(200 * time.Microsecond) // widen the window
	defer atomic.StoreInt32(&c.writing, 0)
	select {
	case c.out <- append([]byte(nil), data...):
	default:
	}
	return nil
}

func (c *strictConn) Close() error {
	c.closeOnce.Do(func() { close(c.in) })
	return nil
}

// H15: exec output, metrics broadcasts and control frames may not write
// concurrently; the hub must serialize writes per connection.
func TestHubSerializesConcurrentWrites(t *testing.T) {
	exec := newFakeExec("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"cccccccccccccccccccccccccccccccc")
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}, running: map[string]bool{"aaa": true}}
	hub := allowAllPerms(NewHub(goodAuth, resolver,
		func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
			return exec, nil
		}, nil))
	hub.SetMetricsBroadcaster(hub)

	conn := newStrictConn()
	done := make(chan struct{})
	go func() { _ = hub.Serve(context.Background(), conn, "tok"); close(done) }()
	defer func() { conn.Close(); <-done }()

	conn.in <- []byte(`{"ch":"metrics","scope":"node","id":"1"}`)
	conn.in <- []byte(`{"ch":"term","node":"n","container":"aaa","cols":80,"rows":24}`)
	time.Sleep(20 * time.Millisecond)

	// Broadcast from many goroutines while exec output is being pumped.
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hub.Broadcast(1, "node", "1", map[string]any{"cpu": 1.0})
			hub.BroadcastImage("nginx:1.25", map[string]any{"stage": "Pulling"})
		}()
	}
	wg.Wait()
	time.Sleep(100 * time.Millisecond)

	if atomic.LoadInt32(&conn.writeRace) == 1 {
		t.Fatal("concurrent WebSocket write detected (H15: gorilla panics on this)")
	}
	if atomic.LoadInt32(&conn.readRace) == 1 {
		t.Fatal("concurrent WebSocket read detected (H15)")
	}
	if atomic.LoadInt32(&conn.writeCount) == 0 {
		t.Fatal("no frames written")
	}
}
