package web

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var changesFirst = time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC) // 30 days: Nov 14 .. Dec 13

func someChanges() []TrendsChange {
	return []TrendsChange{
		{File: "implement.md", NewRev: "e0ad5d4aaaa", Title: "Tighten the implement prompt", Project: "cloche", At: changesFirst.AddDate(0, 0, 5)},
		{File: "develop.cloche", NewRev: "4b1c9aa", Project: "cloche", At: changesFirst.AddDate(0, 0, 20)},
		{File: "old.md", NewRev: "1111111", At: changesFirst.AddDate(0, 0, -3)}, // before the period
		{File: "future.md", NewRev: "2222222", At: changesFirst.AddDate(0, 0, 40)},
	}
}

func TestChangeMarkers_PlacedByDateInsidePeriod(t *testing.T) {
	ms := changeMarkers(someChanges(), changesFirst, 30, 56, 704)
	require.Len(t, ms, 2, "commits outside the period get no marker")
	assert.Equal(t, coord(56+5.0*648/29), ms[0].X)
	assert.Equal(t, coord(56+20.0*648/29), ms[1].X)
	assert.Equal(t, "e0ad5d4 Tighten the implement prompt (Nov 19)", ms[0].Label)
	assert.Equal(t, "4b1c9aa develop.cloche (Dec 4)", ms[1].Label, "no title: the file name")
}

func TestChangeMarkers_OnePointPeriod(t *testing.T) {
	ms := changeMarkers([]TrendsChange{{NewRev: "abc", File: "f", At: changesFirst}}, changesFirst, 1, 0, 100)
	require.Len(t, ms, 1)
	assert.Equal(t, "50", ms[0].X)
}

func TestChangeListItems_NewestFirstWithLinks(t *testing.T) {
	items := changeListItems(someChanges(), changesFirst, 30, "other")
	require.Len(t, items, 2)
	assert.Equal(t, changeItem{Sha: "4b1c9aa", Title: "develop.cloche", Date: "Dec 4", Href: "/cloche/trends"}, items[0])
	assert.Equal(t, changeItem{Sha: "e0ad5d4", Title: "Tighten the implement prompt", Date: "Nov 19", Href: "/cloche/trends"}, items[1])
}

func TestChangeListItems_FallbackProjectAndNone(t *testing.T) {
	cs := []TrendsChange{{NewRev: "abc1234", File: "f.md", At: changesFirst}}
	assert.Equal(t, "/mine/trends", changeListItems(cs, changesFirst, 30, "mine")[0].Href)
	assert.Equal(t, "/trends", changeListItems(cs, changesFirst, 30, "")[0].Href)
	assert.Empty(t, changeListItems(nil, changesFirst, 30, ""))
}

func TestChangesHref_EscapesSlug(t *testing.T) {
	assert.Equal(t, "/a%20b/trends", changesHref("a b"))
}

func TestBuildChanges_OffByDefaultCarriesPickers(t *testing.T) {
	v, ms := buildChanges(TrendsQuery{Project: "cloche", Workflow: "develop", Days: 30}, someChanges(), changesFirst, 30, 0, 100)
	assert.False(t, v.Pressed)
	assert.Equal(t, "1", v.Value, "pressing turns it on")
	assert.Empty(t, ms)
	assert.Empty(t, v.Items)
	assert.Equal(t, [][2]string{{"project", "cloche"}, {"workflow", "develop"}, {"days", "30"}}, v.Hidden)
}

func TestBuildChanges_OnShowsAndTurnsOff(t *testing.T) {
	v, ms := buildChanges(TrendsQuery{Days: 30, Changes: true}, someChanges(), changesFirst, 30, 0, 100)
	assert.True(t, v.Pressed)
	assert.Empty(t, v.Value, "pressing turns it off")
	assert.Len(t, ms, 2)
	assert.Len(t, v.Items, 2)
	assert.NotContains(t, v.Hidden, [2]string{"changes", "1"})
}

// A commit that edits several files arrives as one TrendsChange per file.
func twoFilesOneCommit(project string) []TrendsChange {
	at := changesFirst.AddDate(0, 0, 5)
	return []TrendsChange{
		{File: "develop.cloche", NewRev: "e0ad5d4aaaa", Title: "Rework", Project: project, At: at},
		{File: "implement.md", NewRev: "e0ad5d4aaaa", Title: "Rework", Project: project, At: at},
	}
}

func TestChangeMarkers_SameCommitOnce(t *testing.T) {
	assert.Len(t, changeMarkers(twoFilesOneCommit("cloche"), changesFirst, 30, 56, 704), 1)
}

func TestChangeListItems_SameCommitOnce(t *testing.T) {
	assert.Len(t, changeListItems(twoFilesOneCommit("cloche"), changesFirst, 30, ""), 1)
}

func TestChanges_SameShaInOtherProjectStaysSeparate(t *testing.T) {
	cs := twoFilesOneCommit("cloche")
	cs[1].Project = "other"
	assert.Len(t, changeMarkers(cs, changesFirst, 30, 56, 704), 2)
	assert.Len(t, changeListItems(cs, changesFirst, 30, ""), 2)
}
