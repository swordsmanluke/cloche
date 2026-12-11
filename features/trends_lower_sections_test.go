package features_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// Step definitions for trends_lower_sections.feature. Steps this feature shares
// with trends_page.feature (opening the page, picking a period or workflow, the
// "Sample data" pill, page scrolling) are bound in trends_page_test.go and are
// deliberately not redefined here.

func init() { registerScenarios(initTrendsLowerSectionsScenarios) }

func initTrendsLowerSectionsScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		clear(trendsLowerRanBy)
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		server := trendsLowerDaemon.server
		trendsLowerDaemon.server, trendsLowerDaemon.config = nil, config.DaemonConfig{}
		if server == nil {
			return c, nil
		}
		return c, server.StopLoop(c, trendsLowerDaemon.project)
	})

	// L1: sample data.
	ctx.Step(`^the step performance table has columns for step, median time, sparkline, change, failure rate and tokens$`, trendsLowerStepColumns)
	ctx.Step(`^the step performance table lists the steps "([^"]*)", "([^"]*)", "([^"]*)", "([^"]*)" and "([^"]*)"$`, trendsLowerStepsListed)
	ctx.Step(`^a step is marked as a warning with "([^"]*)"$`, trendsLowerStepWarning)
	ctx.Step(`^the tokens by agent legend shows "([^"]*)" drawn in "([^"]*)"$`, trendsLowerLegendColour)
	ctx.Step(`^every sparkline and the tokens by agent chart is an image with a text label stating the fact$`, trendsLowerChartsLabelled)
	ctx.Step(`^these cards each show their sample reading, a chart with a dotted threshold line and a text label stating the fact:$`, trendsLowerSampleCards)
	ctx.Step(`^each engine capacity card carries a one-line note explaining what it measures$`, trendsLowerCapacityNotes)
	ctx.Step(`^the step performance section says "([^"]*)"$`, trendsLowerStepSubtitle)
	ctx.Step(`^no lower section still mentions 30 days$`, trendsLowerNoThirtyDays)

	// L1: real runs with nothing to show, and layout.
	ctx.Step(`^the project has finished runs that recorded no steps$`, trendsLowerRunsWithoutSteps)
	ctx.Step(`^the step performance, tokens by agent, engine capacity and host sections each say their history is still being collected and offer a next action$`, trendsLowerEmptyStates)
	ctx.Step(`^none of those sections shows a sample number$`, trendsLowerNoSampleNumbers)
	ctx.Step(`^the step performance table scrolls inside its own panel$`, trendsLowerStepTableScrolls)

	// L2: real step and agent numbers from stored runs.
	ctx.Step(`^the "([^"]*)" workflow has stored step runs with these median times:$`, trendsLowerStepTimes)
	ctx.Step(`^(\d+) in (\d+) "([^"]*)" runs in the last 30 days failed$`, trendsLowerStepFailures)
	ctx.Step(`^the "([^"]*)" workflow has stored step runs in the last 30 days$`, trendsLowerOtherWorkflow)
	ctx.Step(`^the step performance rows are grouped under "([^"]*)" and "([^"]*)"$`, trendsLowerGroupedUnder)
	ctx.Step(`^the step rows read:$`, trendsLowerStepRows)
	ctx.Step(`^the "([^"]*)" row shows a failure rate of "([^"]*)" and the tokens its stored runs used$`, trendsLowerFailureAndTokens)
	ctx.Step(`^project "([^"]*)" ran the "([^"]*)" workflow with agent "([^"]*)" (\d+) days ago$`, trendsLowerProjectRan)
	ctx.Step(`^the step performance table and the tokens by agent legend include both projects' work$`, trendsLowerBothProjects)
	ctx.Step(`^only the work of project "([^"]*)" is in the step performance table and the tokens by agent legend$`, trendsLowerOnlyProject)
	ctx.Step(`^the user picks the project "([^"]*)"$`, trendsLowerPickProject)
	ctx.Step(`^the user picks all projects and the workflow "([^"]*)"$`, trendsLowerPickAllProjectsWorkflow)
	ctx.Step(`^(\d+) tasks passed yesterday, each using these tokens per agent:$`, trendsLowerAgentTokens)
	ctx.Step(`^the tokens by agent legend reads "([^"]*)", "([^"]*)", "([^"]*)" and "([^"]*)"$`, trendsLowerLegendReads)
	ctx.Step(`^each agent's line differs from the others in colour$`, trendsLowerDistinctColours)
	ctx.Step(`^the "([^"]*)" and "([^"]*)" lines also differ in line style$`, trendsLowerDistinctStyles)

	// L2: capacity and host cards drawn from a stand-in history.
	ctx.Step(`^the dashboard's history holds these readings for the last 30 days:$`, trendsLowerHistoryReadings)
	ctx.Step(`^the "([^"]*)" card shows "([^"]*)"$`, trendsLowerCardShows)

	// L3: the daemon records history; thresholds are configurable.
	ctx.Step(`^the daemon has just started collecting history and has no readings yet$`, trendsLowerCollectionStarted)
	ctx.Step(`^a run has finished$`, trendsLowerRunFinished)
	ctx.Step(`^the engine capacity and host sections say since when history has been collected$`, trendsLowerSaysSince)
	ctx.Step(`^the daemon has been running for a few minutes$`, trendsLowerDaemonRuns)
	ctx.Step(`^the engine capacity and host cards show readings from this machine$`, trendsLowerMachineReadings)
	ctx.Step(`^the daemon is configured with these alert thresholds:$`, trendsLowerConfiguredThresholds)
	ctx.Step(`^the dashboard has recorded capacity and host history$`, trendsLowerRecordedHistory)
	ctx.Step(`^each of those cards draws its dotted line at the configured threshold$`, trendsLowerLinesAtThresholds)
}

