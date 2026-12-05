package wire

import (
	"bytes"
	"crypto/rand"
	mrand "math/rand/v2"
	"strings"
	"testing"
	"time"
)

var testKey = bytes.Repeat([]byte{7}, KeySize)

// loopConn hands client datagrams straight to a server and queues the
// replies. drop decides, per datagram in either direction, whether it is lost.
type loopConn struct {
	srv    *Server
	in     [][]byte
	n      int
	drop   func(n int) bool
	sent   [][]byte
	tamper func(b []byte)
}

func (c *loopConn) Send(b []byte) error {
	c.sent = append(c.sent, append([]byte{}, b...))
	c.n++
	if c.drop != nil && c.drop(c.n) {
		return nil
	}
	if c.tamper != nil {
		b = append([]byte{}, b...)
		c.tamper(b)
	}
	for _, r := range c.srv.Handle(b) {
		c.n++
		if c.drop != nil && c.drop(c.n) {
			continue
		}
		c.in = append(c.in, r)
	}
	return nil
}

func (c *loopConn) Recv(b []byte, _ time.Duration) (int, error) {
	if len(c.in) == 0 {
		return 0, nil
	}
	n := copy(b, c.in[0])
	c.in = c.in[1:]
	return n, nil
}

type echo struct{ calls int }

func (e *echo) handle(method, path, body string) (int, string) {
	e.calls++
	return 200, method + " " + path + " " + body
}

