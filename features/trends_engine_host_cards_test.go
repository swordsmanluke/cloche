package features_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/history"
)

// Step definitions for trends_engine_host_cards.feature. Steps this feature shares
// with trends_page.feature (opening the page, picking a period or workflow, the
// "Sample data" pill, page scrolling) are bound in trends_page_test.go and are
// deliberately not redefined here.

func init() { registerScenarios(initTrendsEngineHostScenarios) }

func initTrendsEngineHostScenarios(ctx *godog.ScenarioContext) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		server := trendsLowerDaemon.server
		trendsLowerDaemon.server, trendsLowerDaemon.config = nil, config.DaemonConfig{}
		if server == nil {
			return c, nil
		}
		return c, server.StopLoop(c, trendsLowerDaemon.project)
	})

	ctx.Step(`^these cards each show their sample reading, a chart with a dotted threshold line and a text label stating the fact:$`, trendsLowerSampleCards)
	ctx.Step(`^the project has finished runs that recorded no steps$`, trendsLowerRunsWithoutSteps)
	ctx.Step(`^the engine capacity and host cards each say their history is still being collected and offer a next action$`, trendsLowerEmptyStates)
	ctx.Step(`^none of those cards shows a sample number$`, trendsLowerNoSampleNumbers)
	ctx.Step(`^the user picks the project "([^"]*)"$`, func(project string) error { return activeTrends.pick(project) })
	ctx.Step(`^the dashboard's history holds these readings for the last 30 days:$`, trendsLowerHistoryReadings)
	ctx.Step(`^the "([^"]*)" card shows "([^"]*)"$`, trendsLowerCardShows)
	ctx.Step(`^the daemon has just started collecting history and has no readings yet$`, trendsLowerCollectionStarted)
	ctx.Step(`^a run has finished$`, trendsLowerRunFinished)
	ctx.Step(`^the engine capacity and host cards say since when history has been collected$`, trendsLowerSaysSince)
	ctx.Step(`^the daemon has been running for a few minutes$`, trendsLowerDaemonRuns)
	ctx.Step(`^the engine capacity and host cards show readings from this machine$`, trendsLowerMachineReadings)
	ctx.Step(`^the daemon is configured with these alert thresholds:$`, trendsLowerConfiguredThresholds)
	ctx.Step(`^the dashboard has recorded capacity and host history$`, trendsLowerRecordedHistory)
	ctx.Step(`^each of those cards draws its dotted line at the configured threshold$`, trendsLowerLinesAtThresholds)
}

// The overview's cards, as markup of the open page by their label.
var trendsLowerCardRe = regexp.MustCompile(`(?s)<article class="tcard" data-measure="[^"]*" data-state="([^"]*)" data-kpi="([^"]*)">(.*?)</article>`)

type trendsLowerCard struct{ state, markup string }

func trendsLowerCards() map[string]trendsLowerCard {
	cards := map[string]trendsLowerCard{}
	for _, m := range trendsLowerCardRe.FindAllStringSubmatch(activeTrends.text(), -1) {
		cards[m[2]] = trendsLowerCard{m[1], m[3]}
	}
	return cards
}

func (c trendsLowerCard) reading() string {
	m := regexp.MustCompile(`kpi-value">([^<]*)<`).FindStringSubmatch(c.markup)
	if m == nil {
		return ""
	}
	return m[1]
}

var (
	trendsLowerImageRe    = regexp.MustCompile(`<svg [^>]*role="img" aria-label="([^"]*)"`)
	trendsLowerEngineHost = []string{"Engine capacity", "Disk used", "CPU", "Memory used", "Load average"}
)

func trendsLowerSampleCards(table *godog.Table) error {
	cards := trendsLowerCards()
	for _, row := range table.Rows[1:] {
		name, reading := row.Cells[0].Value, row.Cells[1].Value
		card, ok := cards[name]
		if !ok {
			return fmt.Errorf("no card %q", name)
		}
		if !strings.HasPrefix(card.reading(), reading) {
			return fmt.Errorf("card %q does not read %q: %s", name, reading, card.markup)
		}
		if !regexp.MustCompile(`<line class="threshold"[^>]*stroke-dasharray="2 3"`).MatchString(card.markup) {
			return fmt.Errorf("card %q has no dotted threshold line", name)
		}
		m := trendsLowerImageRe.FindStringSubmatch(card.markup)
		if m == nil || !strings.Contains(m[1], strings.Fields(reading)[0]) {
			return fmt.Errorf("the %q chart does not state %q: %v", name, reading, m)
		}
	}
	return nil
}

