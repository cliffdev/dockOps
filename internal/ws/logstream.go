package ws

import (
	"bytes"
	"encoding/binary"
)

// Docker's container log API returns a multiplexed stream whenever the
// container has no TTY: every payload chunk is prefixed with an 8-byte header
// ([stream 1B][0 0 0][payload length 4B big endian]). The stream is a socket,
// so a read can contain several frames, half a frame, or half a line.
//
// logDemuxer normalises that into whole log lines. It also copes with TTY
// containers (raw text, no framing) by sniffing the first bytes.
type logDemuxer struct {
	mode demuxMode
	buf  []byte // bytes of an incomplete frame (multiplexed mode)
	line []byte // partial line held back until it is complete
}

type demuxMode uint8

const (
	modeUndecided demuxMode = iota
	modeRaw
	modeMultiplexed
)

const (
	stdcopyHeaderLen = 8
	// maxLogFrameSize guards against a corrupt header turning into a huge
	// allocation; Docker never emits a single log chunk this large.
	maxLogFrameSize = 32 << 20
)

// Feed consumes a chunk read from the container log stream and returns the
// log lines that became complete with this chunk.
func (d *logDemuxer) Feed(chunk []byte) [][]byte {
	if len(chunk) == 0 {
		return nil
	}
	if d.mode == modeUndecided {
		d.buf = append(d.buf, chunk...)
		if !d.detect() {
			return nil // need more bytes before the framing is known
		}
		chunk = d.buf
		d.buf = nil
	}
	if d.mode == modeRaw {
		return d.appendLines(chunk)
	}

	d.buf = append(d.buf, chunk...)
	var out [][]byte
	for len(d.buf) >= stdcopyHeaderLen {
		if !validStdCopyHeader(d.buf) {
			// Malformed stream: stop guessing and pass the remainder through
			// verbatim rather than dropping the user's log output.
			d.mode = modeRaw
			rest := d.buf
			d.buf = nil
			return append(out, d.appendLines(rest)...)
		}
		size := int(binary.BigEndian.Uint32(d.buf[4:8]))
		if len(d.buf) < stdcopyHeaderLen+size {
			break // wait for the rest of the payload
		}
		payload := d.buf[stdcopyHeaderLen : stdcopyHeaderLen+size]
		out = append(out, d.appendLines(payload)...)
		d.buf = d.buf[stdcopyHeaderLen+size:]
	}
	return out
}

// Flush returns whatever is still buffered when the stream ends (truncated
// frame or a final line without a trailing newline).
func (d *logDemuxer) Flush() [][]byte {
	var out [][]byte
	if len(d.buf) > 0 {
		pending := d.buf
		d.buf = nil
		if d.mode == modeMultiplexed && len(pending) > stdcopyHeaderLen {
			pending = pending[stdcopyHeaderLen:]
		} else if d.mode == modeMultiplexed {
			pending = nil
		}
		out = append(out, d.appendLines(pending)...)
	}
	if len(d.line) > 0 {
		out = appendLineIfNotEmpty(out, d.line)
		d.line = d.line[:0]
	}
	return out
}

// detect decides once whether the stream is multiplexed or raw text.
func (d *logDemuxer) detect() bool {
	if len(d.buf) < stdcopyHeaderLen {
		// A first byte outside {0,1,2} can never start a stdcopy header.
		if len(d.buf) > 0 && d.buf[0] > 2 {
			d.mode = modeRaw
			return true
		}
		return false
	}
	if validStdCopyHeader(d.buf) {
		d.mode = modeMultiplexed
	} else {
		d.mode = modeRaw
	}
	return true
}

func validStdCopyHeader(b []byte) bool {
	if len(b) < stdcopyHeaderLen {
		return false
	}
	if b[0] > 2 { // 0=stdin, 1=stdout, 2=stderr
		return false
	}
	if b[1] != 0 || b[2] != 0 || b[3] != 0 {
		return false
	}
	return binary.BigEndian.Uint32(b[4:8]) <= maxLogFrameSize
}

// appendLines splits p into complete lines, keeping any trailing partial line
// for the next call.
func (d *logDemuxer) appendLines(p []byte) [][]byte {
	var out [][]byte
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			d.line = append(d.line, p...)
			break
		}
		d.line = append(d.line, p[:i]...)
		out = appendLineIfNotEmpty(out, d.line)
		d.line = d.line[:0]
		p = p[i+1:]
	}
	return out
}

// appendLineIfNotEmpty appends a copy of line (minus a trailing CR) unless it
// is blank. The copy matters: d.line is reused for the next chunk.
func appendLineIfNotEmpty(out [][]byte, line []byte) [][]byte {
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		return out
	}
	cp := make([]byte, len(line))
	copy(cp, line)
	return append(out, cp)
}
