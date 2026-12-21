package egress

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dnsQuery builds a query message for name, type A.
func dnsQuery(name string) []byte {
	msg := []byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, l := range splitLabels(name) {
		msg = append(msg, byte(len(l)))
		msg = append(msg, l...)
	}
	msg = append(msg, 0, 0, 1, 0, 1)
	return msg
}

func splitLabels(n string) (out []string) {
	cur := ""
	for _, c := range n {
		if c == '.' {
			out = append(out, cur)
			cur = ""
		} else {
			cur += string(c)
		}
	}
	return append(out, cur)
}

type memLookups struct {
	mu sync.Mutex
	ls []Lookup
}

func (m *memLookups) Record(l Lookup) { m.mu.Lock(); m.ls = append(m.ls, l); m.mu.Unlock() }

// A fake upstream: the forwarder's only outbound traffic is the query to the
// address it was given, and the answer comes back unchanged.
func TestDNSForwarder_AnswersUnchangedAndRecordsTheName(t *testing.T) {
	answer := []byte("\x12\x34\x81\x80 the upstream's own answer bytes")
	var dialed []string
	var gotQuery []byte
	up, down := net.Pipe()
	defer up.Close()
	go func() {
		buf := make([]byte, 512)
		n, _ := up.Read(buf)
		gotQuery = append([]byte(nil), buf[:n]...)
		up.Write(answer)
	}()
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	sink := &memLookups{}
	f := &DNSForwarder{
		Upstreams: []string{"192.0.2.53:53"},
		Sink:      sink,
		Now:       func() time.Time { return at },
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = append(dialed, network+" "+addr)
			return down, nil
		},
	}
	q := dnsQuery("a.example.com")
	resp, err := f.Resolve(context.Background(), "udp", q)
	require.NoError(t, err)
	assert.Equal(t, answer, resp)
	assert.Equal(t, q, gotQuery, "the query reaches the upstream unchanged")
	assert.Equal(t, []string{"udp 192.0.2.53:53"}, dialed, "nothing is contacted but the given upstream")
	assert.Equal(t, []Lookup{{Name: "a.example.com", Time: at}}, sink.ls)
}

func TestDNSForwarder_FallsBackToTheNextUpstream(t *testing.T) {
	sink := &memLookups{}
	up, down := net.Pipe()
	defer up.Close()
	go func() { buf := make([]byte, 512); up.Read(buf); up.Write([]byte("ok")) }()
	f := &DNSForwarder{Upstreams: []string{"192.0.2.1:53", "192.0.2.2:53"}, Sink: sink,
		Dial: func(ctx context.Context, n, addr string) (net.Conn, error) {
			if addr == "192.0.2.1:53" {
				return nil, assert.AnError
			}
			return down, nil
		}}
	resp, err := f.Resolve(context.Background(), "udp", dnsQuery("b.test"))
	require.NoError(t, err)
	assert.Equal(t, "ok", string(resp))
	assert.Len(t, sink.ls, 1, "one lookup, however many upstreams were tried")
}

func TestQueryName(t *testing.T) {
	n, ok := QueryName(dnsQuery("Mixed.Example.com"))
	assert.True(t, ok)
	assert.Equal(t, "Mixed.Example.com", n)
	_, ok = QueryName([]byte{1, 2, 3})
	assert.False(t, ok)
	resp := dnsQuery("a.test")
	resp[2] |= 0x80
	_, ok = QueryName(resp)
	assert.False(t, ok, "a response is not a lookup")
	_, ok = QueryName(append(dnsQuery("a.test")[:12], 0xC0, 0x0C))
	assert.False(t, ok, "compression pointers in a question are refused")
}

func TestParseResolvConf(t *testing.T) {
	got := ParseResolvConf("# c\nsearch x\nnameserver 192.168.1.1\nnameserver 2001:db8::1\nnameserver bad\n")
	assert.Equal(t, []string{"192.168.1.1:53", "[2001:db8::1]:53"}, got)
}

func TestDNSForwarder_ServesUDPAndTCP(t *testing.T) {
	// Upstream: a real UDP socket answering with the query's id and a marker.
	upc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer upc.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := upc.ReadFrom(buf)
			if err != nil {
				return
			}
			upc.WriteTo(append(append([]byte(nil), buf[:2]...), "ANSWER"...), from)
			_ = n
		}
	}()
	sink := &memLookups{}
	f := &DNSForwarder{Upstreams: []string{upc.LocalAddr().String()}, Sink: sink}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// find a port free for both protocols, which Serve needs
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	p, err := net.ListenPacket("udp", addr)
	require.NoError(t, err)
	p.Close()
	l.Close()
	served := make(chan error, 1)
	go func() { served <- f.Serve(ctx, addr) }()
	// Serve listens on TCP after UDP, so a TCP connection means both are up.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-served:
			t.Fatalf("Serve: %v", err)
		default:
		}
		tc, err := net.Dial("tcp", addr)
		if err == nil {
			tc.Close()
			break
		}
		require.True(t, time.Now().Before(deadline), "forwarder never listened: %v", err)
	}

	c, err := net.Dial("udp", addr)
	require.NoError(t, err)
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write(dnsQuery("udp.example.com"))
	buf := make([]byte, 512)
	n, err := c.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "ANSWER", string(buf[2:n]))
}
