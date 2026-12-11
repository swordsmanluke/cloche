package web

import (
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStepChange_TenPercentDeadBand(t *testing.T) {
	const prev = 10 * time.Minute
	for _, c := range []struct {
		now, prev   time.Duration
		text, class string
	}{
		{11 * time.Minute, prev, "+10% slower", "p-warn"},
		{11*time.Minute - time.Second, prev, "no clear change", "p-mute"},
		{9 * time.Minute, prev, "10% faster", "p-ok"},
		{9*time.Minute + time.Second, prev, "no clear change", "p-mute"},
		{prev, 0, "no clear change", "p-mute"},
	} {
		text, class := stepChange(c.now, c.prev)
		assert.Equal(t, c.text, text, "%v against %v", c.now, c.prev)
		assert.Equal(t, c.class, class, "%v against %v", c.now, c.prev)
	}
}

func TestBuildStepGroups_GroupsOnlyForAllWorkflows(t *testing.T) {
	steps := []TrendsStep{{Workflow: "develop", Name: "a"}, {Workflow: "release", Name: "b"}, {Workflow: "develop", Name: "c"}}

	all := buildStepGroups(TrendsQuery{Days: 30}, steps)
	require.Len(t, all, 2)
	assert.Equal(t, "develop", all[0].Workflow)
	assert.Len(t, all[0].Rows, 2)
	assert.Equal(t, "release", all[1].Workflow)

	one := buildStepGroups(TrendsQuery{Days: 30, Workflow: "develop"}, steps[:1])
	require.Len(t, one, 1)
	assert.Empty(t, one[0].Workflow, "no group heading when one workflow is picked")
}

func TestBuildAgentsChart_ExtraAgentsDifferInColourAndStyle(t *testing.T) {
	point := []TrendsPoint{{Value: 1000}, {NoData: true}}
	var d TrendsData
	for _, n := range []string{"unknown", "gemini", "codex", "aider", "claude"} {
		d.Agents = append(d.Agents, TrendsAgent{Name: n, Tokens: point})
	}
	d.Agents = append(d.Agents, TrendsAgent{Name: "idle", Tokens: []TrendsPoint{{NoData: true}}})
	c := buildAgentsChart(30, d)
	require.NotNil(t, c)

	var names []string
	colours, dashes := map[string]bool{}, map[string]bool{}
	for _, l := range c.Lines {
		names = append(names, l.Name)
		colours[l.Colour] = true
		dashes[l.Dash] = true
		assert.Equal(t, l.Name+" · 1k now", l.Legend, "now is the last day with data")
	}
	assert.Equal(t, []string{"claude", "codex", "aider", "gemini", "unknown"}, names)
	assert.Len(t, colours, 5)
	assert.Len(t, dashes, 4, "the pair is solid; each further agent has its own pattern")

	assert.Nil(t, buildAgentsChart(30, TrendsData{}))
}

func TestNiceCeil(t *testing.T) {
	assert.Equal(t, 120000.0, niceCeil(99000))
	assert.Equal(t, 40000.0, niceCeil(40000))
	assert.Equal(t, 4.0, niceCeil(0))
}

func TestTrends_ThresholdsComeFromData(t *testing.T) {
	h, _ := setupHandler(t)
	data := TrendsData{
		Capacity: &TrendsCapacity{SlotLimit: 7, WaitAlert: 8 * time.Minute},
		Host:     &TrendsHost{DiskNow: 82, DiskAlert: 80, CPUAlert: 70, MemoryAlert: 60, LoadAlert: 12},
	}
	WithTrendsProvider(fakeTrends{data})(h)
	body := getTrends(t, h, "/trends")

	for _, want := range []string{
		"Dotted line: slot limit of 7", "Dotted line: 8m wait threshold",
		"alert at 80%", "above the 80% alert threshold", "alert at 70%", "alert at 60%", "alert at 12 (peak",
		"0s, longest 0s",
	} {
		assert.Contains(t, body, want)
	}
}

func TestSampleTrends_Thresholds(t *testing.T) {
	d := sampleTrends{diskAlert: 95, cores: 16}.sampleHost(7)
	assert.Equal(t, 95, d.DiskAlert)
	assert.Equal(t, 16.0, d.LoadAlert)
	assert.Equal(t, defaultDiskAlert, sampleTrends{}.sampleHost(7).DiskAlert)

	h, _ := setupHandler(t)
	h.engineCfg.DiskAlertPercent = 95
	body := getTrends(t, h, "/trends")
	assert.Regexp(t, regexp.MustCompile(`Disk used 91% over the last 30 days, below the 95% alert threshold`), body)
}
