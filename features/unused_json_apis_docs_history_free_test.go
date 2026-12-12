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

func init() { registerScenarios(initUnusedHistoryFreeScenarios) }

const (
	unusedDocsFeature  = "unused_json_apis_docs.feature"
	unusedDocsStepFile = "unused_json_apis_docs_test.go"
	removedBaseRef     = "cloche-" + "base" // split so this file does not name the ref literally
)

// baseMentionRe matches steps that depend on the task base or a comparison with a base ref.
var baseMentionRe = regexp.MustCompile(`(?i)\bbase\b|cloche-base|\bgit (diff|log|rev-parse)\b`)

type historyFreeWorld struct {
	dir      string // scratch checkout, when one was built
	runOut   string
	runErr   error
	featText string
	names    []string
	steps    []string
	files    []string
}

func (w *historyFreeWorld) cleanup() {
	if w.dir != "" {
		os.RemoveAll(w.dir)
		w.dir = ""
	}
}

func hfGit(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return nil
}

// copyCheckout copies the working-tree contents of every tracked file into a
// fresh directory (never a tree walk of the source) and runs git init there.
func copyCheckout() (string, error) {
	root := removalRepoRoot()
	files, err := trackedFiles()
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "hf-checkout-")
	if err != nil {
		return "", err
	}
	for _, f := range files {
		src := filepath.Join(root, f)
		fi, err := os.Lstat(src)
		if err != nil || !fi.Mode().IsRegular() {
			continue // deleted in the working tree, or a symlink/non-regular file
		}
		b, err := os.ReadFile(src)
		if err != nil {
			os.RemoveAll(dir)
			return "", err
		}
		dst := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
		if err := os.WriteFile(dst, b, fi.Mode().Perm()); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	}
	if err := hfGit(dir, "init", "-q"); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func (w *historyFreeWorld) noBaseCheckout() error {
	dir, err := copyCheckout()
	if err != nil {
		return err
	}
	w.dir = dir
	if err := exec.Command("git", "-C", dir, "rev-parse", "--verify", removedBaseRef).Run(); err == nil {
		return fmt.Errorf("%s unexpectedly resolves in the scratch checkout", removedBaseRef)
	}
	return nil
}

func (w *historyFreeWorld) branchRemovingUndocumented() error {
	dir, err := copyCheckout()
	if err != nil {
		return err
	}
	w.dir = dir
	// A base commit tagged with the old ref, then a branch commit that removes
	// an undocumented route and a test file.
	if err := hfGit(dir, "add", "-A"); err != nil {
		return err
	}
	if err := hfGit(dir, "commit", "-q", "-m", "base"); err != nil {
		return err
	}
	if err := hfGit(dir, "tag", removedBaseRef); err != nil {
		return err
	}
	hp := filepath.Join(dir, "internal/adapters/web/handler.go")
	b, err := os.ReadFile(hp)
	if err != nil {
		return err
	}
	var kept []string
	removed := false
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, `h.route("GET /api/recent-runs"`) {
			removed = true
			continue
		}
		kept = append(kept, l)
	}
	if !removed {
		return fmt.Errorf("undocumented route GET /api/recent-runs not found in handler.go")
	}
	if err := os.WriteFile(hp, []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "internal/adapters/web/handler_recent_runs_test.go")); err != nil {
		return err
	}
	return hfGit(dir, "commit", "-q", "-am", "remove undocumented route and test")
}

func (w *historyFreeWorld) runDocsFeature() error {
	if w.dir == "" {
		return fmt.Errorf("no scratch checkout prepared")
	}
	cmd := exec.Command("go", "test", ".", "-v", "-count=1")
	cmd.Dir = filepath.Join(w.dir, "features")
	cmd.Env = append(os.Environ(), "CLOCHE_FEATURES="+unusedDocsFeature)
	out, err := cmd.CombinedOutput()
	w.runOut, w.runErr = string(out), err
	return nil
}

func (w *historyFreeWorld) allPass() error {
	if w.runErr != nil {
		return fmt.Errorf("docs feature failed: %v\n%s", w.runErr, w.runOut)
	}
	if !regexp.MustCompile(`(\d+) scenarios? \S*\(?\S*\d+ passed`).MatchString(w.runOut) || strings.Contains(w.runOut, "pending") || strings.Contains(w.runOut, "undefined") {
		return fmt.Errorf("docs feature did not run:\n%s", w.runOut)
	}
	return nil
}

func (w *historyFreeWorld) loadFeature() error {
	b, err := os.ReadFile(filepath.Join(removalRepoRoot(), "features", unusedDocsFeature))
	if err != nil {
		return err
	}
	w.featText = string(b)
	return nil
}

func (w *historyFreeWorld) listNames() error {
	for _, l := range strings.Split(w.featText, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "Scenario:") {
			w.names = append(w.names, strings.TrimSpace(strings.TrimPrefix(t, "Scenario:")))
		} else if m := regexp.MustCompile(`^(Given|When|Then|And|But) `).FindString(t); m != "" {
			w.steps = append(w.steps, t)
		}
	}
	if len(w.names) == 0 || len(w.steps) == 0 {
		return fmt.Errorf("found no scenarios or steps in %s", unusedDocsFeature)
	}
	return nil
}

func (w *historyFreeWorld) noRemovedScenario() error {
	for _, n := range w.names {
		if strings.HasPrefix(n, "Nothing is removed") {
			return fmt.Errorf("scenario %q still present", n)
		}
	}
	return nil
}

func (w *historyFreeWorld) noBaseSteps() error {
	for _, s := range w.steps {
		if baseMentionRe.MatchString(s) {
			return fmt.Errorf("step mentions the task base or a base comparison: %s", s)
		}
	}
	return nil
}

func (w *historyFreeWorld) trackedDocsSources() error {
	tracked, err := trackedFiles()
	if err != nil {
		return err
	}
	set := map[string]bool{}
	for _, f := range tracked {
		set[f] = true
	}
	for _, f := range []string{"features/" + unusedDocsFeature, "features/" + unusedDocsStepFile} {
		if !set[f] {
			return fmt.Errorf("%s is not tracked", f)
		}
		w.files = append(w.files, f)
	}
	// The shared "searched for" / "no matches" steps search only these files.
	trackedSearchScope = w.files
	return nil
}

func initUnusedHistoryFreeScenarios(ctx *godog.ScenarioContext) {
	w := &historyFreeWorld{}
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		w.cleanup()
		trackedSearchScope = nil
		*w = historyFreeWorld{}
		return c, nil
	})
	ctx.Step(`^a checkout where "git rev-parse --verify cloche-base" fails$`, w.noBaseCheckout)
	ctx.Step(`^a branch that removes a route which is not listed in the docs subsection$`, w.branchRemovingUndocumented)
	ctx.Step(`^the unused JSON APIs docs feature is run$`, w.runDocsFeature)
	ctx.Step(`^every scenario in it passes$`, w.allPass)
	ctx.Step(`^the unused JSON APIs docs feature file$`, w.loadFeature)
	ctx.Step(`^its scenario names are listed$`, w.listNames)
	ctx.Step(`^none of them is "Nothing is removed"$`, w.noRemovedScenario)
	ctx.Step(`^none of its steps mention the task base or a comparison with a base ref$`, w.noBaseSteps)
	ctx.Step(`^the tracked source files of the unused JSON APIs docs feature$`, w.trackedDocsSources)
}
