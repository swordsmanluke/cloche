package features_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/cucumber/godog"
)

// Step definitions for project_tasks_layout_test_fidelity.feature. The pages the
// layout test measures are rendered by internal/adapters/web's
// TestWriteTasksLayoutPages through the real handler and templates; the Recent
// rows live in project-tasks-layout-runs.js. The browser scenarios need
// Chromium and skip (never pass) without it.

func init() { registerScenarios(initProjectTasksLayoutFidelityScenarios) }

var (
	tasksStates   = []string{"ready", "loading", "empty", "running-empty", "error"}
	classAttrRe   = regexp.MustCompile(`class="([^"]*)"`)
	hardcodedFixt = regexp.MustCompile(`(?m)^const (PROJECT_HEAD|REPO_TABS|ATTENTION|RUNNING|RUNNING_EMPTY|RECENT|SKELETON|STATE_BODY)\b`)
)

func classSet(html string) map[string]bool {
	set := map[string]bool{}
	for _, m := range classAttrRe.FindAllStringSubmatch(html, -1) {
		for _, c := range strings.Fields(m[1]) {
			set[c] = true
		}
	}
	return set
}

// fixtureDrift reports the classes the named fixture uses that no template
// renders, or nil when it matches.
func fixtureDrift(name, fixture string, rendered map[string]bool) error {
	var extra []string
	for c := range classSet(fixture) {
		if !rendered[c] {
			extra = append(extra, c)
		}
	}
	if len(extra) == 0 {
		return nil
	}
	sort.Strings(extra)
	return fmt.Errorf("fixture %s drifted from the templates: classes not rendered: %s", name, strings.Join(extra, ", "))
}

type tasksRun struct {
	Title    string `json:"title"`
	Workflow string `json:"workflow"`
	Outcome  string `json:"outcome"`
}

