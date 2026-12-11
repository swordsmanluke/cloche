package features_test

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/version"
)

// Live-daemon steps of status_engine_strip.feature (L2). Runs and captures go
// into a real sqlite store; only what lives in the daemon's memory (loop state,
// slot occupancy, the attention cache) and the host's /proc are stood in for.

type liveProject struct {
	dir     string
	slug    string
	running bool
	slots   int // MaxConcurrency
	busy    []string
}

type liveStrip struct {
	projects []*liveProject
	passed   map[string]int
	failed   map[string]int
	store    *sqlite.Store
}

type liveOccupancy struct{ l *liveStrip }

func (o liveOccupancy) LoopOccupancySnapshot(dir string) (web.LoopOccupancy, bool) {
	for _, p := range o.l.projects {
		if p.dir == dir && p.slots > 0 {
			occ := web.LoopOccupancy{MaxConcurrency: p.slots}
			for i, id := range p.busy {
				occ.Slots = append(occ.Slots, web.OccupancySlot{Index: i, RunID: id, TaskID: "t-" + id, CurrentStep: "code"})
			}
			return occ, true
		}
	}
	return web.LoopOccupancy{}, false
}

func (o liveOccupancy) AllLoopOccupancy() []web.ProjectOccupancy {
	var out []web.ProjectOccupancy
	for _, p := range o.l.projects {
		out = append(out, web.ProjectOccupancy{ProjectDir: p.dir})
	}
	return out
}

type liveHost struct{}

func (liveHost) HostStats(string) web.HostStats {
	return web.HostStats{DiskPercent: 40, CPUPercent: 10, MemPercent: 20}
}

func (l *liveStrip) options(store *sqlite.Store) ([]web.HandlerOption, error) {
	l.store = store
	ctx := context.Background()
	n := 0
	mk := func(p *liveProject, state domain.RunState, finished bool) string {
		n++
		id := fmt.Sprintf("run-%d", n)
		r := domain.NewRun(id, "develop")
		r.ProjectDir, r.State = p.dir, state
		r.StartedAt = time.Now().Add(-10 * time.Minute)
		if finished {
			r.CompletedAt = time.Now().Add(-time.Minute)
		}
		if err := store.CreateRun(ctx, r); err != nil {
			panic(err)
		}
		return id
	}
	for _, p := range l.projects {
		for i := 0; i < l.passed[p.slug]; i++ {
			mk(p, domain.RunStateSucceeded, true)
		}
		for i := 0; i < l.failed[p.slug]; i++ {
			mk(p, domain.RunStateFailed, true)
		}
		for i := range p.busy {
			p.busy[i] = mk(p, domain.RunStateRunning, false)
		}
	}
	return []web.HandlerOption{
		web.WithOccupancyProvider(liveOccupancy{l}),
		web.WithLoopStatusFunc(func(dir string) bool {
			for _, p := range l.projects {
				if p.dir == dir {
					return p.running
				}
			}
			return false
		}),
		web.WithHostProbe(liveHost{}),
	}, nil
}

func (w *stripWorld) addProject(name string, running bool, slots, busy, passed, failed int) {
	if w.live == nil {
		w.live = &liveStrip{passed: map[string]int{}, failed: map[string]int{}}
	}
	p := &liveProject{dir: filepath.Join("/work", name), slug: name, running: running, slots: slots, busy: make([]string, busy)}
	w.live.projects = append(w.live.projects, p)
	w.live.passed[name], w.live.failed[name] = passed, failed
}

func (w *stripWorld) liveDaemon() error {
	w.addProject("alpha", true, 5, 2, 2, 1)
	w.addProject("beta", true, 0, 0, 0, 0)
	w.addProject("gamma", true, 0, 0, 0, 0)
	w.addProject("delta", false, 0, 0, 0, 0)
	return nil
}

// passedAndFailedToday is satisfied by liveDaemon, which seeds 2 passed and 1
// failed run today; it checks that seed.
func (w *stripWorld) passedAndFailedToday() error {
	if w.live == nil || w.live.passed["alpha"] != 2 || w.live.failed["alpha"] != 1 {
		return fmt.Errorf("the live daemon was not seeded with 2 passed and 1 failed run")
	}
	return nil
}

func (w *stripWorld) twoProjectsWithRuns() error {
	w.addProject("cloche", true, 3, 2, 2, 1)
	w.addProject("weave", true, 2, 1, 1, 0)
	return nil
}

