package agentmux

import (
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// Client is the agent side of the mux: it accepts platform-opened streams
// and bridges each one to a local unix socket (typically docker.sock).
type Client struct {
	sockPath string
	conn     Conn

	writeMu sync.Mutex
	buf     []byte

	connsMu sync.Mutex
	conns   map[uint32]net.Conn // stream id → local socket (nil until dialled)

	closeOnce sync.Once
	closed    chan struct{}
}

// NewClient wraps the agent's websocket connection. Serve must be called to
// start dispatching platform streams.
func NewClient(sockPath string, conn Conn) *Client {
	return &Client{
		sockPath: sockPath,
		conn:     conn,
		conns:    make(map[uint32]net.Conn),
		closed:   make(chan struct{}),
	}
}

// Serve runs the dispatch loop until the connection dies. Each accepted SYN
// dials the local socket and spawns two copy goroutines.
func (c *Client) Serve() error {
	for {
		mt, frame, err := c.conn.ReadMessage()
		if err != nil {
			c.Close()
			return err
		}
		if mt != binaryMessage {
			continue
		}
		p, err := Decode(frame)
		if err != nil {
			c.Close()
			return err
		}
		switch p.Op {
		case OpSyn:
			c.accept(p.StreamID)
		case OpData:
			c.feed(p.StreamID, p.Payload)
		case OpEOF:
			c.closeWrite(p.StreamID)
		case OpRst:
			c.teardown(p.StreamID)
		default:
			c.Close()
			return errors.New("agentmux: unknown op from platform")
		}
	}
}

// Close drops the connection and every bridged socket.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
		c.connsMu.Lock()
		for id, n := range c.conns {
			if n != nil {
				_ = n.Close()
			}
			delete(c.conns, id)
		}
		c.connsMu.Unlock()
	})
}

func (c *Client) accept(id uint32) {
	local, err := net.DialTimeout("unix", c.sockPath, 10*time.Second)
	if err != nil {
		_ = c.writePacket(id, OpRst, []byte(err.Error()))
		return
	}
	c.connsMu.Lock()
	c.conns[id] = local
	c.connsMu.Unlock()
	if err := c.writePacket(id, OpSyn, nil); err != nil {
		_ = local.Close()
		c.connsMu.Lock()
		delete(c.conns, id)
		c.connsMu.Unlock()
		return
	}
	// local → platform
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, rerr := local.Read(buf)
			if n > 0 {
				if werr := c.writePacket(id, OpData, buf[:n]); werr != nil {
					_ = local.Close()
					return
				}
			}
			if rerr != nil {
				if rerr != io.EOF {
					_ = c.writePacket(id, OpRst, []byte(rerr.Error()))
				} else {
					_ = c.writePacket(id, OpEOF, nil)
				}
				_ = local.Close()
				return
			}
		}
	}()
}

// feed writes platform DATA into the bridged socket.
func (c *Client) feed(id uint32, payload []byte) {
	c.connsMu.Lock()
	n := c.conns[id]
	c.connsMu.Unlock()
	if n == nil {
		// DATA before SYN-ack cannot happen (platform waits for the ack);
		// a stream we already forgot is torn down for good measure.
		_ = c.writePacket(id, OpRst, []byte("unknown stream"))
		return
	}
	if _, err := n.Write(payload); err != nil {
		_ = c.writePacket(id, OpRst, []byte(err.Error()))
		_ = n.Close()
		c.connsMu.Lock()
		delete(c.conns, id)
		c.connsMu.Unlock()
	}
}

// closeWrite half-closes the bridged socket (platform finished its body).
func (c *Client) closeWrite(id uint32) {
	c.connsMu.Lock()
	n := c.conns[id]
	c.connsMu.Unlock()
	if n == nil {
		return
	}
	if cw, ok := n.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// teardown drops the bridged socket for a stream (platform RST).
func (c *Client) teardown(id uint32) {
	c.connsMu.Lock()
	n := c.conns[id]
	delete(c.conns, id)
	c.connsMu.Unlock()
	if n != nil {
		_ = n.Close()
	}
}

func (c *Client) writePacket(id uint32, op Op, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.buf = Encode(c.buf[:0], id, op, payload)
	return c.conn.WriteMessage(binaryMessage, c.buf)
}