func initProjectTasksLayoutFidelityScenarios(ctx *godog.ScenarioContext) {
	var (
		root, webDir string
		pages        map[string]string // state -> rendered html
		renamed      map[string]string
		driftErr     error
		runs         []tasksRun
	)
	setup := func() error {
		out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
		if err != nil {
			return err
		}
		root = strings.TrimSpace(string(out))
		webDir = filepath.Join(root, "internal", "adapters", "web")
		return nil
	}
	// render runs the Go page writer, optionally with a go build overlay.
	render := func(overlay string) (map[string]string, error) {
		if err := setup(); err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp("", "tasks-pages-")
		if err != nil {
			return nil, err
		}
		args := []string{"test", "-run", "^TestWriteTasksLayoutPages$", "-count=1"}
		if overlay != "" {
			args = append(args, "-overlay="+overlay)
		}
		cmd := exec.Command("go", append(args, ".")...)
		cmd.Dir = webDir
		cmd.Env = append(os.Environ(), "CLOCHE_TASKS_LAYOUT_DIR="+dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("rendering pages: %v\n%s", err, out)
		}
		got := map[string]string{}
		for _, s := range tasksStates {
			b, err := os.ReadFile(filepath.Join(dir, s+".html"))
			if err != nil {
				return nil, err
			}
			got[s] = string(b)
		}
		return got, nil
	}
	allPages := func(p map[string]string) string {
		var sb strings.Builder
		for _, s := range tasksStates {
			sb.WriteString(p[s])
		}
		return sb.String()
	}

	ctx.Step(`^the project Tasks page templates$`, func() error {
		if err := setup(); err != nil {
			return err
		}
		for _, f := range []string{"project_head.html", "project_tasks.html", "task_sections.html"} {
			if _, err := os.Stat(filepath.Join(webDir, "templates", f)); err != nil {
				return err
			}
		}
		return nil
	})
	generate := func() (err error) { pages, err = render(""); return }
	ctx.Step(`^the layout test fixtures are generated$`, generate)
	ctx.Step(`^the layout test fixtures were generated from the templates$`, generate)
	ctx.Step(`^the head, repo tabs, attention, running, recent, skeleton and state-body fixtures come from rendering those templates$`, func() error {
		for part, marker := range map[string]string{
			"head": `class="rd pp-top"`, "repo tabs": `class="pp-repotabs"`, "attention": `class="row attn-row"`,
			"running": `class="row status-row"`, "recent": `class="rd-recent"`, "skeleton": `class="row skeleton-row"`,
			"state body": `id="tasks-live"`,
		} {
			if !strings.Contains(allPages(pages), strings.Split(marker, `"`)[1]) {
				return fmt.Errorf("no rendered %s (%s) in any state", part, marker)
			}
		}
		src, err := os.ReadFile(filepath.Join(webDir, "project-tasks-layout.test.js"))
		if err != nil {
			return err
		}
		if m := hardcodedFixt.FindString(string(src)); m != "" {
			return fmt.Errorf("project-tasks-layout.test.js still hand-writes a fixture: %q", m)
		}
		if !strings.Contains(string(src), "CLOCHE_TASKS_LAYOUT_DIR") {
			return fmt.Errorf("project-tasks-layout.test.js does not render the real templates")
		}
		return nil
	})

	ctx.Step(`^a class is renamed in a Tasks page template$`, func() error {
		tmp, err := os.MkdirTemp("", "tasks-overlay-")
		if err != nil {
			return err
		}
		tpl := filepath.Join(webDir, "templates", "project_tasks.html")
		src, err := os.ReadFile(tpl)
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "pp-repotabs") {
			return fmt.Errorf("project_tasks.html has no pp-repotabs class to rename")
		}
		alt := filepath.Join(tmp, "project_tasks.html")
		if err := os.WriteFile(alt, []byte(strings.ReplaceAll(string(src), "pp-repotabs", "pp-repotabs-renamed")), 0o644); err != nil {
			return err
		}
		ov, err := json.Marshal(map[string]map[string]string{"Replace": {tpl: alt}})
		if err != nil {
			return err
		}
		ovPath := filepath.Join(tmp, "overlay.json")
		if err := os.WriteFile(ovPath, ov, 0o644); err != nil {
			return err
		}
		renamed, err = render(ovPath)
		return err
	})
	ctx.Step(`^the regenerated fixtures contain the renamed class$`, func() error {
		if !strings.Contains(allPages(renamed), "pp-repotabs-renamed") {
			return fmt.Errorf("renamed class missing from the regenerated pages")
		}
		if strings.Contains(allPages(pages), "pp-repotabs-renamed") {
			return fmt.Errorf("original pages already contain the renamed class")
		}
		return nil
	})

	ctx.Step(`^a hand-written fixture whose classes differ from the templates$`, generate)
	ctx.Step(`^the fixture drift check runs$`, func() error {
		rendered := classSet(allPages(pages))
		if err := fixtureDrift("REPO_TABS", `<nav class="pp-repotabs"><a href="/">All</a></nav>`, rendered); err != nil {
			return fmt.Errorf("a fixture matching the templates must pass the drift check: %w", err)
		}
		driftErr = fixtureDrift("RECENT", `<div class="rd-recent-legacy-table"><span class="pp-repotabs">x</span></div>`, rendered)
		return nil
	})
	ctx.Step(`^the check fails and names the drifted fixture$`, func() error {
		if driftErr == nil {
			return fmt.Errorf("drift check passed a fixture with unknown classes")
		}
		if !strings.Contains(driftErr.Error(), "RECENT") || !strings.Contains(driftErr.Error(), "rd-recent-legacy-table") {
			return fmt.Errorf("drift error does not name the fixture and class: %v", driftErr)
		}
		return nil
	})

	ctx.Step(`^the Recent fixture$`, func() error {
		if err := setup(); err != nil {
			return err
		}
		out, err := exec.Command("node", "-e",
			`console.log(JSON.stringify(require(process.argv[1]).RUNS))`, filepath.Join(webDir, "project-tasks-layout-runs.js")).Output()
		if err != nil {
			return fmt.Errorf("loading the Recent fixture: %w", err)
		}
		return json.Unmarshal(out, &runs)
	})
	ctx.Step(`^it contains more than one data row besides the header$`, func() error {
		if len(runs) < 2 {
			return fmt.Errorf("Recent fixture has %d data rows", len(runs))
		}
		return nil
	})
	ctx.Step(`^one row has a failed status pill$`, func() error {
		for _, r := range runs {
			if r.Outcome == "failed" {
				return nil
			}
		}
		return fmt.Errorf("no failed row")
	})
	ctx.Step(`^one row has a long workflow name$`, func() error {
		for _, r := range runs {
			if len(r.Workflow) >= 40 && !strings.ContainsAny(r.Workflow, " \t") {
				return nil
			}
		}
		return fmt.Errorf("no row with a long workflow name")
	})
	ctx.Step(`^one row has a task title with no break opportunities longer than the viewport width$`, func() error {
		for _, r := range runs {
			// At least 6px per character, so this is wider than 375px.
			if !strings.ContainsAny(r.Title, " \t-") && len(r.Title)*6 > 375 {
				return nil
			}
		}
		return fmt.Errorf("no row with a long unbreakable title")
	})

	// Browser scenarios: run the e2e file once; skip without Chromium.
	var e2eDone bool
	var e2eOut string
	var e2eErr error
	e2e := func() error {
		if err := setup(); err != nil {
			return err
		}
		probe := exec.Command("node", "-e", `require('playwright').chromium.launch().then(b=>b.close())`)
		probe.Dir = webDir
		if err := probe.Run(); err != nil {
			return godog.ErrSkip // no Chromium: never reported as passed
		}
		if !e2eDone {
			cmd := exec.Command("node", "--test", "project-tasks-layout.test.js")
			cmd.Dir = webDir
			out, err := cmd.CombinedOutput()
			e2eDone, e2eOut, e2eErr = true, string(out), err
		}
		if e2eErr != nil {
			return fmt.Errorf("project-tasks-layout.test.js failed: %v\n%s", e2eErr, e2eOut)
		}
		if !strings.Contains(e2eOut, "# skipped 0") || !strings.Contains(e2eOut, "# fail 0") {
			return fmt.Errorf("the layout tests did not all run and pass:\n%s", e2eOut)
		}
		return nil
	}
	for _, s := range []string{
		`^the Recent table is rendered at a 375px viewport$`,
		`^the Tasks page is loaded in the browser at 375px$`,
		`^Chromium is installed$`,
	} {
		ctx.Step(s, e2e)
	}
	ok := func() error { return nil } // the e2e step already ran the whole file
	for _, s := range []string{
		`^the layout test measures the page$`,
		`^the test inspects the requests it observed$`,
		`^the web e2e suite runs$`,
		`^the page has no horizontal scrolling$`,
		`^no Recent row extends past the viewport$`,
		`^at least one request was observed$`,
		`^no request went to another host$`,
		`^all project Tasks layout tests pass$`,
	} {
		ctx.Step(s, ok)
	}
}
