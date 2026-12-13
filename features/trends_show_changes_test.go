package features_test

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/web"
)

// Step definitions for trends_show_changes.feature. They run the real web
// handler over a Trends provider that holds history with commits, open the Pass
// rate detail page, press the Show changes form the page serves (its method,
// hidden inputs and button, as a browser would submit it) and read the page
// that comes back.

type showChangesWorld struct {
	rd webRedesignWorld
}

func (w *showChangesWorld) commitsInPeriod() error {
	end := time.Now().UTC().Truncate(24 * time.Hour)
	var d web.TrendsData
	for i := 29; i >= 0; i-- {
		d.Days = append(d.Days, web.TrendsDay{Date: end.AddDate(0, 0, -i), PassRate: 0.7})
	}
	d.Projects = []string{"alpha"}
	d.Changes = []web.TrendsChange{
		{File: "implement.md", NewRev: "e0ad5d4", Title: "Tighten the implement prompt", Project: "alpha", At: end.AddDate(0, 0, -10)},
		{File: "develop.cloche", NewRev: "4b1c9aa", Title: "Add a review step", Project: "alpha", At: end.AddDate(0, 0, -3)},
	}
	if _, err := w.rd.openStore(); err != nil {
		return err
	}
	w.rd.opts = append(w.rd.opts, web.WithTrendsProvider(fixedTrends{d}))
	return w.rd.startServer()
}

type fixedTrends struct{ d web.TrendsData }

func (f fixedTrends) Trends(_ context.Context, _ web.TrendsQuery) web.TrendsData { return f.d }

var showChangesFormRe = regexp.MustCompile(`(?s)<form class="picker changes-toggle"[^>]*>(.*?)</form>`)
var hiddenInputRe = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)
var toggleButtonRe = regexp.MustCompile(`<button[^>]*?(?: name="([^"]*)" value="([^"]*)")? aria-pressed="(true|false)">Show changes</button>`)

func (w *showChangesWorld) pressShowChanges() error {
	if err := w.rd.open("/trends/pass-rate"); err != nil {
		return err
	}
	if strings.Contains(w.rd.page, "change-marker") {
		return fmt.Errorf("changes are drawn before Show changes is pressed")
	}
	form := showChangesFormRe.FindStringSubmatch(w.rd.page)
	if form == nil {
		return fmt.Errorf("the Pass rate page has no Show changes toggle")
	}
	btn := toggleButtonRe.FindStringSubmatch(form[1])
	if btn == nil || btn[3] != "false" || btn[1] == "" {
		return fmt.Errorf("the toggle should start unpressed with a button that turns changes on: %v", btn)
	}
	q := url.Values{btn[1]: {btn[2]}}
	for _, m := range hiddenInputRe.FindAllStringSubmatch(form[1], -1) {
		q.Set(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	if err := w.rd.open("/trends/pass-rate?" + q.Encode()); err != nil {
		return err
	}
	if b := toggleButtonRe.FindStringSubmatch(w.rd.page); b == nil || b[3] != "true" {
		return fmt.Errorf("the toggle is not pressed after pressing it")
	}
	return nil
}

func (w *showChangesWorld) dashedMarkers() error {
	lines := regexp.MustCompile(`<line class="change-marker"[^>]*stroke-dasharray="[^"]+"`).FindAllString(w.rd.page, -1)
	if len(lines) != 2 {
		return fmt.Errorf("want 2 dashed markers, got %d", len(lines))
	}
	return nil
}

func (w *showChangesWorld) commitList() error {
	for _, want := range []string{"e0ad5d4</span> Tighten the implement prompt (", "4b1c9aa</span> Add a review step ("} {
		if !strings.Contains(w.rd.page, want) {
			return fmt.Errorf("the list lacks %q", want)
		}
	}
	links := strings.Count(w.rd.page, `<a class="lnk" href="/alpha/trends">See what changed</a>`)
	if links != 2 {
		return fmt.Errorf("want 2 See what changed links, got %d", links)
	}
	return nil
}

func init() { registerScenarios(initTrendsShowChangesScenarios) }

func initTrendsShowChangesScenarios(ctx *godog.ScenarioContext) {
	w := &showChangesWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.rd.close()
		return c, nil
	})
	ctx.Step(`^the Trends history has commits that changed prompts or workflows during the period$`, w.commitsInPeriod)
	ctx.Step(`^the user opens the Pass rate detail page and presses Show changes$`, w.pressShowChanges)
	ctx.Step(`^the main chart draws a dashed marker for each commit$`, w.dashedMarkers)
	ctx.Step(`^a list under the chart gives each commit as sha, title and date, linking to See what changed$`, w.commitList)
}