// quietDaemon: an idle project (loop stopped) that could run 5 runs at once, and nothing else.
func (w *stripWorld) quietDaemon() error {
	w.addProject("idle", false, 5, 0, 0, 0)
	return nil
}

func (w *stripWorld) quietStrip() error {
	for key, want := range map[string]string{
		"warnings": "No engine warnings",
		"loops":    "0 of 1 loops running",
		"slots":    "0 of 5 slots busy",
		"today":    "0 of 0 runs passed",
	} {
		if err := w.widgetLabelSays(key, want); err != nil {
			return err
		}
	}
	return nil
}

func (w *stripWorld) noSampleValues() error {
	for _, bad := range []string{"%!", "NaN", "118.8k", "v3.21.0", "<nil>"} {
		if strings.Contains(w.page, bad) {
			return fmt.Errorf("the page contains %q", bad)
		}
	}
	return w.widgetLabelSays("version", "Daemon version "+version.Version())
}

func (w *stripWorld) widgetText(key string) (string, error) {
	re := regexp.MustCompile(`data-widget="` + key + `"[\s\S]*?<span class="strip-text mono">([^<]*)</span>`)
	m := re.FindStringSubmatch(w.page)
	if m == nil {
		return "", fmt.Errorf("no text for the %s widget", key)
	}
	return m[1], nil
}

func (w *stripWorld) textReads(key, want string) error {
	got, err := w.widgetText(key)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("the %s widget reads %q, want %q", key, got, want)
	}
	return nil
}

func (w *stripWorld) loopsAndSlotsRead(loops, slots string) error {
	if err := w.textReads("loops", loops); err != nil {
		return err
	}
	return w.textReads("slots", slots)
}

func (w *stripWorld) todayReads(want string) error { return w.textReads("today", want) }

// countsAgreeWithList computes what `cloche list` shows (the stored runs and
// the loops' state) and compares it with the strip.
func (w *stripWorld) countsAgreeWithList(_ string) error {
	runs, err := w.live.store.ListRuns(context.Background(), time.Time{})
	if err != nil {
		return err
	}
	passed, total := 0, 0
	for _, r := range runs {
		if r.State == domain.RunStateSucceeded || r.State == domain.RunStateFailed {
			total++
			if r.State == domain.RunStateSucceeded {
				passed++
			}
		}
	}
	return w.textReads("today", fmt.Sprintf("%d/%d", passed, total))
}

func (w *stripWorld) pickProject(name string) error {
	w.target = "/?project=" + url.QueryEscape(name)
	return w.openStatus()
}

func (w *stripWorld) countsOnlyProject(name string) error {
	var p *liveProject
	passed, finished := 0, 0
	for _, q := range w.live.projects {
		if q.slug == name {
			p = q
			passed, finished = w.live.passed[name], w.live.passed[name]+w.live.failed[name]
		}
	}
	if p == nil {
		return fmt.Errorf("no project %q", name)
	}
	if err := w.textReads("loops", "1/1"); err != nil {
		return err
	}
	if err := w.textReads("slots", fmt.Sprintf("%d/%d", len(p.busy), p.slots)); err != nil {
		return err
	}
	return w.textReads("today", fmt.Sprintf("%d/%d", passed, finished))
}

func (w *stripWorld) pickGroupBy() error {
	w.target = "/?project=weave&group=project"
	return w.openStatus()
}

func (w *stripWorld) pageGroupedByOption() error {
	// Narrowed to weave, the Running table has one group heading, for weave only.
	if !strings.Contains(w.page, `<span class="mono"><a class="proj-link" href="/weave">weave</a></span>`) {
		return fmt.Errorf("no group heading for weave")
	}
	if strings.Contains(w.page, `<span class="mono">cloche</span>`) {
		return fmt.Errorf("the cloche group is shown although only weave is picked")
	}
	return nil
}

func (w *stripWorld) addressHasPickerValues() error {
	// The pickers are a GET form: the browser puts each select's name and
	// value in the address.
	for _, want := range []string{`<form class="rd-pickers" method="get"`, `<select name="project">`, `<select name="group">`,
		`<option value="weave" selected>`, `<option value="project" selected>`} {
		if !strings.Contains(w.page, want) {
			return fmt.Errorf("the pickers lack %s", want)
		}
	}
	return nil
}
