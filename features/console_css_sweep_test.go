package features_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initConsoleCSSSweepScenarios) }

const sweptStylesheet = "../internal/adapters/web/static/style.css"

var (
	cssComment   = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssPrelude   = regexp.MustCompile(`([^{};]+)\{`)
	cssClassName = regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
	cssLogStyle  = regexp.MustCompile(`\.(log-[\w-]+|load-earlier-btn)`)
)

// cssSweepWorld holds the tracked stylesheet and the dashboard the visual
// scenarios share with the console-removal sweep.
type cssSweepWorld struct {
	css   string
	swept *sweptWorld
}

// selectors returns every selector of every rule (and @keyframes name), with
// comments removed.
func (c *cssSweepWorld) selectors() []string {
	var out []string
	for _, m := range cssPrelude.FindAllStringSubmatch(cssComment.ReplaceAllString(c.css, ""), -1) {
		for _, s := range strings.Split(m[1], ",") {
			if s = strings.TrimSpace(s); !strings.HasPrefix(s, "@media") {
				out = append(out, s)
			}
		}
	}
	return out
}

func (c *cssSweepWorld) load() error {
	tracked, err := gitOut("ls-files", "--", "internal/adapters/web/static/style.css")
	if err != nil {
		return err
	}
	if strings.TrimSpace(tracked) == "" {
		return fmt.Errorf("style.css is not tracked")
	}
	b, err := os.ReadFile(sweptStylesheet)
	c.css = string(b)
	return err
}

func (c *cssSweepWorld) noConsoleRules() error {
	for _, s := range c.selectors() {
		if strings.Contains(s, ".console-") || strings.Contains(s, "#console-") || strings.Contains(s, "console-app") {
			return fmt.Errorf("stylesheet still has a console rule: %s", s)
		}
	}
	return nil
}

func (c *cssSweepWorld) noDensity() error {
	if strings.Contains(c.css, "data-density") || regexp.MustCompile(`--d-[\w-]+`).MatchString(c.css) {
		return fmt.Errorf("stylesheet still defines density tokens")
	}
	return nil
}

func (c *cssSweepWorld) noPaneTickerFooter() error {
	for _, s := range c.selectors() {
		if regexp.MustCompile(`density|ticker|footbar|footer|(^|[^\w-])\.?(console-)?detail-pane`).MatchString(s) {
			return fmt.Errorf("stylesheet still has a rule for the removed console chrome: %s", s)
		}
	}
	return nil
}

// pageSources is every tracked, non-test file a dashboard page is built from.
func pageSources() (string, error) {
	files, err := gitOut("ls-files", "--", "internal/adapters/web/templates", "internal/adapters/web/static/*.js", "internal/adapters/web/*.go")
	if err != nil {
		return "", err
	}
	var all strings.Builder
	for _, f := range strings.Fields(files) {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile("../" + f)
		if err != nil {
			return "", err
		}
		all.Write(b)
	}
	return all.String(), nil
}

// unusedClasses lists the class names in the stylesheet that no page source
// mentions. A class built from pieces would show up here, so there are none.
func (c *cssSweepWorld) unusedClasses(only *regexp.Regexp) ([]string, error) {
	src, err := pageSources()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var unused []string
	for _, s := range c.selectors() {
		for _, m := range cssClassName.FindAllStringSubmatch(s, -1) {
			name := m[1]
			if seen[name] || (only != nil && !only.MatchString("."+name)) {
				continue
			}
			seen[name] = true
			if !strings.Contains(src, name) && !builtFromPrefix(src, name) {
				unused = append(unused, name)
			}
		}
	}
	sort.Strings(unused)
	return unused, nil
}

// builtFromPrefix reports whether a class such as "seg-done" can be made by a
// template or script that appends a state to "seg-" (seg-{{.State}}, 'seg-' + x).
func builtFromPrefix(src, name string) bool {
	i := strings.LastIndex(name, "-")
	if i < 0 {
		return false
	}
	prefix := regexp.QuoteMeta(name[:i+1])
	return regexp.MustCompile(prefix + `(\{\{|['"]\s*\+)`).MatchString(src)
}

