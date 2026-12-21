package egress

// The DNS forwarder of a recording project's sidecar: it answers nothing
// itself. Each query is passed unchanged to the host's resolvers, the answer is
// passed back unchanged, and the name asked for is handed to the sink. It
// sends nothing anywhere else.
//
// This file is built into the sidecar image and checked against the daemon's
// compiled-in checksum, like egress.go and record.go. Standard library only.

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// LookupSink receives each lookup as it is made.
type LookupSink interface {
	Record(Lookup)
}

// DNSForwarder forwards DNS queries to Upstreams and records the names asked
// for. Upstreams are "host:port" addresses given to it; it reads no resolver
// configuration itself.
type DNSForwarder struct {
	Upstreams []string
	Sink      LookupSink
	Now       func() time.Time
	// Dial opens the connection to an upstream; nil means net.Dialer.
	Dial    func(ctx context.Context, network, addr string) (net.Conn, error)
	Timeout time.Duration
}

// ParseResolvConf returns the "ip:53" addresses of the nameserver lines of a
// resolv.conf.
func ParseResolvConf(conf string) []string {
	var out []string
	for _, line := range strings.Split(conf, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "nameserver" && net.ParseIP(f[1]) != nil {
			out = append(out, net.JoinHostPort(f[1], "53"))
		}
	}
	return out
}

// QueryName returns the name of the single question of a DNS query message.
func QueryName(msg []byte) (string, bool) {
	if len(msg) < 13 || msg[2]&0x80 != 0 || binary.BigEndian.Uint16(msg[4:6]) < 1 {
		return "", false
	}
	var labels []string
	i := 12
	for {
		if i >= len(msg) {
			return "", false
		}
		n := int(msg[i])
		if n == 0 {
			break
		}
		if n&0xC0 != 0 || i+1+n > len(msg) {
			return "", false
		}
		labels = append(labels, string(msg[i+1:i+1+n]))
		i += 1 + n
	}
	return strings.Join(labels, "."), true
}

func (f *DNSForwarder) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f *DNSForwarder) timeout() time.Duration {
	if f.Timeout > 0 {
		return f.Timeout
	}
	return 5 * time.Second
}

// Resolve records the name of query and returns an upstream's answer, byte for
// byte. network is "udp" or "tcp".
func (f *DNSForwarder) Resolve(ctx context.Context, network string, query []byte) ([]byte, error) {
	if name, ok := QueryName(query); ok && f.Sink != nil {
		f.Sink.Record(Lookup{Name: name, Time: f.now()})
	}
	var last error = errors.New("no upstream resolver")
	for _, up := range f.Upstreams {
		resp, err := f.ask(ctx, network, up, query)
		if err == nil {
			return resp, nil
		}
		last = err
	}
	return nil, last
}

func (f *DNSForwarder) ask(ctx context.Context, network, up string, query []byte) ([]byte, error) {
	dial := f.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: f.timeout()}).DialContext
	}
	c, err := dial(ctx, network, up)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(f.timeout()))
	if network == "tcp" {
		if err := writeFramed(c, query); err != nil {
			return nil, err
		}
		return readFramed(c)
	}
	if _, err := c.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	n, err := c.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func writeFramed(w io.Writer, msg []byte) error {
	b := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(b, uint16(len(msg)))
	copy(b[2:], msg)
	_, err := w.Write(b)
	return err
}

func readFramed(r io.Reader) ([]byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, binary.BigEndian.Uint16(h[:]))
	_, err := io.ReadFull(r, msg)
	return msg, err
}

// Serve answers on addr, UDP and TCP, until ctx ends.
func (f *DNSForwarder) Serve(ctx context.Context, addr string) error {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		pc.Close()
		return err
	}
	go func() { <-ctx.Done(); pc.Close(); ln.Close() }()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); f.serveUDP(ctx, pc) }()
	go func() { defer wg.Done(); f.serveTCP(ctx, ln) }()
	wg.Wait()
	return nil
}

func (f *DNSForwarder) serveUDP(ctx context.Context, pc net.PacketConn) {
	buf := make([]byte, 65535)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		q := append([]byte(nil), buf[:n]...)
		go func() {
			if resp, err := f.Resolve(ctx, "udp", q); err == nil {
				pc.WriteTo(resp, from)
			}
		}()
	}
}

func (f *DNSForwarder) serveTCP(ctx context.Context, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(f.timeout()))
			q, err := readFramed(c)
			if err != nil {
				return
			}
			if resp, err := f.Resolve(ctx, "tcp", q); err == nil {
				writeFramed(c, resp)
			}
		}()
	}
}
