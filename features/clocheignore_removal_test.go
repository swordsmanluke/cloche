package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
)

// Step definitions for clocheignore_removal.feature. Container scenarios run the
// real Runtime.Start (seed push included) against the fake docker and the real
// extraction against the resulting workspace; CLI scenarios run the real binary.

func init() { registerScenarios(initClocheignoreRemovalScenarios) }

// leftoverIgnoreWorld reuses the push-seed fixture for the project, the fake
// docker and the container start.
type leftoverIgnoreWorld struct {
	pushSeedCtx
	output  string
	exitErr error
}

var liw leftoverIgnoreWorld

const leftoverIgnoreBranch = "cloche/leftover-ignore"

func initClocheignoreRemovalScenarios(ctx *godog.ScenarioContext) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		liw.cleanup()
		liw = leftoverIgnoreWorld{}
		return c, nil
	})
	ctx.Step(`^a leftover-ignore project whose \.clocheignore lists the tracked files "([^"]*)" and "([^"]*)"$`, leftoverIgnoreTrackedFiles)
	ctx.Step(`^a leftover-ignore run edits "([^"]*)", deletes "([^"]*)" and is extracted$`, leftoverIgnoreEditDeleteExtract)
	ctx.Step(`^the leftover-ignore result branch has the edited "([^"]*)"$`, leftoverIgnoreBranchHasEdited)
	ctx.Step(`^the leftover-ignore result branch does not have "([^"]*)"$`, leftoverIgnoreBranchLacks)
	ctx.Step(`^a valid leftover-ignore project that still has a \.clocheignore file$`, leftoverIgnoreProjectWithFile)
	ctx.Step(`^the user checks the leftover-ignore project with "([^"]*)"$`, leftoverIgnoreCheck)
	ctx.Step(`^the leftover-ignore output warns that \.clocheignore is no longer read and should be deleted$`, leftoverIgnoreOutputWarns)
	ctx.Step(`^the leftover-ignore command succeeds$`, leftoverIgnoreCommandSucceeds)
	ctx.Step(`^the leftover \.clocheignore is not counted as a doctor failure$`, leftoverIgnoreNotDoctorFailure)
}

// leftoverIgnoreProject commits files plus a .clocheignore listing ignored,
// writes the untracked files afterwards and prepares a container start.
func leftoverIgnoreProject(ignored []string, committed, untracked map[string]string) error {
	liw.repo = liw.tmp()
	if _, err := liw.git(liw.repo, "init", "-q", "-b", "master"); err != nil {
		return err
	}
	committed[".clocheignore"] = strings.Join(ignored, "\n") + "\n"
	for rel, content := range committed {
		if err := liw.write(liw.repo, rel, content); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "base"}} {
		if _, err := liw.git(liw.repo, args...); err != nil {
			return err
		}
	}
	var err error
	if liw.tip, err = liw.git(liw.repo, "rev-parse", "HEAD"); err != nil {
		return err
	}
	for rel, content := range untracked {
		if err := liw.write(liw.repo, rel, content); err != nil {
			return err
		}
	}
	return liw.prepareStart()
}

func leftoverIgnoreTrackedFiles(edited, deleted string) error {
	return leftoverIgnoreProject([]string{edited, deleted},
		map[string]string{edited: "original\n", deleted: "obsolete\n"}, nil)
}

// leftoverIgnoreExtract publishes the container workspace onto a branch cut
// from the base commit.
func leftoverIgnoreExtract() error {
	if _, err := liw.git(liw.repo, "branch", leftoverIgnoreBranch, liw.tip); err != nil {
		return err
	}
	_, err := docker.ExtractFromLocalWorkspace(context.Background(), docker.ExtractOptions{
		ContainerID: psContainer, RepoDir: liw.repo, Branch: leftoverIgnoreBranch, BaseSHA: liw.tip,
		RunID: "run1", WorkflowName: "develop", Result: "succeeded", ScopedDir: filepath.Join(liw.tmp(), "scoped.git"),
	}, liw.ws)
	return err
}