func trendsLowerEmptyStates() error {
	cards := trendsLowerCards()
	for _, name := range trendsLowerEngineHost {
		c, ok := cards[name]
		if !ok {
			return fmt.Errorf("no card %q", name)
		}
		if c.state != "empty" || !strings.Contains(c.markup, "History is still being collected") {
			return fmt.Errorf("card %q does not say its history is being collected: %s", name, c.markup)
		}
		if !regexp.MustCompile(`class="lnk tcard-action" href="/`).MatchString(c.markup) {
			return fmt.Errorf("card %q offers no next action", name)
		}
	}
	return nil
}

func trendsLowerNoSampleNumbers() error {
	cards := trendsLowerCards()
	for _, name := range trendsLowerEngineHost {
		c := cards[name]
		if c.reading() != "—" || strings.Contains(c.markup, "<polyline ") || strings.Contains(c.markup, "<line ") {
			return fmt.Errorf("card %q shows figures: %s", name, c.markup)
		}
	}
	return nil
}

// trendsLowerStoreRun stores a passed run of a project that finished daysAgo
// days ago, with its step captures. The project is a directory named project
// under the scenario's temporary directory.
func trendsLowerStoreRun(id, project, workflow string, daysAgo int, captures []trendsLowerCapture) error {
	if activeTrends.dir == "" {
		dir, err := os.MkdirTemp("", "trends-projects-")
		if err != nil {
			return err
		}
		activeTrends.dir = dir
	}
	store, err := activeTrends.rd.openStore()
	if err != nil {
		return err
	}
	ctx := context.Background()
	r := domain.NewRun(id, workflow)
	r.ProjectDir, r.TaskID, r.State = filepath.Join(activeTrends.dir, project), "task-"+id, domain.RunStateSucceeded
	r.CompletedAt = time.Now().AddDate(0, 0, -daysAgo)
	r.StartedAt = r.CompletedAt.Add(-time.Hour)
	if err := store.CreateRun(ctx, r); err != nil {
		return err
	}
	for _, c := range captures {
		exec := &domain.StepExecution{StepName: c.step, Result: c.result,
			StartedAt: r.StartedAt, CompletedAt: r.StartedAt.Add(c.took)}
		if c.tokens > 0 {
			exec.Usage = &domain.TokenUsage{InputTokens: c.tokens, AgentName: c.agent}
		}
		if err := store.SaveCapture(ctx, id, exec); err != nil {
			return err
		}
	}
	return nil
}

// trendsLowerHistoryReadings stores a finished run per project (so the Project
// picker lists it) and one sample a day for the last 30 days.
func trendsLowerHistoryReadings(table *godog.Table) error {
	var projects []domain.ProjectSample
	var disk float64
	for i, row := range table.Rows[1:] {
		project := row.Cells[0].Value
		busy, err := strconv.Atoi(row.Cells[1].Value)
		if err != nil {
			return err
		}
		if disk, err = strconv.ParseFloat(strings.TrimSuffix(row.Cells[2].Value, "%"), 64); err != nil {
			return err
		}
		if err := trendsLowerStoreRun(fmt.Sprintf("history-%d", i), project, "develop", 1, nil); err != nil {
			return err
		}
		projects = append(projects, domain.ProjectSample{
			ProjectDir: filepath.Join(activeTrends.dir, project), SlotsBusy: busy, SlotLimit: 5})
	}
	var history fakeHistoryStore
	for daysAgo := 29; daysAgo >= 0; daysAgo-- {
		history = append(history, domain.HistorySample{At: time.Now().AddDate(0, 0, -daysAgo),
			Projects: projects, Host: domain.HostSample{DiskPercent: disk}})
	}
	activeTrends.rd.opts = []web.HandlerOption{web.WithHistoryStore(history)}
	return activeTrends.rd.startServer()
}

