package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/domains"
)

func TestBuildDomainsView_ShownWhenRecordingOrRecords(t *testing.T) {
	rows := []domains.Row{
		{Workflow: "dev", Host: "a.example.com", Count: 3, FirstSeen: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), LastSeen: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)},
		{Workflow: "dev", Host: "evil.test", Decision: domains.Refused, Count: 1},
		{Workflow: "other", Host: "x.test", Count: 1},
	}
	assert.False(t, buildDomainsView("p", false, nil).Show, "off and empty: absent")
	assert.True(t, buildDomainsView("p", false, rows).Show, "off with records: shown")
	v := buildDomainsView("p", true, nil)
	assert.True(t, v.Show, "on with none: shown, empty")
	assert.Empty(t, v.Rows)

	v = buildDomainsView("p", true, rows)
	require.Len(t, v.Rows, 3)
	assert.Equal(t, domainRow{Host: "a.example.com", Workflow: "dev", Result: "looked up", Count: 3, First: "2026-12-21 09:00:00", Last: "2026-12-21 10:00:00"}, v.Rows[0])
	assert.True(t, v.Rows[1].Refused)
	assert.Equal(t, "refused", v.Rows[1].Result)
	require.Len(t, v.Workflows, 2)
	assert.Equal(t, `network_allow = ["a.example.com", "evil.test"]`, v.Workflows[0].Line)
	assert.Equal(t, `network_allow = ["x.test"]`, v.Workflows[1].Line, "only that workflow's hosts")
}

func domainsHandler(t *testing.T) (*Handler, *sqlite.Store, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store, WithDomainsSource(store))
	require.NoError(t, err)
	proj := filepath.Join(t.TempDir(), "myproj")
	require.NoError(t, os.MkdirAll(filepath.Join(proj, ".cloche"), 0o755))
	seedRunWithProject(t, store, "d-1", "develop", domain.RunStateSucceeded, proj)
	return h, store, proj
}

func TestProjectPage_DomainsRequestedSection(t *testing.T) {
	h, store, proj := domainsHandler(t)

	_, body := getPage(t, h, "/myproj")
	assert.NotContains(t, body, "Domains requested", "switch off and no records: absent")

	require.NoError(t, store.ObserveDomain(domains.Observation{Project: proj, Workflow: "develop", Host: "a.example.com"}))
	require.NoError(t, store.ObserveDomain(domains.Observation{Project: proj, Workflow: "develop", Host: "a.example.com"}))
	require.NoError(t, store.ObserveDomain(domains.Observation{Project: proj, Workflow: "develop", Host: "evil.test", Decision: domains.Refused}))
	_, body = getPage(t, h, "/myproj")
	assert.Contains(t, body, "Domains requested", "off with records: shown")
	assert.Contains(t, body, "recording is off")
	assert.Contains(t, body, "a.example.com")
	assert.Contains(t, body, `class="dom-refused">refused`)
	assert.Contains(t, body, `data-copy-line="network_allow = [&#34;a.example.com&#34;, &#34;evil.test&#34;]"`)
	assert.Contains(t, body, `id="dom-clear"`)
}

func TestProjectPage_DomainsRequestedShownEmptyWhenSwitchIsOn(t *testing.T) {
	h, _, proj := domainsHandler(t)
	require.NoError(t, os.WriteFile(filepath.Join(proj, ".cloche", "config.toml"), []byte("[network]\nrecord_domains = true\n"), 0o644))
	_, body := getPage(t, h, "/myproj")
	assert.Contains(t, body, "Domains requested")
	assert.Contains(t, body, "No domains recorded yet")
	assert.NotContains(t, body, "recording is off")
}

func TestClearDomains_EmptiesOnlyThisProject(t *testing.T) {
	h, store, proj := domainsHandler(t)
	require.NoError(t, store.ObserveDomain(domains.Observation{Project: proj, Workflow: "develop", Host: "a.example.com"}))
	require.NoError(t, store.ObserveDomain(domains.Observation{Project: "/else", Workflow: "develop", Host: "z.test"}))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/system/projects/myproj/domains/clear", nil))
	assert.Equal(t, http.StatusSeeOther, w.Code)
	rows, _ := store.ListDomains(proj)
	assert.Empty(t, rows)
	rows, _ = store.ListDomains("/else")
	assert.Len(t, rows, 1)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/system/projects/nope/domains/clear", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// Showing the page and copying changes no file in the project.
func TestProjectPage_DomainsRequestedWritesNothingToTheProject(t *testing.T) {
	h, store, proj := domainsHandler(t)
	require.NoError(t, os.WriteFile(filepath.Join(proj, ".cloche", "develop.cloche"), []byte("workflow develop {}\n"), 0o644))
	require.NoError(t, store.ObserveDomain(domains.Observation{Project: proj, Workflow: "develop", Host: "a.example.com"}))
	snapshot := func() map[string]string {
		m := map[string]string{}
		_ = filepath.WalkDir(proj, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(p)
				m[p] = string(b)
			}
			return nil
		})
		return m
	}
	before := snapshot()
	getPage(t, h, "/myproj")
	assert.Equal(t, before, snapshot())
}
