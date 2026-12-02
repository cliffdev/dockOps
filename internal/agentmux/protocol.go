// Package agentmux multiplexes point-to-point byte streams over a single
// websocket connection. The platform opens streams; the agent-side peer
// bridges each stream to a local unix socket (usually /var/run/docker.sock).
//
// Wire format (one binary websocket frame per packet):
//
//	[4B stream id, big-endian uint32][1B op][4B payload length, big-endian uint32][payload]
//
// Operations:
//
//	0x01 SYN  — open a stream (platform→agent) / confirm it (agent→platform)
//	            after the local dial succeeded.
//	0x02 DATA — stream payload (may be empty; empty DATA carries no meaning).
//	0x03 EOF  — sender finished writing (half-close); the receiver keeps reading.
//	0x04 RST  — abort the stream; optional payload is a diagnostic message.
//
// The peer that receives SYN for an unknown stream id must answer SYN
// (accepted) or RST (refused) before any DATA flows. Keepalive uses the
// websocket protocol-level ping/pong handled outside this codec.
package agentmux

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Op is a mux packet operation.
type Op byte

// Packet operations.
const (
	OpSyn  Op = 0x01
	OpData Op = 0x02
	OpEOF  Op = 0x03
	OpRst  Op = 0x04
)

// headerLen is the fixed packet header size: stream id + op + payload length.
const headerLen = 9

// MaxPayload bounds one packet payload. It also doubles as the websocket
// read limit set by both endpoints.
const MaxPayload = 1 << 20 // 1 MiB, aligned with the platform's WS frame cap.

// ErrShortPacket reports a truncated header or an oversized payload.
var ErrShortPacket = errors.New("agentmux: malformed packet")

// Packet is one decoded mux packet.
type Packet struct {
	StreamID uint32
	Op       Op
	Payload  []byte
}

// Encode writes a packet header followed by the payload into dst and returns
// the packet as a single slice (dst grows as needed).
func Encode(dst []byte, id uint32, op Op, payload []byte) []byte {
	total := headerLen + len(payload)
	if cap(dst) < total {
		dst = make([]byte, total)
	}
	dst = dst[:total]
	binary.BigEndian.PutUint32(dst[0:4], id)
	dst[4] = byte(op)
	binary.BigEndian.PutUint32(dst[5:9], uint32(len(payload)))
	copy(dst[headerLen:], payload)
	return dst
}

// Decode splits a websocket frame body into a packet. It validates the
// header and payload length; a frame claiming more than MaxPayload is
// rejected instead of being trusted.
func Decode(frame []byte) (Packet, error) {
	if len(frame) < headerLen {
		return Packet{}, ErrShortPacket
	}
	n := binary.BigEndian.Uint32(frame[5:9])
	if n > MaxPayload || int(n) != len(frame)-headerLen {
		return Packet{}, fmt.Errorf("%w: payload %d, frame body %d", ErrShortPacket, n, len(frame)-headerLen)
	}
	return Packet{
		StreamID: binary.BigEndian.Uint32(frame[0:4]),
		Op:       Op(frame[4]),
		Payload:  frame[headerLen:],
	}, nil
}
