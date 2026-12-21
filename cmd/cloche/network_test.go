package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/disclosure"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/netinfo"
)

func wfWithAllow(name, allow string) *domain.Workflow {
	wf := &domain.Workflow{Name: name, Config: map[string]string{}}
	if allow != "" {
		wf.Config["container.network_allow"] = allow
	}
	return wf
}

// validate prints a notice with the SAFETY.md anchor when network_allow is
// set, and nothing when it is not.
func TestNetworkSidecarNotes(t *testing.T) {
	notes := networkSidecarNotes([]*domain.Workflow{wfWithAllow("a", "github.com"), wfWithAllow("b", ""), wfWithAllow("c", "*")}, config.SidecarConfig{})
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], `workflow "a"`)
	assert.Contains(t, notes[0], "SAFETY.md#network-sidecars")
	assert.Contains(t, notes[0], "records only")

	assert.Empty(t, networkSidecarNotes([]*domain.Workflow{wfWithAllow("b", "")}, config.SidecarConfig{CAPath: "/ca"}))

	notes = networkSidecarNotes([]*domain.Workflow{wfWithAllow("a", "github.com")}, config.SidecarConfig{CAPath: "/ca", Source: "/c"})
	assert.Contains(t, notes[0], "/ca")
}

func TestNetworkShow_SidecarAndNone(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	require.NoError(t, networkShow(&out, dir, "run-x"))
	assert.Equal(t, netinfo.NoSidecarLine+"\n", out.String())

	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	st := disclosure.State{NetworkAllow: []string{"github.com"}, CAPath: "/ca", CASource: "/home/u/.config/cloche/config"}
	require.NoError(t, netinfo.SaveSidecar(dir, "run-x", &netinfo.Sidecar{Run: "run-x", Attempt: "att-1", Marker: disclosure.Marker(st),
		ImageTag: "cloche-sidecar:abc", ImageID: "sha256:1", Check: "ok", Checksums: map[string]string{"Dockerfile": "aa"},
		Disclosures:    disclosure.Disclosures(st),
		Customisations: []netinfo.Customisation{{Kind: "ca", Detail: "/ca", Source: "/home/u/.config/cloche/config"}}}))
	require.NoError(t, netinfo.AppendDecision(dir, "run-x", egress.Decision{Host: "github.com", Port: "443", Decision: egress.DecisionAllowed, Time: at}))
	require.NoError(t, netinfo.AppendDecision(dir, "run-x", egress.Decision{Host: "evil.test", Port: "443", Decision: egress.DecisionRefused, Time: at}))

	out.Reset()
	require.NoError(t, networkShow(&out, dir, "att-1"))
	for _, want := range []string{"2 requested, 1 allowed, 1 blocked", "github.com:443", "evil.test:443", "Disclosures in force",
		"sha256:1", "Checksum check: ok", "aa  Dockerfile", "ca: /ca (from /home/u/.config/cloche/config)", "Sidecar log"} {
		assert.Contains(t, out.String(), want)
	}

	out.Reset()
	printNetworkMarker(&out, dir, "att-1")
	assert.Contains(t, out.String(), "network sidecar: allow-list of 1 host(s), custom CA")
	out.Reset()
	printNetworkMarker(&out, dir, "att-none")
	assert.Empty(t, out.String(), "a default run has no marker")
	_ = strings.TrimSpace
}
