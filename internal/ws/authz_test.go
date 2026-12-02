package ws

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/rbac"
)

// roleAuth returns an AuthFunc that authenticates as the given RBAC role.
func roleAuth(role string) AuthFunc {
	return func(token string) (int64, string, error) { return 1, role, nil }
}

// matrixChecker uses the production seed matrix.
func matrixChecker() PermChecker {
	m := rbac.NewRolePermMatrix()
	m.SeedDefaultMatrix()
	return m.Has
}

// readTextFrame reads frames until a JSON object arrives or the deadline hits.
func readTextFrame(t *testing.T, c *pipeConn, within time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(within)
	_ = c.r.SetReadDeadline(deadline)
	for time.Now().Before(deadline) {
		_, data, err := c.ReadMessage()
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		var m map[string]any
		if json.Unmarshal(data, &m) == nil {
			return m
		}
	}
	t.Fatal("no text frame received")
	return nil
}

func assertForbidden(t *testing.T, frame map[string]any) {
	t.Helper()
	if frame["ch"] != "err" {
		t.Fatalf("frame = %v, want err", frame)
	}
	msg, _ := frame["msg"].(string)
	if !strings.Contains(msg, "forbidden") {
		t.Fatalf("err msg = %q, want forbidden", msg)
	}
}

// waitFor polls cond until it holds or the deadline expires.
func waitFor(t *testing.T, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// C7: each channel maps to exactly one permission point.
func TestChannelPermissionMapping(t *testing.T) {
	cases := []struct {
		name  string
		frame OpenFrame
		want  string
	}{
		{"container terminal", OpenFrame{Ch: "term", Container: "abc"}, "containers:term"},
		{"node shell", OpenFrame{Ch: "term"}, "nodes:term"},
		{"logs", OpenFrame{Ch: "logs"}, "containers:view"},
		{"metrics", OpenFrame{Ch: "metrics"}, "monitor:view"},
		{"images", OpenFrame{Ch: "images"}, "images:pull"},
		{"ping", OpenFrame{Ch: "ping"}, ""},
	}
	for _, c := range cases {
		if got := channelPermission(&c.frame); got != c.want {
			t.Errorf("%s: permission = %q, want %q", c.name, got, c.want)
		}
	}
}

// C7: a read-only guest must not open a container terminal even though the
// container exists and is running.
func TestReadonlyTermDenied(t *testing.T) {
	var execCalled atomic.Bool
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}, running: map[string]bool{"aaa": true}}
	hub := NewHub(roleAuth("只读访客"), resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		execCalled.Store(true)
		return newFakeExec("hi"), nil
	}, nil)
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"n","container":"aaa","cols":80,"rows":24}`))
	assertForbidden(t, readTextFrame(t, c2, 2*time.Second))
	if execCalled.Load() {
		t.Fatal("denied terminal must not open a docker exec session")
	}
}

func TestAdminTermAllowed(t *testing.T) {
	var execCalled atomic.Bool
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}, running: map[string]bool{"aaa": true}}
	hub := NewHub(roleAuth("系统管理员"), resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		execCalled.Store(true)
		return newFakeExec("hello"), nil
	}, nil)
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"n","container":"aaa","cols":80,"rows":24}`))
	waitFor(t, 2*time.Second, func() bool { return execCalled.Load() })
	if !execCalled.Load() {
		t.Fatal("admin terminal should open a docker exec session")
	}
}

// C7: node-level shell is gone with the SSH transport; a role without
// nodes:term is still denied before any container check.
func TestDevNodeShellDenied(t *testing.T) {
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}}
	hub := NewHub(roleAuth("开发工程师"), resolver, nil, nil)
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"n","cols":80,"rows":24}`))
	assertForbidden(t, readTextFrame(t, c2, 2*time.Second))
}

// The node-level SSH shell was removed with the SSH transport: a caller with
// nodes:term but no container target gets an explicit error, not a shell.
func TestNodeShellNoLongerAvailable(t *testing.T) {
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}}
	hub := NewHub(roleAuth("运维工程师"), resolver, nil, nil)
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"n","cols":80,"rows":24}`))
	frame := readTextFrame(t, c2, 2*time.Second)
	msg, _ := frame["msg"].(string)
	if !strings.Contains(msg, "node shell removed") {
		t.Fatalf("expected node-shell removal error, got %v", frame)
	}
}

