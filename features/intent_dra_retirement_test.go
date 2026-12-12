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

func init() { registerScenarios(initIntentDraRetirementScenarios) }

// retireWorld is the state of one scenario of intent_dra_retirement.feature.
// It runs the real `cloche intent` CLI against a copy of this repository's
// tracked .cloche/intent store.
type retireWorld struct {
	project string
	listing string // output of `cloche intent list`
	shown   string // output of `cloche intent show`
	shownID string
}

var lockedReqID = regexp.MustCompile(`(?m)^(req-[0-9a-f]+)\s`)

func (w *retireWorld) cleanup() error {
	if w.project == "" {
		return nil
	}
	return os.RemoveAll(w.project)
}

func (w *retireWorld) cloche(args ...string) (string, error) {
	bin, err := questionsBinary()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(bin, append(args, "--project", w.project)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("cloche %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

// intentStore copies the tracked requirement files into a scratch project.
// Only regular, non-symlink files are copied.
func (w *retireWorld) intentStore() error {
	root := removalRepoRoot()
	tmp, err := os.MkdirTemp("", "intent-retire-")
	if err != nil {
		return err
	}
	w.project = tmp
	out, err := exec.Command("git", "-C", root, "ls-files", ".cloche/intent").Output()
	if err != nil {
		return err
	}
	for _, f := range strings.Fields(string(out)) {
		src := filepath.Join(root, f)
		fi, err := os.Lstat(src)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		dst := filepath.Join(tmp, f)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (w *retireWorld) list() error {
	out, err := w.cloche("intent", "list")
	w.listing = out
	return err
}

func (w *retireWorld) show(id string) error {
	out, err := w.cloche("intent", "show", id)
	w.shown, w.shownID = out, id
	return err
}

// lockedID finds the active requirement that describes locked containers and
// that retired req-f3f4 names as its successor (other active requirements may
// also mention locked containers).
func (w *retireWorld) lockedID() (string, error) {
	successor := ""
	if data, err := os.ReadFile(filepath.Join(w.project, ".cloche/intent/requirements/req-f3f4.md")); err == nil {
		if m := regexp.MustCompile(`(?m)^superseded_by:\s*(req-[0-9a-f]+)`).FindSubmatch(data); m != nil {
			successor = string(m[1])
		}
	}
	for _, line := range strings.Split(w.listing, "\n") {
		if !strings.Contains(line, " active ") {
			continue
		}
		m := lockedReqID.FindStringSubmatch(line)
		if m == nil || (successor != "" && m[1] != successor) {
			continue
		}
		out, err := w.cloche("intent", "show", m[1])
		if err != nil {
			return "", err
		}
		if strings.Contains(out, "locked = true") {
			return m[1], nil
		}
	}
	return "", fmt.Errorf("no active requirement mentions locked = true:\n%s", w.listing)
}

// supersededByLocked reports whether the shown requirement names any active
// locked-container requirement (more than one may describe the lock-down).
func (w *retireWorld) supersededByLocked() error {
	var ids []string
	for _, line := range strings.Split(w.listing, "\n") {
		if !strings.Contains(line, " active ") {
			continue
		}
		m := lockedReqID.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		out, err := w.cloche("intent", "show", m[1])
		if err != nil {
			return err
		}
		if strings.Contains(out, "locked = true") {
			if strings.Contains(w.shown, m[1]) {
				return nil
			}
			ids = append(ids, m[1])
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("no active requirement mentions locked = true:\n%s", w.listing)
	}
	return fmt.Errorf("%s does not name any of %v:\n%s", w.shownID, ids, w.shown)
}

func (w *retireWorld) lockedText() (string, error) {
	if w.listing == "" {
		if err := w.list(); err != nil {
			return "", err
		}
	}
	id, err := w.lockedID()
	if err != nil {
		return "", err
	}
	return w.cloche("intent", "show", id)
}

func (w *retireWorld) field(name string) string {
	for _, line := range strings.Split(w.shown, "\n") {
		if strings.HasPrefix(line, name+":") {
			return strings.TrimSpace(strings.TrimPrefix(line, name+":"))
		}
	}
	return ""
}

func initIntentDraRetirementScenarios(ctx *godog.ScenarioContext) {
	w := &retireWorld{}
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		cerr := w.cleanup()
		*w = retireWorld{}
		return c, cerr
	})

	ctx.Step(`^a project whose intent store holds the original DRA requirements$`, w.intentStore)
	ctx.Step(`^the maintainer lists the intent requirements$`, w.list)
	ctx.Step(`^the maintainer shows the locked-container requirement$`, func() error {
		if err := w.list(); err != nil {
			return err
		}
		id, err := w.lockedID()
		if err != nil {
			return err
		}
		return w.show(id)
	})
	ctx.Step(`^the maintainer shows requirement "([^"]*)"$`, w.show)
	ctx.Step(`^requirement "([^"]*)" is shown as superseded$`, func(id string) error {
		for _, line := range strings.Split(w.listing, "\n") {
			if strings.HasPrefix(line, id+" ") {
				if !strings.Contains(line, " superseded ") {
					return fmt.Errorf("%s is not superseded: %s", id, line)
				}
				return nil
			}
		}
		return fmt.Errorf("%s not in listing", id)
	})
	ctx.Step(`^an active requirement describes "([^"]*)"$`, func(text string) error {
		out, err := w.lockedText()
		if err != nil {
			return err
		}
		if !strings.Contains(out, text) {
			return fmt.Errorf("locked requirement lacks %q:\n%s", text, out)
		}
		return nil
	})
	ctx.Step(`^that requirement mentions a read-only project, an internal network with an egress sidecar honouring network_allow, and no-new-privileges$`, func() error {
		out, err := w.lockedText()
		if err != nil {
			return err
		}
		out = strings.ReplaceAll(out, "`", "") // markdown code spans
		for _, want := range []string{"read-only project", "--internal network", "egress sidecar", "network_allow", "no-new-privileges"} {
			if !strings.Contains(out, want) {
				return fmt.Errorf("locked requirement lacks %q:\n%s", want, out)
			}
		}
		return nil
	})
	ctx.Step(`^it states that CLOCHE_EXTRA_MOUNTS and CLOCHE_EXTRA_ENV are ignored$`, func() error {
		re := regexp.MustCompile("ignores `?CLOCHE_EXTRA_MOUNTS`? and `?CLOCHE_EXTRA_ENV`?")
		if !re.MatchString(w.shown) {
			return fmt.Errorf("requirement does not say they are ignored:\n%s", w.shown)
		}
		return nil
	})
	ctx.Step(`^it is superseded by the locked-container requirement$`, func() error {
		if w.field("Status") != "superseded" {
			return fmt.Errorf("%s status is %q", w.shownID, w.field("Status"))
		}
		if err := w.list(); err != nil {
			return err
		}
		return w.supersededByLocked()
	})
	ctx.Step(`^it is still active$`, func() error {
		if w.field("Status") != "active" {
			return fmt.Errorf("%s status is %q", w.shownID, w.field("Status"))
		}
		return nil
	})
	ctx.Step(`^its text does not mention DRA$`, func() error {
		if removalScan.MatchString(w.shown) {
			return fmt.Errorf("%s still mentions DRA:\n%s", w.shownID, w.shown)
		}
		return nil
	})
	ctx.Step(`^its text is consistent with removing the egress network$`, func() error {
		if !strings.Contains(w.shown, "RemoveEgressNetwork") {
			return fmt.Errorf("text does not account for RemoveEgressNetwork:\n%s", w.shown)
		}
		if strings.Contains(w.shown, "removed only with the main container") {
			return fmt.Errorf("text still says the network goes only with the main container:\n%s", w.shown)
		}
		return nil
	})
	ctx.Step(`^no active requirement mentions "([^"]*)"$`, func(word string) error {
		if err := w.list(); err != nil {
			return err
		}
		for _, line := range strings.Split(w.listing, "\n") {
			m := lockedReqID.FindStringSubmatch(line)
			if m == nil || !strings.Contains(line, " active ") {
				continue
			}
			out, err := w.cloche("intent", "show", m[1])
			if err != nil {
				return err
			}
			if strings.Contains(out, word) {
				return fmt.Errorf("active %s mentions %q", m[1], word)
			}
		}
		return nil
	})
	ctx.Step(`^its original text is still visible$`, func() error {
		if !strings.Contains(w.shown, "The cloche-dra image takes `saga` from the host binary") {
			return fmt.Errorf("original text missing:\n%s", w.shown)
		}
		return nil
	})
	ctx.Step(`^it names the requirement that supersedes it$`, func() error {
		if err := w.list(); err != nil {
			return err
		}
		return w.supersededByLocked()
	})
	ctx.Step(`^every other requirement keeps its status and text$`, func() error {
		// req-1529 is the duplicate locked-container requirement retired later
		// (wrapped_cloche-5u8r), superseded by the locked requirement.
		touched := map[string]bool{"req-f3f4": true, "req-4e9a": true, "req-bea6": true, "req-1529": true}
		root := removalRepoRoot()
		ref := "HEAD"
		if exec.Command("git", "-C", root, "rev-parse", "--verify", "-q", "cloche-base").Run() == nil {
			ref = "cloche-base"
		}
		if w.listing == "" {
			if err := w.list(); err != nil {
				return err
			}
		}
		lockedID, err := w.lockedID()
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(filepath.Join(w.project, ".cloche/intent/requirements"))
		if err != nil {
			return err
		}
		for _, e := range entries {
			id := strings.TrimSuffix(e.Name(), ".md")
			rel := ".cloche/intent/requirements/" + e.Name()
			if touched[id] || id == lockedID {
				continue
			}
			want, err := exec.Command("git", "-C", root, "show", ref+":"+rel).Output()
			if err != nil {
				return fmt.Errorf("%s is new relative to %s", id, ref)
			}
			got, err := os.ReadFile(filepath.Join(w.project, rel))
			if err != nil {
				return err
			}
			if string(got) != string(want) {
				return fmt.Errorf("%s changed relative to %s", id, ref)
			}
		}
		return nil
	})
}
