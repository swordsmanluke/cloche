package netinfo

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/disclosure"
)

func at(s string) time.Time {
	t, _ := time.Parse("15:04:05", s)
	return t
}

func TestSummarize(t *testing.T) {
	rows, tot := Summarize([]egress.Decision{
		{Host: "b.test", Port: "443", Decision: egress.DecisionAllowed, Time: at("10:00:05")},
		{Host: "a.test", Port: "443", Decision: egress.DecisionRefused, Time: at("10:00:09")},
		{Host: "b.test", Port: "443", Decision: egress.DecisionAllowed, Time: at("10:00:01")},
		{Host: "b.test", Port: "443", Decision: egress.DecisionRefused, Time: at("10:00:07")},
		{Host: "b.test", Port: "22", Decision: egress.DecisionRefused, Time: at("10:00:02")},
	})
	assert.Equal(t, Totals{Requested: 5, Allowed: 2, Refused: 3, Domains: 3}, tot)
	require.Len(t, rows, 3)
	assert.Equal(t, "a.test", rows[0].Host)
	assert.Equal(t, "22", rows[1].Port)
	b := rows[2]
	assert.Equal(t, DomainRow{Host: "b.test", Port: "443", Requested: 3, Allowed: 2, Refused: 1, First: at("10:00:01"), Last: at("10:00:07")}, b)

	rows, tot = Summarize(nil)
	assert.Empty(t, rows)
	assert.Equal(t, Totals{}, tot)
}

func TestSaveLoadAndText(t *testing.T) {
	dir := t.TempDir()
	info, err := Load(dir, "r1")
	require.NoError(t, err)
	assert.Nil(t, info, "no sidecar record means none")
	assert.Equal(t, NoSidecarLine+"\n", info.Text())

	sc := &Sidecar{Container: "c", Network: "n", ImageTag: "cloche-sidecar:abc", ImageID: "sha256:1", Args: []string{"--listen", ":3128"},
		Checksums: map[string]string{"Dockerfile": "aa"}, Check: "ok",
		Customisations: []Customisation{{Kind: "ca", Detail: "/ca (read-only)", Source: "/home/u/.config/cloche/config"}},
		Disclosures:    disclosure.Disclosures(disclosure.State{NetworkAllow: []string{"github.com"}})}
	require.NoError(t, SaveSidecar(dir, "r1", sc))
	require.NoError(t, AppendDecision(dir, "r1", egress.Decision{Host: "github.com", Port: "443", Decision: egress.DecisionAllowed, Time: at("10:00:00")}))
	require.NoError(t, AppendLog(dir, "r1", "cloche-sidecar: listening on :3128"))

	info, err = Load(dir, "r1")
	require.NoError(t, err)
	require.NotNil(t, info)
	assert.Len(t, info.Decisions, 1)
	text := info.Text()
	for _, want := range []string{"1 requested, 1 allowed, 0 blocked", "github.com:443", "cloche-sidecar:abc", "sha256:1",
		"--listen :3128", "Checksum check: ok", "aa  Dockerfile", "/ca (read-only) (from /home/u/.config/cloche/config)",
		"listening on :3128", "SAFETY.md#network-sidecars"} {
		assert.Contains(t, text, want)
	}
}

func TestFind_ByRunOrAttempt(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, SaveSidecar(dir, "run-1", &Sidecar{Run: "run-1", Attempt: "att-9", Marker: "network sidecar: allow-list of 1 host(s)", Started: at("10:00:00")}))
	require.NoError(t, SaveSidecar(dir, "run-2", &Sidecar{Run: "run-2", Attempt: "att-9", Started: at("11:00:00")}))
	info, err := Find(dir, "run-1")
	require.NoError(t, err)
	assert.Equal(t, "run-1", info.Run)
	info, err = Find(dir, "att-9")
	require.NoError(t, err)
	assert.Equal(t, "run-2", info.Run, "the latest sidecar of the attempt")
	info, err = Find(dir, "nope")
	require.NoError(t, err)
	assert.Nil(t, info)
}
