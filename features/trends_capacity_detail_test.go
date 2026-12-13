package features_test

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for trends_capacity_detail.feature. They run the real web
// handler over a real sqlite history store holding samples, follow the link
// the Trends overview's Engine capacity card carries, and read the page it
// serves. No browser: the lines are checked in the served SVG and the table in
// its markup.

type capacityDetailWorld struct {
	rd webRedesignWorld
}

// pollSamples seeds three days of samples of two projects: one holds slots busy
// and has runs parked at a poll step as well, the other has only the runs at a
// poll step (they hold no slot).
func (w *capacityDetailWorld) pollSamples() error {
	store, err := w.rd.openStore()
	if err != nil {
		return err
	}
	ctx := context.Background()
	start := time.Now().AddDate(0, 0, -3)
	if err := store.StartCollecting(ctx, start); err != nil {
		return err
	}
	for i := 0; i < 3; i++ {
		at := start.Add(time.Duration(i) * 24 * time.Hour).Add(time.Hour)
		err := store.SaveSample(ctx, domain.HistorySample{At: at,
			Host: domain.HostSample{DiskPercent: 50, CPUPercent: 10, MemoryPercent: 40, Load: 1},
			Projects: []domain.ProjectSample{
				{ProjectDir: "/work/alpha", SlotsBusy: 2 + i%2, SlotLimit: 3, PollWaiting: 1 + i},
				{ProjectDir: "/work/beta", SlotsBusy: 0, SlotLimit: 2, PollWaiting: 2},
			}})
		if err != nil {
			return err
		}
	}
	// The store must also hold a finished run, or the overview shows its sample data.
	r := domain.NewRun("done-1", "develop")
	r.ProjectDir, r.TaskID, r.State = "/work/alpha", "T-1", domain.RunStateSucceeded
	r.CompletedAt = time.Now().Add(-time.Hour)
	r.StartedAt = r.CompletedAt.Add(-5 * time.Minute)
	if err := store.CreateRun(ctx, r); err != nil {
		return err
	}
	w.rd.opts = append(w.rd.opts, web.WithHistoryStore(store))
	return w.rd.startServer()
}

var capacityCardLinkRe = regexp.MustCompile(`(?s)<article class="tcard" data-measure="capacity".*?<a class="tcard-link" href="([^"]+)"`)

func (w *capacityDetailWorld) followCard() error {
	if err := w.rd.open("/trends"); err != nil {
		return err
	}
	m := capacityCardLinkRe.FindStringSubmatch(w.rd.page)
	if m == nil {
		return fmt.Errorf("the Trends overview has no Engine capacity card link")
	}
	if err := w.rd.open(html.UnescapeString(m[1])); err != nil {
		return err
	}
	if !strings.Contains(w.rd.page, "<h1>Engine capacity</h1>") {
		return fmt.Errorf("%s is not the Engine capacity page", w.rd.path)
	}
	return nil
}

var (
	capacityLineRe = regexp.MustCompile(`<polyline class="line line-[ab]"[^>]*>`)
	dashRe         = regexp.MustCompile(`stroke-dasharray="([^"]*)"`)
)

// twoDashedLines: slots busy has no dash, the poll line has one, the slot limit
// is dotted in another one, and the legend names the poll line as dashed.
func (w *capacityDetailWorld) twoDashedLines() error {
	main := regexp.MustCompile(`(?s)<section[^>]*data-panel="slots-polls".*?</section>`).FindString(w.rd.page)
	if main == "" {
		return fmt.Errorf("no slots and polls chart on %s", w.rd.path)
	}
	var slots, polls string
	for _, l := range capacityLineRe.FindAllString(main, -1) {
		switch {
		case strings.Contains(l, `data-series="Slots busy"`):
			slots = l
		case strings.Contains(l, `data-series="Waiting at a poll step"`):
			polls = l
		}
	}
	if slots == "" || polls == "" {
		return fmt.Errorf("the chart does not draw both lines: slots %q, polls %q", slots, polls)
	}
	if dashRe.MatchString(slots) {
		return fmt.Errorf("slots busy should be solid: %s", slots)
	}
	pollDash := dashRe.FindStringSubmatch(polls)
	limit := regexp.MustCompile(`<line class="threshold"[^>]*>`).FindString(main)
	limitDash := dashRe.FindStringSubmatch(limit)
	if pollDash == nil || limitDash == nil {
		return fmt.Errorf("poll line %q and slot limit %q must both be dashed", polls, limit)
	}
	if pollDash[1] == limitDash[1] {
		return fmt.Errorf("the poll line and the slot limit share the dash %q", pollDash[1])
	}
	if !strings.Contains(main, `data-legend="Waiting at a poll step (dashed)"`) {
		return fmt.Errorf("the legend does not name the dashed poll line")
	}
	return nil
}

func (w *capacityDetailWorld) pollColumn() error {
	table := regexp.MustCompile(`(?s)<section[^>]*data-panel="by-project".*?</section>`).FindString(w.rd.page)
	if !strings.Contains(table, "Waiting at poll (avg / peak)") {
		return fmt.Errorf("the by-project table has no waiting-at-poll column on %s", w.rd.path)
	}
	// alpha: polls 1, 2, 3 -> 2.0 / 3. beta: 2 each time -> 2.0 / 2.
	want := map[string]string{"alpha": "2.0 / 3", "beta": "2.0 / 2"}
	rows := regexp.MustCompile(`(?s)<tr data-project="([^"]+)">(.*?)</tr>`).FindAllStringSubmatch(table, -1)
	if len(rows) != len(want) {
		return fmt.Errorf("by-project table has %d rows, want %d", len(rows), len(want))
	}
	for _, r := range rows {
		if !strings.Contains(r[2], `<td class="n">`+want[r[1]]+`</td>`) {
			return fmt.Errorf("row %s should show %q: %s", r[1], want[r[1]], r[2])
		}
	}
	return nil
}

func init() { registerScenarios(initTrendsCapacityDetailScenarios) }

func initTrendsCapacityDetailScenarios(ctx *godog.ScenarioContext) {
	w := &capacityDetailWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.rd.close()
		return c, nil
	})
	ctx.Step(`^the engine capacity history has samples where runs wait at a poll step$`, w.pollSamples)
	ctx.Step(`^the user follows the Engine capacity card from the Trends overview$`, w.followCard)
	ctx.Step(`^the capacity detail page draws slots busy and poll waiting as two differently dashed lines$`, w.twoDashedLines)
	ctx.Step(`^the by-project table shows the waiting-at-poll average and peak for each project$`, w.pollColumn)
}
