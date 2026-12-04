package ws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// ─── fakes ───

type fakeResolver struct {
	nodeIDs map[string]int64
	running map[string]bool
	nodeErr error
}

func (r *fakeResolver) NodeID(ctx context.Context, name string) (int64, error) {
	if r.nodeErr != nil {
		return 0, r.nodeErr
	}
	id, ok := r.nodeIDs[name]
	if !ok {
		return 0, errors.New("no such node")
	}
	return id, nil
}

func (r *fakeResolver) ContainerRunning(ctx context.Context, nodeID int64, container string) (bool, error) {
	return r.running[container], nil
}

type fakeExec struct {
	mu      sync.Mutex
	out     chan []byte
	written [][]byte
	resizes [][2]int
	closed  bool
	open    bool
}

func newFakeExec(out ...string) *fakeExec {
	e := &fakeExec{out: make(chan []byte, 16), open: true}
	for _, o := range out {
		e.out <- []byte(o)
	}
	return e
}

func (e *fakeExec) Read(buf []byte) (int, error) {
	select {
	case b, ok := <-e.out:
		if !ok {
			return 0, io.EOF
		}
		n := copy(buf, b)
		return n, nil
	case <-time.After(50 * time.Millisecond):
		return 0, nil // no data yet
	}
}

func (e *fakeExec) Write(b []byte) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.written = append(e.written, b)
	return nil
}

func (e *fakeExec) Resize(cols, rows int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.resizes = append(e.resizes, [2]int{cols, rows})
	return nil
}

func (e *fakeExec) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	e.open = false
	return nil
}

var goodAuth = func(token string) (int64, string, error) { return 1, "admin", nil }

// allowAllPerms injects a permissive checker for tests that only exercise
// channel mechanics; authorization is covered by authz_test.go against the
// real RBAC matrix.
func allowAllPerms(h *Hub) *Hub {
	h.SetPermChecker(func(role, perm string) bool { return true })
	return h
}

type fakeLogsSource struct {
	lines []string
	err   error
}

func (l *fakeLogsSource) src(ctx context.Context, nodeID int64, container string, tail int) (chan []byte, error) {
	if l.err != nil {
		return nil, l.err
	}
	ch := make(chan []byte, 16)
	for _, line := range l.lines {
		ch <- []byte(line)
	}
	close(ch)
	return ch, nil
}

// ─── tests ───

func TestPingPong(t *testing.T) {
	c1, c2 := newPipeConn()
	hub := allowAllPerms(NewHub(goodAuth, nil, nil, nil))

	go hub.Serve(context.Background(), c1, "tok")

	c2.WriteMessage(1, []byte(`{"ch":"ping"}`))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mt, data, err := c2.ReadMessage()
		if err == nil && mt == 1 {
			var p PingFrame
			if json.Unmarshal(data, &p) == nil && p.Ch == "pong" {
				return // pass
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("ping should be answered with pong")
}

func TestUnknownChannel(t *testing.T) {
	c1, c2 := newPipeConn()
	hub := allowAllPerms(NewHub(goodAuth, nil, nil, nil))

	go hub.Serve(context.Background(), c1, "tok")

	c2.WriteMessage(1, []byte(`{"ch":"metrics"}`))

	var got map[string]string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mt, data, err := c2.ReadMessage()
		if err == nil && mt == 1 {
			json.Unmarshal(data, &got)
			if got["ch"] == "err" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("unknown channel should produce err frame, got %v", got)
}

func TestAuthFailure(t *testing.T) {
	c1, _ := newPipeConn()
	hub := NewHub(func(string) (int64, string, error) { return 0, "", errors.New("bad") }, nil, nil, nil)

	err := hub.Serve(context.Background(), c1, "tok")
	if !errors.Is(err, ErrAuthFailed) {
		t.Errorf("auth failure should be ErrAuthFailed, got %v", err)
	}
}

func TestTermDisconnectReleasesExec(t *testing.T) {
	exec := newFakeExec("hello-stdout")
	resolver := &fakeResolver{nodeIDs: map[string]int64{"prod-node-01": 1}, running: map[string]bool{"aaa": true}}
	hub := allowAllPerms(NewHub(goodAuth, resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		return exec, nil
	}, nil))

	c1, c2 := newPipeConn()
	done := make(chan struct{})
	go func() { _ = hub.Serve(context.Background(), c1, "tok"); close(done) }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"prod-node-01","container":"aaa","cols":120,"rows":32}`))

	// consume the binary "hello-stdout" frame (deadline-enforced reads)
	deadline := time.Now().Add(2 * time.Second)
	sawStdout := false
	for time.Now().Before(deadline) && !sawStdout {
		_ = c2.r.SetReadDeadline(deadline)
		_, data, err := c2.ReadMessage()
		if err != nil {
			t.Fatalf("read stdout frame: %v", err)
		}
		if string(data) == "hello-stdout" {
			sawStdout = true
		}
	}
	if !sawStdout {
		t.Fatal("exec stdout should be pumped as binary frames")
	}

	// disconnect → session released
	c2.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("hub Serve should return after disconnect")
	}
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if !exec.closed {
		t.Error("exec session must be closed after ws disconnect")
	}
}

func TestTermForwardsInputAndResize(t *testing.T) {
	exec := newFakeExec()
	resolver := &fakeResolver{nodeIDs: map[string]int64{"prod-node-01": 1}, running: map[string]bool{"aaa": true}}
	hub := allowAllPerms(NewHub(goodAuth, resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		return exec, nil
	}, nil))

	c1, c2 := newPipeConn()
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"prod-node-01","container":"aaa","cols":120,"rows":32}`))
	time.Sleep(50 * time.Millisecond) // let session establish

	c2.WriteMessage(2, []byte("echo hi\n")) // binary stdin
	c2.WriteMessage(1, []byte(`{"ev":"resize","cols":100,"rows":30}`))
	time.Sleep(100 * time.Millisecond)

	exec.mu.Lock()
	defer exec.mu.Unlock()
	if len(exec.written) != 1 || string(exec.written[0]) != "echo hi\n" {
		t.Errorf("input not forwarded: %q", exec.written)
	}
	if len(exec.resizes) != 1 || exec.resizes[0] != [2]int{100, 30} {
		t.Errorf("resize not forwarded: %v", exec.resizes)
	}
}

