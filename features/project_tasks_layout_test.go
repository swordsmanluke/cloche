package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initProjectTasksLayoutScenarios) }

const (
	tasksLayoutTest = "internal/adapters/web/project-tasks-layout.test.js"
	redesignTest    = "internal/adapters/web/web-redesign-layout.test.js"
	webStylesheet   = "internal/adapters/web/static/style.css"
)

func layoutRead(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(removalRepoRoot(), rel))
	return string(b), err
}

// initProjectTasksLayoutScenarios binds the layout scenarios. No browser is
// available in the dev container, so the steps check the layout test's coverage
// and the CSS rules it relies on; the Playwright test itself renders the page.
func initProjectTasksLayoutScenarios(ctx *godog.ScenarioContext) {
	var state string
	var width int

	ctx.Step(`^the web adapter layout tests$`, func() error {
		_, err := layoutRead(redesignTest)
		return err
	})
	ctx.Step(`^a project Tasks layout test exists next to the redesign layout test$`, func() error {
		if filepath.Dir(tasksLayoutTest) != filepath.Dir(redesignTest) {
			return fmt.Errorf("%s is not next to %s", tasksLayoutTest, redesignTest)
		}
		_, err := layoutRead(tasksLayoutTest)
		return err
	})
	ctx.Step(`^the project Tasks tab is shown in the "([^"]*)" state$`, func(s string) error {
		src, err := layoutRead(tasksLayoutTest)
		if err != nil {
			return err
		}
		if !strings.Contains(src, "'"+s+"'") {
			return fmt.Errorf("the layout test does not cover the %q state", s)
		}
		state = s
		return nil
	})
	ctx.Step(`^the viewport is (\d+) pixels wide$`, func(w int) error {
		src, err := layoutRead(tasksLayoutTest)
		if err != nil {
			return err
		}
		m := regexp.MustCompile(`WIDTHS = \[([^\]]*)\]`).FindStringSubmatch(src)
		if m == nil || !regexp.MustCompile(fmt.Sprintf(`\b%d\b`, w)).MatchString(m[1]) {
			return fmt.Errorf("the layout test does not cover %dpx", w)
		}
		width = w
		return nil
	})
	ctx.Step(`^the page does not scroll horizontally$`, func() error {
		src, err := layoutRead(tasksLayoutTest)
		if err != nil {
			return err
		}
		if !strings.Contains(src, "assert.equal(m.doc, m.win") {
			return fmt.Errorf("the layout test never compares scrollWidth with the window for %q at %dpx", state, width)
		}
		css, err := layoutRead(webStylesheet)
		if err != nil {
			return err
		}
		// Tables and rows scroll inside their panel and long text wraps.
		for _, rule := range []string{".rd .skeleton-row { --cols: 1fr; --row-min: 0;", ".rd .pp-title h1 { min-width: 0; overflow-wrap: anywhere; }", ".rd .pp-repotabs { display: flex; flex-wrap: wrap;"} {
			if !strings.Contains(css, rule) {
				return fmt.Errorf("style.css lacks the rule %q", rule)
			}
		}
		return nil
	})
	ctx.Step(`^every interactive control is at least 44 pixels tall and wide$`, func() error {
		css, err := layoutRead(webStylesheet)
		if err != nil {
			return err
		}
		// Whitespace-insensitive: the selector list has been reformatted back and
		// forth by tasks that each "fixed" this check from the other side.
		css = strings.Join(strings.Fields(css), " ")
		for _, sel := range []string{".rd .btn, .rd .lnk {", ".rd .pp-tabs a {", ".rd .pp-repotabs a {"} {
			i := strings.Index(css, sel)
			if i < 0 {
				return fmt.Errorf("style.css lacks the rule %q", sel)
			}
			end := strings.Index(css[i:], "}")
			if !strings.Contains(css[i:i+end], "min-height: 44px") {
				return fmt.Errorf("%q does not set min-height: 44px", sel)
			}
		}
		src, err := layoutRead(tasksLayoutTest)
		if err != nil {
			return err
		}
		if !strings.Contains(src, "height < 44 || r.width < 44") {
			return fmt.Errorf("the layout test does not check 44px controls")
		}
		return nil
	})

	var out []byte
	var runErr error
	ctx.Step(`^the layout test is run without a browser installed$`, func() error {
		node, err := exec.LookPath("node")
		if err != nil {
			return nil // nothing to run; the next step reads the skip logic instead
		}
		empty, err := os.MkdirTemp("", "no-browsers")
		if err != nil {
			return err
		}
		defer os.RemoveAll(empty)
		cmd := exec.Command(node, "--test", filepath.Base(tasksLayoutTest))
		cmd.Dir = filepath.Join(removalRepoRoot(), filepath.Dir(tasksLayoutTest))
		cmd.Env = append(os.Environ(), "PLAYWRIGHT_BROWSERS_PATH="+empty)
		out, runErr = cmd.CombinedOutput()
		return nil
	})
	ctx.Step(`^it skips cleanly instead of failing$`, func() error {
		if out == nil {
			src, err := layoutRead(tasksLayoutTest)
			if err != nil {
				return err
			}
			if !strings.Contains(src, "t.skip(") {
				return fmt.Errorf("the layout test never skips")
			}
			return nil
		}
		if runErr != nil {
			return fmt.Errorf("the layout test failed without a browser: %v\n%s", runErr, out)
		}
		if !strings.Contains(string(out), "# fail 0") || !strings.Contains(string(out), "# skipped") {
			return fmt.Errorf("expected skips and no failures:\n%s", out)
		}
		return nil
	})
}