// trendsLowerSection is the markup of one lower section of the open page.
func trendsLowerSection(name string) (string, error) {
	re := regexp.MustCompile(`(?s)<section [^>]*data-section="` + name + `">(.*?)</section>`)
	m := re.FindStringSubmatch(activeTrends.text())
	if m == nil {
		return "", fmt.Errorf("no %s section on %s", name, activeTrends.rd.path)
	}
	return m[1], nil
}

var trendsLowerSections = []string{"steps", "agents", "capacity", "host"}

var (
	trendsLowerStepRowRe = regexp.MustCompile(`(?s)<div class="row step-row" role="row" data-step="([^"]*)">(.*?)</div>`)
	trendsLowerMetricRe  = regexp.MustCompile(`(?s)<article class="metric" data-metric="([^"]*)">(.*?)</article>`)
	trendsLowerImageRe   = regexp.MustCompile(`<svg [^>]*role="img" aria-label="([^"]*)"`)
)

func trendsLowerStepColumns() error {
	sec, err := trendsLowerSection("steps")
	if err != nil {
		return err
	}
	var got []string
	for _, c := range regexp.MustCompile(`<span role="columnheader"[^>]*>([^<]*)</span>`).FindAllStringSubmatch(sec, -1) {
		got = append(got, c[1])
	}
	want := "Step|Median time|30-day trend|Change|Failure rate|Tokens"
	if strings.Join(got, "|") != want {
		return fmt.Errorf("columns are %v, want %s", got, want)
	}
	return nil
}

func trendsLowerStepsListed(a, b, c, d, e string) error {
	sec, err := trendsLowerSection("steps")
	if err != nil {
		return err
	}
	var got []string
	for _, m := range trendsLowerStepRowRe.FindAllStringSubmatch(sec, -1) {
		got = append(got, m[1])
	}
	if want := []string{a, b, c, d, e}; !slices.Equal(got, want) {
		return fmt.Errorf("steps are %v, want %v", got, want)
	}
	return nil
}

