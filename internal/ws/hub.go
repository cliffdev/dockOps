package ws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/rbac"
)

// WSConn abstracts a websocket connection so the hub is unit-testable
// over in-memory pipes (production impl wraps gorilla/websocket).
type WSConn interface {
	ReadMessage() (int, []byte, error)
	WriteMessage(msgType int, data []byte) error
	Close() error
}

// readLimiter is implemented by gorilla-style connections (H15/M27).
type readLimiter interface {
	SetReadLimit(limit int64)
}

// maxWSReadBytes caps a single client frame (1 MiB).
const maxWSReadBytes = 1 << 20

// wsReadTimeout bounds how long a connection may stay silent (M27).
// The browser client sends {"ch":"ping"} every 30s, so 90s is a safe bound;
// half-open TCP connections are released instead of holding a goroutine.
const wsReadTimeout = 90 * time.Second

// readDeadlineSetter is implemented by gorilla-style connections (M27).
type readDeadlineSetter interface {
	SetReadDeadline(t time.Time) error
}

// hubConn serializes writes: gorilla/websocket permits only one concurrent
// writer, while the hub writes from the read loop, exec output pumps and
// broadcast goroutines (H15).
type hubConn struct {
	conn WSConn
	mu   sync.Mutex
}

func (c *hubConn) writeMessage(msgType int, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.WriteMessage(msgType, data)
}

