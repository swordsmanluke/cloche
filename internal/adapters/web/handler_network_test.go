package web

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/disclosure"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/netinfo"
)

type fakeNetwork struct {
	run     *netinfo.Info
	project netinfo.ProjectSummary
	has     bool
}

func (f fakeNetwork) Run(string, string) (*netinfo.Info, error)     { return f.run, nil }
func (f fakeNetwork) Project(string) (netinfo.ProjectSummary, bool) { return f.project, f.has }

func sidecarInfo() *netinfo.Info {
	at := time.Date(2026, 12, 21, 10, 0, 5, 0, time.UTC)
	st := disclosure.State{NetworkAllow: []string{"github.com"}, CAPath: "/etc/corp-ca", CASource: "/home/u/.config/cloche/config"}
	return &netinfo.Info{Run: "r", Sidecar: &netinfo.Sidecar{
		Marker: disclosure.Marker(st), ImageTag: "cloche-sidecar:abc123", ImageID: "sha256:feedface",
		Args: []string{"--listen", ":3128", "--allow", "github.com:443"}, Check: "ok: files and image match",
		Checksums:      map[string]string{"Dockerfile": "d0d0", "main.go": "e1e1"},
		Disclosures:    disclosure.Disclosures(st),
		Customisations: []netinfo.Customisation{{Kind: "ca", Detail: "/etc/corp-ca mounted read-only", Source: "/home/u/.config/cloche/config"}},
	}, Decisions: []egress.Decision{
		{Host: "github.com", Port: "443", Decision: egress.DecisionAllowed, Time: at},
		{Host: "github.com", Port: "443", Decision: egress.DecisionAllowed, Time: at.Add(time.Minute)},
		{Host: "evil.test", Port: "443", Decision: egress.DecisionRefused, Time: at},
	}, Log: []string{"cloche-sidecar: listening on :3128"}}
}

// Aggregation of the panel: counts and times of requested, allowed, blocked.
func TestBuildNetworkView(t *testing.T) {
	v := buildNetworkView(sidecarInfo())
	assert.True(t, v.Present)
	assert.Equal(t, 3, v.Requested)
	assert.Equal(t, 2, v.Allowed)
	assert.Equal(t, 1, v.Blocked)
	require.Len(t, v.Rows, 2)
	assert.Equal(t, networkRow{Host: "evil.test", Port: "443", Requested: 1, Allowed: 0, Block: 1, First: "10:00:05", Last: "10:00:05"}, v.Rows[0])
	assert.Equal(t, networkRow{Host: "github.com", Port: "443", Requested: 2, Allowed: 2, Block: 0, First: "10:00:05", Last: "10:01:05"}, v.Rows[1])
	assert.Equal(t, "d0d0", v.Checksums[0].Sum)

	none := buildNetworkView(nil)
	assert.False(t, none.Present)
	assert.Equal(t, netinfo.NoSidecarLine, none.NoneLine)
}

func TestRunPage_NetworkPanelShowsTheSidecar(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 1, domain.RunStateSucceeded, "")
	e.opts = []HandlerOption{WithNetworkSource(fakeNetwork{run: sidecarInfo()})}
	code, body := e.get(e.runURL("r1"))
	require.Equal(t, http.StatusOK, code)
	for _, want := range []string{
		"3 requested, 2 allowed, 1 blocked", "github.com:443", "evil.test:443", "10:01:05", // domains with counts and times
		"listening on :3128", "allowed github.com:443", "refused evil.test:443", // the log (decisions too)
		"network sidecar: allow-list of 1 host(s), custom CA",   // the marker
		"records only host, port", "SAFETY.md#network-sidecars", // disclosures
		"cloche-sidecar:abc123", "sha256:feedface", "--listen :3128", "ok: files and image match", // image, args, check
		"d0d0", "Dockerfile", "e1e1", // checksums
		"/etc/corp-ca mounted read-only", "/home/u/.config/cloche/config", // customisation and its config file
	} {
		assert.Contains(t, body, want)
	}
}

func TestRunPage_NoSidecarSaysSoInOneLine(t *testing.T) {
	e := newRunPageEnv(t)
	e.addRun("r1", 1, domain.RunStateSucceeded, "")
	code, body := e.get(e.runURL("r1"))
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, netinfo.NoSidecarLine)
	for _, absent := range []string{"Checksums (SHA-256)", "Disclosures in force", "Sidecar log", "network sidecar: allow", "requested,"} {
		assert.NotContains(t, body, absent)
	}
}

func TestProjectPage_NetworkSummary(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "pn-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")
	info := sidecarInfo()
	sum := netinfo.ProjectSummary{Runs: 2, Totals: netinfo.Totals{Requested: 7, Allowed: 5, Refused: 2},
		Marker: info.Sidecar.Marker, Disclosures: info.Sidecar.Disclosures, Customisations: info.Sidecar.Customisations}
	h.network = fakeNetwork{project: sum, has: true}
	code, body := getPage(t, h, "/myproj")
	require.Equal(t, http.StatusOK, code)
	for _, want := range []string{"7 requested, 5 allowed, 2 blocked", "network sidecar: allow-list of 1 host(s), custom CA",
		"/etc/corp-ca mounted read-only", "/home/u/.config/cloche/config", "SAFETY.md#network-sidecars"} {
		assert.Contains(t, body, want)
	}

	h.network = fakeNetwork{}
	_, body = getPage(t, h, "/myproj")
	assert.NotContains(t, body, "network-summary")
	assert.NotContains(t, body, "network sidecar:")
}
