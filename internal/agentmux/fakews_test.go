package agentmux

import (
	"errors"
	"net"
	"sync"
	"time"
)

// memConn is an in-memory Conn pair (simulates a websocket pair in tests).
type memConn struct {
	peerInbox  chan []byte
	peerClosed chan struct{}
	inbox      chan []byte
	closeOnce  sync.Once
	closed     chan struct{}
}

func pipeConnPair() (*memConn, *memConn) {
	a := &memConn{inbox: make(chan []byte, 256), closed: make(chan struct{})}
	b := &memConn{inbox: make(chan []byte, 256), closed: make(chan struct{})}
	a.peerInbox, a.peerClosed = b.inbox, b.closed
	b.peerInbox, b.peerClosed = a.inbox, a.closed
	return a, b
}

func (m *memConn) WriteMessage(messageType int, data []byte) error {
	payload := append([]byte(nil), data...)
	select {
	case <-m.peerClosed:
		return errors.New("peer closed")
	default:
	}
	select {
	case m.peerInbox <- payload:
		return nil
	case <-m.peerClosed:
		return errors.New("peer closed")
	}
}

func (m *memConn) ReadMessage() (messageType int, data []byte, err error) {
	select {
	case d := <-m.inbox:
		return binaryMessage, d, nil
	case <-m.closed:
		return 0, nil, errors.New("connection closed")
	}
}

func (m *memConn) SetReadDeadline(t time.Time) error { return nil }

func (m *memConn) SetPongHandler(h func(string) error) {}

func (m *memConn) Close() error {
	m.closeOnce.Do(func() { close(m.closed) })
	return nil
}

// unixEchoListener starts an echo server on a temp unix socket and returns
// the socket path; the returned func stops the listener.
func unixEchoListener(dir string) (string, func()) {
	path := dir + "/test.sock"
	ln, err := net.Listen("unix", path)
	if err != nil {
		panic(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				buf := make([]byte, 4096)
				for {
					n, rerr := c.Read(buf)
					if n > 0 {
						if _, werr := c.Write(buf[:n]); werr != nil {
							break
						}
					}
					if rerr != nil {
						break
					}
				}
				_ = c.Close()
			}(c)
		}
	}()
	return path, func() { _ = ln.Close() }
}