func (c *cssSweepWorld) logStylesUsed() error {
	unused, err := c.unusedClasses(cssLogStyle)
	if err != nil {
		return err
	}
	if len(unused) > 0 {
		return fmt.Errorf("log-line styles no Task or Run page uses: %v", unused)
	}
	return nil
}

func (c *cssSweepWorld) noClassUnused() error {
	unused, err := c.unusedClasses(nil)
	if err != nil {
		return err
	}
	if len(unused) > 0 {
		return fmt.Errorf("stylesheet classes no page or script uses: %v", unused)
	}
	return nil
}

func (c *cssSweepWorld) listedSelectorsAbsent() error {
	removed, err := sweptRemovedSelectors(c.css)
	if err != nil {
		return err
	}
	list, err := os.ReadFile("testdata/console_removal_removed_selectors.txt")
	if err != nil {
		return err
	}
	var declared []string
	for _, s := range c.selectors() {
		if strings.Contains(string(list), "\n"+s+"\n") || strings.HasPrefix(string(list), s+"\n") {
			declared = append(declared, s)
		}
	}
	if len(declared) > 0 {
		return fmt.Errorf("listed selectors still declared: %v (%d of the list are absent)", declared, len(removed))
	}
	return nil
}

func (c *cssSweepWorld) listHasConsole() error {
	list, err := os.ReadFile("testdata/console_removal_removed_selectors.txt")
	if err != nil {
		return err
	}
	if !strings.Contains(string(list), "\n.console-") && !strings.HasPrefix(string(list), ".console-") {
		return fmt.Errorf("the list names no .console- selector")
	}
	return nil
}

func initConsoleCSSSweepScenarios(ctx *godog.ScenarioContext) {
	c := &cssSweepWorld{swept: &sweptWorld{}}
	w := c.swept
	ctx.After(func(cx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return cx, nil
	})
	ctx.Step(`^the dashboard stylesheet as tracked in the repository$`, c.load)
	ctx.Step(`^the stylesheet contains no rule whose selector starts with "\.console-"$`, c.noConsoleRules)
	ctx.Step(`^the stylesheet defines no density tokens$`, c.noDensity)
	ctx.Step(`^the stylesheet has no rule for the density toggle, detail pane, ticker or footer$`, c.noPaneTickerFooter)
	ctx.Step(`^the log-line styles are looked up in the dashboard pages and scripts$`, func() error { return nil })
	ctx.Step(`^every log-line style still present in the stylesheet is used by the Task or Run page$`, c.logStylesUsed)
	ctx.Step(`^no log-line style is left that no page uses$`, c.logStylesUsed)
	ctx.Step(`^every selector in the list is absent from the stylesheet$`, c.listedSelectorsAbsent)
	ctx.Step(`^the list includes the "\.console-" selectors removed by this sweep$`, c.listHasConsole)
	ctx.Step(`^no rule's class selector is unused by tracked dashboard pages and scripts$`, c.noClassUnused)
	ctx.Step(`^the tracked removed-selectors list "([^"]*)"$`, func(path string) error {
		if path != "features/testdata/console_removal_removed_selectors.txt" {
			return fmt.Errorf("unexpected list %s", path)
		}
		return nil
	})

	// The visual scenarios open the real pages and check that no removed rule
	// matched anything on them (the sweptWorld checks).
	ctx.Step(`^a css-sweep dashboard with a project "([^"]*)" with a run that has log output$`, w.dashboard)
	ctx.Step(`^a css-sweep dashboard with a project "([^"]*)" with tasks, runs, workflows and modules$`, w.dashboard)
	ctx.Step(`^the operator opens the css-sweep Task page and Run page$`, w.viewEveryPage)
	ctx.Step(`^the log lines are styled as they were before the sweep$`, w.stylingKept)
	ctx.Step(`^the operator views each css-sweep page in the (?:light|dark) colour scheme$`, w.viewEveryPage)
	ctx.Step(`^every visible element is styled as it was before the sweep$`, w.stylingKept)
}