func trendsLowerStepWarning(change string) error {
	sec, err := trendsLowerSection("steps")
	if err != nil {
		return err
	}
	if !strings.Contains(sec, `<span class="pill p-warn">`+change+`</span>`) {
		return fmt.Errorf("no warning pill %q", change)
	}
	return nil
}

func trendsLowerLegendColour(legend, colour string) error {
	sec, err := trendsLowerSection("agents")
	if err != nil {
		return err
	}
	for _, li := range regexp.MustCompile(`(?s)<li data-agent="[^"]*">(.*?)</li>`).FindAllStringSubmatch(sec, -1) {
		if strings.Contains(li[1], "<span>"+legend+"</span>") {
			if !strings.Contains(li[1], `stroke="`+colour+`"`) {
				return fmt.Errorf("legend %q is not drawn in %s: %s", legend, colour, li[1])
			}
			return nil
		}
	}
	return fmt.Errorf("no legend entry %q", legend)
}

func trendsLowerChartsLabelled() error {
	steps, err := trendsLowerSection("steps")
	if err != nil {
		return err
	}
	rows := trendsLowerStepRowRe.FindAllStringSubmatch(steps, -1)
	if len(rows) == 0 {
		return fmt.Errorf("no step rows")
	}
	for _, row := range rows {
		m := trendsLowerImageRe.FindStringSubmatch(row[2])
		if m == nil || !strings.HasPrefix(m[1], row[1]+" median time over the last 30 days: ") {
			return fmt.Errorf("the %s sparkline is not an image stating the fact: %s", row[1], row[2])
		}
	}
	agents, err := trendsLowerSection("agents")
	if err != nil {
		return err
	}
	m := trendsLowerImageRe.FindStringSubmatch(agents)
	if m == nil || !strings.Contains(m[1], "claude 86k, codex 73k") {
		return fmt.Errorf("the tokens by agent chart is not an image stating the fact: %v", m)
	}
	return nil
}

// trendsLowerCards maps each capacity and host card's name to its markup.
func trendsLowerCards() map[string]string {
	cards := map[string]string{}
	for _, m := range trendsLowerMetricRe.FindAllStringSubmatch(activeTrends.text(), -1) {
		cards[m[1]] = m[2]
	}
	return cards
}

func trendsLowerSampleCards(table *godog.Table) error {
	cards := trendsLowerCards()
	for _, row := range table.Rows[1:] {
		name, reading := row.Cells[0].Value, row.Cells[1].Value
		card, ok := cards[name]
		if !ok {
			return fmt.Errorf("no card %q", name)
		}
		if !strings.Contains(card, `<p class="metric-reading">`+reading+`</p>`) {
			return fmt.Errorf("card %q does not read %q: %s", name, reading, card)
		}
		if !regexp.MustCompile(`<line class="threshold"[^>]*stroke-dasharray="2 3"`).MatchString(card) {
			return fmt.Errorf("card %q has no dotted threshold line", name)
		}
		m := trendsLowerImageRe.FindStringSubmatch(card)
		if m == nil || !strings.Contains(m[1], reading) {
			return fmt.Errorf("the %q chart does not state %q: %v", name, reading, m)
		}
	}
	return nil
}

func trendsLowerCapacityNotes() error {
	sec, err := trendsLowerSection("capacity")
	if err != nil {
		return err
	}
	cards := trendsLowerMetricRe.FindAllStringSubmatch(sec, -1)
	if len(cards) != 3 {
		return fmt.Errorf("%d engine capacity cards, want 3", len(cards))
	}
	for _, c := range cards {
		if !regexp.MustCompile(`<p class="metric-note">[^<\n]+</p>`).MatchString(c[2]) {
			return fmt.Errorf("card %q has no one-line note", c[1])
		}
	}
	return nil
}

func trendsLowerStepSubtitle(want string) error {
	sec, err := trendsLowerSection("steps")
	if err != nil {
		return err
	}
	if !strings.Contains(sec, `<span class="sec-count">`+want+`</span>`) {
		return fmt.Errorf("step performance does not say %q", want)
	}
	return nil
}

