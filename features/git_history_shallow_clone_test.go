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
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initGitHistoryScenarios) }

// Container steps use a real git repo, the real push that seeds the container, and the real extraction code against that clone as the
// container workspace (no Docker daemon).
func initGitHistoryScenarios(ctx *godog.ScenarioContext) {
	w := &gitHistoryWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = gitHistoryWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, f := range w.cleanup {
			f()
		}
		return c, nil
	})
	ctx.Step(`^a container has been started for the workflow at the base commit$`, w.startContainer)
	ctx.Step(`^a container is started for the workflow at the base commit$`, w.startContainer)
	ctx.Step(`^a git repository with several commits and a workflow where every step sets git_history = "shallow"$`, func() error { return w.repoAndWorkflow("shallow", "shallow") })
	ctx.Step(`^a git repository with several commits and a workflow where one step sets git_history = "full"$`, func() error { return w.repoAndWorkflow("shallow", "full") })
	ctx.Step(`^a git repository with several commits and a workflow whose steps set no git_history$`, func() error { return w.repoAndWorkflow("", "") })
	ctx.Step(`^a git repository with several commits and a workflow with a "shallow" step and a "full" step$`, func() error { return w.repoAndWorkflow("shallow", "full") })
	ctx.Step(`^a step commits a change inside the container$`, w.commitInContainer)
	ctx.Step(`^a step writes a symlink to a host file in the container's output$`, w.writeSymlink)
	ctx.Step(`^a workflow file where step "build" sets git_history = "bogus"$`, func() error { return w.load("bogus") })
	ctx.Step(`^a workflow file with steps setting git_history to "shallow" and "full"$`, func() error { return w.load("shallow", "full") })
	ctx.Step(`^it documents the git_history key with values "shallow" and "full"$`, func() error {
		for _, want := range []string{"git_history", `"shallow"`, `"full"`} {
			if !strings.Contains(w.docs, want) {
				return fmt.Errorf("docs/workflows.md does not mention %s", want)
			}
		}
		return nil
	})
	ctx.Step(`^it states that one step's "full" setting applies to the whole workflow's container$`, func() error {
		if !strings.Contains(w.docs, `One step's `+"`\"full\"`"+` applies to the whole workflow's container`) {
			return fmt.Errorf("docs/workflows.md does not state the shared-container effect")
		}
		return nil
	})
	ctx.Step(`^the container's checked\-out commit is the base commit$`, func() error { return w.expectEq(w.git(w.snap, "rev-parse", "HEAD"), w.base, "container HEAD") })
	ctx.Step(`^the container's history contains every commit up to the base commit$`, func() error {
		return w.expectEq(w.git(w.snap, "rev-list", "--count", "HEAD"), fmt.Sprint(w.commits), "container commit count")
	})
	ctx.Step(`^the container's repository is not shallow$`, func() error {
		return w.expectEq(w.git(w.snap, "rev-parse", "--is-shallow-repository"), "false", "is-shallow")
	})
	ctx.Step(`^the container's repository is not shallow for the "shallow" step as well$`, func() error {
		return w.expectEq(w.git(w.snap, "rev-parse", "--is-shallow-repository"), "false", "is-shallow")
	})
	ctx.Step(`^the container's repository is shallow$`, func() error {
		return w.expectEq(w.git(w.snap, "rev-parse", "--is-shallow-repository"), "true", "is-shallow")
	})
	ctx.Step(`^the error names the step "build" and the allowed values "shallow" and "full"$`, func() error {
		msg := strings.Join(w.errs, "\n")
		for _, want := range []string{`step "build"`, `"shallow"`, `"full"`} {
			if !strings.Contains(msg, want) {
				return fmt.Errorf("error %q does not contain %s", msg, want)
			}
		}
		return nil
	})
	ctx.Step(`^the extracted branch contains the new commit on top of the base commit$`, w.expectCommitOnBase)
	ctx.Step(`^the extracted file contents match what the step committed$`, w.expectFileMatches)
	ctx.Step(`^the extraction reports the symlink was refused$`, w.expectSymlinkRefused)
	ctx.Step(`^the project's tracked workflow documentation$`, func() error { return w.readDocs() })
	ctx.Step(`^the run's results are extracted$`, w.extract)
	ctx.Step(`^the symlink target's contents are not published$`, w.expectNotPublished)
	ctx.Step(`^the user runs validate on it$`, func() error { return w.validate() })
	ctx.Step(`^validation fails$`, func() error {
		if len(w.errs) == 0 {
			return fmt.Errorf("expected validation to fail")
		}
		return nil
	})
	ctx.Step(`^validation succeeds$`, func() error {
		if len(w.errs) > 0 {
			return fmt.Errorf("expected validation to succeed, got %v", w.errs)
		}
		return nil
	})
}

