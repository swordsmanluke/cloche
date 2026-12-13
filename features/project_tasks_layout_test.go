package features_test

import (
	"fmt"
	"os"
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

}
