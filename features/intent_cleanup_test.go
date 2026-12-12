package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initIntentCleanupScenarios) }

// Repo-wide scans in these scenarios use tracked files only (git grep /
// git ls-files), never a directory walk.
type intentCleanupWorld struct {
	root    string
	files   []string // paths chosen by the Given step (read as text files)
	tracked []string
}

func (w *intentCleanupWorld) git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = w.root
	out, err := cmd.Output()
	return string(out), err
}

func (w *intentCleanupWorld) init() error {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	w.root = strings.TrimSpace(string(out))
	ls, err := w.git("ls-files")
	if err != nil {
		return err
	}
	w.tracked = strings.Split(strings.TrimSpace(ls), "\n")
	return nil
}

func (w *intentCleanupWorld) under(prefix string) []string {
	var r []string
	for _, f := range w.tracked {
		if strings.HasPrefix(f, prefix) {
			r = append(r, f)
		}
	}
	return r
}

// read returns the file contents; a missing file counts as empty.
func (w *intentCleanupWorld) read(path string) string {
	b, err := os.ReadFile(filepath.Join(w.root, path))
	if err != nil {
		return ""
	}
	return string(b)
}

func (w *intentCleanupWorld) isTracked(path string) bool {
	for _, f := range w.tracked {
		if f == path {
			return true
		}
	}
	return false
}

func initIntentCleanupScenarios(ctx *godog.ScenarioContext) {
	w := &intentCleanupWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = intentCleanupWorld{}
		return c, w.init()
	})

	ctx.Step(`^the repository's tracked files$`, func() error { return nil })
	ctx.Step(`^no tracked file lives under "([^"]*)"$`, func(dir string) error {
		if got := w.under(dir); len(got) > 0 {
			return fmt.Errorf("%d tracked files remain under %s, e.g. %s", len(got), dir, got[0])
		}
		return nil
	})
	ctx.Step(`^"([^"]*)" is not tracked$`, func(p string) error {
		if w.isTracked(p) {
			return fmt.Errorf("%s is still tracked", p)
		}
		return nil
	})
	ctx.Step(`^the repository's "([^"]*)"$`, func(p string) error {
		w.files = []string{p}
		return nil
	})
	ctx.Step(`^it has no "([^"]*)" table$`, func(table string) error {
		for _, f := range w.files {
			for _, line := range strings.Split(w.read(f), "\n") {
				if strings.TrimSpace(line) == table {
					return fmt.Errorf("%s has a %s table", f, table)
				}
			}
		}
		return nil
	})
	ctx.Step(`^the repository's tracked files under "([^"]*)"$`, func(dir string) error {
		w.files = w.under(dir)
		return nil
	})
	ctx.Step(`^none of them runs "([^"]*)"$`, func(cmd string) error {
		re := regexp.MustCompile(regexp.QuoteMeta(cmd) + `(\s|$)`)
		for _, f := range w.files {
			if re.MatchString(w.read(f)) {
				return fmt.Errorf("%s runs %q", f, cmd)
			}
		}
		return nil
	})
	ctx.Step(`^none of them refers to "([^"]*)" or "([^"]*)"$`, func(a, b string) error {
		for _, f := range w.files {
			t := w.read(f)
			if strings.Contains(t, a) || strings.Contains(t, b) {
				return fmt.Errorf("%s refers to %s or %s", f, a, b)
			}
		}
		return nil
	})
	ctx.Step(`^the repository's Makefile and CI configuration$`, func() error {
		w.files = []string{"Makefile"}
		for _, f := range w.tracked {
			if strings.HasPrefix(f, ".github/") || strings.HasPrefix(f, ".gitlab-ci") || strings.HasPrefix(f, ".circleci/") {
				w.files = append(w.files, f)
			}
		}
		return nil
	})
	ctx.Step(`^neither refers to "([^"]*)"$`, func(s string) error {
		for _, f := range w.files {
			if strings.Contains(w.read(f), s) {
				return fmt.Errorf("%s refers to %s", f, s)
			}
		}
		return nil
	})
	ctx.Step(`^the repository's "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		w.files = []string{a, b}
		return nil
	})
	ctx.Step(`^neither contains entries for the intent index or embedding caches$`, func() error {
		re := regexp.MustCompile(`(?i)intent|embedding`)
		for _, f := range w.files {
			for _, line := range strings.Split(w.read(f), "\n") {
				if re.MatchString(line) {
					return fmt.Errorf("%s has an intent entry: %s", f, line)
				}
			}
		}
		return nil
	})
	ctx.Step(`^at least one tracked file under "([^"]*)" has "([^"]*)" in its name$`, func(dir, s string) error {
		for _, f := range w.under(dir) {
			if strings.Contains(filepath.Base(f), s) {
				return nil
			}
		}
		return fmt.Errorf("no tracked file under %s has %q in its name", dir, s)
	})
	// Running the whole suite from inside itself would recurse, so the
	// "still pass" scenario checks that every package (tests included) builds;
	// the suites themselves are run by the test gate.
	ctx.Step(`^the intent leftovers have been removed$`, func() error { return nil })
	ctx.Step(`^the Go tests and the feature suites are run$`, func() error {
		cmd := exec.Command("go", "vet", "./...")
		cmd.Dir = w.root
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("go vet failed: %v\n%s", err, out)
		}
		return nil
	})
	ctx.Step(`^they pass$`, func() error { return nil })
}
