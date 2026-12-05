package wire

import (
	"bytes"
	"crypto/rand"
	"io"
	mrand "math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"
)

// ring is a board's UART receive buffer: 128 bytes, dropping on overflow,
// read slowly.
type ring struct {
	mu      sync.Mutex
	buf     []byte
	dropped int
}

func (r *ring) fill(src io.Reader) {
	b := make([]byte, 1)
	for {
		if _, err := src.Read(b); err != nil {
			return
		}
		r.mu.Lock()
		if len(r.buf) < 128 {
			r.buf = append(r.buf, b[0])
		} else {
			r.dropped++
		}
		r.mu.Unlock()
	}
}

func (r *ring) Buffered() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.buf)
}

func (r *ring) ReadByte() (byte, error) {
	time.Sleep(5 * time.Microsecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) == 0 {
		return 0, io.EOF
	}
	c := r.buf[0]
	r.buf = r.buf[1:]
	return c, nil
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type duplex struct {
	io.Reader
	io.Writer
}

// A client on the board side of a serial line reaches a server through a
// relay. Console text passes through, and the ACK window keeps a slow
// 128 byte receive buffer from ever overflowing.
func TestIntegrationSerialRelay(t *testing.T) {
	toBoard, fromRelay := io.Pipe()
	toRelay, fromBoard := io.Pipe()
	rb := &ring{}
	go rb.fill(toBoard)

	e := &echo{}
	srv, err := NewServer(testKey, e.handle, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	console := &lockedBuffer{}
	relay := NewRelay(duplex{toRelay, fromRelay}, console)
	frames := make(chan []byte, 64)
	go func() {
		_ = relay.Run(func(b []byte) { frames <- append([]byte{}, b...) })
	}()
	go func() {
		for f := range frames {
			for _, out := range srv.Handle(f) {
				if err := relay.Send(out); err != nil {
					t.Error(err)
				}
			}
		}
	}()

	board := &SerialConn{R: rb, W: fromBoard, Idle: time.Millisecond}
	c, err := NewClient(testKey, board, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c.Part = 512
	_, _ = fromBoard.Write([]byte("boot ok\r\n"))
	for _, body := range []string{"", "x", strings.Repeat("b", 3000)} {
		st, resp, err := c.Request("POST", "llm", body)
		if err != nil || st != 200 || resp != "POST llm "+body {
			t.Fatalf("got %d %.40q %v", st, resp, err)
		}
		_, _ = fromBoard.Write([]byte("> done\r\n"))
	}
	time.Sleep(10 * time.Millisecond)
	if rb.dropped != 0 {
		t.Errorf("receive buffer dropped %d bytes", rb.dropped)
	}
	if e.calls != 3 {
		t.Errorf("handler ran %d times", e.calls)
	}
	if got := console.String(); got != "boot ok\r\n> done\r\n> done\r\n> done\r\n" {
		t.Errorf("console %q", got)
	}
}

// Console text and broken frame headers before a frame never hide it, and
// the board side never crashes on them.
func TestIntegrationSerialNoiseBeforeFrame(t *testing.T) {
	rng := mrand.New(mrand.NewPCG(3, 4))
	noises := [][]byte{nil, []byte("abc"), []byte("boot\r\n"), []byte("\x01Dzz"), []byte("\x01Dg"), []byte("\x01Q"), []byte("D00")}
	for i := 0; i < 200; i++ {
		noise := make([]byte, rng.IntN(60))
		for j := range noise {
			if noise[j] = byte(rng.IntN(256)); noise[j] == SOH {
				noise[j] = '.'
			}
		}
		noises = append(noises, noise)
	}
	for i, noise := range noises {
		payload := bytes.Repeat([]byte{byte('a' + i%26)}, rng.IntN(300))
		in := append(append([]byte{}, noise...), frameHeader(len(payload))...)
		r := &sliceReader{b: append(in, payload...)}
		s := &SerialConn{R: r, W: io.Discard}
		buf := make([]byte, 512)
		n, err := s.Recv(buf, 0)
		if err != nil || !bytes.Equal(buf[:n], payload) {
			t.Fatalf("noise %q: got %d bytes %v, want the %d byte payload", noise, n, err, len(payload))
		}
	}
}

type sliceReader struct{ b []byte }

func (s *sliceReader) Buffered() int { return len(s.b) }
func (s *sliceReader) done() bool    { return len(s.b) == 0 }
func (s *sliceReader) ReadByte() (byte, error) {
	if len(s.b) == 0 {
		return 0, io.EOF
	}
	c := s.b[0]
	s.b = s.b[1:]
	return c, nil
}

// The board side reads a length in upper case hex, and refuses a frame that
// does not fit its buffer instead of overrunning it.
func TestIntegrationSerialFrameLength(t *testing.T) {
	payload := bytes.Repeat([]byte{'p'}, 0xAF)
	s := &SerialConn{R: &sliceReader{b: append([]byte("\x01D00AF"), payload...)}, W: io.Discard}
	buf := make([]byte, 512)
	if n, err := s.Recv(buf, 0); err != nil || !bytes.Equal(buf[:n], payload) {
		t.Fatalf("upper case length: %d bytes %v", n, err)
	}
	s = &SerialConn{R: &sliceReader{b: append(frameHeader(300), bytes.Repeat([]byte{'q'}, 300)...)}, W: io.Discard}
	if n, err := s.Recv(make([]byte, 100), 0); err == nil {
		t.Fatalf("frame of 300 bytes accepted into a buffer of 100: %d", n)
	}
}