// trendsLowerCollectionStarted enables a loop with nothing to do for project
// "app" and starts the recorder without taking a sample.
func trendsLowerCollectionStarted() error {
	dir, err := os.MkdirTemp("", "trends-projects-")
	if err != nil {
		return err
	}
	activeTrends.dir = dir
	project := filepath.Join(dir, "app")
	if err := os.MkdirAll(filepath.Join(project, ".cloche"), 0o755); err != nil {
		return err
	}
	workflows := `workflow list-tasks {
  host {}
  step list { run = "true" results = [success, fail] }
  list:success -> done
  list:fail -> abort
}
workflow main {
  host {}
  step work { run = "true" results = [success, fail] }
  work:success -> done
  work:fail -> abort
}
`
	if err := os.WriteFile(filepath.Join(project, ".cloche", "host.cloche"), []byte(workflows), 0o644); err != nil {
		return err
	}
	store, err := activeTrends.rd.openStore()
	if err != nil {
		return err
	}
	server := adaptgrpc.NewClocheServerWithCaptures(store, store, nil, "unused")
	if _, err := server.EnableLoop(context.Background(), &pb.EnableLoopRequest{ProjectDir: project, MaxConcurrent: 2}); err != nil {
		return err
	}
	trendsLowerDaemon.server, trendsLowerDaemon.project, trendsLowerDaemon.since = server, project, time.Now()
	trendsLowerDaemon.recorder = history.Recorder{Store: store, Engine: server.EngineSample, Host: web.NewHostSampler(dir)}
	if err := trendsLowerDaemon.recorder.Start(context.Background(), trendsLowerDaemon.since); err != nil {
		return err
	}
	activeTrends.rd.opts = []web.HandlerOption{web.WithHistoryStore(store)}
	return nil
}

func trendsLowerRunFinished() error {
	if err := trendsLowerStoreRun("finished", "app", "develop", 0, nil); err != nil {
		return err
	}
	return activeTrends.rd.startServer()
}

func trendsLowerDaemonRuns() error {
	for minutesAgo := 2; minutesAgo >= 0; minutesAgo-- {
		at := time.Now().Add(-time.Duration(minutesAgo) * time.Minute)
		if err := trendsLowerDaemon.recorder.Sample(context.Background(), at); err != nil {
			return err
		}
	}
	return nil
}

// trendsLowerConfiguredThresholds writes the thresholds to a daemon config
// file and reads them back the way cloched does.
func trendsLowerConfiguredThresholds(table *godog.Table) error {
	dir, err := os.MkdirTemp("", "trends-projects-")
	if err != nil {
		return err
	}
	activeTrends.dir = dir
	trendsLowerThresholds = map[string]string{}
	text := "[daemon]\n"
	for _, row := range table.Rows[1:] {
		card, value := row.Cells[0].Value, row.Cells[1].Value
		key, ok := trendsLowerThresholdKeys[card]
		if !ok {
			return fmt.Errorf("no config key for card %q", card)
		}
		trendsLowerThresholds[card] = value
		if percent, isPercent := strings.CutSuffix(value, "%"); isPercent {
			text += key + " = " + percent + "\n"
		} else {
			text += key + " = " + strconv.Quote(value) + "\n"
		}
	}
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return err
	}
	cfg, err := config.LoadGlobalFrom(path)
	if err != nil {
		return err
	}
	trendsLowerDaemon.config = cfg.Daemon
	return nil
}

// trendsLowerRunsWithoutSteps stores finished runs and no step captures.
func trendsLowerRunsWithoutSteps() error {
	dir, err := os.MkdirTemp("", "trends-project-")
	if err != nil {
		return err
	}
	activeTrends.dir = dir
	for i, d := range []int{1, 2, 3} {
		if err := activeTrends.seedRun(fmt.Sprintf("nosteps-%d", i), fmt.Sprintf("N-%d", i), domain.RunStateSucceeded, d); err != nil {
			return err
		}
	}
	return activeTrends.rd.startServer()
}

type fakeHistoryStore []domain.HistorySample

