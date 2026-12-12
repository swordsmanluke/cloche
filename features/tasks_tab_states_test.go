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
		TaskID: prefix + "-running", Project: w.slug, Workflow: "develop", Steps: []string{web.StepDone, web.StepCurrent, web.StepTodo},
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

func (w *tabStateWorld) slowData(slug string) error {
	if err := w.project(slug); err != nil {
		return err
	}
	w.slow = make(chan struct{})
	_, err := w.run(domain.RunStateSucceeded, "done", "")
	return err
}

func (w *tabStateWorld) noTasks(slug string) error {
	if err := w.project(slug); err != nil {
		return err
	}
	// A run that has not finished makes the project known and is no task row.
	_, err := w.run(domain.RunStatePending, "queued-elsewhere", "")
	return err
}

func (w *tabStateWorld) onlyFinished(slug string, loop bool) error {
	if err := w.project(slug); err != nil {
		return err
	}
	w.loop = loop
	_, err := w.run(domain.RunStateSucceeded, "done", "")
	return err
}

func (w *tabStateWorld) failToLoad(slug string) error {
	if err := w.project(slug); err != nil {
		return err
	}
	w.failing = true
	_, err := w.run(domain.RunStateSucceeded, "done", "")
	return err
}

func (w *tabStateWorld) twoRepos(slug, a, b string) error {
	if err := w.project(slug); err != nil {
		return err
	}
	cfg := fmt.Sprintf("[[repositories]]\nname = %q\npath = %q\n[[repositories]]\nname = %q\npath = %q\n", a, a, b, b)
	if err := os.WriteFile(filepath.Join(w.dir, ".cloche", "config.toml"), []byte(cfg), 0o644); err != nil {
		return err
	}
	for _, repo := range []string{a, b} {
		if err := w.tasks(repo, repo); err != nil {
			return err
		}
	}
	return nil
}

