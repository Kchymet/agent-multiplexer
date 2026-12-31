package harnessproto

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// countingReader reports how many bytes the Conn pulled from the peer, so a
// test can prove the reader stopped early instead of buffering the whole line.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

type rwc struct {
	io.Reader
	io.Writer
}

func (rwc) Close() error { return nil }

// endless yields newline-free bytes forever: the GSR-027 attack shape.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestReadRejectsNewlineFreeStreamAtLimit(t *testing.T) {
	src := &countingReader{r: endless{}}
	c := NewConn(rwc{Reader: src, Writer: io.Discard})
	c.SetReadLimit(HandshakeFrameBytes)
	_, err := c.ReadHarness()
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("ReadHarness err = %v, want ErrFrameTooLarge", err)
	}
	var fe *FrameTooLargeError
	if !errors.As(err, &fe) || fe.Limit != HandshakeFrameBytes {
		t.Fatalf("err = %#v, want FrameTooLargeError{Limit: %d}", err, HandshakeFrameBytes)
	}
	// The reader stops within one buffer of the limit, not at EOF (never).
	if src.n > 2*HandshakeFrameBytes {
		t.Fatalf("read %d bytes from peer, want at most %d", src.n, 2*HandshakeFrameBytes)
	}
}

func TestDefaultIsUnboundedAsBefore(t *testing.T) {
	// Staged hardening: NewConn keeps the historical behavior, so a frame larger
	// than MaxFrameBytes still decodes until a caller opts in.
	payload := bytes.Repeat([]byte{9}, MaxFrameBytes) // base64 makes the line ~1.33x
	var b bytes.Buffer
	if err := NewConn(rwc{Reader: strings.NewReader(""), Writer: &b}).WriteMux(MuxMsg{Type: MInput, PaneID: "p", Data: payload}); err != nil {
		t.Fatal(err)
	}
	if b.Len() <= MaxFrameBytes {
		t.Fatalf("test frame is %d bytes, want > %d", b.Len(), MaxFrameBytes)
	}
	c := NewConn(rwc{Reader: &b, Writer: io.Discard})
	if got := c.ReadLimit(); got != 0 {
		t.Fatalf("default ReadLimit = %d, want 0 (unbounded)", got)
	}
	m, err := c.ReadMux()
	if err != nil || !bytes.Equal(m.Data, payload) {
		t.Fatalf("default read: %d data bytes, %v", len(m.Data), err)
	}
}

func TestClientSideLimitBoundsMuxReads(t *testing.T) {
	// GSR-049: the provider (client) side reads MuxMsg; with MaxFrameBytes set
	// a newline-free broker stream fails instead of growing memory.
	c := NewConn(rwc{Reader: endless{}, Writer: io.Discard})
	c.SetReadLimit(MaxFrameBytes)
	if _, err := c.ReadMux(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("ReadMux err = %v, want ErrFrameTooLarge", err)
	}
}

func TestReadAcceptsFrameAtLimitAndRejectsOneByteOver(t *testing.T) {
	encode := func(n int) []byte {
		var b bytes.Buffer
		if err := NewConn(rwc{Reader: strings.NewReader(""), Writer: &b}).WriteMux(MuxMsg{Type: MInput, PaneID: "p", Data: bytes.Repeat([]byte{7}, n)}); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	// A multi-buffer frame (larger than the 64 KiB bufio buffer) round-trips.
	frame := encode(200 << 10)
	limit := len(frame)

	c := NewConn(rwc{Reader: bytes.NewReader(frame), Writer: io.Discard})
	c.SetReadLimit(limit)
	m, err := c.ReadMux()
	if err != nil {
		t.Fatalf("frame of exactly limit bytes: %v", err)
	}
	if len(m.Data) != 200<<10 || m.PaneID != "p" {
		t.Fatalf("decoded %d data bytes for pane %q", len(m.Data), m.PaneID)
	}

	c = NewConn(rwc{Reader: bytes.NewReader(frame), Writer: io.Discard})
	c.SetReadLimit(limit - 1)
	if _, err := c.ReadMux(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("frame one byte over limit: err = %v, want ErrFrameTooLarge", err)
	}
}

func TestReadLimitCanBeRaisedAfterHandshake(t *testing.T) {
	var b bytes.Buffer
	w := NewConn(rwc{Reader: strings.NewReader(""), Writer: &b})
	if err := w.WriteHarness(HarnessMsg{Type: HRegister, Versions: []int{Version2}, Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteHarness(HarnessMsg{Type: HOutput, PaneID: "p", Data: bytes.Repeat([]byte{1}, 2*HandshakeFrameBytes)}); err != nil {
		t.Fatal(err)
	}

	c := NewConn(rwc{Reader: &b, Writer: io.Discard})
	c.SetReadLimit(HandshakeFrameBytes)
	if m, err := c.ReadHarness(); err != nil || m.Type != HRegister {
		t.Fatalf("handshake frame: %+v, %v", m, err)
	}
	c.SetReadLimit(MaxFrameBytes)
	if got := c.ReadLimit(); got != MaxFrameBytes {
		t.Fatalf("ReadLimit = %d, want %d", got, MaxFrameBytes)
	}
	if m, err := c.ReadHarness(); err != nil || len(m.Data) != 2*HandshakeFrameBytes {
		t.Fatalf("post-handshake frame: %d bytes, %v", len(m.Data), err)
	}
}

func TestReadSeesEOFAndTruncatedLine(t *testing.T) {
	c := NewConn(rwc{Reader: strings.NewReader(`{"type":"hello"`), Writer: io.Discard})
	if _, err := c.ReadHarness(); !errors.Is(err, io.EOF) {
		t.Fatalf("truncated line err = %v, want io.EOF", err)
	}
}

func TestHandshakeDeadlineUnblocksSilentPeer(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := NewConn(a)
	if err := c.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.ReadHarness(); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("err = %v, want os.ErrDeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read did not return after the handshake deadline")
	}
	if err := c.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("clear read deadline: %v", err)
	}
	if err := c.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("clear write deadline: %v", err)
	}
}

func TestDeadlineUnsupportedStream(t *testing.T) {
	c := NewConn(rwc{Reader: strings.NewReader(""), Writer: io.Discard})
	for name, err := range map[string]error{
		"SetDeadline":      c.SetDeadline(time.Now()),
		"SetReadDeadline":  c.SetReadDeadline(time.Now()),
		"SetWriteDeadline": c.SetWriteDeadline(time.Now()),
	} {
		if !errors.Is(err, ErrDeadlineUnsupported) {
			t.Errorf("%s err = %v, want ErrDeadlineUnsupported", name, err)
		}
	}
}