func (f fakeHistoryStore) Samples(_ context.Context, from, to time.Time) ([]domain.HistorySample, error) {
	var out []domain.HistorySample
	for _, s := range f {
		if !s.At.Before(from) && s.At.Before(to) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f fakeHistoryStore) CollectingSince(context.Context) (time.Time, error) {
	return time.Time{}, nil
}

// trendsLowerDaemon is the recording side of the daemon of the scenario: a real
// server with an idle orchestration loop, sampled into the dashboard's store.
var trendsLowerDaemon struct {
	server   *adaptgrpc.ClocheServer
	recorder history.Recorder
	project  string
	since    time.Time
	config   config.DaemonConfig
}

// trendsLowerCapture is one step execution of a seeded run.
type trendsLowerCapture struct {
	step, result, agent string
	took                time.Duration
	tokens              int64
}

var trendsLowerThresholdKeys = map[string]string{"Disk used": "disk_alert_percent", "CPU": "cpu_alert_percent",
	"Memory used": "memory_alert_percent"}

var trendsLowerThresholds map[string]string // card -> configured threshold

// trendsLowerRecordedHistory stores readings above every threshold, so that
// each chart's scale puts its dotted line at a height that depends on it.
func trendsLowerRecordedHistory() error {
	if err := trendsLowerStoreRun("recorded", "app", "develop", 0, nil); err != nil {
		return err
	}
	store, err := activeTrends.rd.openStore()
	if err != nil {
		return err
	}
	if err := store.SaveSample(context.Background(), domain.HistorySample{At: time.Now(),
		Host: domain.HostSample{DiskPercent: 100, CPUPercent: 100, MemoryPercent: 100, Load: 1},
		Projects: []domain.ProjectSample{{ProjectDir: filepath.Join(activeTrends.dir, "app"), SlotsBusy: 1,
			SlotLimit: 2, Waits: []time.Duration{20 * time.Minute}}}}); err != nil {
		return err
	}
	cfg := trendsLowerDaemon.config
	activeTrends.rd.opts = []web.HandlerOption{web.WithHistoryStore(store),
		web.WithEngineStatusConfig(web.EngineStatusConfig{DiskAlertPercent: cfg.DiskAlertPercent}),
		web.WithTrendsThresholds(web.ThresholdsFromConfig(cfg))}
	return activeTrends.rd.startServer()
}

func trendsLowerCardShows(name, want string) error {
	card, ok := trendsLowerCards()[name]
	if !ok {
		return fmt.Errorf("no card %q on %s", name, activeTrends.rd.path)
	}
	if !strings.HasPrefix(card.reading(), want) {
		return fmt.Errorf("card %q does not show %q: %s", name, want, card.markup)
	}
	return nil
}

func trendsLowerSaysSince() error {
	since := "History is still being collected, since " + trendsLowerDaemon.since.Format("Jan 2, 2006 at 15:04")
	cards := trendsLowerCards()
	for _, name := range trendsLowerEngineHost {
		if !strings.Contains(cards[name].markup, since) {
			return fmt.Errorf("card %q does not say %q: %s", name, since, cards[name].markup)
		}
	}
	return nil
}

func trendsLowerMachineReadings() error {
	if err := trendsLowerCardShows("Engine capacity", "0.0 of 2"); err != nil {
		return err
	}
	machine := web.NewHostSampler(activeTrends.dir)()
	cards := trendsLowerCards()
	// Disk and memory move little between the samples and now.
	for card, want := range map[string]float64{"Disk used": machine.DiskPercent, "Memory used": machine.MemoryPercent} {
		m := regexp.MustCompile(`^(\d+)%`).FindStringSubmatch(cards[card].reading())
		if m == nil {
			return fmt.Errorf("card %q has no reading: %q", card, cards[card].markup)
		}
		got, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return err
		}
		if want <= 0 || math.Abs(got-want) > 10 {
			return fmt.Errorf("card %q reads %v%%, this machine %v%%", card, got, want)
		}
	}
	for _, card := range []string{"CPU", "Load average"} {
		if cards[card].state != "ok" {
			return fmt.Errorf("card %q draws no readings: %q", card, cards[card].markup)
		}
	}
	return nil
}

func trendsLowerLinesAtThresholds() error {
	cards := trendsLowerCards()
	line := regexp.MustCompile(`<line class="threshold" [^>]*y1="([^"]*)"`)
	for card, value := range trendsLowerThresholds {
		// The chart is 50 high with 4 of room, scaled to the reading of 100 above.
		percent, _ := strings.CutSuffix(value, "%")
		at, err := strconv.ParseFloat(percent, 64)
		if err != nil {
			return err
		}
		want := strconv.FormatFloat(math.Round((46-at/100*42)*10)/10, 'f', -1, 64)
		m := line.FindStringSubmatch(cards[card].markup)
		if m == nil || m[1] != want {
			return fmt.Errorf("card %q draws its line at %v, want y=%s for %s: %q", card, m, want, value, cards[card].markup)
		}
	}
	return nil
}