// gitHistoryWorld holds one scenario's workflow source, validation errors and
// the docs text.
type gitHistoryWorld struct {
	src  string
	errs []string
	docs string

	// container scenarios
	repo    string // host project
	base    string // base commit (the host HEAD)
	commits int    // commits in the host repo
	history string // resolved git_history
	snap    string // the container's workspace (a directory standing in for /workspace)
	secret  string // host file a symlink points at
	wt      docker.ExtractWorktree
	result  docker.ExtractResult
	cleanup []func()
}

// load builds a workflow with one step per given git_history value; a lone
// value goes on a step named "build".
func (w *gitHistoryWorld) load(values ...string) error {
	var b strings.Builder
	b.WriteString("workflow w {\n")
	for i, v := range values {
		name := "build"
		if len(values) > 1 {
			name = fmt.Sprintf("step%d", i)
		}
		hist := ""
		if v != "" {
			hist = fmt.Sprintf("    git_history = %q\n", v)
		}
		fmt.Fprintf(&b, "  step %s {\n    run = \"true\"\n%s    results = [success]\n  }\n", name, hist)
	}
	last := "build"
	if len(values) > 1 {
		last = fmt.Sprintf("step%d", len(values)-1)
	}
	for i := 0; i < len(values)-1; i++ {
		fmt.Fprintf(&b, "  step%d:success -> step%d\n", i, i+1)
	}
	fmt.Fprintf(&b, "  %s:success -> done\n}\n", last)
	w.src = b.String()
	return nil
}

// validate parses the workflow and runs the git_history validation, the
// same checks `cloche validate` applies.
func (w *gitHistoryWorld) validate() error {
	wf, err := dsl.Parse(w.src)
	if err != nil {
		w.errs = []string{err.Error()}
		return nil
	}
	w.errs = wf.ValidateGitHistory()
	return nil
}

func (w *gitHistoryWorld) readDocs() error {
	b, err := os.ReadFile("../docs/workflows.md")
	if err != nil {
		return err
	}
	w.docs = string(b)
	return nil
}

// git runs git in dir with a fixed identity and returns trimmed output; a
// failure is recorded on the world and surfaces as a mismatch.
func (w *gitHistoryWorld) git(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=bdd", "GIT_AUTHOR_EMAIL=bdd@example.com",
		"GIT_COMMITTER_NAME=bdd", "GIT_COMMITTER_EMAIL=bdd@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("git %v failed: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *gitHistoryWorld) expectEq(got, want, what string) error {
	if got != want {
		return fmt.Errorf("%s = %q, want %q", what, got, want)
	}
	return nil
}

// repoAndWorkflow creates a host repo with several commits and a workflow
// whose two steps carry the given git_history values ("" omits the key), then
// resolves the workflow's history mode the way the executor does.
func (w *gitHistoryWorld) repoAndWorkflow(a, b string) error {
	dir, err := os.MkdirTemp("", "bdd-githistory-")
	if err != nil {
		return err
	}
	w.cleanup = append(w.cleanup, func() { os.RemoveAll(dir) })
	w.repo = filepath.Join(dir, "project")
	if err := os.Mkdir(w.repo, 0o755); err != nil {
		return err
	}
	w.git(w.repo, "init", "--quiet", "-b", "main")
	w.commits = 4
	for i := 1; i <= w.commits; i++ {
		if err := os.WriteFile(filepath.Join(w.repo, "file.txt"), []byte(fmt.Sprintf("v%d\n", i)), 0o644); err != nil {
			return err
		}
		w.git(w.repo, "add", ".")
		w.git(w.repo, "commit", "--quiet", "-m", fmt.Sprintf("commit %d", i))
	}
	w.base = w.git(w.repo, "rev-parse", "HEAD")
	w.secret = filepath.Join(dir, "host-secret.txt")
	if err := os.WriteFile(w.secret, []byte("TOP SECRET\n"), 0o600); err != nil {
		return err
	}
	if err := w.load(a, b); err != nil {
		return err
	}
	wf, err := dsl.Parse(w.src)
	if err != nil {
		return err
	}
	w.history = wf.ResolveGitHistory()
	return nil
}