// 终端会话期间客户端心跳 {"ch":"ping"} 必须原地应答，不得作为 stdin 注入
// shell（此前每 25s 出现一次 ping 字符串污染终端输入）。
func TestTermPingNotInjectedIntoStdin(t *testing.T) {
	exec := newFakeExec()
	resolver := &fakeResolver{nodeIDs: map[string]int64{"prod-node-01": 1}, running: map[string]bool{"aaa": true}}
	hub := allowAllPerms(NewHub(goodAuth, resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		return exec, nil
	}, nil))

	c1, c2 := newPipeConn()
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"prod-node-01","container":"aaa","cols":120,"rows":32}`))
	time.Sleep(50 * time.Millisecond) // let session establish

	c2.WriteMessage(1, []byte(`{"ch":"ping"}`))
	time.Sleep(100 * time.Millisecond)

	// ping 必须得到 pong 应答
	sawPong := false
	deadline := time.Now().Add(2 * time.Second)
	_ = c2.r.SetReadDeadline(deadline)
	for time.Now().Before(deadline) && !sawPong {
		mt, data, err := c2.ReadMessage()
		if err != nil {
			break
		}
		if mt == 1 {
			var p PingFrame
			if json.Unmarshal(data, &p) == nil && p.Ch == "pong" {
				sawPong = true
			}
		}
	}
	if !sawPong {
		t.Error("ping during active terminal should still be answered with pong")
	}

	// 且不得写入 exec stdin
	exec.mu.Lock()
	defer exec.mu.Unlock()
	if len(exec.written) != 0 {
		t.Errorf("ping frame must not be injected into terminal stdin: %q", exec.written)
	}
}

func TestTermContainerNotRunningWarns(t *testing.T) {
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}, running: map[string]bool{"aaa": false}}
	hub := allowAllPerms(NewHub(goodAuth, resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		t.Error("exec must not open when container is not running")
		return nil, nil
	}, nil))

	c1, c2 := newPipeConn()
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"n","container":"aaa","cols":120,"rows":32}`))

	var got map[string]string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, data, err := c2.ReadMessage()
		if err == nil {
			json.Unmarshal(data, &got)
			if strings.Contains(got["msg"], "not running") {
				return // pass (422 warning semantics)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("non-running container should produce 422 warning frame, got %v", got)
}

func TestLogsFrames(t *testing.T) {
	src := &fakeLogsSource{lines: []string{
		"INFO server started",
		"ERROR failed to bind :8080",
		"WARN disk almost full",
	}}
	hub := allowAllPerms(NewHub(goodAuth, &fakeResolver{nodeIDs: map[string]int64{"n": 1}, running: map[string]bool{"aaa": true}}, nil, src.src))

	c1, c2 := newPipeConn()
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"logs","node":"n","container":"aaa","tail":100}`))

	var frames []LogFrame
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(frames) < 3 {
		mt, data, err := c2.ReadMessage()
		if err != nil || mt != 1 {
			continue
		}
		var lf LogFrame
		if json.Unmarshal(data, &lf) == nil {
			frames = append(frames, lf)
		}
	}
	if len(frames) != 3 {
		t.Fatalf("log frames = %d, want 3: %+v", len(frames), frames)
	}
	if frames[0].LV != "INFO" || !strings.Contains(frames[0].Msg, "server started") {
		t.Errorf("frame0 = %+v", frames[0])
	}
	if frames[1].LV != "ERROR" {
		t.Errorf("frame1 level = %q, want ERROR (level-colored UX)", frames[1].LV)
	}
	if frames[2].LV != "WARN" {
		t.Errorf("frame2 level = %q, want WARN", frames[2].LV)
	}
}

func TestFrameFromLogLine(t *testing.T) {
	if f := FrameFromLogLine([]byte("INFO started")); f.LV != "INFO" || f.Msg != "started" {
		t.Errorf("INFO line = %+v", f)
	}
	if f := FrameFromLogLine([]byte("2026/11/30 09:41 ERROR boom")); f.LV != "ERROR" || f.Msg != "boom" {
		t.Errorf("timestamped ERROR = %+v", f)
	}
}

// C3: first ch:"images" subscription must not panic on a nil map, and the
// broadcast must reach the subscriber.
func TestImageSubscribeInitializesMap(t *testing.T) {
	hub := allowAllPerms(NewHub(goodAuth, nil, nil, nil))

	c1, c2 := newPipeConn()
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"images","container":"nginx:1.25"}`))
	time.Sleep(50 * time.Millisecond) // let the subscription register

	go hub.BroadcastImage("nginx:1.25", map[string]any{"stage": "Pulling"})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, data, err := c2.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var got map[string]any
		if json.Unmarshal(data, &got) == nil && got["ch"] == "images" && got["ref"] == "nginx:1.25" {
			return
		}
	}
	t.Fatal("subscribed connection should receive the image progress frame")
}