func leftoverIgnoreEditDeleteExtract(edited, deleted string) error {
	if err := liw.mustStart(); err != nil {
		return err
	}
	// The agent can only edit and delete what the start put there.
	for _, f := range []string{edited, deleted} {
		if err := liw.workspaceHas(f); err != nil {
			return err
		}
	}
	if err := liw.write(liw.ws, edited, "edited by the agent\n"); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(liw.ws, deleted)); err != nil {
		return err
	}
	return leftoverIgnoreExtract()
}

func leftoverIgnoreBranchHasEdited(file string) error {
	got, err := liw.git(liw.repo, "show", leftoverIgnoreBranch+":"+file)
	if err != nil || got != "edited by the agent" {
		return fmt.Errorf("%s on the result branch = %q (%v), want the agent's edit", file, got, err)
	}
	return nil
}

func leftoverIgnoreBranchLacks(file string) error {
	out, err := liw.git(liw.repo, "ls-tree", "--name-only", leftoverIgnoreBranch, file)
	if err != nil || out != "" {
		return fmt.Errorf("%s is still on the result branch: %q (%v)", file, out, err)
	}
	return nil
}

func leftoverIgnoreValidProject(withFile bool) error {
	liw.repo = liw.tmp()
	files := map[string]string{
		".cloche/config.toml": "active = true\n",
		".cloche/develop.cloche": `workflow develop {
  step build {
    run = "true"
    results = [success, fail]
  }
  build:success -> done
  build:fail -> abort
}
`,
	}
	if withFile {
		files[".clocheignore"] = "secrets/\n"
	}
	for rel, content := range files {
		if err := liw.write(liw.repo, rel, content); err != nil {
			return err
		}
	}
	return nil
}

func leftoverIgnoreProjectWithFile() error { return leftoverIgnoreValidProject(true) }

// leftoverIgnoreCLI runs the cloche binary in liw.repo with a private HOME, no
// daemon and a fake docker, so nothing on the machine is touched.
func leftoverIgnoreCLI(args ...string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	fake, err := fakedocker.Install(liw.tmp())
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = liw.repo
	cmd.Env = append(os.Environ(), "HOME="+liw.tmp(), "CLOCHE_ADDR=127.0.0.1:1",
		"PATH="+fake.BinDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	liw.output, liw.exitErr = string(out), err
	return nil
}

func leftoverIgnoreCheck(command string) error {
	switch command {
	case "cloche validate":
		return leftoverIgnoreCLI("validate")
	case "cloche doctor":
		return leftoverIgnoreCLI("doctor", "--timeout", "5s")
	}
	return fmt.Errorf("unsupported command %q", command)
}

func leftoverIgnoreOutputWarns() error {
	if !strings.Contains(liw.output, ".clocheignore is no longer read; delete it") {
		return fmt.Errorf("no leftover-file warning in output:\n%s", liw.output)
	}
	return nil
}

func leftoverIgnoreCommandSucceeds() error {
	if liw.exitErr != nil {
		return fmt.Errorf("command failed: %v\n%s", liw.exitErr, liw.output)
	}
	return nil
}

// leftoverIgnoreNotDoctorFailure checks the file's own line says "warning" and
// that doctor fails exactly the same checks once the file is gone (some checks
// fail here regardless: there is no daemon).
func leftoverIgnoreNotDoctorFailure() error {
	failures := func(out string) string {
		var f []string
		for _, l := range strings.Split(out, "\n") {
			if strings.HasSuffix(l, "FAIL") {
				f = append(f, l)
			}
		}
		return strings.Join(f, "\n")
	}
	warned := false
	for _, l := range strings.Split(liw.output, "\n") {
		if strings.Contains(l, "leftover .clocheignore") && strings.HasSuffix(l, "warning") {
			warned = true
		}
	}
	if !warned {
		return fmt.Errorf("the leftover-file check is not reported as a warning:\n%s", liw.output)
	}
	with := failures(liw.output)
	if err := os.Remove(filepath.Join(liw.repo, ".clocheignore")); err != nil {
		return err
	}
	if err := leftoverIgnoreCheck("cloche doctor"); err != nil {
		return err
	}
	if without := failures(liw.output); with != without {
		return fmt.Errorf("failed checks differ with the file:\n%s\nwithout it:\n%s", with, without)
	}
	return nil
}
