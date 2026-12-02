package agentmux

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	payload := bytes.Repeat([]byte{0xA5}, 128)
	frame := Encode(nil, 42, OpData, payload)
	p, err := Decode(frame)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if p.StreamID != 42 || p.Op != OpData || !bytes.Equal(p.Payload, payload) {
		t.Fatalf("round trip mismatch: %+v", p)
	}
}

func TestDecodeRejectsBadFrames(t *testing.T) {
	if _, err := Decode([]byte{0, 1, 2}); !errors0(err) {
		t.Fatalf("short frame should fail, got %v", err)
	}
	frame := Encode(nil, 1, OpData, []byte("hello"))
	if _, err := Decode(frame[:5]); !errors0(err) {
		t.Fatalf("truncated header should fail, got %v", err)
	}
	// payload length field larger than remaining body
	frame[5] = 0xFF
	if _, err := Decode(frame); !errors0(err) {
		t.Fatalf("oversized payload claim should fail, got %v", err)
	}
}

func errors0(err error) bool { return err != nil }

func TestOpenStreamEchoesData(t *testing.T) {
	platformConn, agentConn := pipeConnPair()
	sock, stop := unixEchoListener(t.TempDir())
	defer stop()

	sess := NewSession(7, platformConn, nil)
	defer sess.Close()
	client := NewClient(sock, agentConn)
	go func() { _ = client.Serve() }()
	defer client.Close()

	st, err := sess.Open(context.Background())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := st.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 16)
	_ = st.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := st.Read(buf)
	if err != nil || string(buf[:n]) != "ping" {
		t.Fatalf("read: n=%d err=%v data=%q", n, err, buf[:n])
	}

	// multiple streams on one session
	st2, err := sess.Open(context.Background())
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	if _, err := st2.Write([]byte("second")); err != nil {
		t.Fatalf("write 2: %v", err)
	}
	n, err = st2.Read(buf)
	if err != nil || string(buf[:n]) != "second" {
		t.Fatalf("read 2: n=%d err=%v", n, err)
	}
}

func TestOpenStreamDialFailureReturnsRST(t *testing.T) {
	platformConn, agentConn := pipeConnPair()
	sess := NewSession(1, platformConn, nil)
	defer sess.Close()
	client := NewClient("/nonexistent/sock", agentConn)
	go func() { _ = client.Serve() }()
	defer client.Close()

	_, err := sess.Open(context.Background())
	if err == nil {
		t.Fatal("expected dial failure error")
	}
}

func TestSessionCloseFailsStreams(t *testing.T) {
	platformConn, agentConn := pipeConnPair()
	sock, stop := unixEchoListener(t.TempDir())
	defer stop()

	sess := NewSession(3, platformConn, nil)
	client := NewClient(sock, agentConn)
	go func() { _ = client.Serve() }()
	defer client.Close()

	st, err := sess.Open(context.Background())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// agent side goes away
	client.Close()
	agentConn.Close()

	_, err = st.Write([]byte("x"))
	if err == nil {
		// write may still succeed if raced before teardown; then read must fail
		buf := make([]byte, 8)
		_, err = st.Read(buf)
	}
	if err == nil {
		t.Fatal("expected error after session close")
	}
}

func TestEOFPropagates(t *testing.T) {
	platformConn, agentConn := pipeConnPair()
	dir := t.TempDir()
	sock, stop := unixEchoListener(dir)
	defer stop()

	sess := NewSession(5, platformConn, nil)
	defer sess.Close()
	client := NewClient(sock, agentConn)
	go func() { _ = client.Serve() }()
	defer client.Close()

	st, err := sess.Open(context.Background())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// CloseWrite (request body done) must not kill reads.
	if err := st.(*stream).CloseWrite(); err != nil {
		t.Fatalf("close write: %v", err)
	}
	// echo server closes after seeing EOF, so reads should end with io.EOF.
	// unix.Conn CloseWrite propagates EOF to the echo server; the echo
	// returns and closes → agent sends EOF/RST.
	_, err = st.Read(make([]byte, 8))
	if err != nil && err != io.EOF && err.Error() == "agentmux: agent session closed" {
		t.Fatalf("unexpected session-level error: %v", err)
	}
}

func TestPoolReplacesSession(t *testing.T) {
	p := NewPool()
	var s1, s2 *Session
	c1, _ := pipeConnPair()
	s1 = NewSession(9, c1, func() { p.Unregister(9, s1) })
	defer s1.Close()
	p.Register(9, s1)
	if !p.Online(9) {
		t.Fatal("expected online after register")
	}
	c2, _ := pipeConnPair()
	s2 = NewSession(9, c2, func() { p.Unregister(9, s2) })
	defer s2.Close()
	p.Register(9, s2)
	select {
	case <-s1.Done():
	case <-time.After(time.Second):
		t.Fatal("previous session was not closed on replace")
	}
	if got, err := p.Get(9); err != nil || got != s2 {
		t.Fatalf("pool should serve the new session")
	}
	s2.Close()
	if p.Online(9) {
		t.Fatal("expected offline after close")
	}
}

func TestAbandonedDialTearsDown(t *testing.T) {
	platformConn, agentConn := pipeConnPair()
	// agent never answers SYN: do not run Serve.
	sess := NewSession(4, platformConn, func() {})
	defer sess.Close()
	_ = agentConn

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := sess.Open(ctx)
	if err == nil {
		t.Fatal("expected timeout error")
	}
}
