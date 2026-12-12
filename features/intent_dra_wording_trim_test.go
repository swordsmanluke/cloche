package features_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initIntentDraWordingTrimScenarios) }

// trimWorld is the state of one scenario of intent_dra_wording_trim.feature.
// It reads the tracked requirement files of this repository directly.
type trimWorld struct {
	id   string
	text string // whole file of the requirement being read
}

var (
	trimDraWord = regexp.MustCompile(`(?i)\bdras?\b`)
	trimFront   = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n(.*)\z`)
)

func trimPath(id string) string {
	return filepath.Join(removalRepoRoot(), ".cloche", "intent", "requirements", id+".md")
}

// trimRead reads a requirement file, refusing symlinks and non-regular files.
func trimRead(id string) (string, error) {
	p := trimPath(id)
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", p)
	}
	b, err := os.ReadFile(p)
	return string(b), err
}

func (w *trimWorld) read(id string) error {
	t, err := trimRead(id)
	if err != nil {
		return err
	}
	w.id, w.text = id, t
	return nil
}

func (w *trimWorld) parts() (front, body string, err error) {
	m := trimFront.FindStringSubmatch(w.text)
	if m == nil {
		return "", "", fmt.Errorf("%s has no front matter", w.id)
	}
	return m[1], m[2], nil
}

func (w *trimWorld) why() (string, error) {
	_, body, err := w.parts()
	if err != nil {
		return "", err
	}
	i := strings.Index(body, "**Why:**")
	if i < 0 {
		return "", fmt.Errorf("%s has no Why", w.id)
	}
	return body[i:], nil
}

func (w *trimWorld) hints() (string, error) {
	front, _, err := w.parts()
	if err != nil {
		return "", err
	}
	m := regexp.MustCompile(`(?s)hints:\n(.*?)\nconfidence:`).FindStringSubmatch(front)
	if m == nil {
		return "", fmt.Errorf("%s has no hints", w.id)
	}
	return m[1], nil
}

func (w *trimWorld) domains() ([]string, error) {
	front, _, err := w.parts()
	if err != nil {
		return nil, err
	}
	m := regexp.MustCompile(`(?s)domains:\n(.*?)\nhints:`).FindStringSubmatch(front)
	if m == nil {
		return nil, fmt.Errorf("%s has no domains", w.id)
	}
	var out []string
	for _, l := range strings.Split(m[1], "\n") {
		out = append(out, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "- ")))
	}
	return out, nil
}

func initIntentDraWordingTrimScenarios(ctx *godog.ScenarioContext) {
	w := &trimWorld{}
	ids := []string{"req-32fa", "req-4658", "req-2797"}

	ctx.Step(`^the project's intent requirements for the wording trim$`, func() error {
		_, err := os.Stat(filepath.Join(removalRepoRoot(), ".cloche", "intent", "requirements"))
		return err
	})
	ctx.Step(`^the user lists the requirements for the wording trim$`, func() error { return nil })
	ctx.Step(`^the user reads requirement "([^"]*)" for the wording trim$`, w.read)

	ctx.Step(`^it names the per-project signal token as the credential that remains$`, func() error {
		_, body, err := w.parts()
		if err != nil {
			return err
		}
		if !strings.Contains(body, "per-project signal token") {
			return fmt.Errorf("%s does not name the per-project signal token", w.id)
		}
		return nil
	})
	ctx.Step(`^it names no per-run /mcp token and no per-wake-up credential$`, func() error {
		_, body, err := w.parts()
		if err != nil {
			return err
		}
		if strings.Contains(body, "/mcp") || strings.Contains(body, "wake-up") {
			return fmt.Errorf("%s still names a /mcp or wake-up credential", w.id)
		}
		return nil
	})
	ctx.Step(`^its domains are "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		d, err := w.domains()
		if err != nil {
			return err
		}
		if len(d) != 2 || d[0] != a || d[1] != b {
			return fmt.Errorf("domains = %v, want [%s %s]", d, a, b)
		}
		return nil
	})
	ctx.Step(`^none of its hints mention a DRA or the /mcp token$`, func() error {
		h, err := w.hints()
		if err != nil {
			return err
		}
		if trimDraWord.MatchString(h) || strings.Contains(h, "/mcp") {
			return fmt.Errorf("hints still mention DRA or /mcp:\n%s", h)
		}
		return nil
	})
	ctx.Step(`^its Why still explains that routes with their own credential stay guarded$`, func() error {
		y, err := w.why()
		if err != nil {
			return err
		}
		if !strings.Contains(y, "carry their own credential stay guarded") {
			return fmt.Errorf("Why lost its guarded-routes explanation: %s", y)
		}
		return nil
	})
	ctx.Step(`^its Why does not mention DRAs$`, func() error {
		y, err := w.why()
		if err != nil {
			return err
		}
		if trimDraWord.MatchString(y) {
			return fmt.Errorf("Why mentions DRA: %s", y)
		}
		return nil
	})
	ctx.Step(`^it says the budget cap stops the loop and timed work$`, func() error {
		if !strings.Contains(w.text, "(loop, timed work)") {
			return fmt.Errorf("%s does not list loop and timed work", w.id)
		}
		return nil
	})
	ctx.Step(`^it does not mention DRAs$`, func() error {
		if trimDraWord.MatchString(w.text) {
			return fmt.Errorf("%s mentions DRA", w.id)
		}
		return nil
	})
	ctx.Step(`^manual "cloche run" still works with a warning$`, func() error {
		if !strings.Contains(w.text, "manual `cloche run` still works with a warning") {
			return fmt.Errorf("%s lost the manual-run clause", w.id)
		}
		return nil
	})
	ctx.Step(`^in-flight runs still get a grace period and are parked, not killed$`, func() error {
		if !strings.Contains(w.text, "`grace` period") || !strings.Contains(w.text, "parked") || !strings.Contains(w.text, "not killed") {
			return fmt.Errorf("%s lost the grace/parking clause", w.id)
		}
		return nil
	})
	ctx.Step(`^"emergency_overflow" is still described$`, func() error {
		if !strings.Contains(w.text, "`emergency_overflow`") {
			return fmt.Errorf("%s lost emergency_overflow", w.id)
		}
		return nil
	})

	// The over-cap behaviour is exercised by the gRPC server's own test: a
	// hand-started run is launched and carries a budget warning.
	var runOut string
	ctx.Step(`^the daemon-wide budget cap has been reached$`, func() error { return nil })
	ctx.Step(`^the user runs "cloche run" manually$`, func() error {
		cmd := exec.Command("go", "test", "-count=1", "-run", "TestRunWorkflow_OverCapWarnsButResumeFlowStillWorks", "./internal/adapters/grpc/")
		cmd.Dir = removalRepoRoot()
		out, err := cmd.CombinedOutput()
		runOut = string(out)
		if err != nil {
			return fmt.Errorf("over-cap run test failed: %v\n%s", err, out)
		}
		return nil
	})
	ctx.Step(`^the run is launched$`, func() error {
		if !strings.Contains(runOut, "ok") {
			return fmt.Errorf("run was not launched:\n%s", runOut)
		}
		return nil
	})
	ctx.Step(`^a budget-cap warning is shown$`, func() error {
		// The test asserts resp.BudgetWarning mentions the cap and "by hand";
		// the CLI prints it as "warning: ..." (cmd/cloche/main.go).
		b, err := os.ReadFile(filepath.Join(removalRepoRoot(), "cmd", "cloche", "main.go"))
		if err != nil {
			return err
		}
		if !strings.Contains(string(b), "resp.BudgetWarning") {
			return fmt.Errorf("CLI does not print the budget warning")
		}
		return nil
	})

	ctx.Step(`^its requirement text is otherwise unchanged$`, func() error {
		if !strings.Contains(w.text, "The tracker module contract has phases list-tasks, claim-task, close-task, release-task") {
			return fmt.Errorf("%s requirement text changed", w.id)
		}
		return nil
	})

	var found string
	ctx.Step(`^the tracked files for "([^"]*)", "([^"]*)" and "([^"]*)" are searched for DRA wording$`,
		func(a, b, c string) error {
			var files []string
			for _, id := range []string{a, b, c} {
				files = append(files, ".cloche/intent/requirements/"+id+".md")
			}
			args := append([]string{"-C", removalRepoRoot(), "grep", "-n", "-i", "-w", "-E", "dras?", "--"}, files...)
			out, err := exec.Command("git", args...).Output()
			// git grep exits 1 when nothing matches; any other failure is real.
			var exitErr *exec.ExitError
			if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1) {
				return fmt.Errorf("git grep failed: %w", err)
			}
			found = strings.TrimSpace(string(out))
			return nil
		})
	ctx.Step(`^no match is found$`, func() error {
		if found != "" {
			return fmt.Errorf("DRA wording remains:\n%s", found)
		}
		return nil
	})
	ctx.Step(`^"([^"]*)", "([^"]*)" and "([^"]*)" are listed as active$`, func(a, b, c string) error {
		for _, id := range []string{a, b, c} {
			t, err := trimRead(id)
			if err != nil {
				return err
			}
			if !strings.Contains(t, "\nstatus: active\n") {
				return fmt.Errorf("%s is not active", id)
			}
		}
		return nil
	})
	ctx.Step(`^each of them is marked as edited by the user$`, func() error {
		for _, id := range ids {
			t, err := trimRead(id)
			if err != nil {
				return err
			}
			if !strings.Contains(t, "\nuser_edited: true\n") {
				return fmt.Errorf("%s is not marked user_edited", id)
			}
		}
		return nil
	})
	ctx.Step(`^each of them still parses with its original id and provenance$`, func() error {
		for _, id := range ids {
			t, err := trimRead(id)
			if err != nil {
				return err
			}
			if !strings.Contains(t, "\nid: "+id+"\n") || !strings.Contains(t, "\nprovenance:\n") ||
				!trimFront.MatchString(t) {
				return fmt.Errorf("%s lost its id or provenance", id)
			}
		}
		return nil
	})
}
