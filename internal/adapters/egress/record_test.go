package egress

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fieldNames(v any) []string {
	t := reflect.TypeOf(v)
	var out []string
	for i := 0; i < t.NumField(); i++ {
		out = append(out, t.Field(i).Name)
	}
	return out
}

// The record types hold exactly what the sidecar is allowed to know. A new
// field fails this test and so needs a deliberate decision (and a SAFETY.md
// edit).
func TestRecordedFieldsAreExactlyThePromisedOnes(t *testing.T) {
	assert.Equal(t, []string{"Host", "Port", "Decision", "Time"}, fieldNames(Decision{}))
	assert.Equal(t, []string{"Name", "Time"}, fieldNames(Lookup{}))
}

type memSink struct {
	mu sync.Mutex
	ds []Decision
}

func (m *memSink) Record(d Decision) { m.mu.Lock(); m.ds = append(m.ds, d); m.mu.Unlock() }

func TestProxy_RecordsHostPortDecisionAndTimeOnly(t *testing.T) {
	// A fake upstream that must see the tunnelled bytes unread and unchanged.
	up, down := net.Pipe()
	defer up.Close()
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := up.Read(buf)
		got <- string(buf[:n])
	}()
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	sink := &memSink{}
	p := &Proxy{
		Rules: []Rule{{"model.test", "443"}},
		Dial:  func(ctx context.Context, n, a string) (net.Conn, error) { return down, nil },
		Sink:  sink,
		Now:   func() time.Time { return at },
	}
	addr := startProxy(t, p)

	resp := connect(t, addr, "Evil.Example.org:8443")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	conn, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte("CONNECT model.test:443 HTTP/1.1\r\nHost: model.test:443\r\nUser-Agent: secret-agent\r\n\r\n"))
	require.NoError(t, err)
	buf := make([]byte, 64)
	n, _ := conn.Read(buf)
	require.Contains(t, string(buf[:n]), "200")
	_, err = conn.Write([]byte("\x16\x03\x01 opaque tls bytes"))
	require.NoError(t, err)
	assert.Equal(t, "\x16\x03\x01 opaque tls bytes", <-got, "the tunnel relays bytes unread")

	sink.mu.Lock()
	defer sink.mu.Unlock()
	assert.Equal(t, []Decision{
		{Host: "evil.example.org", Port: "8443", Decision: DecisionRefused, Time: at},
		{Host: "model.test", Port: "443", Decision: DecisionAllowed, Time: at},
	}, sink.ds)
}

func TestJSONSink_LineHasOnlyThePromisedKeys(t *testing.T) {
	var buf bytes.Buffer
	(&JSONSink{W: &buf}).Record(Decision{Host: "a.test", Port: "443", Decision: DecisionAllowed, Time: time.Unix(0, 0).UTC()})
	var m map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &m))
	keys := map[string]bool{}
	for k := range m {
		keys[k] = true
	}
	assert.Equal(t, map[string]bool{"host": true, "port": true, "decision": true, "time": true}, keys)

	buf.Reset()
	(&JSONLookupSink{W: &buf}).Record(Lookup{Name: "a.test", Time: time.Unix(0, 0).UTC()})
	m = nil
	require.NoError(t, json.Unmarshal(buf.Bytes(), &m))
	assert.Len(t, m, 2)
	assert.Contains(t, m, "name")
	assert.Contains(t, m, "time")
}

// Each decision the sidecar logs reaches the run's own log once, with the same
// four fields; lines that are not decisions are kept apart.
func TestRelay_ForwardsEachDecisionOnce(t *testing.T) {
	var buf bytes.Buffer
	s := &JSONSink{W: &buf}
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s.Record(Decision{Host: "a.test", Port: "443", Decision: DecisionAllowed, Time: at})
	buf.WriteString("sidecar: listening on :3128\n")
	s.Record(Decision{Host: "b.test", Port: "22", Decision: DecisionRefused, Time: at})

	var got []Decision
	var other []string
	require.NoError(t, Relay(&buf, func(d Decision) { got = append(got, d) }, func(l string) { other = append(other, l) }))
	assert.Equal(t, []Decision{
		{Host: "a.test", Port: "443", Decision: DecisionAllowed, Time: at},
		{Host: "b.test", Port: "22", Decision: DecisionRefused, Time: at},
	}, got)
	assert.Equal(t, []string{"sidecar: listening on :3128"}, other)
	_ = strings.TrimSpace
}

func TestRelayEvents_SplitsDecisionsLookupsAndOtherLines(t *testing.T) {
	var buf bytes.Buffer
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	(&JSONLookupSink{W: &buf}).Record(Lookup{Name: "a.test", Time: at})
	(&JSONSink{W: &buf}).Record(Decision{Host: "b.test", Port: "443", Decision: DecisionRefused, Time: at})
	buf.WriteString("cloche-sidecar: DNS forwarder\n")
	var ls []Lookup
	var ds []Decision
	var other []string
	require.NoError(t, RelayEvents(&buf, func(d Decision) { ds = append(ds, d) }, func(l Lookup) { ls = append(ls, l) }, func(s string) { other = append(other, s) }))
	assert.Equal(t, []Lookup{{Name: "a.test", Time: at}}, ls)
	assert.Len(t, ds, 1)
	assert.Equal(t, []string{"cloche-sidecar: DNS forwarder"}, other)
}
