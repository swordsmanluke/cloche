package features_test

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for disk_unknown_history.feature. "the user opens the Trends
// page" is bound in trends_page_test.go. Trends scenarios serve a stand-in
// history through the real handler; the sampler scenario records a sample from a
// stand-in probe into a real store; the System scenario serves the page with a
// host source that cannot read the disk.

func init() { registerScenarios(initDiskUnknownHistoryScenarios) }

// diskUnknownWorld is the state of one scenario.
type diskUnknownWorld struct {
	probeBlind bool // the host probe cannot read disk usage
	recorded   domain.HostSample
	system     webRedesignWorld
}

// blindProbe is a host probe on a host that cannot measure disk usage.
type blindProbe struct{}

func (blindProbe) HostStats(string) web.HostStats {
	return web.HostStats{DiskPercent: web.DiskUnknown, CPUPercent: 12, MemPercent: 34}
}

func initDiskUnknownHistoryScenarios(ctx *godog.ScenarioContext) {
	w := &diskUnknownWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.system.close()
		*w = diskUnknownWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.system.close()
		return c, nil
	})

	ctx.Step(`^the host history holds samples whose disk usage is unknown$`, func() error {
		return w.seedHistory(domain.HostSample{DiskUnknown: true, CPUPercent: 10})
	})
	ctx.Step(`^the Trends host section shows disk as "([^"]*)"$`, w.trendsDiskShows)
	ctx.Step(`^the Trends page shows no negative disk figure$`, w.trendsNoNegative)
	ctx.Step(`^the host history holds two samples with disk (\d+) and (\d+) percent and one with unknown disk$`, func(a, b int) error {
		return w.seedHistory(diskSample(a), diskSample(b), domain.HostSample{DiskUnknown: true, CPUPercent: 10})
	})
	ctx.Step(`^the Trends average disk is (\d+) percent$`, w.trendsAverageDisk)
	ctx.Step(`^the host history holds samples whose disk usage is unknown but whose CPU is (\d+) percent$`, func(cpu int) error {
		return w.seedHistory(domain.HostSample{DiskUnknown: true, CPUPercent: float64(cpu)})
	})
	ctx.Step(`^the Trends host section shows CPU of (\d+) percent$`, w.trendsCPU)
	ctx.Step(`^the host probe cannot read disk usage$`, func() error { w.probeBlind = true; return nil })
	ctx.Step(`^the host sampler takes a sample$`, w.takeSample)
	ctx.Step(`^the recorded sample marks disk as unknown rather than holding a negative value$`, w.sampleMarksUnknown)
	ctx.Step(`^the user opens the System page$`, w.openSystem)
	ctx.Step(`^the System host Disk line says "([^"]*)"$`, w.systemDiskSays)
	ctx.Step(`^the System page shows no negative disk percentage$`, w.systemNoNegative)
	ctx.Step(`^the host history holds samples with disk (\d+) and (\d+) percent$`, func(a, b int) error {
		return w.seedHistory(diskSample(a), diskSample(b))
	})
}

func diskSample(disk int) domain.HostSample {
	return domain.HostSample{DiskPercent: float64(disk), CPUPercent: 10}
}

// seedHistory serves the Trends page over a history holding hosts, all taken
// on yesterday so that the day's average is the figure of the chart.
func (w *diskUnknownWorld) seedHistory(hosts ...domain.HostSample) error {
	y := time.Now().AddDate(0, 0, -1)
	var history fakeHistoryStore
	for i, h := range hosts {
		at := time.Date(y.Year(), y.Month(), y.Day(), 12, i, 0, 0, time.Local)
		history = append(history, domain.HistorySample{At: at, Host: h})
	}
	// Without a finished run the page shows its sample data, not the history.
	if err := trendsLowerStoreRun("disk-history", "app", "develop", 1, nil); err != nil {
		return err
	}
	activeTrends.rd.opts = []web.HandlerOption{web.WithHistoryStore(history)}
	return activeTrends.rd.startServer()
}

var (
	negativePercent = regexp.MustCompile(`-\s*\d+(\.\d+)?\s*%`)
	pointRe         = regexp.MustCompile(`<polyline points="([^"]*)"`)
	thresholdYRe    = regexp.MustCompile(`class="threshold"[^>]*y1="([^"]*)"`)
)

func (w *diskUnknownWorld) diskCard() (string, error) {
	card, ok := trendsLowerCards()["Disk used"]
	if !ok {
		return "", fmt.Errorf("no Disk used card on %s", activeTrends.rd.path)
	}
	return card, nil
}

func (w *diskUnknownWorld) trendsDiskShows(want string) error {
	card, err := w.diskCard()
	if err != nil {
		return err
	}
	if !strings.Contains(card, `<p class="metric-reading">`+want+`</p>`) {
		return fmt.Errorf("Disk used card does not read %q: %s", want, card)
	}
	return nil
}