func trendsLowerNoThirtyDays() error {
	for _, name := range trendsLowerSections {
		sec, err := trendsLowerSection(name)
		if err != nil {
			return err
		}
		if m := regexp.MustCompile(`30 days|30-day|30 before`).FindString(sec); m != "" {
			return fmt.Errorf("the %s section still says %q", name, m)
		}
	}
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

func trendsLowerEmptyStates() error {
	for _, name := range trendsLowerSections {
		sec, err := trendsLowerSection(name)
		if err != nil {
			return err
		}
		if !strings.Contains(sec, "history") || !strings.Contains(sec, "is still being collected.") {
			return fmt.Errorf("the %s section does not say its history is being collected: %s", name, sec)
		}
		if !strings.Contains(sec, `<a class="lnk" href="/`) {
			return fmt.Errorf("the %s section offers no next action", name)
		}
	}
	return nil
}

func trendsLowerNoSampleNumbers() error {
	for _, name := range trendsLowerSections {
		sec, err := trendsLowerSection(name)
		if err != nil {
			return err
		}
		// Besides the title's period, an empty section has no figures at all.
		body := regexp.MustCompile(`(?s)<h2.*?</h2>`).ReplaceAllString(sec, "")
		body = regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, "")
		if regexp.MustCompile(`\d`).MatchString(body) || strings.Contains(sec, "<svg") {
			return fmt.Errorf("the %s section shows figures: %s", name, sec)
		}
	}
	return nil
}

func trendsLowerStepTableScrolls() error {
	if !regexp.MustCompile(`class="panel trends-steps"[^>]*>\s*<div class="row step-row trends-head"`).MatchString(activeTrends.rd.page) {
		return fmt.Errorf("step rows are not inside their panel")
	}
	if err := activeTrends.rd.wantDeclared(".rd .panel", "overflow-x", "auto"); err != nil {
		return err
	}
	return activeTrends.rd.wantDeclared(".rd .step-row", "--row-min", "760px")
}

// ---- L2: real step and agent numbers from stored runs ----

// trendsLowerSeed is what a scenario's Givens collect before the runs are
// stored by its last one.
var trendsLowerSeed struct {
	workflow      string
	times         [][3]string // step, median before, median now
	failed, outOf int
	failingStep   string
}

