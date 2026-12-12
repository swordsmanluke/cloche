package features_test

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/intent"
)

func init() { registerScenarios(initStaleDRAIntentScenarios) }

type staleDRAWorld struct {
	id      string
	checked []string // ids notActiveDRA has examined
	root    string
	reqs    map[string]*intent.Requirement
	out     string
	err     error
}

func (w *staleDRAWorld) load() error {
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

func (w *staleDRAWorld) run(cmdline string) error {
	if err := w.load(); err != nil {
		return err
	}
	args := strings.Fields(cmdline)
	if len(args) < 2 || args[0] != "cloche" {
		return fmt.Errorf("unsupported command %q", cmdline)
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args[1:]...)
	cmd.Dir = w.root
	out, err := cmd.CombinedOutput()
	w.out, w.err = string(out), err
	return nil
}

// mentionsDRA reports whether an active requirement describes removed behaviour.
func mentionsDRA(r *intent.Requirement) bool {
	if removalScan.MatchString(r.Body) || strings.Contains(r.Body, "charter.md") || strings.Contains(r.Body, "notes.md") {
		return true
	}
	for _, d := range r.Scope.Domains {
		if d == "dras" {
			return true
		}
	}
	return false
}

func (w *staleDRAWorld) req7eeeClean() error {
	r, ok := w.reqs["req-7eee"]
	if !ok {
		return fmt.Errorf("req-7eee is missing: requirements are retired, never deleted")
	}
	if r.Status == intent.StatusActive && mentionsDRA(r) {
		return fmt.Errorf("req-7eee is active and still describes DRAs")
	}
	return nil
}

func (w *staleDRAWorld) lockedReq() (*intent.Requirement, error) {
	return lockedReqIn(w.reqs)
}

// lockedReqIn finds the locked-container requirement (req-b5c0) by id and
// rejects any other active requirement that describes a locked DRA image.
func lockedReqIn(reqs map[string]*intent.Requirement) (*intent.Requirement, error) {
	r, ok := reqs["req-b5c0"]
	if !ok || r.Status != intent.StatusActive {
		return nil, fmt.Errorf("req-b5c0 (locked container) is missing or not active")
	}
	for id, other := range reqs {
		if id != r.ID && other.Status == intent.StatusActive && strings.Contains(other.Body, "locked") && mentionsDRA(other) {
			return nil, fmt.Errorf("active requirement %s describes a locked DRA image", id)
		}
	}
	return r, nil
}

func (w *staleDRAWorld) readLocked() error { return w.load() }

func (w *staleDRAWorld) lockedRefers() error {
	r, err := w.lockedReq()
	if err != nil {
		return err
	}
	if !strings.Contains(r.Body, "locked = true") {
		return fmt.Errorf("%s does not state container { locked = true } (req-b5c0)", r.ID)
	}
	if mentionsDRA(r) {
		return fmt.Errorf("%s mentions DRAs", r.ID)
	}
	return nil
}

func (w *staleDRAWorld) noneActiveDescribeDRA() error {
	for id, r := range w.reqs {
		if r.Status == intent.StatusActive && mentionsDRA(r) {
			return fmt.Errorf("active requirement %s describes removed DRA behaviour", id)
		}
	}
	return nil
}

func (w *staleDRAWorld) notActiveDRA(id string) error {
	w.checked = append(w.checked, id)
	r, ok := w.reqs[id]
	if !ok {
		return fmt.Errorf("%s is missing: requirements are retired, never deleted", id)
	}
	if r.Status == intent.StatusActive && mentionsDRA(r) {
		return fmt.Errorf("%s is an active description of removed DRA behaviour", id)
	}
	return nil
}

func (w *staleDRAWorld) b5c0Active() error {
	r, ok := w.reqs["req-b5c0"]
	if !ok || r.Status != intent.StatusActive {
		return fmt.Errorf("req-b5c0 is not active")
	}
	return nil
}

func (w *staleDRAWorld) listParses() error {
	if w.err != nil {
		return fmt.Errorf("cloche intent list failed: %v\n%s", w.err, w.out)
	}
	if err := w.load(); err != nil {
		return err
	}
	if len(w.reqs) == 0 {
		return fmt.Errorf("no requirements parsed")
	}
	return nil
}

func initStaleDRAIntentScenarios(ctx *godog.ScenarioContext) {
	w := &staleDRAWorld{}
	// "the project's intent requirements" is bound by retire_dra_requirements_test.go.
	ctx.Step(`^the operator runs the intent command "([^"]*)"$`, w.run)
	ctx.Step(`^req-7eee is either absent from the active list or active with no mention of DRAs, charter\.md or notes\.md$`, func() error {
		if err := w.load(); err != nil {
			return err
		}
		return w.req7eeeClean()
	})
	ctx.Step(`^the operator reads the active requirement about locked-down containers$`, w.readLocked)
	ctx.Step(`^it refers to container \{ locked = true \} \(req-b5c0\) and not to a DRA image$`, w.lockedRefers)
	ctx.Step(`^the operator lists the active requirements$`, w.readLocked)
	ctx.Step(`^none of them describes DRA directories, a DRA image or the "dras" domain as current behaviour$`, w.noneActiveDescribeDRA)
	ctx.Step(`^the operator looks up requirement (req-[0-9a-f]+)$`, func(id string) error { w.id = id; return w.load() })
	ctx.Step(`^it is not an active description of removed DRA behaviour$`, func() error {
		if w.id == "" {
			return fmt.Errorf("no requirement was looked up")
		}
		return w.notActiveDRA(w.id)
	})
	ctx.Step(`^req-b5c0 is still active$`, w.b5c0Active)
	ctx.Step(`^the command succeeds and every requirement file parses$`, w.listParses)
}
