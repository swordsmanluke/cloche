package features_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/intent"
)

func init() { registerScenarios(initRetireDuplicateLockedScenarios) }

type dupLockedWorld struct {
	root   string
	reqs   map[string]*intent.Requirement
	found  []string
	target *intent.Requirement
	out    string
	diff   []string
}

func (w *dupLockedWorld) load() error {
	w.root = removalRepoRoot()
	list, err := intent.NewStore(w.root).ListRequirements()
	if err != nil {
		return err
	}
	w.reqs = map[string]*intent.Requirement{}
	for _, r := range list {
		w.reqs[r.ID] = r
	}
	return nil
}

func (w *dupLockedWorld) lookActive(phrase string) error {
	w.found = nil
	for id, r := range w.reqs {
		if r.Status == intent.StatusActive && strings.Contains(r.Body, phrase) {
			w.found = append(w.found, id)
		}
	}
	sort.Strings(w.found)
	return nil
}

func (w *dupLockedWorld) exactlyOne(id string) error {
	if len(w.found) != 1 || w.found[0] != id {
		return fmt.Errorf("active requirements mentioning the phrase: %v, want only [%s]", w.found, id)
	}
	return nil
}

func (w *dupLockedWorld) inspect(id string) error {
	r, ok := w.reqs[id]
	if !ok {
		return fmt.Errorf("%s is missing: requirements must be retired, never deleted", id)
	}
	w.target = r
	return nil
}

func (w *dupLockedWorld) supersededBy(id string) error {
	if w.target.Status != intent.StatusSuperseded || w.target.SupersededBy != id {
		return fmt.Errorf("%s is %q (superseded_by %q), want superseded by %s", w.target.ID, w.target.Status, w.target.SupersededBy, id)
	}
	return nil
}

func (w *dupLockedWorld) fileTracked() error {
	out, err := exec.Command("git", "-C", w.root, "ls-files", "--", filepath.Join(".cloche/intent/requirements", w.target.ID+".md")).Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return fmt.Errorf("%s has no tracked requirement file", w.target.ID)
	}
	return nil
}

func (w *dupLockedWorld) runList() error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "intent", "list")
	cmd.Dir = w.root
	out, err := cmd.CombinedOutput()
	w.out = string(out)
	return err
}

func (w *dupLockedWorld) listedStatus(id string) (string, error) {
	for _, line := range strings.Split(w.out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == id {
			return f[1], nil
		}
	}
	return "", fmt.Errorf("%s is not listed", id)
}

func (w *dupLockedWorld) listedAs(dup, survivor string) error {
	for id, want := range map[string]string{dup: "superseded", survivor: "active"} {
		got, err := w.listedStatus(id)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("%s is listed as %q, want %q", id, got, want)
		}
	}
	return nil
}

// compareWithParent diffs the requirements directory between the parent of
// the retirement commit (the first commit that made req-1529 superseded) and
// that commit. Before the retirement is committed it diffs the working tree
// against HEAD, so the scenario is meaningful both in a layer branch and on
// main.
func (w *dupLockedWorld) compareWithParent() error {
	dir := ".cloche/intent/requirements"
	out, err := exec.Command("git", "-C", w.root, "log", "--reverse", "--format=%H",
		"-S", "superseded_by: req-b5c0", "--", filepath.Join(dir, "req-1529.md")).Output()
	if err != nil {
		return err
	}
	args := []string{"-C", w.root, "diff", "--name-only", "HEAD", "--", dir}
	if shas := strings.Fields(string(out)); len(shas) > 0 {
		// In a shallow or squashed history the retirement commit can be the
		// root, so there is no parent to compare against.
		if err := exec.Command("git", "-C", w.root, "rev-parse", "--verify", "--quiet", shas[0]+"^").Run(); err != nil {
			return godog.ErrSkip
		}
		args = []string{"-C", w.root, "diff", "--name-only", shas[0] + "^", shas[0], "--", dir}
	}
	out, err = exec.Command("git", args...).Output()
	if err != nil {
		return err
	}
	w.diff = nil
	for _, line := range strings.Fields(string(out)) {
		w.diff = append(w.diff, strings.TrimSuffix(filepath.Base(line), ".md"))
	}
	sort.Strings(w.diff)
	return nil
}

func (w *dupLockedWorld) onlyDiffer(a, b string) error {
	want := []string{a, b}
	sort.Strings(want)
	if strings.Join(w.diff, ",") != strings.Join(want, ",") {
		return fmt.Errorf("changed requirements %v, want %v", w.diff, want)
	}
	return nil
}

func initRetireDuplicateLockedScenarios(ctx *godog.ScenarioContext) {
	w := &dupLockedWorld{}
	ctx.Step(`^the project's intent requirements for duplicate review$`, w.load)
	ctx.Step(`^the user looks for active requirements mentioning "([^"]*)"$`, w.lookActive)
	ctx.Step(`^exactly one is found and it is "([^"]*)"$`, w.exactlyOne)
	ctx.Step(`^the user inspects the duplicate requirement "([^"]*)"$`, w.inspect)
	ctx.Step(`^it is superseded by "([^"]*)"$`, w.supersededBy)
	ctx.Step(`^its file is still tracked$`, w.fileTracked)
	ctx.Step(`^the user runs "cloche intent" for duplicate review$`, w.runList)
	ctx.Step(`^"([^"]*)" is listed as superseded and "([^"]*)" as active$`, w.listedAs)
	ctx.Step(`^the user compares requirements with the parent of the retirement commit$`, w.compareWithParent)
	ctx.Step(`^only "([^"]*)" and "([^"]*)" differ$`, w.onlyDiffer)
}
