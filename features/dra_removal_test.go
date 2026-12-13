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

func init() { registerScenarios(initDraRemovalScenarios) }

// removalWorld is the state of one scenario of dra_removal.feature.
type removalWorld struct {
	bin     string
	project string
	output  string
	exit    int
	tmp     []string

	lockWF  string // the workflow source of the lock-down scenario
	lockCtx *pushSeedCtx
	status  int
	body    string
}

// removalScan is what no tracked file may contain once DRAs are gone. The two
// files that must name the removed container key to reject it are exempt, as
// are the changelogs and the historical plans.
var removalScan = regexp.MustCompile(`(?i)\bdras?\b|\bdra[-_/.]|[-_/.]dra\b|draauth|CLOCHE_DRA`)

func removalRepoRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ".."
	}
	return strings.TrimSpace(string(out))
}

// trackedFiles lists the tracked files of the repository (never a tree walk:
// a host checkout holds untracked run snapshots).
func trackedFiles() ([]string, error) {
	out, err := exec.Command("git", "-C", removalRepoRoot(), "ls-files").Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		// A file git still lists but the working tree no longer has is a
		// pending deletion, not a leftover.
		if _, err := os.Stat(filepath.Join(removalRepoRoot(), f)); err == nil {
			files = append(files, f)
		}
	}
	return files, nil
}

func (w *removalWorld) mkdir() string {
	d, err := os.MkdirTemp("", "removal-check")
	if err != nil {
		panic(err)
	}
	w.tmp = append(w.tmp, d)
	return d
}

func (w *removalWorld) cleanup() {
	for _, d := range w.tmp {
		os.RemoveAll(d)
	}
	if w.lockCtx != nil {
		w.lockCtx.cleanup()
	}
	*w = removalWorld{}
}

func (w *removalWorld) write(rel, content string) error {
	full := filepath.Join(w.project, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

// clocheRun runs the real cloche binary with args in the scenario's project.
func (w *removalWorld) clocheRun(args ...string) error {
	if w.bin == "" {
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		w.bin = bin
	}
	dir := w.project
	if dir == "" {
		dir = w.mkdir()
	}
	cmd := exec.Command(w.bin, args...)
	cmd.Dir = dir
	// No daemon is reachable: the commands under test never need one.
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR=127.0.0.1:1", "NO_COLOR=1")
	out, err := cmd.CombinedOutput()
	w.output = string(out)
	w.exit = 0
	if ee, ok := err.(*exec.ExitError); ok {
		w.exit = ee.ExitCode()
	} else if err != nil {
		return err
	}
	return nil
}

const removalStep = "  step run {\n    run = \"true\"\n    results = [success]\n  }\n  run:success -> done\n"

// validProject writes the minimal project cloche validate accepts.
func (w *removalWorld) validProject() error {
	w.project = w.mkdir()
	if err := w.write(".cloche/config.toml", "active = true\n"); err != nil {
		return err
	}
	return w.write(".cloche/develop.cloche", "workflow develop {\n"+removalStep+"}\n")
}

func initDraRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &removalWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.cleanup()
		return c, nil
	})

	// --- the CLI ---

	// --- the tracked sources ---

	// --- legacy DRA config ---

	// --- signals ---

	// --- container keys ---

	// --- lock-down through DSL keys ---

	// --- the ledger ---

	// --- judge and question leftovers ---

	// --- the engine knows no qa contract ---

	// --- the Saga module ---
}

// module installs a module under the scenario's project. defined names the
// workflows its .cloche file actually defines.
func (w *removalWorld) module(name, ifaceLine string, exports []string, defined map[string]bool) error {
	quoted := make([]string, len(exports))
	for i, e := range exports {
		quoted[i] = fmt.Sprintf("%q", e)
	}
	base := ".cloche/modules/" + name + "/"
	if err := w.write(base+"module.toml", fmt.Sprintf("name = %q\ndescription = \"test\"\n%sexports = [%s]\n", name, ifaceLine, strings.Join(quoted, ", "))); err != nil {
		return err
	}
	if err := w.write(base+"README.md", "# "+name+"\n"); err != nil {
		return err
	}
	var src strings.Builder
	for _, e := range exports {
		if defined[e] {
			src.WriteString("workflow " + e + " {\n" + removalStep + "}\n")
		}
	}
	return w.write(base+"m.cloche", src.String())
}
