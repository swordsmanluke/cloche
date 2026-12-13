//go:build !windows

package features_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initInitWorkflowProtectScenarios) }

// protectWorld is one scenario's git project, stub agent and the result of
// running `cloche init-workflow --agent <stub>` in it.
type protectWorld struct {
	proj      string
	custom    map[string]string // customised file -> content
	agentPath string
	output    string
	runErr    error
	ran       bool
	fileOrig  map[string]string
}

const protectValidWorkflow = "workflow extra {\n  step only {\n    run     = \"true\"\n    results = [success, fail]\n  }\n\n  only:success -> done\n  only:fail    -> abort\n}\n"

func (w *protectWorld) path(rel string) string { return filepath.Join(w.proj, rel) }

func (w *protectWorld) sh(dir string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %v: %v\n%s", name, args, err, out)
	}
	return nil
}

func (w *protectWorld) writeFile(rel, content string) error {
	if err := os.MkdirAll(filepath.Dir(w.path(rel)), 0755); err != nil {
		return err
	}
	return os.WriteFile(w.path(rel), []byte(content), 0644)
}

// setupAgent writes a stub agent script whose body is the given shell lines,
// run with the project as its working directory.
func (w *protectWorld) setupAgent(body string) error {
	dir, err := os.MkdirTemp("", "protect-agent-")
	if err != nil {
		return err
	}
	w.agentPath = filepath.Join(dir, "stub-agent")
	return os.WriteFile(w.agentPath, []byte("#!/bin/sh\ncat >/dev/null\n"+body), 0755)
}

func (w *protectWorld) read(rel string) (string, error) {
	b, err := os.ReadFile(w.path(rel))
	return string(b), err
}