// startContainer starts a container through the real Runtime, which seeds its
// workspace by pushing the base commit exactly as the daemon does. The docker
// CLI is the fake one, whose /workspace is a directory, so git push and
// checkout run for real.
func (w *gitHistoryWorld) startContainer() error {
	tmp, err := os.MkdirTemp("", "bdd-githistory-docker-")
	if err != nil {
		return err
	}
	w.cleanup = append(w.cleanup, func() { os.RemoveAll(tmp) })
	fake, err := fakedocker.Install(tmp)
	if err != nil {
		return err
	}
	if w.snap, err = fake.EnableWorkspace("att1-develop"); err != nil {
		return err
	}
	if err := fake.AddImage("cloche-agent:latest", nil); err != nil {
		return err
	}
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	restore := map[string]string{"PATH": os.Getenv("PATH"), "HOME": os.Getenv("HOME")}
	os.Setenv("PATH", fake.BinDir()+":"+restore["PATH"])
	os.Setenv("HOME", home)
	defer func() {
		for k, v := range restore {
			os.Setenv(k, v)
		}
	}()
	seed := &ports.PushSeed{RepoDir: w.repo, BaseSHA: w.base, Branch: "main"}
	_, err = (&docker.Runtime{}).Start(context.Background(), ports.ContainerConfig{
		Image: "cloche-agent:latest", WorkflowName: "develop",
		ProjectDir: w.repo, HostProjectDir: w.repo,
		RunID: "run1", AttemptID: "att1", TaskID: "task1", Cmd: []string{"cloche-agent"},
		SeedPush: seed,
	})
	if err != nil {
		return err
	}
	// A full-history workflow's container is deepened in place after the seed
	// (the daemon's deepen gate does this before the first step).
	if w.history == domain.GitHistoryFull {
		return docker.Deepener{}.Deepen(context.Background(), "att1-develop", seed)
	}
	return err
}

func (w *gitHistoryWorld) commitInContainer() error {
	if err := os.WriteFile(filepath.Join(w.snap, "feature.txt"), []byte("agent work\n"), 0o644); err != nil {
		return err
	}
	w.git(w.snap, "add", ".")
	if out := w.git(w.snap, "commit", "--quiet", "-m", "agent: add feature"); strings.Contains(out, "failed") {
		return fmt.Errorf("%s", out)
	}
	return nil
}

func (w *gitHistoryWorld) writeSymlink() error {
	return os.Symlink(w.secret, filepath.Join(w.snap, "leak"))
}

func (w *gitHistoryWorld) extract() error {
	wt, err := docker.PrepareExtractBranch(context.Background(), docker.PrepareOptions{
		ProjectDir: w.repo, BaseSHA: w.base, Branch: "cloche/bdd",
	})
	if err != nil {
		return err
	}
	w.wt = wt
	w.result, err = docker.ExtractFromLocalWorkspace(context.Background(), docker.ExtractOptions{
		ContainerID: "local", RepoDir: w.repo, Branch: wt.Branch,
		BaseSHA: w.base, RunID: "bdd", WorkflowName: "develop", Result: "succeeded",
		ScopedDir: filepath.Join(w.repo, ".cloche", "runs", "bdd", "git", "repo.git"),
	}, w.snap)
	return err
}

func (w *gitHistoryWorld) expectCommitOnBase() error {
	return w.expectEq(w.git(w.repo, "rev-parse", w.result.Branch+"^"), w.base, "extracted commit's parent")
}

func (w *gitHistoryWorld) expectFileMatches() error {
	return w.expectEq(w.git(w.repo, "show", w.result.Branch+":feature.txt"), "agent work", "extracted feature.txt")
}

func (w *gitHistoryWorld) expectSymlinkRefused() error {
	for _, r := range w.result.Refused {
		if r == "leak" {
			return nil
		}
	}
	return fmt.Errorf("extraction did not report the symlink as refused: %v", w.result.Refused)
}

func (w *gitHistoryWorld) expectNotPublished() error {
	if tree := w.git(w.repo, "ls-tree", "-r", "--name-only", w.result.Branch); strings.Contains(tree, "leak") {
		return fmt.Errorf("symlink published on the branch: %s", tree)
	}
	return nil
}