// OpenFrame is the client's subscription frame (design §4).
type OpenFrame struct {
	Ch        string `json:"ch"`        // term | logs | ping
	Node      string `json:"node"`      // node name
	Container string `json:"container"` // container id
	Tail      int    `json:"tail,omitempty"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
	Scope     string `json:"scope,omitempty"` // metrics (P3)
	ID        string `json:"id,omitempty"`    // metrics scope id
	Interval  int    `json:"interval,omitempty"`
}

// PingFrame is the {"ch":"ping"} → {"ch":"pong"} heartbeat.
type PingFrame struct {
	Ch string `json:"ch"`
}

// LogFrame is one logs-channel message: {"t":"09:41:02","lv":"INFO","msg":"…"}.
type LogFrame struct {
	T   string `json:"t"`
	LV  string `json:"lv"` // INFO|WARN|ERROR|DEBUG
	Msg string `json:"msg"`
}

// ControlFrame is a server control frame: {"ev":"resize","cols":..,"rows":..}.
type ControlFrame struct {
	Ev   string `json:"ev"` // resize | exit
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
	Code int    `json:"code,omitempty"`
}

// ExecSession is a live docker exec attach (decoupled for tests).
type ExecSession interface {
	Read(buf []byte) (int, error) // read from exec stdout; n bytes, err signals exit
	Write(b []byte) error
	Resize(cols, rows int) error
	Close() error
}

// AuthFunc verifies the JWT carried in the ws ?token= query param.
type AuthFunc func(token string) (userID int64, role string, err error)

// PermChecker reports whether a role holds a permission point. The hub
// consults it before starting any channel session (C7). A nil checker
// denies every channel (fail closed).
type PermChecker func(role, perm string) bool

// EnvChecker reports whether a role may touch the given node's environment
// (H17). nil means unrestricted (production always injects it).
type EnvChecker func(role string, nodeID int64) bool

// Resolver maps node name → node id and validates container access.
type Resolver interface {
	NodeID(ctx context.Context, nodeName string) (int64, error)
	ContainerRunning(ctx context.Context, nodeID int64, container string) (bool, error)
}

// ExecFactory opens a tty exec session on a node container.
type ExecFactory func(ctx context.Context, nodeID int64, container string, cols, rows int) (ExecSession, error)

// LogsSource streams raw docker log bytes for a container.
type LogsSource func(ctx context.Context, nodeID int64, container string, tail int) (chan []byte, error)

// MetricsBroadcaster pushes live metric frames to subscribed WS clients.
type MetricsBroadcaster interface {
	Broadcast(nodeID int64, scope string, id string, data any)
}

// Hub is the WS server: dispatch on open frames, manage sessions.
type Hub struct {
	auth       AuthFunc
	ticketAuth AuthFunc // optional one-time ticket redemption (M27)
	resolver   Resolver
	exec       ExecFactory
	logsSrc    func(ctx context.Context, nodeID int64, container string, tail int) (chan []byte, error)
	metrics    MetricsBroadcaster
	perm       PermChecker
	env        EnvChecker
	mu         sync.Mutex
	sessions   map[*hubConn]*sessionCtx
	// metricsSubs tracks active metrics subscriptions per connection
	metricsSubs map[*hubConn][]*metricsSub
	// imageSubs tracks image-pull progress subscriptions: conn → ref
	imageSubs map[*hubConn]map[string]bool
}

type metricsSub struct {
	scope string // node | container
	id    string // node ID or container ID
}

type sessionCtx struct {
	cancel context.CancelFunc
	exec   ExecSession
}

// NewHub wires deps.
func NewHub(auth AuthFunc, resolver Resolver, exec ExecFactory, logs func(ctx context.Context, nodeID int64, container string, tail int) (chan []byte, error)) *Hub {
	return &Hub{
		auth:        auth,
		resolver:    resolver,
		exec:        exec,
		logsSrc:     logs,
		sessions:    map[*hubConn]*sessionCtx{},
		metricsSubs: map[*hubConn][]*metricsSub{},
		imageSubs:   map[*hubConn]map[string]bool{},
	}
}

// SetMetricsBroadcaster injects the broadcaster (monitor service) after creation.
func (h *Hub) SetMetricsBroadcaster(b MetricsBroadcaster) {
	h.metrics = b
}

// SetPermChecker injects the RBAC check used by every channel subscription.
func (h *Hub) SetPermChecker(p PermChecker) {
	h.perm = p
}

// SetEnvChecker injects the environment-isolation check for node channels.
func (h *Hub) SetEnvChecker(e EnvChecker) {
	h.env = e
}

// SetTicketAuth injects one-time ticket redemption (M27). When set, the
// credential is first tried as a ticket, then as a JWT (compatibility).
func (h *Hub) SetTicketAuth(f AuthFunc) {
	h.ticketAuth = f
}

// authenticate resolves the handshake credential: ticket first, then JWT.
func (h *Hub) authenticate(cred string) (int64, string, error) {
	if h.ticketAuth != nil {
		if uid, role, err := h.ticketAuth(cred); err == nil {
			return uid, role, nil
		}
	}
	return h.auth(cred)
}

func (h *Hub) envAllowed(role string, nodeID int64) bool {
	return h.env == nil || h.env(role, nodeID)
}

var (
	// ErrAuthFailed is returned when the ws token is invalid/expired.
	ErrAuthFailed = errors.New("ws auth failed")
	// ErrUnknownChannel is returned for unsupported ch values.
	ErrUnknownChannel = errors.New("unknown channel")
	// ErrContainerNotRunning is surfaced as a 422-ish warning frame.
	ErrContainerNotRunning = errors.New("container not running: start it first (422)")
	// ErrNodeUnknown when the node name cannot be resolved.
	ErrNodeUnknown = errors.New("node unknown")
)

// Serve runs the hub loop for one connection until it closes.
//
// One goroutine reads (this loop) and all writes go through hubConn's mutex.
// While a terminal session is active this loop forwards stdin/resize frames
// to the exec session instead of parsing new open frames (H15).
func (h *Hub) Serve(ctx context.Context, conn WSConn, credential string) error {
	userID, role, err := h.authenticate(credential)
	if err != nil {
		return ErrAuthFailed
	}
	_ = userID

	if rl, ok := conn.(readLimiter); ok {
		rl.SetReadLimit(maxWSReadBytes)
	}
	hc := &hubConn{conn: conn}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	h.mu.Lock()
	h.sessions[hc] = &sessionCtx{cancel: cancel}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		s := h.sessions[hc]
		delete(h.sessions, hc)
		delete(h.metricsSubs, hc)
		delete(h.imageSubs, hc)
		h.mu.Unlock()
		if s != nil && s.exec != nil {
			_ = s.exec.Close()
		}
		_ = conn.Close()
	}()

	for {
		// M27: 每轮读之前续期；客户端 30s 心跳一次，静默 90s 即判定半开连接。
		if dl, ok := conn.(readDeadlineSetter); ok {
			_ = dl.SetReadDeadline(time.Now().Add(wsReadTimeout))
		}
		mt, data, err := conn.ReadMessage()
		if err != nil {
			return err // disconnect — session released via defer
		}

		// Active terminal: this loop is the only reader, so stdin frames are
		// forwarded here (previously a second read pump raced with it).
		if exec := h.activeExec(hc); exec != nil {
			// 心跳帧不得作为 stdin 注入 shell：先识别 ping 并原地应答，
			// 其余（文本控制帧 / 二进制输入）才交给终端转发。
			if mt == 1 && isPingFrame(data) {
				h.writeJSON(hc, PingFrame{Ch: "pong"})
				continue
			}
			h.forwardTerminalInput(hc, exec, mt, data)
			continue
		}

		var f OpenFrame
		if err := json.Unmarshal(data, &f); err != nil {
			h.writeErr(hc, "bad frame")
			continue
		}
		switch f.Ch {
		case "ping":
			h.writeJSON(hc, PingFrame{Ch: "pong"})
		case "term":
			if !h.allowed(role, &f) {
				h.writeErr(hc, rbac.ErrForbidden.Error())
				continue
			}
			if err := h.startTerm(ctx, hc, role, &f); err != nil {
				h.writeErr(hc, err.Error())
			}
		case "logs":
			if !h.allowed(role, &f) {
				h.writeErr(hc, rbac.ErrForbidden.Error())
				continue
			}
			if err := h.serveLogs(ctx, hc, role, &f); err != nil {
				h.writeErr(hc, err.Error())
			}
		case "metrics":
			if !h.allowed(role, &f) {
				h.writeErr(hc, rbac.ErrForbidden.Error())
				continue
			}
			h.serveMetrics(hc, &f)
		case "images":
			if !h.allowed(role, &f) {
				h.writeErr(hc, rbac.ErrForbidden.Error())
				continue
			}
			h.serveImages(hc, &f)
		default:
			h.writeErr(hc, ErrUnknownChannel.Error())
		}
	}
}

// activeExec returns the live exec session for a connection, if any.
func (h *Hub) activeExec(c *hubConn) ExecSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[c]; s != nil {
		return s.exec
	}
	return nil
}

// isPingFrame reports whether a text frame is the client heartbeat
// {"ch":"ping"}（终端会话中也必须识别，避免注入 stdin）。
func isPingFrame(data []byte) bool {
	var f OpenFrame
	return json.Unmarshal(data, &f) == nil && f.Ch == "ping"
}

// setExec installs an exec session; false when one is already active.
func (h *Hub) setExec(c *hubConn, exec ExecSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[c]
	if s == nil {
		return false
	}
	if s.exec != nil {
		return false
	}
	s.exec = exec
	return true
}

// clearExec removes the exec session if it is still the current one.
func (h *Hub) clearExec(c *hubConn, exec ExecSession) {
	h.mu.Lock()
	if s := h.sessions[c]; s != nil && s.exec == exec {
		s.exec = nil
	}
	h.mu.Unlock()
}

// forwardTerminalInput writes stdin / resize control to the exec session.
func (h *Hub) forwardTerminalInput(c *hubConn, exec ExecSession, mt int, data []byte) {
	if mt == 1 {
		var cf ControlFrame
		if json.Unmarshal(data, &cf) == nil && cf.Ev == "resize" {
			_ = exec.Resize(cf.Cols, cf.Rows)
			return
		}
	}
	if err := exec.Write(data); err != nil {
		h.writeErr(c, err.Error())
	}
}

// startTerm resolves the target and installs a terminal session. Output is
// pumped by a dedicated goroutine; input is handled by Serve's read loop.
func (h *Hub) startTerm(ctx context.Context, c *hubConn, role string, f *OpenFrame) error {
	nodeID, err := h.resolveNode(ctx, f.Node)
	if err != nil {
		return err
	}
	if !h.envAllowed(role, nodeID) {
		return rbac.ErrEnvIsolated
	}
	// node-level terminal (SSH shell) was removed with the SSH transport;
	// only container terminals remain.
	if f.Container == "" {
		return errors.New("node shell removed: agent-only nodes expose container terminals")
	}
	running, err := h.resolver.ContainerRunning(ctx, nodeID, f.Container)
	if err != nil {
		return fmt.Errorf("check container: %w", err)
	}
	if !running {
		return ErrContainerNotRunning // hub writes a warning frame (422 semantics)
	}

	exec, err := h.exec(ctx, nodeID, f.Container, f.Cols, f.Rows)
	if err != nil {
		return fmt.Errorf("exec attach: %w", err)
	}
	if !h.setExec(c, exec) {
		_ = exec.Close()
		return errors.New("terminal already open on this connection")
	}
	go h.pumpExecOutput(c, exec)
	return nil
}

// pumpExecOutput streams exec stdout as binary frames until EOF, then emits
// the exit control frame and releases the session.
func (h *Hub) pumpExecOutput(c *hubConn, exec ExecSession) {
	buf := make([]byte, 4096)
	for {
		n, rerr := exec.Read(buf)
		if n > 0 {
			if err := c.writeMessage(2, buf[:n]); err != nil { // 2 = binary
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	h.clearExec(c, exec)
	h.writeJSON(c, ControlFrame{Ev: "exit"})
	_ = exec.Close()
}

func (h *Hub) serveLogs(ctx context.Context, c *hubConn, role string, f *OpenFrame) error {
	nodeID, err := h.resolveNode(ctx, f.Node)
	if err != nil {
		return err
	}
	if !h.envAllowed(role, nodeID) {
		return rbac.ErrEnvIsolated
	}
	ch, err := h.logsSrc(ctx, nodeID, f.Container, f.Tail)
	if err != nil {
		return fmt.Errorf("logs: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case raw, ok := <-ch:
			if !ok {
				return nil // log stream ended (follow=false or EOF)
			}
			frame := FrameFromLogLine(raw)
			h.writeJSON(c, frame)
		}
	}
}

// serveMetrics registers a metrics subscription. The monitor service
// calls Broadcast() to push frames to this connection.
func (h *Hub) serveMetrics(c *hubConn, f *OpenFrame) {
	if f.Scope != "node" && f.Scope != "container" {
		h.writeErr(c, "metrics scope must be node or container")
		return
	}
	if f.ID == "" {
		h.writeErr(c, "metrics id required")
		return
	}
	h.mu.Lock()
	h.metricsSubs[c] = append(h.metricsSubs[c], &metricsSub{scope: f.Scope, id: f.ID})
	h.mu.Unlock()
}

// Broadcast sends a metric frame to all subscribers matching nodeID+scope+id.
// Called by the monitor service every 15s.
func (h *Hub) Broadcast(nodeID int64, scope string, id string, data any) {
	if h.metrics == nil {
		return
	}
	h.mu.Lock()
	type subRef struct {
		conn  *hubConn
		scope string
		id    string
	}
	var matched []subRef
	for conn, subs := range h.metricsSubs {
		for _, sub := range subs {
			if sub.scope == scope && sub.id == id {
				matched = append(matched, subRef{conn: conn, scope: scope, id: id})
				break // one match per connection is enough
			}
		}
	}
	h.mu.Unlock()

	frame := map[string]any{
		"ch":    "metrics",
		"scope": scope,
		"id":    id,
		"data":  data,
	}
	b, _ := json.Marshal(frame)
	for _, m := range matched {
		if err := m.conn.writeMessage(1, b); err != nil {
			// dead connection — clean up
			h.mu.Lock()
			subs := h.metricsSubs[m.conn]
			for i, sub := range subs {
				if sub.scope == m.scope && sub.id == m.id {
					h.metricsSubs[m.conn] = append(subs[:i], subs[i+1:]...)
					break
				}
			}
			if len(h.metricsSubs[m.conn]) == 0 {
				delete(h.metricsSubs, m.conn)
			}
			h.mu.Unlock()
		}
	}
}

// serveImages subscribes this connection to pull-progress frames for ref.
func (h *Hub) serveImages(c *hubConn, f *OpenFrame) {
	ref := f.Container // reusing the field: image ref travels in "container"
	if ref == "" {
		h.writeErr(c, "image ref required")
		return
	}
	h.mu.Lock()
	if h.imageSubs[c] == nil {
		h.imageSubs[c] = map[string]bool{}
	}
	h.imageSubs[c][ref] = true
	h.mu.Unlock()
}

// BroadcastImage pushes a pull-progress frame to subscribers of ref.
// Called by the image service during ImagePull.
func (h *Hub) BroadcastImage(ref string, data any) {
	h.mu.Lock()
	var conns []*hubConn
	for conn, refs := range h.imageSubs {
		if refs[ref] {
			conns = append(conns, conn)
		}
	}
	h.mu.Unlock()

	frame := map[string]any{"ch": "images", "ref": ref, "data": data}
	b, _ := json.Marshal(frame)
	for _, conn := range conns {
		if err := conn.writeMessage(1, b); err != nil {
			h.mu.Lock()
			if refs := h.imageSubs[conn]; refs != nil {
				delete(refs, ref)
				if len(refs) == 0 {
					delete(h.imageSubs, conn)
				}
			}
			h.mu.Unlock()
		}
	}
}

// resolveNode maps node name → id via the resolver.
func (h *Hub) resolveNode(ctx context.Context, nodeName string) (int64, error) {
	if nodeName == "" {
		return 0, ErrNodeUnknown
	}
	id, err := h.resolver.NodeID(ctx, nodeName)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNodeUnknown, err)
	}
	return id, nil
}

// channelPermission maps a subscription frame to its required permission
// point (C7): container terminal needs containers:term, node shell needs
// nodes:term, logs are a read of containers:view, metrics monitor:view,
// image progress images:pull.
func channelPermission(f *OpenFrame) string {
	switch f.Ch {
	case "term":
		if f.Container == "" {
			return "nodes:term"
		}
		return "containers:term"
	case "logs":
		return "containers:view"
	case "metrics":
		return "monitor:view"
	case "images":
		return "images:pull"
	}
	return ""
}

// allowed reports whether role may open the frame's channel. Missing
// checker → deny (never fall open).
func (h *Hub) allowed(role string, f *OpenFrame) bool {
	perm := channelPermission(f)
	if perm == "" {
		return true
	}
	if h.perm == nil {
		return false
	}
	return h.perm(role, perm)
}

// FrameFromLogLine maps a raw docker log line to {"t","lv","msg"}.
// Level is derived from the line prefix (INFO/WARN/ERROR/FATAL or ANSI codes).
func FrameFromLogLine(line []byte) LogFrame {
	s := string(line)
	lv := "INFO"
	msg := s
	for _, kw := range []string{"ERROR", "FATAL", "WARN", "INFO"} {
		if i := strings.Index(s, kw+" "); i >= 0 {
			lv = kw
			if kw == "FATAL" {
				lv = "ERROR"
			}
			msg = s[i+len(kw)+1:]
			break
		}
	}
	t := time.Now().Format("15:04:05")
	return LogFrame{T: t, LV: lv, Msg: msg}
}

func (h *Hub) writeJSON(c *hubConn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeMessage(1, b) // 1 = text
}

func (h *Hub) writeErr(c *hubConn, msg string) {
	h.writeJSON(c, map[string]any{"ch": "err", "msg": msg})
}

// pipeConn is an in-memory WSConn pair for tests.
type pipeConn struct {
	mu     sync.Mutex
	r, w   net.Conn
	closed bool
}

func newPipeConn() (*pipeConn, *pipeConn) {
	a, b := net.Pipe()
	// Each endpoint plays both duplex roles: Read(a) completes on Write(b)
	// and vice versa. Hand one full endpoint to each side.
	return &pipeConn{r: a, w: a}, &pipeConn{r: b, w: b}
}

func (p *pipeConn) ReadMessage() (int, []byte, error) {
	buf := make([]byte, 8192)
	n, err := p.r.Read(buf)
	if err != nil {
		return 0, nil, err
	}
	return 1, buf[:n], nil
}

func (p *pipeConn) WriteMessage(msgType int, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("closed")
	}
	_, err := p.w.Write(data)
	return err
}

func (p *pipeConn) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		p.w.Close()
		p.r.Close()
	}
	return nil
}

// ReadMessageWithTimeout reads one message or returns an error after d.
// Test helper: net.Pipe is synchronous, so reads need a deadline guard.
func (p *pipeConn) ReadMessageWithTimeout(d time.Duration) (int, []byte, error) {
	type readResult struct {
		mt   int
		data []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		mt, data, err := p.ReadMessage()
		ch <- readResult{mt: mt, data: data, err: err}
	}()
	select {
	case r := <-ch:
		return r.mt, r.data, r.err
	case <-time.After(d):
		return 0, nil, errors.New("read timeout")
	}
}
