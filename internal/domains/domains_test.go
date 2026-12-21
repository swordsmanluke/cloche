package domains

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/dsl"
)

func TestNormalizeHost(t *testing.T) {
	for in, want := range map[string]string{
		"A.Example.com":        "a.example.com",
		"a.example.com.":       "a.example.com",
		"Host.Test:8443":       "host.test",
		"  api.anthropic.com ": "api.anthropic.com",
	} {
		got, ok := NormalizeHost(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	for _, bad := range []string{"", "a.test/path", "a.test?q=1", "user@a.test", "10.0.0.1", "10.0.0.1:443", "::1", "[::1]:443", "a b", "a..test", "-.", "a.test:port", "ex\"ample.com"} {
		_, ok := NormalizeHost(bad)
		assert.False(t, ok, bad)
	}
}

func TestNetworkAllowLine_SortedDedupedOnlyThoseHosts(t *testing.T) {
	rows := []Row{
		{Workflow: "dev", Host: "b.example.com", Decision: Allowed},
		{Workflow: "dev", Host: "a.example.com", Decision: Refused},
		{Workflow: "dev", Host: "b.example.com", Decision: Refused},
		{Workflow: "other", Host: "c.example.com"},
	}
	assert.Equal(t, `network_allow = ["a.example.com", "b.example.com"]`, NetworkAllowLine(HostsFor(rows, "dev")))
}

func TestNetworkAllowLine_NothingIsNotAnEmptyList(t *testing.T) {
	line := NetworkAllowLine(nil)
	assert.Equal(t, NoHostsLine, line)
	assert.NotContains(t, line, "network_allow =")
}

func TestNetworkAllowLine_ParsesAsAContainerKey(t *testing.T) {
	line := NetworkAllowLine([]string{"b.example.com", "a.example.com", `x".test`})
	wf, err := dsl.Parse("workflow w {\n  step s {\n    run = \"true\"\n    container {\n      " + line + "\n    }\n    results = [success]\n  }\n  s:success -> done\n}")
	require.NoError(t, err)
	assert.Equal(t, "a.example.com,b.example.com", wf.Steps["s"].Config["container.network_allow"])
}

func TestFieldsArePinned(t *testing.T) {
	names := func(v any) (out []string) {
		for i := 0; i < reflect.TypeOf(v).NumField(); i++ {
			out = append(out, reflect.TypeOf(v).Field(i).Name)
		}
		return
	}
	assert.Equal(t, []string{"Project", "Workflow", "Host", "Decision"}, names(Observation{}))
	assert.Equal(t, []string{"Project", "Workflow", "Host", "Decision", "FirstSeen", "LastSeen", "Count"}, names(Row{}))
}

type spyStore struct {
	got []Observation
	err error
}

func (s *spyStore) ObserveDomain(o Observation) error { s.got = append(s.got, o); return s.err }
func (s *spyStore) ListDomains(string) ([]Row, error) { return nil, nil }
func (s *spyStore) ClearDomains(string) error         { return nil }

func TestStoreRecorder_SwitchOffWritesNothing(t *testing.T) {
	st := &spyStore{}
	r := &StoreRecorder{Store: st, Enabled: func(p string) bool { return p == "on" }}
	r.Record(Observation{Project: "off", Workflow: "w", Host: "a.test"})
	assert.Empty(t, st.got)
	r.Record(Observation{Project: "on", Workflow: "w", Host: "A.Test.:443", Decision: Refused})
	assert.Equal(t, []Observation{{Project: "on", Workflow: "w", Host: "a.test", Decision: Refused}}, st.got)
	r.Record(Observation{Project: "on", Workflow: "w", Host: "http://a.test/x"})
	assert.Len(t, st.got, 1, "what is not a host name is dropped")
}

func TestStoreRecorder_StoreErrorIsLoggedNotReturned(t *testing.T) {
	var logged int
	r := &StoreRecorder{Store: &spyStore{err: errors.New("disk")}, Enabled: func(string) bool { return true },
		Logf: func(string, ...any) { logged++ }}
	r.Record(Observation{Project: "p", Host: "a.test"})
	assert.Equal(t, 1, logged)
	_ = time.Now
}