func initInitWorkflowProtectScenarios(ctx *godog.ScenarioContext) {
	w := &protectWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = protectWorld{custom: map[string]string{}, fileOrig: map[string]string{}}
		return c, nil
	})

	ctx.Step(`^a project with a customised "([^"]*)", "([^"]*)" and "([^"]*)"$`, func(a, b, c string) error {
		dir, err := os.MkdirTemp("", "protect-proj-")
		if err != nil {
			return err
		}
		w.proj = dir
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		if err := w.sh(dir, "git", "init", "-q"); err != nil {
			return err
		}
		cmd := exec.Command(bin, "init", "--new")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("cloche init --new: %v\n%s", err, out)
		}
		for _, rel := range []string{a, b, c} {
			orig, err := w.read(rel)
			if err != nil {
				return fmt.Errorf("scaffold lacks %s: %v", rel, err)
			}
			w.custom[rel] = orig + "\n# customised by the user: " + rel + "\n"
			if err := w.writeFile(rel, w.custom[rel]); err != nil {
				return err
			}
		}
		if err := w.writeFile("src/main.go", "package main\n\nfunc main() {}\n"); err != nil {
			return err
		}
		w.fileOrig["src/main.go"] = "package main\n\nfunc main() {}\n"
		return w.sh(dir, "sh", "-c", "git add -A && git -c user.name=t -c user.email=t@t commit -qm project")
	})

	ctx.Step(`^a stub agent that rewrites those three files with valid content$`, func() error {
		body := ""
		for rel, content := range w.custom {
			// Keep the content valid for its type by appending a comment.
			body += fmt.Sprintf("printf '%%s' %q > %s\n", strings.Replace(content, "customised by the user", "rewritten by the agent", 1), rel)
		}
		return w.setupAgent(body)
	})

	ctx.Step(`^the user runs init-workflow with the stub agent$`, func() error {
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		cmd := exec.Command(bin, "init-workflow", "--non-interactive", "--agent", w.agentPath)
		cmd.Dir = w.proj
		cmd.Env = append(os.Environ(), "CLOCHE_INIT_AGENT_TIMEOUT=60s")
		done := make(chan struct{})
		var out []byte
		go func() { out, w.runErr = cmd.CombinedOutput(); close(done) }()
		select {
		case <-done:
		case <-time.After(90 * time.Second):
			cmd.Process.Kill()
			return fmt.Errorf("init-workflow did not finish")
		}
		w.output, w.ran = string(out), true
		return nil
	})

	ctx.Step(`^each of those three files has its original customised content$`, func() error {
		for rel, want := range w.custom {
			got, err := w.read(rel)
			if err != nil || got != want {
				return fmt.Errorf("%s changed: want %q got %q (%v)\noutput:\n%s", rel, want, got, err, w.output)
			}
		}
		return nil
	})

	ctx.Step(`^the output says the existing files were left untouched$`, func() error {
		for rel := range w.custom {
			if !strings.Contains(w.output, ".cloche/"+strings.TrimPrefix(rel, ".cloche/")+" (existing file left unchanged)") {
				return fmt.Errorf("output does not say %s was left unchanged:\n%s", rel, w.output)
			}
		}
		return nil
	})

	ctx.Step(`^a stub agent that adds "([^"]*)" and rewrites "([^"]*)"$`, func(add, rewrite string) error {
		body := fmt.Sprintf("mkdir -p $(dirname %s)\necho 'review prompt by agent' > %s\necho 'FROM scratch' > %s\n", add, add, rewrite)
		return w.setupAgent(body)
	})

	ctx.Step(`^"([^"]*)" exists with the agent's content$`, func(rel string) error {
		got, err := w.read(rel)
		if err != nil {
			return fmt.Errorf("%s missing: %v\noutput:\n%s", rel, err, w.output)
		}
		if strings.TrimSpace(got) != "review prompt by agent" {
			return fmt.Errorf("%s has unexpected content %q", rel, got)
		}
		return nil
	})

	ctx.Step(`^"([^"]*)" has its original customised content$`, func(rel string) error {
		got, err := w.read(rel)
		if err != nil || got != w.custom[rel] {
			return fmt.Errorf("%s changed: want %q got %q (%v)", rel, w.custom[rel], got, err)
		}
		return nil
	})

	ctx.Step(`^a stub agent that adds a valid workflow and also edits "([^"]*)"$`, func(rel string) error {
		return w.setupAgent(fmt.Sprintf("cat > .cloche/extra.cloche <<'EOF'\n%sEOF\necho '// edited by agent' >> %s\n", protectValidWorkflow, rel))
	})

	ctx.Step(`^the output warns that "([^"]*)" was changed outside "([^"]*)"$`, func(rel, _ string) error {
		return w.checkOutsideWarning(rel)
	})

	ctx.Step(`^a stub agent that edits "([^"]*)", creates "([^"]*)" and writes an invalid workflow$`, func(edit, create string) error {
		return w.setupAgent(fmt.Sprintf("echo '// edited by agent' >> %s\necho stray > %s\necho 'workflow broken {' > .cloche/broken.cloche\n", edit, create))
	})

	ctx.Step(`^the command fails$`, func() error {
		if w.runErr == nil {
			return fmt.Errorf("init-workflow succeeded; output:\n%s", w.output)
		}
		return nil
	})

	ctx.Step(`^"([^"]*)" has its original content and "([^"]*)" does not exist$`, func(rel, gone string) error {
		got, err := w.read(rel)
		if err != nil || got != w.fileOrig[rel] {
			return fmt.Errorf("%s not reverted: got %q (%v)", rel, got, err)
		}
		if _, err := os.Stat(w.path(gone)); err == nil {
			return fmt.Errorf("%s still exists", gone)
		}
		return nil
	})

	ctx.Step(`^the output warns that "([^"]*)" and "([^"]*)" were changed outside "([^"]*)"$`, func(a, b, _ string) error {
		if err := w.checkOutsideWarning(a); err != nil {
			return err
		}
		return w.checkOutsideWarning(b)
	})

	ctx.Step(`^a stub agent that only adds a valid new workflow inside "([^"]*)"$`, func(_ string) error {
		return w.setupAgent(fmt.Sprintf("cat > .cloche/extra.cloche <<'EOF'\n%sEOF\n", protectValidWorkflow))
	})

	ctx.Step(`^the output contains no warning about changes outside "([^"]*)"$`, func(_ string) error {
		if w.runErr != nil {
			return fmt.Errorf("init-workflow failed unexpectedly: %v\n%s", w.runErr, w.output)
		}
		if strings.Contains(w.output, "outside .cloche/") {
			return fmt.Errorf("unexpected warning:\n%s", w.output)
		}
		return nil
	})
}

// checkOutsideWarning requires a warning line naming rel as changed outside .cloche/.
func (w *protectWorld) checkOutsideWarning(rel string) error {
	if !strings.Contains(w.output, "changed files outside .cloche/") {
		return fmt.Errorf("no outside-.cloche warning in output:\n%s", w.output)
	}
	if !bytes.Contains([]byte(w.output), []byte("  "+rel+"\n")) {
		return fmt.Errorf("warning does not list %s:\n%s", rel, w.output)
	}
	return nil
}
