package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initTasksTabStatesScenarios) }

// tabStateWorld serves a project's Tasks tab over a fake status provider, the
// real handler and an in-memory store, and reads the HTML it answers with.
type tabStateWorld struct {
	store   *sqlite.Store
	server  *httptest.Server
	root    string
	slug    string
	dir     string
	snap    web.StatusSnapshot
	items   []attention.Item
	loop    bool
	slow    chan struct{} // while set and open, the status provider blocks
	failing bool
	page    string
	nRuns   int
	titles  map[string][]string // repository -> task titles drawn for it
}

func (w *tabStateWorld) close() {
	if w.slow != nil {
		close(w.slow)
	}
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
	if w.root != "" {
		os.RemoveAll(w.root)
	}
}

func (w *tabStateWorld) StatusRuns(context.Context) web.StatusSnapshot {
	if w.slow != nil {
		<-w.slow
	}
	return w.snap
}

func (w *tabStateWorld) StatusRunsErr(ctx context.Context) (web.StatusSnapshot, error) {
	if w.failing {
		return web.StatusSnapshot{}, fmt.Errorf("the daemon did not answer")
	}
	return w.StatusRuns(ctx), nil
}

func (w *tabStateWorld) AttentionSnapshot(string) attention.Snapshot {
	return attention.Snapshot{Items: w.items}
}

func (w *tabStateWorld) project(slug string) error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store, w.slug, w.titles = store, slug, map[string][]string{}
	if w.root, err = os.MkdirTemp("", "tabstate"); err != nil {
		return err
	}
	w.dir = filepath.Join(w.root, slug)
	return os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755)
}

// run stores a run of the project; repo may be empty.
func (w *tabStateWorld) run(state domain.RunState, taskID, repo string) (string, error) {
	w.nRuns++
	run := domain.NewRun(fmt.Sprintf("run-%d", w.nRuns), "develop")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.State, run.Repository = w.dir, taskID, "Title of "+taskID, state, repo
	run.StartedAt = time.Now().Add(-time.Duration(w.nRuns+10) * time.Minute)
	if state != domain.RunStatePending && state != domain.RunStateRunning {
		run.CompletedAt = run.StartedAt.Add(4 * time.Minute)
	}
	return run.ID, w.store.CreateRun(context.Background(), run)
}

// tasks adds a failed, a running and a finished task attributed to repo.
func (w *tabStateWorld) tasks(prefix, repo string) error {
	failedRun, err := w.run(domain.RunStateFailed, prefix+"-failed", repo)
	if err != nil {
		return err
	}
	w.items = append(w.items, attention.Item{Kind: attention.KindRepeatFailure, ProjectDir: w.dir, TaskID: prefix + "-failed",
		RunID: failedRun, Reason: "3 consecutive failed attempts, task still open in tracker", Since: time.Now().Add(-20 * time.Minute),
		Actions: []string{"release", "run-once"}, Key: "repeat-failure:" + prefix})
	var repos []string
	if repo != "" {
		repos = []string{repo}
	}
	w.snap.Running = append(w.snap.Running, web.StatusRunningRun{RunID: "live-" + prefix, TaskTitle: "Title of " + prefix + "-running",
		TaskID: prefix + "-running", Project: w.slug, Workflow: "develop",
		CurrentStep: "code", InStep: time.Minute, Attempt: 1, Tokens: 900, Repositories: repos})
	w.titles[repo] = append(w.titles[repo], "Title of "+prefix+"-running")
	_, err = w.run(domain.RunStateSucceeded, prefix+"-finished", repo)
	return err
}

func (w *tabStateWorld) oneOfEach(slug string) error {
	if err := w.project(slug); err != nil {
		return err
	}
	return w.tasks(slug, "")
}

// open serves the page. The markup does not depend on the screen width, so
// the narrow-screen steps check the layout rules the page relies on.
func (w *tabStateWorld) open(path string) error {
	if w.server == nil {
		opts := []web.HandlerOption{web.WithTaskStore(w.store), web.WithStatusRuns(w), web.WithAttentionProvider(w),
			web.WithLoopStatusFunc(func(string) bool { return w.loop }), web.WithTasksLoadBudget(50 * time.Millisecond)}
		h, err := web.NewHandler(w.store, w.store, opts...)
		if err != nil {
			return err
		}
		w.server = httptest.NewServer(h)
	}
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	w.page = string(body)
	return nil
}