// C3: disconnect must release the image subscription (no leaked conn refs).
func TestImageSubsCleanedOnDisconnect(t *testing.T) {
	hub := allowAllPerms(NewHub(goodAuth, nil, nil, nil))

	c1, c2 := newPipeConn()
	done := make(chan struct{})
	go func() { _ = hub.Serve(context.Background(), c1, "tok"); close(done) }()

	c2.WriteMessage(1, []byte(`{"ch":"images","container":"redis:7"}`))
	time.Sleep(50 * time.Millisecond)

	hub.mu.Lock()
	subs := len(hub.imageSubs)
	hub.mu.Unlock()
	if subs != 1 {
		t.Fatalf("image subscriptions = %d, want 1", subs)
	}

	c2.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Serve should return after disconnect")
	}

	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.imageSubs) != 0 {
		t.Errorf("imageSubs must be cleaned on disconnect, %d entries remain", len(hub.imageSubs))
	}
}

func TestResolveNodeEmpty(t *testing.T) {
	hub := NewHub(goodAuth, &fakeResolver{nodeIDs: map[string]int64{}}, nil, nil)
	if _, err := hub.resolveNode(context.Background(), ""); !errors.Is(err, ErrNodeUnknown) {
		t.Errorf("empty node name should be ErrNodeUnknown, got %v", err)
	}
	if _, err := hub.resolveNode(context.Background(), "ghost"); !errors.Is(err, ErrNodeUnknown) {
		t.Errorf("unknown node should wrap ErrNodeUnknown, got %v", err)
	}
}

// P0-4: a metrics broadcast must only reach subscribers whose subscription
// id matches (the agent ingestion endpoint passes the node id as string).
func TestBroadcastMatchesSubscriberID(t *testing.T) {
	hub := allowAllPerms(NewHub(goodAuth, &fakeResolver{nodeIDs: map[string]int64{"prod-node-01": 7}}, nil, nil))
	hub.SetMetricsBroadcaster(hub) // production wiring: hub broadcasts to itself

	c1, c2 := newPipeConn()
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	// subscribe with node id "7" (what openMetricsSession sends)
	c2.WriteMessage(1, []byte(`{"ch":"metrics","scope":"node","id":"7"}`))
	time.Sleep(50 * time.Millisecond)

	// broadcast must carry the same id — empty id (old bug) never matches.
	// net.Pipe is synchronous: broadcast from its own goroutine, read here.
	go hub.Broadcast(7, "node", "7", map[string]any{"cpu": 42.0})

	var got map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, data, err := c2.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if json.Unmarshal(data, &got) == nil {
			break
		}
	}
	if got["id"] != "7" {
		t.Fatalf("subscriber should receive frame for id 7, got %v", got)
	}
	if got["data"] == nil {
		t.Error("data payload missing")
	}

	// a broadcast whose id does not match the subscription must NOT be
	// delivered (guards the P0-4 regression: scope/id must both match).
	go hub.Broadcast(7, "node", "999", map[string]any{"cpu": 1})
	time.Sleep(200 * time.Millisecond)
	if _, _, err := c2.ReadMessageWithTimeout(100 * time.Millisecond); err == nil {
		t.Error("broadcast with non-matching id must not reach the subscriber")
	}
}
