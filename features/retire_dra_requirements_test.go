package features_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/intent"
)

func init() { registerScenarios(initRetireDraRequirementsScenarios) }

// staleDraRequirements are the intent requirements that described removed
// DRAs (wrapped_cloche-y9v). They are retired, never deleted.
var staleDraRequirements = []string{
	"req-72ff", "req-998a", "req-5565", "req-4188", "req-7b6d", "req-7869",
	"req-2501", "req-1e25", "req-ae63", "req-e32c", "req-7eee",
}

type retireReqsWorld struct {
	root  string
	store *intent.Store
	reqs  map[string]*intent.Requirement
	out   string
}

func (w *retireReqsWorld) isStale(id string) bool {
	for _, s := range staleDraRequirements {
		if s == id {
			return true
		}
	}
	return false
}

func (w *retireReqsWorld) load() error {
	w.root = removalRepoRoot()
	w.store = intent.NewStore(w.root)
	list, err := w.store.ListRequirements()
	if err != nil {
		return err
	}
	w.reqs = map[string]*intent.Requirement{}
	for _, r := range list {
		w.reqs[r.ID] = r
	}
	return nil
}

func (w *retireReqsWorld) stale(id string) (*intent.Requirement, error) {
	r, ok := w.reqs[id]
	if !ok {
		return nil, fmt.Errorf("%s is missing: requirements must be retired, never deleted", id)
	}
	return r, nil
}

func retired(r *intent.Requirement) bool {
	return r.Status == intent.StatusDisabled || r.Status == intent.StatusSuperseded
}

func (w *retireReqsWorld) nop() error { return nil }

func (w *retireReqsWorld) noneHaveStatus(status string) error {
	for _, id := range staleDraRequirements {
		r, err := w.stale(id)
		if err != nil {
			return err
		}
		if string(r.Status) == status {
			return fmt.Errorf("%s has status %q", id, status)
		}
	}
	return nil
}

func (w *retireReqsWorld) runIntentList() error {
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

func (w *retireReqsWorld) listedAsRetired() error {
	for _, id := range staleDraRequirements {
		found := false
		for _, line := range strings.Split(w.out, "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 && f[0] == id {
				found = true
				if f[1] != "disabled" && f[1] != "superseded" {
					return fmt.Errorf("%s is listed as %q", id, f[1])
				}
			}
		}
		if !found {
			return fmt.Errorf("%s is not listed", id)
		}
	}
	return nil
}

func (w *retireReqsWorld) filesRemain() error {
	for _, id := range staleDraRequirements {
		out, err := exec.Command("git", "-C", w.root, "ls-files", "--", filepath.Join(".cloche/intent/requirements", id+".md")).Output()
		if err != nil || strings.TrimSpace(string(out)) == "" {
			return fmt.Errorf("%s has no tracked requirement file", id)
		}
	}
	return nil
}

func (w *retireReqsWorld) noSuccessors() error {
	for _, id := range staleDraRequirements {
		r, err := w.stale(id)
		if err != nil {
			return err
		}
		if r.SupersededBy == "" {
			continue
		}
		succ, ok := w.reqs[r.SupersededBy]
		if !ok || succ.Status != intent.StatusActive || !strings.Contains(succ.Body, "locked") {
			return fmt.Errorf("%s names successor %q that is not the active locked-container requirement", id, r.SupersededBy)
		}
	}
	return nil
}

// lockedRequirement finds the active requirement about locked containers.
func (w *retireReqsWorld) lockedRequirement() (*intent.Requirement, error) {
	for _, r := range w.reqs {
		if r.Status == intent.StatusActive && strings.Contains(r.Body, "locked = true") {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no active requirement about `locked = true` containers")
}

func (w *retireReqsWorld) lockedStates() error {
	r, err := w.lockedRequirement()
	if err != nil {
		return err
	}
	for _, want := range []string{"read-only project", "--internal", "egress", "no-new-privileges"} {
		if !strings.Contains(r.Body, want) {
			return fmt.Errorf("%s does not mention %q", r.ID, want)
		}
	}
	return nil
}

func (w *retireReqsWorld) lockedNoDra() error {
	r, err := w.lockedRequirement()
	if err != nil {
		return err
	}
	if removalScan.MatchString(r.Body) {
		return fmt.Errorf("%s mentions DRAs", r.ID)
	}
	return nil
}

func (w *retireReqsWorld) inspect(id string) error {
	r, err := w.stale(id)
	if err != nil {
		return err
	}
	if !retired(r) {
		return fmt.Errorf("%s is not retired", id)
	}
	return nil
}

func (w *retireReqsWorld) lockedActive() error {
	_, err := w.lockedRequirement()
	return err
}

// othersUnchanged compares every non-stale requirement file with the base
// branch (cloche-base when it exists), so the retirement touched only its set.
func (w *retireReqsWorld) othersUnchanged() error {
	base := "HEAD"
	if exec.Command("git", "-C", w.root, "rev-parse", "--verify", "-q", "cloche-base").Run() == nil {
		base = "cloche-base"
	}
	out, err := exec.Command("git", "-C", w.root, "diff", "--name-status", base, "--", ".cloche/intent/requirements").Output()
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(f[1]), ".md")
		if f[0] == "A" || w.isStale(id) {
			continue
		}
		return fmt.Errorf("%s changed (%s) but is not in the stale DRA set", id, f[0])
	}
	return nil
}

func initRetireDraRequirementsScenarios(ctx *godog.ScenarioContext) {
	w := &retireReqsWorld{}
	ctx.Step(`^the project's intent requirements$`, w.load)
	ctx.Step(`^the user lists the stale DRA requirements$`, w.nop)
	ctx.Step(`^none of them has the status "([^"]*)"$`, w.noneHaveStatus)
	ctx.Step(`^the requirements user runs "cloche intent"$`, w.runIntentList)
	ctx.Step(`^each stale DRA requirement is listed as retired$`, w.listedAsRetired)
	ctx.Step(`^the stale DRA requirements have been retired$`, w.nop)
	ctx.Step(`^every stale DRA requirement still has a file in the requirements directory$`, w.filesRemain)
	ctx.Step(`^the user inspects the requirements retired as removed DRAs$`, w.nop)
	ctx.Step(`^none of them names a successor, except the one superseded by the locked-container requirement$`, w.noSuccessors)
	ctx.Step(`^the user looks for the active requirement about locked containers$`, w.nop)
	ctx.Step(`^it states a read-only project, an internal network with an egress allowlist, and no-new-privileges$`, w.lockedStates)
	ctx.Step(`^it does not mention DRAs$`, w.lockedNoDra)
	ctx.Step(`^the user inspects requirement "([^"]*)"$`, w.inspect)
	ctx.Step(`^the locked-container requirement is active$`, w.lockedActive)
	ctx.Step(`^the user lists requirements that are not in the stale DRA set$`, w.nop)
	ctx.Step(`^their statuses are unchanged$`, w.othersUnchanged)
}
