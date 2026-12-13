//go:build !windows

package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initInitWorkflowSubdirGuardScenarios) }

// subdirWorld is one scenario's git repository whose project is a subdirectory,
// the stub agent, and the result of running init-workflow in the project.
type subdirWorld struct {
	root, proj string
	agentPath  string
	orig       map[string]string // tracked file -> committed content
	custom     map[string]string
	output     string
	runErr     error
}

const subdirValidWorkflow = "workflow extra {\n  step only {\n    run     = \"true\"\n    results = [success, fail]\n  }\n\n  only:success -> done\n  only:fail    -> abort\n}\n"

func (w *subdirWorld) path(rel string) string { return filepath.Join(w.proj, rel) }

func (w *subdirWorld) sh(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %v: %v\n%s", name, args, err, out)
	}
	return nil
}

func (w *subdirWorld) commit() error {
	return w.sh(w.root, "sh", "-c", "git add -A && git -c user.name=t -c user.email=t@t commit -qm project")
}

func (w *subdirWorld) setupAgent(body string) error {
	dir, err := os.MkdirTemp("", "subdir-agent-")
	if err != nil {
		return err
	}
	w.agentPath = filepath.Join(dir, "stub-agent")
	return os.WriteFile(w.agentPath, []byte("#!/bin/sh\ncat >/dev/null\n"+body), 0755)
}

func (w *subdirWorld) requireOutsideWarning(rel string) error {
	if !strings.Contains(w.output, "changed files outside .cloche/") {
		return fmt.Errorf("no outside-.cloche warning in output:\n%s", w.output)
	}
	if !strings.Contains(w.output, "\n  "+rel+"\n") {
		return fmt.Errorf("warning does not list %s:\n%s", rel, w.output)
	}
	return nil
}

func (w *subdirWorld) requireNoWarning() error {
	if strings.Contains(w.output, "outside .cloche/") {
		return fmt.Errorf("unexpected warning:\n%s", w.output)
	}
	return nil
}

func initInitWorkflowSubdirGuardScenarios(ctx *godog.ScenarioContext) {
	w := &subdirWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = subdirWorld{orig: map[string]string{}, custom: map[string]string{}}
		return c, nil
	})

	ctx.Step(`^a git repository whose project "([^"]*)" has a tracked file "([^"]*)"$`, func(project, file string) error {
		root, err := os.MkdirTemp("", "subdir-repo-")
		if err != nil {
			return err
		}
		w.root, w.proj = root, filepath.Join(root, project)
		if err := os.MkdirAll(filepath.Dir(w.path(file)), 0755); err != nil {
			return err
		}
		content := "package main\n\nfunc main() {}\n"
		if err := os.WriteFile(w.path(file), []byte(content), 0644); err != nil {
			return err
		}
		w.orig[file] = content
		// A file at the repository root, so the root and the project differ.
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("mono\n"), 0644); err != nil {
			return err
		}
		if err := w.sh(root, "git", "init", "-q"); err != nil {
			return err
		}
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		cmd := exec.Command(bin, "init", "--new")
		cmd.Dir = w.proj
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("cloche init --new: %v\n%s", err, out)
		}
		return w.commit()
	})

	ctx.Step(`^a subdir stub agent that only adds a valid workflow inside "([^"]*)"$`, func(dir string) error {
		return w.setupAgent(fmt.Sprintf("cat > %sextra.cloche <<'EOF'\n%sEOF\n", dir+"/", subdirValidWorkflow))
	})

	ctx.Step(`^a subdir stub agent that adds a valid workflow and edits "([^"]*)"$`, func(rel string) error {
		return w.setupAgent(fmt.Sprintf("cat > .cloche/extra.cloche <<'EOF'\n%sEOF\necho '// edited by agent' >> %s\n", subdirValidWorkflow, rel))
	})

	ctx.Step(`^a subdir stub agent that edits "([^"]*)", creates "([^"]*)" and writes an invalid workflow$`, func(edit, create string) error {
		return w.setupAgent(fmt.Sprintf("echo '// edited by agent' >> %s\necho stray > %s\nmkdir -p .cloche\necho 'workflow broken {' > .cloche/broken.cloche\n", edit, create))
	})

	ctx.Step(`^the project has a customised "([^"]*)"$`, func(rel string) error {
		b, err := os.ReadFile(w.path(rel))
		if err != nil {
			return fmt.Errorf("scaffold lacks %s: %v", rel, err)
		}
		w.custom[rel] = string(b) + "\n# customised by the user\n"
		if err := os.WriteFile(w.path(rel), []byte(w.custom[rel]), 0644); err != nil {
			return err
		}
		return w.commit()
	})

	ctx.Step(`^a subdir stub agent that rewrites "([^"]*)" with valid content$`, func(rel string) error {
		return w.setupAgent(fmt.Sprintf("printf '%%s' %q > %s\n", strings.Replace(w.custom[rel], "customised by the user", "rewritten by the agent", 1), rel))
	})

	ctx.Step(`^the user runs init-workflow in the project subdirectory$`, func() error {
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(w.proj, 0755); err != nil {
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
		w.output = string(out)
		return nil
	})

	ctx.Step(`^the subdir run succeeds$`, func() error {
		if w.runErr != nil {
			return fmt.Errorf("init-workflow failed: %v\n%s", w.runErr, w.output)
		}
		return nil
	})

	ctx.Step(`^the subdir run fails$`, func() error {
		if w.runErr == nil {
			return fmt.Errorf("init-workflow succeeded; output:\n%s", w.output)
		}
		return nil
	})

	ctx.Step(`^the subdir output has no warning about changes outside "([^"]*)"$`, func(_ string) error {
		return w.requireNoWarning()
	})

	ctx.Step(`^the subdir output warns that "([^"]*)" was changed outside "([^"]*)"$`, func(rel, _ string) error {
		return w.requireOutsideWarning(rel)
	})

	ctx.Step(`^the subdir output does not mention "([^"]*)" files as changed$`, func(dir string) error {
		// Warning lines are the two-space-indented paths after the warning header.
		for _, line := range strings.Split(w.output, "\n") {
			if strings.HasPrefix(line, "  "+dir) {
				return fmt.Errorf("%s reported as changed: %q\n%s", dir, line, w.output)
			}
		}
		return nil
	})

	ctx.Step(`^the subdir file "([^"]*)" has its original content$`, func(rel string) error {
		got, err := os.ReadFile(w.path(rel))
		if err != nil || string(got) != w.orig[rel] {
			return fmt.Errorf("%s not reverted: got %q (%v)\n%s", rel, got, err, w.output)
		}
		return nil
	})

	ctx.Step(`^the subdir file "([^"]*)" does not exist$`, func(rel string) error {
		if _, err := os.Stat(w.path(rel)); err == nil {
			return fmt.Errorf("%s still exists", rel)
		}
		return nil
	})

	ctx.Step(`^the subdir output warns that "([^"]*)" and "([^"]*)" were changed outside "([^"]*)"$`, func(a, b, _ string) error {
		if err := w.requireOutsideWarning(a); err != nil {
			return err
		}
		return w.requireOutsideWarning(b)
	})

	ctx.Step(`^the subdir file "([^"]*)" has its original customised content$`, func(rel string) error {
		got, err := os.ReadFile(w.path(rel))
		if err != nil || string(got) != w.custom[rel] {
			return fmt.Errorf("%s changed: want %q got %q (%v)", rel, w.custom[rel], got, err)
		}
		return nil
	})
}
