package features_test

import (
	"context"
	"crypto/sha256"
	"errors"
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
	ctx.Step(`^a leftover-ignore project whose \.clocheignore lists the tracked file "([^"]*)"$`, leftoverIgnoreTrackedFile)
	ctx.Step(`^a leftover-ignore run starts its container$`, leftoverIgnoreRunStarts)
	ctx.Step(`^the leftover-ignore container has "([^"]*)" as committed$`, leftoverIgnoreHasCommitted)
	ctx.Step(`^a leftover-ignore project whose \.clocheignore lists the tracked files "([^"]*)" and "([^"]*)"$`, leftoverIgnoreTrackedFiles)
	ctx.Step(`^a leftover-ignore run edits "([^"]*)", deletes "([^"]*)" and is extracted$`, leftoverIgnoreEditDeleteExtract)
	ctx.Step(`^the leftover-ignore result branch has the edited "([^"]*)"$`, leftoverIgnoreBranchHasEdited)
	ctx.Step(`^the leftover-ignore result branch does not have "([^"]*)"$`, leftoverIgnoreBranchLacks)
	ctx.Step(`^a leftover-ignore project with an untracked file "([^"]*)" named in both \.clocheinclude and \.clocheignore$`, leftoverIgnoreIncludedFile)
	ctx.Step(`^the leftover-ignore container has "([^"]*)" with its host contents$`, leftoverIgnoreHasHostContents)
	ctx.Step(`^a leftover-ignore project with an override for "([^"]*)" which \.clocheignore also lists$`, leftoverIgnoreOverride)
	ctx.Step(`^the leftover-ignore container has the override contents at "([^"]*)"$`, leftoverIgnoreHasOverride)
	ctx.Step(`^after extraction without agent changes the leftover-ignore result branch keeps the committed "([^"]*)"$`, leftoverIgnoreBranchKeepsCommitted)
	ctx.Step(`^a valid leftover-ignore project that still has a \.clocheignore file$`, leftoverIgnoreProjectWithFile)
	ctx.Step(`^the user checks the leftover-ignore project with "([^"]*)"$`, leftoverIgnoreCheck)
	ctx.Step(`^the leftover-ignore output warns that \.clocheignore is no longer read and should be deleted$`, leftoverIgnoreOutputWarns)
	ctx.Step(`^the leftover-ignore command succeeds$`, leftoverIgnoreCommandSucceeds)
	ctx.Step(`^the leftover \.clocheignore is not counted as a doctor failure$`, leftoverIgnoreNotDoctorFailure)
	ctx.Step(`^a valid leftover-ignore project without a \.clocheignore file$`, leftoverIgnoreProjectWithoutFile)
	ctx.Step(`^the leftover-ignore output does not mention \.clocheignore$`, leftoverIgnoreOutputSilent)
	ctx.Step(`^an empty leftover-ignore directory$`, leftoverIgnoreEmptyDir)
	ctx.Step(`^the user initializes it with "([^"]*)"$`, leftoverIgnoreInit)
	ctx.Step(`^the leftover-ignore directory has no \.clocheignore file$`, leftoverIgnoreDirHasNoFile)
	ctx.Step(`^the Cloche repository's tracked files$`, leftoverIgnoreRepoTrackedFiles)
	ctx.Step(`^only the leftover-file warning, its tests and historical records mention clocheignore$`, leftoverIgnoreOnlyAllowedMentions)
	ctx.Step(`^the Cloche repository tracks no \.clocheignore file$`, leftoverIgnoreRepoTracksNoFile)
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

func leftoverIgnoreTrackedFile(file string) error {
	return leftoverIgnoreProject([]string{file}, map[string]string{file: "committed\n"}, nil)
}

func leftoverIgnoreRunStarts() error { return liw.mustStart() }

func leftoverIgnoreHasCommitted(file string) error { return liw.workspaceHas(file) }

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

func leftoverIgnoreIncludedFile(file string) error {
	return leftoverIgnoreProject([]string{file},
		map[string]string{".clocheinclude": file + "\n", "src/main.go": "package main\n"},
		map[string]string{file: "host contents\n"})
}

func leftoverIgnoreHasHostContents(file string) error {
	got, err := liw.readWS(file)
	if err != nil || got != "host contents\n" {
		return fmt.Errorf("container %s = %q (%v), want the host contents", file, got, err)
	}
	return nil
}

func leftoverIgnoreOverride(file string) error {
	return leftoverIgnoreProject([]string{file}, map[string]string{
		file:                        "committed\n",
		".cloche/overrides/" + file: "override\n",
	}, nil)
}

func leftoverIgnoreHasOverride(file string) error {
	got, err := liw.readWS(file)
	if err != nil || got != "override\n" {
		return fmt.Errorf("container %s = %q (%v), want the override contents", file, got, err)
	}
	// The override lands on top of the committed file, not on a hole.
	if out, err := liw.git(liw.ws, "ls-files", file); err != nil || out != file {
		return fmt.Errorf("container does not track %s: %q (%v)", file, out, err)
	}
	return nil
}

func leftoverIgnoreBranchKeepsCommitted(file string) error {
	// The fake docker discards the manifest the start copies to /etc/cloche, so
	// write the one describing what the override wrote.
	etc := liw.tmp()
	manifest := fmt.Sprintf(`{"version":1,"files":{%q:"sha256:%x"}}`, file, sha256.Sum256([]byte("override\n")))
	if err := liw.write(etc, "overrides.json", manifest); err != nil {
		return err
	}
	liw.setenv("FAKE_ETC", etc)
	if err := leftoverIgnoreExtract(); err != nil {
		return err
	}
	got, err := liw.git(liw.repo, "show", leftoverIgnoreBranch+":"+file)
	if err != nil || got != "committed" {
		return fmt.Errorf("%s on the result branch = %q (%v), want the committed contents", file, got, err)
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

func leftoverIgnoreProjectWithFile() error    { return leftoverIgnoreValidProject(true) }
func leftoverIgnoreProjectWithoutFile() error { return leftoverIgnoreValidProject(false) }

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

func leftoverIgnoreOutputSilent() error {
	if strings.Contains(liw.output, ".clocheignore") {
		return fmt.Errorf("output mentions .clocheignore:\n%s", liw.output)
	}
	return nil
}

func leftoverIgnoreEmptyDir() error {
	liw.repo = liw.tmp()
	return nil
}

// Only --new scaffolds project files, so that is the form under test.
func leftoverIgnoreInit(command string) error {
	if command != "cloche init" {
		return fmt.Errorf("unsupported command %q", command)
	}
	if err := leftoverIgnoreCLI("init", "--new", "--no-llm"); err != nil {
		return err
	}
	return leftoverIgnoreCommandSucceeds()
}

func leftoverIgnoreDirHasNoFile() error {
	if _, err := os.Lstat(filepath.Join(liw.repo, ".cloche", "develop.cloche")); err != nil {
		return fmt.Errorf("init did not scaffold the project: %w\n%s", err, liw.output)
	}
	if _, err := os.Lstat(filepath.Join(liw.repo, ".clocheignore")); !os.IsNotExist(err) {
		return fmt.Errorf("init left a .clocheignore (stat err: %v)", err)
	}
	return nil
}

// The repository scans use git, never a tree walk, so untracked directories such
// as .gitworktrees/ are not searched.
func leftoverIgnoreRepoTrackedFiles() error {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return fmt.Errorf("locating the Cloche repository: %w", err)
	}
	liw.repo = strings.TrimSpace(string(out))
	return nil
}

// Allowed: the validate/doctor warning, its tests and historical records.
func leftoverIgnoreOnlyAllowedMentions() error {
	cmd := exec.Command("git", "grep", "-liI", "clocheignore", "--", ".",
		":!cmd/cloche/validate.go", ":!cmd/cloche/doctor.go", ":!cmd/cloche/init_test.go",
		":!features/clocheignore_removal.feature", ":!features/clocheignore_removal_test.go",
		":!CHANGELOG.md", ":!docs/CHANGELOG-DETAILED.md", ":!docs/plans", ":!.cloche/intent")
	cmd.Dir = liw.repo
	out, err := cmd.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 { // no matches
		return nil
	}
	if err != nil {
		return fmt.Errorf("git grep: %w", err)
	}
	return fmt.Errorf("files still mention clocheignore:\n%s", out)
}

func leftoverIgnoreRepoTracksNoFile() error {
	cmd := exec.Command("git", "ls-files", "--", ".clocheignore", "**/.clocheignore")
	cmd.Dir = liw.repo
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	if len(out) > 0 {
		return fmt.Errorf("tracked .clocheignore files:\n%s", out)
	}
	return nil
}
