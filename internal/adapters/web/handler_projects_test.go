package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// stubCounts answers the Projects page's count queries from maps and records
// the since it was asked for.
type stubCounts struct {
	finished, failed, succeeded, tasks, active, waiting map[string]int
	sinceMs                                             int64
}

func (s *stubCounts) CountFinishedSince(_ context.Context, since int64, dir string) (int, int, error) {
	s.sinceMs = since
	return s.finished[dir], s.failed[dir], nil
}
func (s *stubCounts) CountActiveRunsByProject(_ context.Context, dir string, _ bool) (int, error) {
	return s.active[dir], nil
}
func (s *stubCounts) CountWaitingRunsByProject(_ context.Context, dir string, _ bool) (int, error) {
	return s.waiting[dir], nil
}
func (s *stubCounts) CountTasksCompletedSince(_ context.Context, since int64) (map[string]int, error) {
	s.sinceMs = since
	return s.tasks, nil
}

func (s *stubCounts) CountSucceededSince(_ context.Context, since int64) (map[string]int, error) {
	s.sinceMs = since
	return s.succeeded, nil
}

var projectsNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// projectsPage builds a handler over a store with the given projects (the
// first dirs get a run each unless registered only) and the stub counts.
func projectsPage(t *testing.T, dirs []string, counts *stubCounts, running map[string]bool) *Handler {
	t.Helper()
	h, store := setupHandler(t)
	for i, d := range dirs {
		if strings.HasSuffix(d, "-norun") {
			require.NoError(t, store.RegisterProject(context.Background(), d))
			continue
		}
		seedRunWithProject(t, store, "run"+string(rune('a'+i)), "develop", "pending", d)
	}
	WithProjectCounts(counts)(h)
	WithLoopStatusFunc(func(d string) bool { return running[d] })(h)
	WithTrendsClock(func() time.Time { return projectsNow })(h)
	return h
}

func get(h *Handler, path string) (int, string) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

var tbodyRe = regexp.MustCompile(`(?s)<tbody id="projects-rows">.*?</tbody>`)

func TestProjectsPage_RowsForEveryProjectWithCounts(t *testing.T) {
	counts := &stubCounts{
		finished: map[string]int{"/w/alpha": 5}, failed: map[string]int{"/w/alpha": 2}, succeeded: map[string]int{"/w/alpha": 2},
		tasks:  map[string]int{"/w/alpha": 4},
		active: map[string]int{"/w/alpha": 2}, waiting: map[string]int{"/w/alpha": 1},
	}
	h := projectsPage(t, []string{"/w/alpha", "/w/beta", "/w/gamma-norun"}, counts, map[string]bool{"/w/alpha": true})
	code, body := get(h, "/projects")
	require.Equal(t, http.StatusOK, code)

	require.Equal(t, 3, strings.Count(body, `class="prj-row"`))
	require.Contains(t, body, `<a class="proj-link" href="/alpha">alpha</a>`)
	rows := regexp.MustCompile(`(?s)<tr class="prj-row" data-project="([\w-]+)">(.*?)</tr>`).FindAllStringSubmatch(body, -1)
	cell := func(row string) []string {
		var out []string
		for _, m := range regexp.MustCompile(`(?s)<t[dh][^>]*>(.*?)</t[dh]>`).FindAllStringSubmatch(row, -1) {
			out = append(out, regexp.MustCompile(`<[^>]+>`).ReplaceAllString(m[1], ""))
		}
		return out
	}
	byName := map[string][]string{}
	for _, r := range rows {
		byName[r[1]] = cell(r[2])
	}
	// name, loop, tasks completed, succeeded (not finished - failed: one was cancelled), failed, now
	require.Equal(t, []string{"alpha", "running", "4", "2", "2", "2 running, 1 queued"}, byName["alpha"])
	require.Equal(t, []string{"beta", "stopped", "0", "0", "0", "idle"}, byName["beta"])
	require.Equal(t, []string{"gamma-norun", "stopped", "0", "0", "0", "idle"}, byName["gamma-norun"])

	for _, col := range []string{"Tasks completed (last 24h)", "Runs succeeded (last 24h)", "Runs failed (last 24h)"} {
		require.Contains(t, body, col)
	}
	require.Equal(t, projectsNow.Add(-24*time.Hour).UnixMilli(), counts.sinceMs)
	require.Contains(t, body, `<script src="/static/projects.js">`)
}

func TestProjectsPage_EmptyDaemonSaysHowToAddAProject(t *testing.T) {
	h := projectsPage(t, nil, &stubCounts{}, nil)
	code, body := get(h, "/projects")
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, body, `class="prj-row"`)
	require.Contains(t, body, "cloche init")
}

func TestProjectsNav_OnEveryPageWithAriaCurrentOnlyOnItsOwn(t *testing.T) {
	h := projectsPage(t, []string{"/w/alpha"}, &stubCounts{}, nil)
	link := regexp.MustCompile(`<a href="/projects"( aria-current="page")?>Projects</a>`)
	for path, current := range map[string]bool{"/": false, "/trends": false, "/system": false, "/projects": true} {
		_, body := get(h, path)
		m := link.FindStringSubmatch(body)
		require.NotNil(t, m, path)
		require.Equal(t, current, m[1] != "", path)
	}
}

func TestProjectsSlug_IsReservedAndNotShadowedByAProject(t *testing.T) {
	require.True(t, reservedProjectSlugs["projects"])
	require.Equal(t, "w--projects", projectSlugs([]string{"/w/projects"})["/w/projects"])

	h := projectsPage(t, []string{"/w/projects", "/w/rows"}, &stubCounts{}, nil)
	_, body := get(h, "/projects")
	require.Contains(t, body, "<h1>Projects</h1>")
	require.Contains(t, body, `href="/w--projects"`)

	// A project named "rows" does not take the fragment's path.
	code, frag := get(h, "/projects/rows")
	require.Equal(t, http.StatusOK, code)
	require.True(t, strings.HasPrefix(frag, `<tbody id="projects-rows">`))
}

func TestProjectsRows_FragmentEqualsPageRowsAndFollowsTheCounts(t *testing.T) {
	counts := &stubCounts{finished: map[string]int{"/w/alpha": 5}, failed: map[string]int{"/w/alpha": 2}, succeeded: map[string]int{"/w/alpha": 2}}
	h := projectsPage(t, []string{"/w/alpha"}, counts, nil)
	_, page := get(h, "/projects")
	_, frag := get(h, "/projects/rows")
	require.Equal(t, tbodyRe.FindString(page), frag)

	counts.succeeded["/w/alpha"] = 7
	_, frag = get(h, "/projects/rows")
	require.Contains(t, frag, `<td class="num">7</td>`)
}

func TestBuildProjectRows_SucceededIsTheSucceededCount(t *testing.T) {
	rows := buildProjectRows([]string{"/w/b", "/w/a"}, nil, map[string]projectCountsOf{
		"/w/a": {Failed: 2, Succeeded: 2, TasksCompleted: 4, Waiting: 3},
	})
	require.Equal(t, "a", rows[0].Name)
	require.Equal(t, 2, rows[0].Succeeded) // one of the five finished was cancelled
	require.Equal(t, 4, rows[0].Tasks)
	require.Equal(t, "3 queued", rows[0].Now)
	require.Equal(t, projectRow{Slug: "b", Name: "b", Now: "idle"}, rows[1])
}