func (w *tabStateWorld) singleRepo(slug string) error {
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

func (w *tabStateWorld) offersLink(label, href string) error {
	re := regexp.MustCompile(`<a [^>]*href="` + regexp.QuoteMeta(href) + `"[^>]*>\s*` + regexp.QuoteMeta(label) + `\s*</a>`)
	if !re.MatchString(w.page) {
		return fmt.Errorf("no %q link to %s", label, href)
	}
	return nil
}

func (w *tabStateWorld) offers(label string) error {
	if !actionRe(label).MatchString(w.page) {
		return fmt.Errorf("the page offers no %q action", label)
	}
	return nil
}

func (w *tabStateWorld) doesNotOffer(label string) error {
	if actionRe(label).MatchString(w.page) {
		return fmt.Errorf("the page offers %q", label)
	}
	return nil
}

func (w *tabStateWorld) runningShows(a, b string) error {
	section := regexp.MustCompile(`(?s)<section aria-labelledby="running-title">.*?</section>`).FindString(w.page)
	if section == "" {
		return fmt.Errorf("the page has no Running section")
	}
	for _, text := range []string{a, b} {
		if !strings.Contains(section, text) {
			return fmt.Errorf("Running does not show %q", text)
		}
	}
	return nil
}

var tabSubTabRe = regexp.MustCompile(`<a href="[^"]*"( aria-current="page")?>([^<]*)</a>`)

func (w *tabStateWorld) subTabs(a, b, c, selected string) error {
	nav := regexp.MustCompile(`(?s)<nav class="pp-repotabs".*?</nav>`).FindString(w.page)
	if nav == "" {
		return fmt.Errorf("the page has no repo sub-tabs")
	}
	var names []string
	current := ""
	for _, m := range tabSubTabRe.FindAllStringSubmatch(nav, -1) {
		names = append(names, m[2])
		if m[1] != "" {
			current = m[2]
		}
	}
	if strings.Join(names, ",") != strings.Join([]string{a, b, c}, ",") {
		return fmt.Errorf("sub-tabs are %v", names)
	}
	if current != selected {
		return fmt.Errorf("%q is selected, not %q", current, selected)
	}
	return nil
}

func (w *tabStateWorld) onlyRepo(repo string) error {
	if len(w.titles[repo]) == 0 {
		return fmt.Errorf("no tasks of %s were seeded", repo)
	}
	for other, titles := range w.titles {
		for _, title := range titles {
			if present := strings.Contains(w.page, ">"+title+"<"); present != (other == repo) {
				return fmt.Errorf("%q (repository %q) present=%v on the %s tab", title, other, present, repo)
			}
		}
	}
	// The failed task of the other repository is a Needs attention row.
	for other := range w.titles {
		if other != repo && strings.Contains(w.page, other+"-failed") {
			return fmt.Errorf("Needs attention lists a task of %s", other)
		}
	}
	if !strings.Contains(w.page, repo+"-failed") {
		return fmt.Errorf("Needs attention lacks the task of %s", repo)
	}
	return nil
}

func (w *tabStateWorld) noSubTabs() error {
	if strings.Contains(w.page, "pp-repotabs") {
		return fmt.Errorf("the page shows repo sub-tabs")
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

var tabSegsRe = regexp.MustCompile(`<span class="segs" role="img"[^>]*aria-label="([^"]*)"`)

func (w *tabStateWorld) segments() error {
	n := strings.Count(w.page, `class="segs"`)
	labels := tabSegsRe.FindAllStringSubmatch(w.page, -1)
	if n == 0 || len(labels) != n {
		return fmt.Errorf("%d progress bars, %d with an image role and label", n, len(labels))
	}
	for _, m := range labels {
		if !regexp.MustCompile(`^Step \d+ of \d+, \w+`).MatchString(m[1]) {
			return fmt.Errorf("progress label %q is not like \"Step 3 of 6, implement\"", m[1])
		}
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

func (w *tabStateWorld) controls44() error {
	css, err := w.css()
	if err != nil {
		return err
	}
	for name, re := range map[string]string{
		"buttons":   `(?s)\.rd \.btn,\s*\.rd \.lnk \{[^}]*min-height:\s*44px`,
		"sub-tabs":  `(?s)\.rd \.pp-repotabs a \{[^}]*min-height:\s*44px`,
		"tab links": `(?s)\.rd \.pp-tabs a \{[^}]*min-height:\s*44px`,
	} {
		if !regexp.MustCompile(re).MatchString(css) {
			return fmt.Errorf("style.css does not make %s 44px tall", name)
		}
	}
	return nil
}

func (w *tabStateWorld) noConsoleChrome() error {
	for _, id := range []string{"console-app", "console-centre", "console-stack", "console-ticker", "console-footbar", "console-keys", "console-density-toggle", "console-activity-overlay"} {
		if strings.Contains(w.page, id) {
			return fmt.Errorf("the page still has %s", id)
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
	ctx.Step(`^a tabstate project "([^"]*)" whose task data is slow to arrive$`, w.slowData)
	ctx.Step(`^a tabstate project "([^"]*)" with no tasks$`, w.noTasks)
	ctx.Step(`^a tabstate project "([^"]*)" with a stopped loop and only finished tasks$`, func(s string) error { return w.onlyFinished(s, false) })
	ctx.Step(`^a tabstate project "([^"]*)" with a running loop and only finished tasks$`, func(s string) error { return w.onlyFinished(s, true) })
	ctx.Step(`^a tabstate project "([^"]*)" whose tasks fail to load$`, w.failToLoad)
	ctx.Step(`^a tabstate project "([^"]*)" with repositories "([^"]*)" and "([^"]*)" and tasks in both$`, w.twoRepos)
	ctx.Step(`^a tabstate project "([^"]*)" with a single repository$`, w.singleRepo)
	ctx.Step(`^the operator opens the tabstate page "([^"]*)"$`, w.open)
	ctx.Step(`^the operator opens the tabstate page "([^"]*)" at 375px wide$`, w.open)
	ctx.Step(`^the tabstate page shows the sections "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.sections)
	ctx.Step(`^each tabstate task title links to its task page$`, w.titlesLink)
	ctx.Step(`^the tabstate page shows a skeleton of three rows in each section$`, w.skeleton)
	ctx.Step(`^the tabstate page shows "([^"]*)"$`, w.shows)
	ctx.Step(`^the tabstate page offers the action "([^"]*)" linking to "([^"]*)"$`, w.offersLink)
	ctx.Step(`^the tabstate page offers the action "([^"]*)"$`, w.offers)
	ctx.Step(`^the tabstate page does not offer the action "([^"]*)"$`, w.doesNotOffer)
	ctx.Step(`^the tabstate Running section shows "([^"]*)" and "([^"]*)"$`, w.runningShows)
	ctx.Step(`^the tabstate page shows repo sub-tabs "([^"]*)", "([^"]*)" and "([^"]*)" with "([^"]*)" selected$`, w.subTabs)
	ctx.Step(`^every tabstate section lists only tasks of repository "([^"]*)"$`, w.onlyRepo)
	ctx.Step(`^the tabstate page shows no repo sub-tabs$`, w.noSubTabs)
	ctx.Step(`^the tabstate page has no page-level horizontal overflow$`, w.noOverflow)
	ctx.Step(`^the tabstate progress segments carry an image role with a step label$`, w.segments)
	ctx.Step(`^the tabstate All and Failed only toggle uses aria-pressed$`, w.toggle)
	ctx.Step(`^the tabstate controls are at least 44px tall$`, w.controls44)
	ctx.Step(`^the tabstate page has no detail pane, activity ticker, shortcut footer or density toggle$`, w.noConsoleChrome)

	var tracked, refs string
	ctx.Step(`^the tracked files are searched for the removed console assets$`, func() (err error) {
		if tracked, err = gitOut("ls-files"); err != nil {
			return err
		}
		// Design history and run records describe the old console on purpose.
		refs, err = gitOut("grep", "-n", "-E", `console\.html|static/console|console-tabs\.js|console\.js`, "--",
			".", ":!docs/plans", ":!docs/design/web-redesign.md", ":!.cloche", ":!features", ":!CHANGELOG.md", ":!docs/CHANGELOG-DETAILED.md")
		return err
	})
	ctx.Step(`^console\.html and static console scripts are not tracked$`, func() error {
		if m := regexp.MustCompile(`(?m)^.*(templates/console\.html|static/console[^/]*\.js)$`).FindString(tracked); m != "" {
			return fmt.Errorf("still tracked: %s", m)
		}
		return nil
	})
	ctx.Step(`^no tracked file references them$`, func() error {
		if refs != "" {
			return fmt.Errorf("references to the removed console assets:\n%s", refs)
		}
		return nil
	})
}
