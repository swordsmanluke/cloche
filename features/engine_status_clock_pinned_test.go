package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initEngineStatusClockPinnedScenarios) }

type engineClockWorld struct {
	file string
	src  string
	out  string
	err  error
}

var noonHelperRe = regexp.MustCompile(`(?s)func noonToday\(\) time\.Time \{(.*?)\n\}`)

func initEngineStatusClockPinnedScenarios(ctx *godog.ScenarioContext) {
	w := &engineClockWorld{}
	ctx.Step(`^the engine status test file ([^ ]+)$`, func(path string) error {
		w.file = path
		out, err := os.ReadFile("../" + path)
		if err != nil {
			return fmt.Errorf("read %s: %v", path, err)
		}
		w.src = string(out)
		return nil
	})
	ctx.Step(`^its tracked source is searched for wall-clock reads$`, func() error {
		out, err := exec.Command("git", "-C", "..", "grep", "-n", "-E", `time\.(Now|Since|Until)\(`, "--", w.file).CombinedOutput()
		if err != nil && len(out) > 0 {
			return fmt.Errorf("git grep: %v: %s", err, out)
		}
		w.out = strings.TrimSpace(string(out))
		return nil
	})
	ctx.Step(`^the only wall-clock read is the helper that builds a mid-day time for today$`, func() error {
		lines := strings.Split(w.out, "\n")
		if w.out == "" || len(lines) != 1 {
			return fmt.Errorf("want exactly one wall-clock read, got %d:\n%s", len(lines), w.out)
		}
		m := noonHelperRe.FindStringSubmatch(w.src)
		if m == nil {
			return fmt.Errorf("helper noonToday not found in %s", w.file)
		}
		if !strings.Contains(m[1], "time.Now()") {
			return fmt.Errorf("the wall-clock read is not inside noonToday:\n%s", w.out)
		}
		if !regexp.MustCompile(`time\.Date\(.*, 12, 0, 0, 0,`).MatchString(m[1]) {
			return fmt.Errorf("noonToday does not build 12:00 today:\n%s", m[1])
		}
		return nil
	})
	ctx.Step(`^the default clock of a new engine world is that mid-day time$`, func() error {
		if !regexp.MustCompile(`(?s)func newEngineWorld\(.*?now:\s*noonToday\(\)`).MatchString(w.src) {
			return fmt.Errorf("newEngineWorld does not default now to noonToday()")
		}
		return nil
	})

	var clock time.Time
	ctx.Step(`^the pinned clock is evaluated at 00:15 UTC$`, func() error {
		m := noonHelperRe.FindStringSubmatch(w.src)
		if m == nil {
			return fmt.Errorf("helper noonToday not found in %s", w.file)
		}
		dm := regexp.MustCompile(`time\.Date\(\w+\.Year\(\), \w+\.Month\(\), \w+\.Day\(\), (\d+), (\d+), (\d+), (\d+),`).FindStringSubmatch(m[1])
		if dm == nil {
			return fmt.Errorf("noonToday is not built from today's year/month/day:\n%s", m[1])
		}
		h, _ := strconv.Atoi(dm[1])
		mi, _ := strconv.Atoi(dm[2])
		s, _ := strconv.Atoi(dm[3])
		ns, _ := strconv.Atoi(dm[4])
		now := time.Date(2026, 12, 13, 0, 15, 0, 0, time.UTC)
		clock = time.Date(now.Year(), now.Month(), now.Day(), h, mi, s, ns, now.Location())
		return nil
	})
	ctx.Step(`^runs seeded 30 minutes before the clock still fall on the same day as the clock$`, func() error {
		seeded := clock.Add(-30 * time.Minute)
		if seeded.Format("2006-01-02") != clock.Format("2006-01-02") {
			return fmt.Errorf("seeded %s falls on a different day than clock %s", seeded, clock)
		}
		if clock.Day() != 13 {
			return fmt.Errorf("pinned clock %s left the evaluated day", clock)
		}
		return nil
	})

	ctx.Step(`^the engine status tests are run$`, func() error {
		cmd := exec.Command("go", "test", "-count=1", "-run", "EngineStatus|BuildStrip", "./internal/adapters/web/")
		cmd.Dir = ".."
		out, err := cmd.CombinedOutput()
		w.out, w.err = string(out), err
		return nil
	})
	ctx.Step(`^the engine status tests pass$`, func() error {
		if w.err != nil {
			return fmt.Errorf("engine status tests failed: %v\n%s", w.err, w.out)
		}
		return nil
	})
}
