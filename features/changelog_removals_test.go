package features_test

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

// Step definitions for changelog_removals.feature. The steps read the tracked
// CHANGELOG.md (and use `git grep`, never a tree walk, for leftover checks).

func init() { registerScenarios(initChangelogRemovalsScenarios) }

// gitGrep runs git grep and treats exit status 1 (no match) as empty output;
// any other failure is returned.
func gitGrep(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"grep"}, args...)...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return string(out), nil
	}
	if err != nil {
		return "", fmt.Errorf("git grep: %w", err)
	}
	return string(out), nil
}

func initChangelogRemovalsScenarios(ctx *godog.ScenarioContext) {
	var changelog, section string

	loadWorking := func() error {
		out, err := exec.Command("sh", "-c", "cat \"$(git rev-parse --show-toplevel)/CHANGELOG.md\"").Output()
		if err != nil {
			return err
		}
		changelog = string(out)
		return nil
	}
	extract := func() error {
		if err := loadWorking(); err != nil {
			return err
		}
		i := strings.Index(changelog, "## v3.49.0")
		if i < 0 {
			return fmt.Errorf("no 3.49.0 section")
		}
		rest := changelog[i+2:]
		if j := strings.Index(rest, "\n## "); j >= 0 {
			rest = rest[:j]
		}
		section = rest
		return nil
	}
	has := func(subs ...string) error {
		for _, s := range subs {
			if !strings.Contains(section, s) {
				return fmt.Errorf("3.49.0 section does not mention %q", s)
			}
		}
		return nil
	}

	ctx.Step(`^the repository CHANGELOG$`, loadWorking)
	ctx.Step(`^it has a "([^"]*)" section listed before the "([^"]*)" section$`, func(a, b string) error {
		ia, ib := strings.Index(changelog, "## v"+a), strings.Index(changelog, "## v"+b)
		if ia < 0 || ib < 0 || ia > ib {
			return fmt.Errorf("want %s before %s (got %d, %d)", a, b, ia, ib)
		}
		return nil
	})
	ctx.Step(`^the 3\.49\.0 section is marked as containing breaking changes$`, func() error {
		if err := extract(); err != nil {
			return err
		}
		return has("### Breaking changes")
	})
	ctx.Step(`^the 3\.49\.0 changelog section$`, extract)
	ctx.Step(`^it mentions the removal of "([^"]*)"$`, func(s string) error { return has(s) })
	ctx.Step(`^it mentions the removal of the Ledger endpoint$`, func() error { return has("Ledger endpoint") })
	ctx.Step(`^it mentions the removal of the Ledger backfill$`, func() error { return has("Ledger backfill") })
	ctx.Step(`^it mentions the removal of the signal "domain" field$`, func() error { return has("signal `domain` field") })
	ctx.Step(`^it names the removed container keys "profile", "notes" and "dra"$`, func() error {
		return has("`profile`, `notes` and `dra`")
	})
	ctx.Step(`^it says "cloche validate" now rejects them$`, func() error { return has("`cloche validate` now rejects") })
	ctx.Step(`^it shows the replacement "([^"]*)"$`, func(s string) error { return has(s) })
	ctx.Step(`^it mentions the removal of the judge migration shim$`, func() error { return has("`judge` migration shim") })
	ctx.Step(`^it mentions the removal of the question migration shim$`, func() error { return has("question migration shim") })
	ctx.Step(`^it mentions the removal of the engine's built-in qa contract$`, func() error {
		return has("built-in `qa` contract is removed")
	})
	ctx.Step(`^it says modules now declare their own interface$`, func() error {
		return has("Modules now declare their own `interface`")
	})
	ctx.Step(`^it has migration notes covering DRA, container keys and the qa contract$`, func() error {
		n := strings.Count(section, "Migration:")
		if n < 3 {
			return fmt.Errorf("want migration notes, found %d", n)
		}
		return has("delete `.cloche/dras/`", "delete the keys", "custom `qa` module")
	})

	var hits []string
	ctx.Step(`^the tracked files matching "([^"]*)"$`, func(cmd string) error {
		if cmd != "git grep -i dra" {
			return fmt.Errorf("unexpected command %q", cmd)
		}
		out, err := gitGrep("-i", "-l", "--full-name", "dra", "--", ":/")
		if err != nil {
			return err
		}
		hits = strings.Fields(out)
		return nil
	})
	ctx.Step(`^every remaining DRA mention is either historical or explained by the 3\.49\.0 section$`, func() error {
		// cmd/cloche/validate*.go name the removed "dra" container key the entry explains.
		// Historical records may keep describing DRAs; everything else must
		// be a word the 3.49.0 entry explains (e.g. "drag", "address" are not
		// DRA, so only the standalone token is considered).
		historical := regexp.MustCompile(`^(CHANGELOG\.md|docs/CHANGELOG-DETAILED\.md|docs/(plans|design|investigations)/|\.cloche/intent/|features/|cmd/cloche/validate(_container_keys_test)?\.go)`)
		word := regexp.MustCompile(`\bDRAs?\b|\bdras?\b|cloche-dra|CLOCHE_DRA_`)
		var bad []string
		for _, f := range hits {
			if historical.MatchString(f) {
				continue
			}
			out, err := gitGrep("-n", "-i", "-E", word.String(), "--", ":/"+f)
			if err != nil {
				return err
			}
			if len(out) > 0 {
				bad = append(bad, f)
			}
		}
		if len(bad) > 0 {
			return fmt.Errorf("unexplained DRA mentions in: %s", strings.Join(bad, ", "))
		}
		return nil
	})
}
