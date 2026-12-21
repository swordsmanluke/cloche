package sqlite

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domains"
)

func domainsStore(t *testing.T) (*Store, *time.Time) {
	s, err := NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	clock := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s.domainNow = func() time.Time { return clock }
	return s, &clock
}

func TestDomains_SameHostThreeTimesIsOneRowWithCountAndTimes(t *testing.T) {
	s, clock := domainsStore(t)
	first := *clock
	o := domains.Observation{Project: "/p", Workflow: "dev", Host: "a.example.com"}
	for i := 0; i < 3; i++ {
		require.NoError(t, s.ObserveDomain(o))
		*clock = clock.Add(time.Minute)
	}
	rows, err := s.ListDomains("/p")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 3, rows[0].Count)
	assert.True(t, first.Equal(rows[0].FirstSeen))
	assert.True(t, first.Add(2*time.Minute).Equal(rows[0].LastSeen))
	assert.Equal(t, domains.None, rows[0].Decision, "a lookup stores no decision")
}

func TestDomains_PerProjectWorkflowAndDecision(t *testing.T) {
	s, _ := domainsStore(t)
	for _, o := range []domains.Observation{
		{Project: "/p", Workflow: "dev", Host: "a.test", Decision: domains.Allowed},
		{Project: "/p", Workflow: "dev", Host: "a.test", Decision: domains.Refused},
		{Project: "/p", Workflow: "other", Host: "a.test"},
		{Project: "/q", Workflow: "dev", Host: "a.test"},
	} {
		require.NoError(t, s.ObserveDomain(o))
	}
	rows, err := s.ListDomains("/p")
	require.NoError(t, err)
	assert.Len(t, rows, 3)

	require.NoError(t, s.ClearDomains("/p"))
	rows, _ = s.ListDomains("/p")
	assert.Empty(t, rows)
	rows, _ = s.ListDomains("/q")
	assert.Len(t, rows, 1, "clearing one project leaves the others")
}

// The table holds a host and counters, nothing that could be a URL or an address.
func TestDomains_ColumnsArePinned(t *testing.T) {
	s, _ := domainsStore(t)
	rows, err := s.read.Query(`SELECT name FROM pragma_table_info('requested_domains') ORDER BY cid`)
	require.NoError(t, err)
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		cols = append(cols, c)
	}
	assert.Equal(t, []string{"project", "workflow", "host", "decision", "first_seen", "last_seen", "count"}, cols)
}