func (w *diskUnknownWorld) trendsNoNegative() error {
	card, err := w.diskCard()
	if err != nil {
		return err
	}
	if m := negativePercent.FindString(text(card)); m != "" {
		return fmt.Errorf("Disk used card shows %q: %s", m, text(card))
	}
	return nil
}

// trendsAverageDisk reads the disk chart's one plotted day back into a
// percentage, using the dotted alert line (at the alert threshold) as scale.
func (w *diskUnknownWorld) trendsAverageDisk(want int) error {
	card, err := w.diskCard()
	if err != nil {
		return err
	}
	pm, tm := pointRe.FindStringSubmatch(card), thresholdYRe.FindStringSubmatch(card)
	if pm == nil || tm == nil {
		return fmt.Errorf("Disk used card has no plotted day: %s", card)
	}
	thresholdY, err := strconv.ParseFloat(tm[1], 64)
	if err != nil {
		return err
	}
	_, ys, _ := strings.Cut(strings.Fields(pm[1])[0], ",")
	pointY, err := strconv.ParseFloat(ys, 64)
	if err != nil {
		return err
	}
	// The chart is 90 high with a 2 unit margin; y(v) = 88 - v/top*86 and the
	// alert line is drawn at the default 90 percent.
	const alert = 90.0
	top := alert * 86 / (88 - thresholdY)
	got := (88 - pointY) * top / 86
	if math.Abs(got-float64(want)) > 1 {
		return fmt.Errorf("the disk chart plots %.1f percent, want %d", got, want)
	}
	return nil
}

func (w *diskUnknownWorld) trendsCPU(want int) error {
	card, ok := trendsLowerCards()["CPU"]
	if !ok {
		return fmt.Errorf("no CPU card on %s", activeTrends.rd.path)
	}
	if !strings.Contains(card, fmt.Sprintf(`<p class="metric-reading">%d%%</p>`, want)) {
		return fmt.Errorf("CPU card does not read %d%%: %s", want, card)
	}
	return nil
}

// takeSample samples the host and stores the sample, as the daemon does, so
// that the recorded sample is what a later reader of the history gets back.
func (w *diskUnknownWorld) takeSample() error {
	if !w.probeBlind {
		return fmt.Errorf("no probe set up")
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Now()
	sampled := web.NewHostSamplerFromProbe(blindProbe{}, "")()
	if err := store.SaveSample(ctx, domain.HistorySample{At: now, Host: sampled}); err != nil {
		return err
	}
	got, err := store.Samples(ctx, now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil {
		return err
	}
	if len(got) != 1 {
		return fmt.Errorf("store holds %d samples, want 1", len(got))
	}
	w.recorded = got[0].Host
	return nil
}

func (w *diskUnknownWorld) sampleMarksUnknown() error {
	if !w.recorded.DiskUnknown {
		return fmt.Errorf("recorded sample does not mark disk unknown: %+v", w.recorded)
	}
	if w.recorded.DiskPercent < 0 {
		return fmt.Errorf("recorded sample holds a negative disk %v", w.recorded.DiskPercent)
	}
	return nil
}

func (w *diskUnknownWorld) openSystem() error {
	if !w.probeBlind {
		return fmt.Errorf("no probe set up")
	}
	if _, err := w.system.openStore(); err != nil {
		return err
	}
	w.system.opts = []web.HandlerOption{web.WithHostResourcesSource(
		web.NewFakeHostResources(web.HostResources{DiskPercent: web.DiskUnknown, CPUPercent: 12}, nil))}
	if err := w.system.startServer(); err != nil {
		return err
	}
	return w.system.open("/system")
}

func (w *diskUnknownWorld) hostLine() (string, error) {
	_, rest, ok := strings.Cut(w.system.page, `<div class="host-line">`)
	if !ok {
		return "", fmt.Errorf("System page has no host Disk line")
	}
	line, _, _ := strings.Cut(rest, "</div>")
	return line, nil
}

func (w *diskUnknownWorld) systemDiskSays(want string) error {
	line, err := w.hostLine()
	if err != nil {
		return err
	}
	if !strings.Contains(line, `<span class="mono">`+want+`</span>`) {
		return fmt.Errorf("Disk line does not say %q: %s", want, line)
	}
	return nil
}

func (w *diskUnknownWorld) systemNoNegative() error {
	if m := negativePercent.FindString(text(w.system.page)); m != "" {
		return fmt.Errorf("System page shows %q", m)
	}
	if strings.Contains(w.system.page, `aria-label="Disk -`) {
		return fmt.Errorf("the disk meter's text alternative is negative")
	}
	return nil
}
