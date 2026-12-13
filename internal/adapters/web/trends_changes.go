package web

import (
	"net/url"
	"sort"
	"time"
)

// The optional "Show changes" toggle of the Work and capacity detail pages
// (docs/design/web-redesign.md, Changes): dashed vertical markers on the main
// chart and a list of "sha title (date)" under it. Everything here is a pure
// function of the changes and the period, so the page is testable without git.

const dashChange = "4 3" // a change marker: dashed, and named in the list, not colour-only

// changeMark is a dashed vertical line at a commit's day.
type changeMark struct {
	X     string // horizontal position in the chart's own units
	Label string // "sha title (date)", the line's text alternative
}

// changeItem is one entry of the list under the chart.
type changeItem struct {
	Sha, Title, Date, Href string
}

// changesView is the toggle with what it reveals. Nil means the page has no toggle.
type changesView struct {
	Pressed bool
	Hidden  [][2]string // the toggle form's hidden inputs: the page's own pickers
	Value   string      // value of the button's changes parameter; empty when it turns changes off
	Items   []changeItem
	Empty   string // shown instead of the list when the period holds no change
}

// changesHref is where "See what changed" leads: the project's Trends page.
// The Run page's link is the same.
func changesHref(slug string) string {
	if slug == "" {
		return "/trends"
	}
	return "/" + url.PathEscape(slug) + "/trends"
}

// changeTitle is what a change is called: its commit title, else the file it edited.
func changeTitle(c TrendsChange) string { return firstNonEmpty(c.Title, c.File) }

// changeOffset is how many days after first the change landed, and whether it
// falls in the period of n days.
func changeOffset(c TrendsChange, first time.Time, n int) (float64, bool) {
	off := c.At.Sub(first).Hours() / 24
	return off, n > 0 && off >= 0 && off <= float64(n-1)
}

// uniqueChanges copies cs, keeping the first entry of each commit (NewRev in a
// Project): a commit that edits several files arrives once per file.
func uniqueChanges(cs []TrendsChange) []TrendsChange {
	type key struct{ project, rev string }
	seen := map[key]bool{}
	out := make([]TrendsChange, 0, len(cs))
	for _, c := range cs {
		k := key{c.Project, c.NewRev}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

// changeMarkers places a dashed line for each change inside the period of n
// days that starts on first, oldest first, on a plot from left to right.
func changeMarkers(cs []TrendsChange, first time.Time, n int, left, right float64) []changeMark {
	sorted := uniqueChanges(cs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })
	var out []changeMark
	for _, c := range sorted {
		off, ok := changeOffset(c, first, n)
		if !ok {
			continue
		}
		x := left + (right-left)/2
		if n >= 2 {
			x = left + off*(right-left)/float64(n-1)
		}
		out = append(out, changeMark{X: coord(x), Label: changeLine(c)})
	}
	return out
}

func changeLine(c TrendsChange) string {
	return shortSHA(c.NewRev) + " " + changeTitle(c) + " (" + shortDate(c.At) + ")"
}

// changeListItems lists the changes inside the period, newest first. fallback
// is the project slug of a change that does not name its own.
func changeListItems(cs []TrendsChange, first time.Time, n int, fallback string) []changeItem {
	sorted := uniqueChanges(cs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.After(sorted[j].At) })
	var out []changeItem
	for _, c := range sorted {
		if _, ok := changeOffset(c, first, n); !ok {
			continue
		}
		out = append(out, changeItem{Sha: shortSHA(c.NewRev), Title: changeTitle(c), Date: shortDate(c.At),
			Href: changesHref(firstNonEmpty(c.Project, fallback))})
	}
	return out
}

// buildChanges is the toggle of a page whose pickers are q, with its markers.
// The period is n days from first; the plot runs from left to right.
func buildChanges(q TrendsQuery, cs []TrendsChange, first time.Time, n int, left, right float64) (*changesView, []changeMark) {
	hidden := q
	hidden.Changes = false
	v := &changesView{Pressed: q.Changes, Value: "1", Empty: "No changes in this period."}
	for _, name := range []string{"project", "workflow", "days"} {
		if val := trendsValues(hidden).Get(name); val != "" {
			v.Hidden = append(v.Hidden, [2]string{name, val})
		}
	}
	if !q.Changes {
		return v, nil
	}
	v.Value = ""
	v.Items = changeListItems(cs, first, n, q.Project)
	return v, changeMarkers(cs, first, n, left, right)
}
