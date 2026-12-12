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
	root     string
	reqs     map[string]*intent.Requirement
	found    []string
	target   *intent.Requirement
	out      string
	reviewed []string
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

// reviewLocked and expectedStatuses assert a fixed id->status set, independent
// of git history (squashed, shallow or rewritten).
func (w *dupLockedWorld) reviewLocked(a, b, c string) error {
	w.reviewed = []string{a, b, c}
	for _, id := range w.reviewed {
		if _, ok := w.reqs[id]; !ok {
			return fmt.Errorf("%s is missing: requirements must be retired, never deleted", id)
		}
	}
	return nil
}

func (w *dupLockedWorld) expectedStatuses(dup, s1, pred, s2, survivor string) error {
	want := map[string]struct {
		status intent.Status
		by     string
	}{
		dup:      {intent.StatusSuperseded, s1},
		pred:     {intent.StatusSuperseded, s2},
		survivor: {intent.StatusActive, ""},
	}
	for _, id := range w.reviewed {
		exp, ok := want[id]
		if !ok {
			return fmt.Errorf("%s was reviewed but has no expected status", id)
		}
		r := w.reqs[id]
		if r.Status != exp.status || r.SupersededBy != exp.by {
			return fmt.Errorf("%s is %q (superseded_by %q), want %q (superseded_by %q)", id, r.Status, r.SupersededBy, exp.status, exp.by)
		}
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
	ctx.Step(`^the user reviews the locked-container requirements "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.reviewLocked)
	ctx.Step(`^"([^"]*)" is superseded by "([^"]*)", "([^"]*)" is superseded by "([^"]*)" and "([^"]*)" is active$`, w.expectedStatuses)
}