// C7: logs require containers:view — a role with no permissions is denied.
func TestLogsRequiresContainersView(t *testing.T) {
	var logsCalled atomic.Bool
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}}
	src := func(ctx context.Context, nodeID int64, container string, tail int) (chan []byte, error) {
		logsCalled.Store(true)
		ch := make(chan []byte)
		close(ch)
		return ch, nil
	}
	hub := NewHub(roleAuth("无权限角色"), resolver, nil, src)
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"logs","node":"n","container":"aaa","tail":100}`))
	assertForbidden(t, readTextFrame(t, c2, 2*time.Second))
	if logsCalled.Load() {
		t.Fatal("denied role must not start a log stream")
	}
}

// Logs are a read: containers:view (held by 只读访客) is sufficient.
func TestReadonlyLogsAllowed(t *testing.T) {
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}}
	src := func(ctx context.Context, nodeID int64, container string, tail int) (chan []byte, error) {
		ch := make(chan []byte, 1)
		ch <- []byte("INFO hello")
		close(ch)
		return ch, nil
	}
	hub := NewHub(roleAuth("只读访客"), resolver, nil, src)
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"logs","node":"n","container":"aaa","tail":100}`))
	frame := readTextFrame(t, c2, 2*time.Second)
	if frame["msg"] != "hello" {
		t.Fatalf("log frame = %v, want hello (containers:view allows logs)", frame)
	}
}

func TestMetricsRequiresMonitorView(t *testing.T) {
	hub := NewHub(roleAuth("无权限角色"), &fakeResolver{nodeIDs: map[string]int64{"n": 1}}, nil, nil)
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"metrics","scope":"node","id":"1"}`))
	assertForbidden(t, readTextFrame(t, c2, 2*time.Second))

	hub.mu.Lock()
	subs := len(hub.metricsSubs)
	hub.mu.Unlock()
	if subs != 0 {
		t.Errorf("denied metrics subscription registered: %d", subs)
	}
}

func TestImagesRequiresImagesPull(t *testing.T) {
	hub := NewHub(roleAuth("只读访客"), nil, nil, nil) // 只读访客 has images:view, not images:pull
	hub.SetPermChecker(matrixChecker())

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"images","container":"nginx:1.25"}`))
	assertForbidden(t, readTextFrame(t, c2, 2*time.Second))

	hub.mu.Lock()
	subs := len(hub.imageSubs)
	hub.mu.Unlock()
	if subs != 0 {
		t.Errorf("denied image subscription registered: %d", subs)
	}
}

// Fail closed: forgetting to inject the checker must not grant every channel.
func TestChannelOpsFailClosedWithoutChecker(t *testing.T) {
	resolver := &fakeResolver{nodeIDs: map[string]int64{"n": 1}, running: map[string]bool{"aaa": true}}
	hub := NewHub(roleAuth("系统管理员"), resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		t.Error("exec must not open without a permission checker")
		return newFakeExec(), nil
	}, nil)

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"n","container":"aaa"}`))
	assertForbidden(t, readTextFrame(t, c2, 2*time.Second))
}

// H17: a dev-scoped role cannot open a terminal on a prod node.
func TestDevRoleCannotOpenProdTerminal(t *testing.T) {
	var execCalled atomic.Bool
	resolver := &fakeResolver{nodeIDs: map[string]int64{"prod": 1}, running: map[string]bool{"aaa": true}}
	hub := NewHub(roleAuth("开发工程师"), resolver, func(ctx context.Context, nodeID int64, c string, cols, rows int) (ExecSession, error) {
		execCalled.Store(true)
		return newFakeExec("hi"), nil
	}, nil)
	hub.SetPermChecker(matrixChecker())
	// prod node id 1 is outside the dev scope
	hub.SetEnvChecker(func(role string, nodeID int64) bool { return nodeID != 1 })

	c1, c2 := newPipeConn()
	t.Cleanup(func() { c2.Close() })
	go func() { _ = hub.Serve(context.Background(), c1, "tok") }()

	c2.WriteMessage(1, []byte(`{"ch":"term","node":"prod","container":"aaa","cols":80,"rows":24}`))
	frame := readTextFrame(t, c2, 2*time.Second)
	if frame["ch"] != "err" {
		t.Fatalf("frame = %v, want err", frame)
	}
	msg, _ := frame["msg"].(string)
	if !strings.Contains(msg, "env isolated") {
		t.Fatalf("msg = %q, want env isolated (H17)", msg)
	}
	if execCalled.Load() {
		t.Fatal("cross-env terminal must not open an exec session")
	}
}
