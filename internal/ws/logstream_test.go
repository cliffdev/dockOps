package ws

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

// stdcopyFrame builds one Docker multiplexed log frame:
// [stream 1B][0 0 0][payload length 4B big endian][payload].
func stdcopyFrame(stream byte, payload string) []byte {
	out := make([]byte, 8+len(payload))
	out[0] = stream
	binary.BigEndian.PutUint32(out[4:8], uint32(len(payload)))
	copy(out[8:], payload)
	return out
}

func collectLines(d *logDemuxer, chunks ...[]byte) []string {
	var lines []string
	for _, c := range chunks {
		for _, l := range d.Feed(c) {
			lines = append(lines, string(l))
		}
	}
	for _, l := range d.Flush() {
		lines = append(lines, string(l))
	}
	return lines
}

// A multiplexed stream carries multiple frames in one read. The old code
// only looked at the first byte of the buffer, skipped a fixed 8 bytes and
// split on the literal two-character sequence "\n", so every frame after the
// first leaked its 8-byte header into the UI as control characters.
func TestLogDemuxerMultipleFramesInOneRead(t *testing.T) {
	var stream []byte
	stream = append(stream, stdcopyFrame(1, "hello world\n")...)
	stream = append(stream, stdcopyFrame(2, "ERROR boom\n")...)
	stream = append(stream, stdcopyFrame(1, "bye\n")...)

	got := collectLines(&logDemuxer{}, stream)
	want := []string{"hello world", "ERROR boom", "bye"}
	if !equalStrings(got, want) {
		t.Fatalf("lines = %#v, want %#v", got, want)
	}
	for _, l := range got {
		if strings.ContainsRune(l, 0) {
			t.Fatalf("line %q contains NUL from a leaked header", l)
		}
	}
}

// Docker's stream is a socket: frames arrive split at arbitrary boundaries.
func TestLogDemuxerFramesSplitAcrossReads(t *testing.T) {
	raw := append(stdcopyFrame(1, "first line\nsecond "), stdcopyFrame(1, "line\n")...)

	d := &logDemuxer{}
	var got []string
	for i := 0; i < len(raw); i++ {
		for _, l := range d.Feed(raw[i : i+1]) {
			got = append(got, string(l))
		}
	}
	got = append(got, toStrings(d.Flush())...)

	want := []string{"first line", "second line"}
	if !equalStrings(got, want) {
		t.Fatalf("lines = %#v, want %#v", got, want)
	}
}

// Containers started with Tty=true produce a raw text stream with no
// stdcopy framing; the demuxer must not eat the first 8 bytes.
func TestLogDemuxerRawTTYStream(t *testing.T) {
	got := collectLines(&logDemuxer{}, []byte("plain log line\nsecond line\n"))
	want := []string{"plain log line", "second line"}
	if !equalStrings(got, want) {
		t.Fatalf("lines = %#v, want %#v", got, want)
	}
}

// A partial trailing line is held back until Flush (or the next chunk
// completes it), so the UI never renders half a line as a whole entry.
func TestLogDemuxerHoldsPartialLine(t *testing.T) {
	d := &logDemuxer{}
	if lines := d.Feed(stdcopyFrame(1, "complete\npartial")); len(lines) != 1 || string(lines[0]) != "complete" {
		t.Fatalf("first feed = %#v, want only \"complete\"", lines)
	}
	lines := d.Feed(stdcopyFrame(1, " tail\n"))
	if len(lines) != 1 || string(lines[0]) != "partial tail" {
		t.Fatalf("second feed = %#v, want [\"partial tail\"]", lines)
	}
	if rest := d.Flush(); len(rest) != 0 {
		t.Fatalf("flush should be empty, got %#v", rest)
	}
}

// Log lines may end with CRLF (Windows images) and empty lines must not
// produce empty frames.
func TestLogDemuxerCRLFAndBlankLines(t *testing.T) {
	got := collectLines(&logDemuxer{}, []byte("a\r\n\r\nb\n"))
	want := []string{"a", "b"}
	if !equalStrings(got, want) {
		t.Fatalf("lines = %#v, want %#v", got, want)
	}
}

// A single frame can exceed the 8 KiB read buffer; the payload must be
// reassembled from several reads before being emitted.
func TestLogDemuxerLargeFrameAcrossReads(t *testing.T) {
	big := strings.Repeat("x", 20000)
	stream := stdcopyFrame(1, big+"\n")

	d := &logDemuxer{}
	var got []string
	const chunk = 4096
	for i := 0; i < len(stream); i += chunk {
		end := i + chunk
		if end > len(stream) {
			end = len(stream)
		}
		for _, l := range d.Feed(stream[i:end]) {
			got = append(got, string(l))
		}
	}
	got = append(got, toStrings(d.Flush())...)

	if len(got) != 1 || got[0] != big {
		t.Fatalf("got %d lines (len=%d), want one line of len %d", len(got), len(strings.Join(got, "")), len(big))
	}
}

// A truncated frame (stream closed mid-payload) must not panic or hang;
// whatever payload arrived is still delivered on flush.
func TestLogDemuxerTruncatedFrame(t *testing.T) {
	frame := stdcopyFrame(1, "truncated payload")
	d := &logDemuxer{}
	got := collectLines(d, frame[:12])

	if len(got) != 1 || !bytes.Contains([]byte(got[0]), []byte("trun")) {
		t.Fatalf("flush of truncated frame = %#v, want the partial payload", got)
	}
}

func toStrings(raw [][]byte) []string {
	out := make([]string, len(raw))
	for i, b := range raw {
		out[i] = string(b)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
