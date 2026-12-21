package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domains"
)

type fakeDomains struct {
	rows      []domains.Row
	recording bool
	cleared   []string
}

func (f *fakeDomains) List(ctx context.Context, p string) (bool, []domains.Row, error) {
	return f.recording, f.rows, nil
}
func (f *fakeDomains) Clear(ctx context.Context, p string) error {
	f.cleared = append(f.cleared, p)
	return nil
}

var sampleRows = []domains.Row{
	{Workflow: "dev", Host: "a.example.com", Count: 3, FirstSeen: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC), LastSeen: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)},
	{Workflow: "dev", Host: "evil.example.org", Decision: domains.Refused, Count: 1, FirstSeen: time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC), LastSeen: time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)},
}

func TestFormatDomains_BothHostsWithCountsAndTimesRefusedMarked(t *testing.T) {
	var out bytes.Buffer
	FormatDomains(&out, true, sampleRows)
	s := out.String()
	assert.Contains(t, s, "a.example.com")
	assert.Contains(t, s, "2026-12-21T09:00:00Z")
	assert.Contains(t, s, "2026-12-21T10:00:00Z")
	assert.Regexp(t, `evil\.example\.org\s+dev\s+refused\s+1\s`, s)
	assert.Regexp(t, `a\.example\.com\s+dev\s+looked up\s+3\s`, s)
	assert.NotContains(t, s, "recording is off")
}

func TestFormatDomains_OffAndEmpty(t *testing.T) {
	var out bytes.Buffer
	FormatDomains(&out, false, nil)
	assert.Contains(t, out.String(), "recording is off")
	assert.Contains(t, out.String(), "No domains recorded")
}

func TestDomainsCommand_ClearCallsTheDaemonWithTheProject(t *testing.T) {
	f := &fakeDomains{}
	var out bytes.Buffer
	require.NoError(t, domainsCommand([]string{"domains", "clear"}, "/p", f, &out))
	assert.Equal(t, []string{"/p"}, f.cleared)
}

func TestDomainsCommand_AllowPrintsOnlyThatWorkflowsHosts(t *testing.T) {
	f := &fakeDomains{rows: append(append([]domains.Row{}, sampleRows...), domains.Row{Workflow: "other", Host: "x.test"})}
	var out bytes.Buffer
	require.NoError(t, domainsCommand([]string{"allow", "dev"}, "/p", f, &out))
	assert.Equal(t, "network_allow = [\"a.example.com\", \"evil.example.org\"]\n", out.String())

	assert.Error(t, domainsCommand([]string{"allow"}, "/p", f, &out), "two workflows: one must be named")
	out.Reset()
	require.NoError(t, domainsCommand([]string{"allow", "none"}, "/p", f, &out))
	assert.Equal(t, domains.NoHostsLine+"\n", out.String())
}

func TestDomainsCommand_NoWorkflowFileIsWritten(t *testing.T) {
	dir := t.TempDir()
	before, _ := globAll(dir)
	var out bytes.Buffer
	require.NoError(t, domainsCommand([]string{"allow", "dev"}, dir, &fakeDomains{rows: sampleRows}, &out))
	after, _ := globAll(dir)
	assert.Equal(t, before, after)
}

func globAll(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		out = append(out, p)
		return err
	})
	return out, err
}
