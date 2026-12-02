package agentmux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Conn abstracts the websocket primitives the mux needs (production impl:
// gorilla/websocket; tests: in-memory pipe).
type Conn interface {
	WriteMessage(messageType int, data []byte) error
	ReadMessage() (messageType int, data []byte, err error)
	SetReadDeadline(t time.Time) error
	SetPongHandler(h func(appData string) error)
	Close() error
}

// messageType mirrors websocket.BinaryMessage without importing gorilla here.
const binaryMessage = 2

// dialAckTimeout bounds the wait for the agent's SYN confirmation.
const dialAckTimeout = 10 * time.Second

// ErrSessionClosed is returned once the underlying connection is gone.
var ErrSessionClosed = errors.New("agentmux: agent session closed")

// ErrNodeNotConnected is returned by Pool when the agent has no live session.
var ErrNodeNotConnected = errors.New("agentmux: agent not connected")

// Pool tracks one live mux session per node.
type Pool struct {
	mu       sync.Mutex
	sessions map[int64]*Session
}

// NewPool creates an empty pool.
func NewPool() *Pool { return &Pool{sessions: make(map[int64]*Session)} }

// Register installs a session for nodeID, closing any previous one.
func (p *Pool) Register(nodeID int64, s *Session) {
	p.mu.Lock()
	prev := p.sessions[nodeID]
	p.sessions[nodeID] = s
	p.mu.Unlock()
	if prev != nil && prev != s {
		prev.Close()
	}
}

// Unregister removes nodeID's session only if it is still s (a reconnect may
// have replaced it between the close and this call).
func (p *Pool) Unregister(nodeID int64, s *Session) {
	p.mu.Lock()
	if p.sessions[nodeID] == s {
		delete(p.sessions, nodeID)
	}
	p.mu.Unlock()
}

// Get returns the live session for nodeID, or ErrNodeNotConnected.
func (p *Pool) Get(nodeID int64) (*Session, error) {
	p.mu.Lock()
	s := p.sessions[nodeID]
	p.mu.Unlock()
	if s == nil {
		return nil, ErrNodeNotConnected
	}
	return s, nil
}

// Online reports whether nodeID has a live agent session.
func (p *Pool) Online(nodeID int64) bool {
	p.mu.Lock()
	s := p.sessions[nodeID]
	p.mu.Unlock()
	return s != nil
}

// Session is the platform side of one agent connection. Streams are opened
// only by the platform; the agent accepts them and bridges to a local socket.
type Session struct {
	nodeID int64
	conn   Conn
	onDrop func()

	writeMu sync.Mutex
	buf     []byte

	streamsMu sync.Mutex
	streams   map[uint32]*stream
	nextID    uint32

	done      chan struct{}
	closeOnce sync.Once
}

// NewSession wraps a websocket connection as one node's mux session. onDrop
// runs once when the connection dies (pool unregister hook); it may be nil.
// The caller is responsible for keepalive (ping/pong) on conn.
func NewSession(nodeID int64, conn Conn, onDrop func()) *Session {
	s := &Session{
		nodeID:  nodeID,
		conn:    conn,
		onDrop:  onDrop,
		streams: make(map[uint32]*stream),
		nextID:  0,
		done:    make(chan struct{}),
	}
	go s.readLoop()
	return s
}

// Open dials a new stream to the agent's local socket. SYN is answered by
// the agent's SYN (dial succeeded) or RST with a diagnostic payload.
func (s *Session) Open(ctx context.Context) (net.Conn, error) {
	select {
	case <-s.done:
		return nil, ErrSessionClosed
	default:
	}
	id := s.allocID()
	st := s.addStream(id)
	if err := s.writePacket(id, OpSyn, nil); err != nil {
		s.removeStream(id)
		return nil, fmt.Errorf("agentmux: send SYN: %w", err)
	}
	timer := time.NewTimer(dialAckTimeout)
	defer timer.Stop()
	select {
	case err := <-st.dialErr:
		return nil, err
	case <-st.ack:
		return st, nil
	case <-timer.C:
		s.abandon(id, "dial ack timeout")
		return nil, errors.New("agentmux: agent dial ack timeout")
	case <-ctx.Done():
		s.abandon(id, "caller cancelled")
		return nil, ctx.Err()
	}
}

// Close tears the session down and fails every open stream.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
		s.streamsMu.Lock()
		streams := make([]*stream, 0, len(s.streams))
		for _, st := range s.streams {
			streams = append(streams, st)
		}
		s.streams = make(map[uint32]*stream)
		s.streamsMu.Unlock()
		for _, st := range streams {
			st.fail(ErrSessionClosed)
		}
		_ = s.conn.Close()
		if s.onDrop != nil {
			s.onDrop()
		}
	})
}

// Done reports session shutdown.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) allocID() uint32 {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	// 0 is reserved; wrap-around skips exhausted ids still present in the map.
	for {
		s.nextID++
		if s.nextID == 0 {
			s.nextID++
		}
		if _, taken := s.streams[s.nextID]; !taken {
			return s.nextID
		}
	}
}

func (s *Session) addStream(id uint32) *stream {
	st := newStream(id, s)
	s.streamsMu.Lock()
	s.streams[id] = st
	s.streamsMu.Unlock()
	return st
}

func (s *Session) removeStream(id uint32) {
	s.streamsMu.Lock()
	delete(s.streams, id)
	s.streamsMu.Unlock()
}

