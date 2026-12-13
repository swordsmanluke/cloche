package features_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/sweeper"
)

func init() { registerScenarios(initSweeperSettingRangesScenarios) }

var rangeSettingKeys = map[string]string{
	"keep failed days": "cleanup.keep_failed_days",
	"disk threshold":   "cleanup.disk_threshold_percent",
	"full-disk age":    "cleanup.full_disk_age_hours",
}

func initSweeperSettingRangesScenarios(ctx *godog.ScenarioContext) {
	w := sweepShared
	var loaded sweeper.Settings
	var doc string
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		loaded, doc = sweeper.Settings{}, ""
		return c, nil
	})

	ctx.Step(`^the stored (keep failed days|disk threshold|full-disk age) setting is (\d+)$`, func(name, v string) error {
		if err := w.ensure(); err != nil {
			return err
		}
		return w.store.SetSetting(context.Background(), rangeSettingKeys[name], v)
	})
	ctx.Step(`^cloche has a stopped container 5 hours old$`, func() error {
		return w.seed("5 hour", domain.RunStateSucceeded, 5*time.Hour)
	})
	ctx.Step(`^cloche has a stopped failed container 8 days old$`, func() error {
		return w.seed("8 day", domain.RunStateFailed, 8*day)
	})
	ctx.Step(`^the 5 hour old stopped container is deleted$`, func() error { return w.isDeleted("5 hour") })
	ctx.Step(`^the 8 day old failed container is deleted$`, func() error { return w.isDeleted("8 day") })

	for _, label := range []string{"disk threshold", "keep days", "full-disk age"} {
		label := label
		ctx.Step(`^the daemon log says the `+label+` setting was out of range and the default (\d+) was used$`, func(def string) error {
			if err := logHas(w, fmt.Sprintf("the %s setting was out of range", label)); err != nil {
				return err
			}
			return logHas(w, fmt.Sprintf("and the default %s was used", def))
		})
	}

	ctx.Step(`^the sweep settings are loaded$`, func() error {
		if err := w.ensure(); err != nil {
			return err
		}
		if w.logSave == nil {
			w.logSave = log.Writer()
		}
		log.SetOutput(&w.logs)
		var err error
		loaded, err = sweeper.Load(context.Background(), w.store)
		return err
	})
	ctx.Step(`^the (keep failed days|disk threshold|full-disk age) setting in use is (\d+)$`, func(name, v string) error {
		got := map[string]int{"keep failed days": loaded.KeepFailedDays, "disk threshold": loaded.DiskThresholdPercent, "full-disk age": loaded.FullDiskAgeHours}[name]
		if fmt.Sprint(got) != v {
			return fmt.Errorf("%s in use is %d, want %s", name, got, v)
		}
		return nil
	})
	ctx.Step(`^the daemon log has no out-of-range message$`, func() error {
		if strings.Contains(w.logs.String(), "out of range") {
			return fmt.Errorf("unexpected log:\n%s", w.logs.String())
		}
		return nil
	})

	ctx.Step(`^a person reads the sweeper section of docs/web-dashboard\.md$`, func() error {
		b, err := os.ReadFile("../docs/web-dashboard.md")
		if err != nil {
			return err
		}
		s := string(b)
		i := strings.Index(s, "## Container cleanup")
		if i < 0 {
			return errors.New("no Container cleanup section")
		}
		rest := s[i+3:]
		if j := strings.Index(rest, "\n## "); j >= 0 {
			rest = rest[:j]
		}
		doc = strings.Join(strings.Fields(rest), " ")
		return nil
	})
	ctx.Step(`^it says a stored value outside the saved range is replaced by the default$`, func() error {
		for _, want := range []string{"outside the range the page saves", "1 to 3650", "1 to 100", "1 to 87600", "is replaced by the default"} {
			if !strings.Contains(doc, want) {
				return fmt.Errorf("docs do not say %q", want)
			}
		}
		return nil
	})
	ctx.Step(`^it no longer says only a non-positive value is replaced$`, func() error {
		if strings.Contains(doc, "not a positive whole number") {
			return errors.New("docs still say only a non-positive value is replaced")
		}
		return nil
	})
}

func logHas(w *sweepWorld, sub string) error {
	if !strings.Contains(w.logs.String(), sub) {
		return fmt.Errorf("log does not mention %q:\n%s", sub, w.logs.String())
	}
	return nil
}