// trendsLowerCapture is one step execution of a seeded run.
type trendsLowerCapture struct {
	step, result, agent string
	took                time.Duration
	tokens              int64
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

func trendsLowerStepTimes(workflow string, table *godog.Table) error {
	trendsLowerSeed.workflow, trendsLowerSeed.times = workflow, nil
	for _, row := range table.Rows[1:] {
		trendsLowerSeed.times = append(trendsLowerSeed.times,
			[3]string{row.Cells[0].Value, row.Cells[1].Value, row.Cells[2].Value})
	}
	return nil
}

func trendsLowerStepFailures(failed, outOf int, step string) error {
	trendsLowerSeed.failed, trendsLowerSeed.outOf, trendsLowerSeed.failingStep = failed, outOf, step
	return nil
}

// trendsLowerOtherWorkflow stores the scenario's runs: outOf runs 45 days ago
// and outOf runs 5 days ago, each step taking its period's median time and
// each "implement" execution using 1500 tokens, then one run of the other
// workflow.
func trendsLowerOtherWorkflow(other string) error {
	for period, daysAgo := range []int{45, 5} {
		for i := 0; i < trendsLowerSeed.outOf; i++ {
			var captures []trendsLowerCapture
			for _, row := range trendsLowerSeed.times {
				took, err := time.ParseDuration(strings.ReplaceAll(row[1+period], " ", ""))
				if err != nil {
					return err
				}
				c := trendsLowerCapture{step: row[0], result: "success", took: took}
				if period == 1 && row[0] == trendsLowerSeed.failingStep && i < trendsLowerSeed.failed {
					c.result = "fail"
				}
				if row[0] == "implement" {
					c.agent, c.tokens = "claude", 1500
				}
				captures = append(captures, c)
			}
			id := fmt.Sprintf("times-%d-%d", period, i)
			if err := trendsLowerStoreRun(id, "app", trendsLowerSeed.workflow, daysAgo, captures); err != nil {
				return err
			}
		}
	}
	if err := trendsLowerStoreRun("other", "app", other, 4,
		[]trendsLowerCapture{{step: "publish", result: "success", took: time.Minute}}); err != nil {
		return err
	}
	return activeTrends.rd.startServer()
}

func trendsLowerGroupedUnder(first, second string) error {
	sec, err := trendsLowerSection("steps")
	if err != nil {
		return err
	}
	var got []string
	for _, m := range regexp.MustCompile(`data-workflow="([^"]*)"`).FindAllStringSubmatch(sec, -1) {
		got = append(got, m[1])
	}
	if want := []string{first, second}; !slices.Equal(got, want) {
		return fmt.Errorf("workflow groups are %v, want %v", got, want)
	}
	return nil
}

// trendsLowerRows maps each listed step to its row's markup.
func trendsLowerRows() (map[string]string, error) {
	sec, err := trendsLowerSection("steps")
	if err != nil {
		return nil, err
	}
	rows := map[string]string{}
	for _, m := range trendsLowerStepRowRe.FindAllStringSubmatch(sec, -1) {
		rows[m[1]] = m[2]
	}
	return rows, nil
}

func trendsLowerStepRows(table *godog.Table) error {
	rows, err := trendsLowerRows()
	if err != nil {
		return err
	}
	for _, want := range table.Rows[1:] {
		step, median := want.Cells[0].Value, want.Cells[1].Value
		change, tone := want.Cells[2].Value, want.Cells[3].Value
		row := rows[step]
		if !strings.Contains(row, `<span role="cell" class="num">`+median+`</span>`) ||
			!strings.Contains(row, `<span class="pill p-`+tone+`">`+change+`</span>`) {
			return fmt.Errorf("the %s row does not read %s, %s (%s): %q", step, median, change, tone, row)
		}
	}
	return nil
}

// trendsLowerFailureAndTokens: the last 30 days hold 4 executions of 1500
// tokens each.
func trendsLowerFailureAndTokens(step, rate string) error {
	rows, err := trendsLowerRows()
	if err != nil {
		return err
	}
	var got []string
	for _, m := range regexp.MustCompile(`<span role="cell" class="num">([^<]*)</span>`).FindAllStringSubmatch(rows[step], -1) {
		got = append(got, m[1])
	}
	if len(got) != 3 || got[1] != rate || got[2] != "6k" {
		return fmt.Errorf("the %s row shows %v, want failure rate %s and 6k tokens", step, got, rate)
	}
	return nil
}

// trendsLowerRanBy remembers what each project of the pickers scenario ran.
var trendsLowerRanBy = map[string]struct{ step, agent string }{}

func trendsLowerProjectRan(project, workflow, agent string, daysAgo int) error {
	step := workflow + "-step"
	trendsLowerRanBy[project] = struct{ step, agent string }{step, agent}
	if err := trendsLowerStoreRun(project+"-run", project, workflow, daysAgo,
		[]trendsLowerCapture{{step: step, result: "success", agent: agent, took: time.Minute, tokens: 1000}}); err != nil {
		return err
	}
	// The server starts when the page is opened, once both projects are stored.
	if len(trendsLowerRanBy) == 2 {
		return activeTrends.rd.startServer()
	}
	return nil
}

// trendsLowerShows checks that the step table and the agent legend hold
// exactly the work of the named projects.
func trendsLowerShows(projects ...string) error {
	rows, err := trendsLowerRows()
	if err != nil {
		return err
	}
	agents, err := trendsLowerSection("agents")
	if err != nil {
		return err
	}
	for project, ran := range trendsLowerRanBy {
		want := slices.Contains(projects, project)
		if _, got := rows[ran.step]; got != want {
			return fmt.Errorf("%s: step %s listed = %v, want %v", activeTrends.rd.path, ran.step, got, want)
		}
		if got := strings.Contains(agents, `<li data-agent="`+ran.agent+`">`); got != want {
			return fmt.Errorf("%s: agent %s in the legend = %v, want %v", activeTrends.rd.path, ran.agent, got, want)
		}
	}
	return nil
}

func trendsLowerBothProjects() error { return trendsLowerShows("alpha", "beta") }

func trendsLowerOnlyProject(project string) error { return trendsLowerShows(project) }

func trendsLowerPickProject(project string) error { return activeTrends.pick(project) }

func trendsLowerPickAllProjectsWorkflow(workflow string) error {
	if err := activeTrends.pick("All projects"); err != nil {
		return err
	}
	return activeTrends.pick(workflow)
}

func trendsLowerAgentTokens(tasks int, table *godog.Table) error {
	var captures []trendsLowerCapture
	for _, row := range table.Rows[1:] {
		tokens, err := strconv.ParseInt(row.Cells[1].Value, 10, 64)
		if err != nil {
			return err
		}
		agent := row.Cells[0].Value
		c := trendsLowerCapture{step: "step-" + strconv.Itoa(len(captures)), result: "success", agent: agent, took: time.Minute, tokens: tokens}
		if agent == "not recorded" {
			c.agent = ""
		}
		captures = append(captures, c)
	}
	for i := 0; i < tasks; i++ {
		if err := trendsLowerStoreRun(fmt.Sprintf("agents-%d", i), "app", "develop", 1, captures); err != nil {
			return err
		}
	}
	return activeTrends.rd.startServer()
}

// trendsLowerLegend lists the legend entries and each agent's stroke colour
// and dash pattern.
func trendsLowerLegend() (texts []string, colours, dashes map[string]string, err error) {
	sec, err := trendsLowerSection("agents")
	if err != nil {
		return nil, nil, nil, err
	}
	colours, dashes = map[string]string{}, map[string]string{}
	re := regexp.MustCompile(`(?s)<li data-agent="([^"]*)">.*?stroke="([^"]*)" stroke-width="2"(?: stroke-dasharray="([^"]*)")?.*?<span>([^<]*)</span></li>`)
	for _, m := range re.FindAllStringSubmatch(sec, -1) {
		colours[m[1]], dashes[m[1]] = m[2], m[3]
		texts = append(texts, m[4])
	}
	return texts, colours, dashes, nil
}

func trendsLowerLegendReads(a, b, c, d string) error {
	got, _, _, err := trendsLowerLegend()
	if err != nil {
		return err
	}
	if want := []string{a, b, c, d}; !slices.Equal(got, want) {
		return fmt.Errorf("legend reads %q, want %q", got, want)
	}
	return nil
}

func trendsLowerDistinctColours() error {
	_, colours, _, err := trendsLowerLegend()
	if err != nil {
		return err
	}
	seen := map[string]string{}
	for agent, colour := range colours {
		if other, ok := seen[colour]; ok {
			return fmt.Errorf("%s and %s are both drawn in %s", agent, other, colour)
		}
		seen[colour] = agent
	}
	if len(seen) != 4 {
		return fmt.Errorf("%d line colours, want 4", len(seen))
	}
	return nil
}

func trendsLowerDistinctStyles(a, b string) error {
	_, _, dashes, err := trendsLowerLegend()
	if err != nil {
		return err
	}
	// claude and codex are solid (no dash pattern).
	if dashes[a] == "" || dashes[b] == "" || dashes[a] == dashes[b] || dashes["claude"] != "" || dashes["codex"] != "" {
		return fmt.Errorf("line styles are %q", dashes)
	}
	return nil
}

// ---- L2: capacity and host cards drawn from a stand-in history ----

// fakeHistoryStore is a ports.HistoryStore holding fixed samples.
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

func trendsLowerCardShows(name, want string) error {
	card, ok := trendsLowerCards()[name]
	if !ok {
		return fmt.Errorf("no card %q on %s", name, activeTrends.rd.path)
	}
	if !strings.Contains(card, `<p class="metric-reading">`+want) {
		return fmt.Errorf("card %q does not show %q: %s", name, want, card)
	}
	return nil
}

// ---- L3: the daemon records history; thresholds are configurable ----

// trendsLowerDaemon is the recording side of the daemon of the scenario: a real
// server with an idle orchestration loop, sampled into the dashboard's store.
var trendsLowerDaemon struct {
	server   *adaptgrpc.ClocheServer
	recorder history.Recorder
	project  string
	since    time.Time
	config   config.DaemonConfig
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

func trendsLowerSaysSince() error {
	since := "is still being collected, since " + trendsLowerDaemon.since.Format("Jan 2, 2006 at 15:04") + "."
	for _, name := range []string{"capacity", "host"} {
		sec, err := trendsLowerSection(name)
		if err != nil {
			return err
		}
		if !strings.Contains(sec, since) {
			return fmt.Errorf("the %s section does not say %q: %s", name, since, sec)
		}
	}
	return nil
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

func trendsLowerMachineReadings() error {
	for card, want := range map[string]string{"Slots busy": "0.0 of 2", "Queue depth": "0, average 0.0", "Wait for a slot": "0s"} {
		if err := trendsLowerCardShows(card, want); err != nil {
			return err
		}
	}
	machine := web.NewHostSampler(activeTrends.dir)()
	cards := trendsLowerCards()
	// Disk and memory move little between the samples and now.
	for card, want := range map[string]float64{"Disk used": machine.DiskPercent, "Memory used": machine.MemoryPercent} {
		m := regexp.MustCompile(`<p class="metric-reading">(\d+)%`).FindStringSubmatch(cards[card])
		if m == nil {
			return fmt.Errorf("card %q has no reading: %q", card, cards[card])
		}
		got, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return err
		}
		if want <= 0 || math.Abs(got-want) > 10 {
			return fmt.Errorf("card %q reads %v%%, this machine %v%%", card, got, want)
		}
	}
	for _, card := range []string{"CPU", "Load"} {
		if !strings.Contains(cards[card], "<polyline ") {
			return fmt.Errorf("card %q draws no readings: %q", card, cards[card])
		}
	}
	return nil
}

var trendsLowerThresholdKeys = map[string]string{"Disk used": "disk_alert_percent", "CPU": "cpu_alert_percent",
	"Memory used": "memory_alert_percent", "Wait for a slot": "wait_alert"}

var trendsLowerThresholds map[string]string // card -> configured threshold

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

func trendsLowerLinesAtThresholds() error {
	cards := trendsLowerCards()
	line := regexp.MustCompile(`<line class="threshold" [^>]*y1="([^"]*)"`)
	for card, value := range trendsLowerThresholds {
		// The chart is 90 high and scaled to 1.1 times the reading above.
		at, peak, text := 0.0, 100.0, "alert at "+value
		if percent, isPercent := strings.CutSuffix(value, "%"); isPercent {
			v, err := strconv.ParseFloat(percent, 64)
			if err != nil {
				return err
			}
			at = v
		} else {
			d, err := time.ParseDuration(value)
			if err != nil {
				return err
			}
			at, peak, text = d.Seconds(), (20 * time.Minute).Seconds(), value+" wait threshold"
		}
		want := strconv.FormatFloat(math.Round((88-at/(peak*1.1)*86)*10)/10, 'f', -1, 64)
		m := line.FindStringSubmatch(cards[card])
		if m == nil || m[1] != want {
			return fmt.Errorf("card %q draws its line at %v, want y=%s for %s: %q", card, m, want, value, cards[card])
		}
		if !strings.Contains(cards[card], text) {
			return fmt.Errorf("card %q does not say %q: %q", card, text, cards[card])
		}
	}
	return nil
}