func (s *Session) abandon(id uint32, reason string) {
	s.removeStream(id)
	_ = s.writePacket(id, OpRst, []byte(reason))
}

func (s *Session) writePacket(id uint32, op Op, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.buf = Encode(s.buf[:0], id, op, payload)
	return s.conn.WriteMessage(binaryMessage, s.buf)
}

// readLoop dispatches inbound packets until the connection dies.
func (s *Session) readLoop() {
	for {
		mt, frame, err := s.conn.ReadMessage()
		if err != nil {
			s.Close()
			return
		}
		if mt != binaryMessage {
			continue // control/text noise is not part of the protocol
		}
		p, err := Decode(frame)
		if err != nil {
			s.Close() // a malformed peer is not recoverable
			return
		}
		switch p.Op {
		case OpSyn: // agent's dial-ack
			s.streamsMu.Lock()
			st := s.streams[p.StreamID]
			s.streamsMu.Unlock()
			if st != nil {
				st.ackDial()
			}
		case OpData:
			s.streamsMu.Lock()
			st := s.streams[p.StreamID]
			s.streamsMu.Unlock()
			if st != nil {
				st.deliver(p.Payload)
			}
		case OpEOF:
			s.streamsMu.Lock()
			st := s.streams[p.StreamID]
			s.streamsMu.Unlock()
			if st != nil {
				st.eof()
			}
		case OpRst:
			msg := string(p.Payload)
			s.streamsMu.Lock()
			st := s.streams[p.StreamID]
			delete(s.streams, p.StreamID)
			s.streamsMu.Unlock()
			if st != nil {
				if msg == "" {
					st.fail(errors.New("agentmux: stream reset by agent"))
				} else {
					st.fail(errors.New(msg))
				}
			}
		default:
			s.Close() // unknown op: protocol version mismatch
			return
		}
	}
}

// stream is the platform end of one multiplexed stream (net.Conn).
// Deadline setters are accepted but advisory: HTTP deadlines here are
// enforced via request contexts, not socket deadlines.
type stream struct {
	id   uint32
	sess *Session

	// inbox carries inbound DATA payloads; a nil entry means EOF, and the
	// channel close signals RST/session end.
	inbox     chan []byte
	readBuf   []byte
	readErr   error
	ack       chan struct{}
	dialErr   chan error
	ackOnce   sync.Once
	failOnce  sync.Once
	closeOnce sync.Once
}

func newStream(id uint32, sess *Session) *stream {
	return &stream{
		id:      id,
		sess:    sess,
		inbox:   make(chan []byte, 32),
		ack:     make(chan struct{}),
		dialErr: make(chan error, 1),
	}
}

func (st *stream) ackDial() { st.ackOnce.Do(func() { close(st.ack) }) }

func (st *stream) deliver(payload []byte) {
	select {
	case st.inbox <- payload:
	default:
		// Backpressure via blocking drop is not acceptable; slow readers
		// throttle the session read loop, so just enqueue — the channel cap
		// (32 × ≤1MiB) is generous and HTTP bodies here are small.
		st.inbox <- payload
	}
}

func (st *stream) eof() {
	select {
	case st.inbox <- nil:
	default:
		st.inbox <- nil
	}
}

func (st *stream) fail(err error) {
	st.failOnce.Do(func() {
		if err != nil {
			st.readErr = err
			// An abort before the SYN-ack also unblocks Session.Open.
			select {
			case st.dialErr <- err:
			default:
			}
		}
		close(st.inbox)
	})
}

func (st *stream) Read(buf []byte) (int, error) {
	for len(st.readBuf) == 0 {
		payload, ok := <-st.inbox
		if !ok {
			if st.readErr != nil {
				return 0, st.readErr
			}
			return 0, ErrSessionClosed
		}
		if payload == nil {
			if st.readErr != nil {
				return 0, st.readErr
			}
			return 0, io.EOF
		}
		st.readBuf = payload
	}
	n := copy(buf, st.readBuf)
	st.readBuf = st.readBuf[n:]
	return n, nil
}

func (st *stream) Write(b []byte) (int, error) {
	select {
	case <-st.sess.done:
		return 0, ErrSessionClosed
	default:
	}
	if err := st.sess.writePacket(st.id, OpData, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// CloseWrite signals EOF to the agent (HTTP request body fully sent).
func (st *stream) CloseWrite() error {
	select {
	case <-st.sess.done:
		return ErrSessionClosed
	default:
	}
	return st.sess.writePacket(st.id, OpEOF, nil)
}

func (st *stream) Close() error {
	st.closeOnce.Do(func() {
		st.sess.removeStream(st.id)
		_ = st.sess.writePacket(st.id, OpRst, nil)
		st.fail(errors.New("agentmux: stream closed"))
	})
	return nil
}

func (st *stream) LocalAddr() net.Addr                { return dummyAddr{} }
func (st *stream) RemoteAddr() net.Addr               { return dummyAddr{} }
func (st *stream) SetDeadline(t time.Time) error      { return nil }
func (st *stream) SetReadDeadline(t time.Time) error  { return nil }
func (st *stream) SetWriteDeadline(t time.Time) error { return nil }

type dummyAddr struct{}

func (dummyAddr) Network() string { return "agentmux" }
func (dummyAddr) String() string  { return "agentmux" }