func pair(t *testing.T, h Handler) (*Client, *loopConn) {
	t.Helper()
	srv, err := NewServer(testKey, h, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	conn := &loopConn{srv: srv}
	c, err := NewClient(testKey, conn, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c.Timeout = time.Millisecond
	return c, conn
}

func TestIntegrationRoundTrip(t *testing.T) {
	e := &echo{}
	c, conn := pair(t, e.handle)
	for _, body := range []string{"", "hi", strings.Repeat("x", 10000)} {
		st, resp, err := c.Request("POST", "llm", body)
		if err != nil || st != 200 || resp != "POST llm "+body {
			t.Fatalf("got %d %.40q %v", st, resp, err)
		}
	}
	if e.calls != 3 {
		t.Fatalf("handler ran %d times", e.calls)
	}
	seen := map[string]bool{}
	for _, b := range conn.sent {
		n := string(b[3:headerSize])
		if seen[n] {
			t.Fatal("nonce reused")
		}
		seen[n] = true
	}
}

// Losing 30% of datagrams in both directions costs retries but never runs a
// request twice.
func TestIntegrationLoss(t *testing.T) {
	e := &echo{}
	c, conn := pair(t, e.handle)
	rng := mrand.New(mrand.NewPCG(1, 2))
	conn.drop = func(int) bool { return rng.IntN(10) < 3 }
	c.Retries = 20
	body := strings.Repeat("y", 5000)
	for i := 0; i < 5; i++ {
		st, resp, err := c.Request("GET", "tg/getUpdates", body)
		if err != nil || st != 200 || resp != "GET tg/getUpdates "+body {
			t.Fatalf("request %d: %d %.40q %v", i, st, resp, err)
		}
	}
	if e.calls != 5 {
		t.Fatalf("handler ran %d times, want 5", e.calls)
	}
}

func TestIntegrationSmallParts(t *testing.T) {
	e := &echo{}
	c, _ := pair(t, e.handle)
	c.Part = 48
	st, resp, err := c.Request("GET", "p", strings.Repeat("z", 3000))
	if err != nil || st != 200 || len(resp) != 3000+6 {
		t.Fatalf("got %d %d %v", st, len(resp), err)
	}
}

func TestIntegrationRejects(t *testing.T) {
	e := &echo{}
	c, conn := pair(t, e.handle)
	conn.tamper = func(b []byte) { b[len(b)-1] ^= 1 }
	c.Retries = 1
	if _, _, err := c.Request("GET", "x", ""); err != ErrTimeout {
		t.Fatalf("tampered datagram answered: %v", err)
	}

	other, err := NewClient(bytes.Repeat([]byte{8}, KeySize), conn, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	conn.tamper = nil
	other.Timeout, other.Retries = time.Millisecond, 1
	if _, _, err := other.Request("GET", "x", ""); err != ErrTimeout {
		t.Fatalf("wrong key answered: %v", err)
	}
	if e.calls != 0 {
		t.Fatalf("handler ran %d times", e.calls)
	}

	// A replayed older request is ignored, the latest one gets the cache.
	conn.sent = nil
	if _, _, err := c.Request("GET", "one", ""); err != nil {
		t.Fatal(err)
	}
	first := conn.sent[0]
	if _, _, err := c.Request("GET", "two", ""); err != nil {
		t.Fatal(err)
	}
	if out := conn.srv.Handle(first); out != nil {
		t.Fatal("replayed request answered")
	}
	if e.calls != 2 {
		t.Fatalf("handler ran %d times, want 2", e.calls)
	}
}

func TestIntegrationTooLarge(t *testing.T) {
	c, _ := pair(t, func(string, string, string) (int, string) {
		return 200, strings.Repeat("r", MaxParts*DefaultPart)
	})
	if _, _, err := c.Request("GET", "x", strings.Repeat("q", MaxMessage)); err == nil {
		t.Fatal("oversized request sent")
	}
	st, _, err := c.Request("GET", "x", "")
	if err != nil || st != 502 {
		t.Fatalf("oversized response: %d %v", st, err)
	}
}

// The fields of a request reach the handler unchanged, whatever their
// lengths, including empty ones and lengths that need a longer varint.
func TestIntegrationRequestFields(t *testing.T) {
	var got [3]string
	c, _ := pair(t, func(method, path, body string) (int, string) {
		got = [3]string{method, path, body}
		return 200, "ok"
	})
	for _, n := range []int{0, 1, 127, 128, 300, 16383, 16384} {
		want := [3]string{strings.Repeat("m", n%7), strings.Repeat("p", n), strings.Repeat("b", n)}
		if st, _, err := c.Request(want[0], want[1], want[2]); err != nil || st != 200 || got != want {
			t.Fatalf("length %d: status %d %v, handler got lengths %d %d %d", n, st, err, len(got[0]), len(got[1]), len(got[2]))
		}
	}
}

// A request that is authentic but whose fields are malformed is answered
// with 400 and never reaches the handler.
func TestIntegrationRequestMalformedFields(t *testing.T) {
	for _, payload := range [][]byte{
		{5, 'a'},
		Encode("a", "b"),
		Encode("a", "b", "c", "d"),
		{0x80},
		{},
	} {
		srv, err := NewServer(testKey, func(string, string, string) (int, string) {
			t.Error("handler reached")
			return 200, ""
		}, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := newSealer(testKey, rand.Reader)
		out := srv.Handle(s.seal(&part{kindRequest, 1, 0, 1, 64, payload}))
		if len(out) != 1 {
			t.Fatalf("%q: %d datagrams back", payload, len(out))
		}
		_, p, err := open(s.aead, out[0])
		if err != nil {
			t.Fatal(err)
		}
		if f, err := Decode(p.payload, 2); err != nil || f[0] != "400" {
			t.Errorf("%q: answered %q %v, want 400", payload, f, err)
		}
	}
}

// Truncated and bit flipped datagrams never crash the server and never
// reach the handler. The unharmed datagram does.
func TestIntegrationServerRefusesDamagedDatagrams(t *testing.T) {
	s, _ := newSealer(testKey, bytes.NewReader(make([]byte, 16)))
	good := s.seal(&part{kindRequest, 1, 0, 1, 64, Encode("GET", "x", "")})
	calls := 0
	serve := func(b []byte) {
		srv, _ := NewServer(testKey, func(string, string, string) (int, string) {
			calls++
			return 200, ""
		}, rand.Reader)
		srv.Handle(b)
	}
	for n := 0; n < len(good); n++ {
		serve(good[:n])
	}
	for i := range good {
		for _, flip := range []byte{1, 0x80, 0xff} {
			b := append([]byte{}, good...)
			b[i] ^= flip
			serve(b)
		}
	}
	for _, junk := range []string{"", "CX\x01", "CX\x01" + strings.Repeat("x", 100), strings.Repeat("\xff", 200)} {
		serve([]byte(junk))
	}
	if calls != 0 {
		t.Fatalf("handler reached %d times by damaged datagrams", calls)
	}
	serve(good)
	if calls != 1 {
		t.Fatalf("handler ran %d times for the good datagram", calls)
	}
}

// An authentic datagram that is not a well formed request part, a response
// part, request id 0 or an impossible part count, is dropped unanswered.
func TestIntegrationServerDropsMalformedParts(t *testing.T) {
	good := Encode("GET", "x", "")
	for _, p := range []part{
		{kindResponse, 1, 0, 1, 64, good},
		{kindRequest, 0, 0, 1, 64, good},
		{kindRequest, 1, 0, 0, 64, good},
		{kindRequest, 1, 1, 1, 64, good},
		{kindRequest, 1, 0, MaxParts + 1, 64, good},
	} {
		srv, err := NewServer(testKey, func(string, string, string) (int, string) {
			t.Errorf("handler reached by %+v", p)
			return 200, ""
		}, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := newSealer(testKey, rand.Reader)
		if out := srv.Handle(s.seal(&p)); out != nil {
			t.Errorf("%+v answered", p)
		}
	}
}