func (w *tabStateWorld) sections(a, b, c string) error {
	for _, title := range []string{a, b, c} {
		if !strings.Contains(w.page, ">"+title+" <") {
			return fmt.Errorf("the page has no %q section", title)
		}
	}
	return nil
}

var tabTitleLinkRe = regexp.MustCompile(`<a class="(?:attn-title|status-title)" href="([^"]*)"`)

func (w *tabStateWorld) titlesLink() error {
	links := tabTitleLinkRe.FindAllStringSubmatch(w.page, -1)
	if len(links) < 2 {
		return fmt.Errorf("expected linked titles in Needs attention and Running, found %d", len(links))
	}
	for _, m := range links {
		if !strings.HasPrefix(m[1], "/"+w.slug+"/") {
			return fmt.Errorf("a task title links to %q, not a page of %s", m[1], w.slug)
		}
	}
	return nil
}

func (w *tabStateWorld) skeleton() error {
	if n := strings.Count(w.page, `class="row skeleton-row"`); n != 9 {
		return fmt.Errorf("expected 3 skeleton rows in each of 3 sections (9), found %d", n)
	}
	return nil
}

func (w *tabStateWorld) shows(text string) error {
	if !strings.Contains(w.page, text) {
		return fmt.Errorf("the page does not show %q", text)
	}
	return nil
}

func actionRe(label string) *regexp.Regexp {
	return regexp.MustCompile(`>\s*` + regexp.QuoteMeta(label) + `\s*</(?:a|button)>`)
}

func (w *tabStateWorld) offers(label string) error {
	if !actionRe(label).MatchString(w.page) {
		return fmt.Errorf("the page offers no %q action", label)
	}
	return nil
}

func (w *tabStateWorld) css() (string, error) {
	resp, err := http.Get(w.server.URL + "/static/style.css")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

// noOverflow checks the rules that keep a wide table inside its panel: the
// panel scrolls, rows hold a minimum width, and sub-tabs wrap.
func (w *tabStateWorld) noOverflow() error {
	css, err := w.css()
	if err != nil {
		return err
	}
	for name, re := range map[string]string{
		"the panel scrolls":   `(?s)\.rd \.panel \{[^}]*overflow-x:\s*auto`,
		"rows keep a minimum": `(?s)\.rd \.row \{[^}]*min-width:\s*var\(--row-min`,
		"sub-tabs wrap":       `(?s)\.rd \.pp-repotabs \{[^}]*flex-wrap:\s*wrap`,
	} {
		if !regexp.MustCompile(re).MatchString(css) {
			return fmt.Errorf("style.css lacks the rule that %s", name)
		}
	}
	if !strings.Contains(w.page, `name="viewport" content="width=device-width, initial-scale=1"`) {
		return fmt.Errorf("the page has no viewport meta")
	}
	return nil
}

func (w *tabStateWorld) toggle() error {
	for _, id := range []string{"recent-filter-all", "recent-filter-failed"} {
		if !regexp.MustCompile(`id="` + id + `" aria-pressed="(true|false)"`).MatchString(w.page) {
			return fmt.Errorf("%s has no aria-pressed", id)
		}
	}
	return nil
}

// gitOut runs git in the repository root. Only tracked files count: a host
// checkout holds untracked directories (old run snapshots) a tree walk finds.
func gitOut(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", ".."}, args...)...).Output()
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 && len(out) == 0 {
		return "", nil // git grep: no match
	}
	return string(out), err
}

func initTasksTabStatesScenarios(ctx *godog.ScenarioContext) {
	w := &tabStateWorld{}
	reset := func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = tabStateWorld{}
		return c, nil
	}
	ctx.Before(reset)
	ctx.After(func(c context.Context, s *godog.Scenario, _ error) (context.Context, error) { return reset(c, s) })
	ctx.Step(`^a tabstate project "([^"]*)" with one failed task, one running task and one finished task$`, w.oneOfEach)
	ctx.Step(`^the operator opens the tabstate page "([^"]*)"$`, w.open)
	ctx.Step(`^the tabstate page shows the sections "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.sections)
	ctx.Step(`^each tabstate task title links to its task page$`, w.titlesLink)

}
