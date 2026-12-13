package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

func init() { registerScenarios(initSelfReviewContextFileScenarios) }

type srcWorld struct {
	wf         *domain.Workflow
	prompt     string
	repo       string
	ctxFile    string
	base       string
	branch     string
	scriptErr  error
	scriptDone bool
}

var src srcWorld

func srcRoot() string { return ".." } // features tests run from <repo>/features

func srcGit(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return nil
}

func srcNewRepo(layerCommits bool) error {
	dir, err := os.MkdirTemp("", "src-repo-")
	if err != nil {
		return err
	}
	src.repo, src.base, src.branch = dir, "main", "vertical/t/layer-1"
	src.ctxFile = filepath.Join(dir, "..", filepath.Base(dir)+"-ctx", "self-review-context.md")
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "base"}, {"checkout", "-q", "-b", src.branch}} {
		if err := srcGit(dir, a...); err != nil {
			return err
		}
	}
	if layerCommits {
		if err := os.WriteFile(filepath.Join(dir, "feature.go"), []byte("package x\n"), 0o644); err != nil {
			return err
		}
		if err := srcGit(dir, "add", "."); err != nil {
			return err
		}
		return srcGit(dir, "commit", "-q", "-m", "layer")
	}
	return nil
}

func srcRunScript() error {
	script, err := filepath.Abs(filepath.Join(srcRoot(), ".cloche/scripts/self-review-context.sh"))
	if err != nil {
		return err
	}
	cmd := exec.Command("bash", script)
	cmd.Dir = src.repo
	cmd.Env = append(os.Environ(),
		"SELF_REVIEW_REPO_DIR="+src.repo,
		"SELF_REVIEW_BASE_BRANCH="+src.base,
		"SELF_REVIEW_CONTEXT_FILE="+src.ctxFile,
		"SELF_REVIEW_TEST_CMD=go test ./...")
	_, src.scriptErr = cmd.CombinedOutput()
	src.scriptDone = true
	return nil
}

func srcContext() (string, error) {
	b, err := os.ReadFile(src.ctxFile)
	return string(b), err
}

func srcContains(what, want string) error {
	got, err := srcContext()
	if err != nil {
		return fmt.Errorf("context file unreadable: %w", err)
	}
	if !strings.Contains(got, want) {
		return fmt.Errorf("context file lacks %s %q:\n%s", what, want, got)
	}
	return nil
}

func srcLoadPrompt() error {
	b, err := os.ReadFile(filepath.Join(srcRoot(), ".cloche/prompts/vertical-self-review.md"))
	src.prompt = string(b)
	return err
}

func srcAbsentOrUnusable() error {
	got, err := srcContext()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.Contains(strings.ToLower(got), "unusable") {
		return nil
	}
	return fmt.Errorf("context file exists and is not marked unusable:\n%s", got)
}

func initSelfReviewContextFileScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		src = srcWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if src.repo != "" {
			os.RemoveAll(src.repo)
			os.RemoveAll(filepath.Dir(src.ctxFile))
		}
		return c, nil
	})

	ctx.Step(`^the implement-vertical-layer workflow in \.cloche/vertical\.cloche$`, func() error {
		data, err := os.ReadFile(filepath.Join(srcRoot(), ".cloche/vertical.cloche"))
		if err != nil {
			return err
		}
		wfs, err := dsl.ParseAll(string(data))
		if err != nil {
			return err
		}
		wf, ok := wfs["implement-vertical-layer"]
		if !ok {
			return fmt.Errorf("workflow implement-vertical-layer not found")
		}
		src.wf = wf
		return nil
	})
	ctx.Step(`^a script step runs between test:success and self-review$`, func() error {
		var to string
		for _, w := range src.wf.Wiring {
			if w.From == "test" && w.Result == "success" {
				to = w.To
			}
		}
		st := src.wf.Steps[to]
		if st == nil || st.Type != domain.StepTypeScript {
			return fmt.Errorf("test:success leads to %q, which is not a script step", to)
		}
		if !strings.Contains(st.Config["run"], "self-review-context.sh") {
			return fmt.Errorf("step %s runs %q, not the context script", to, st.Config["run"])
		}
		return nil
	})
	ctx.Step(`^that step's result is not fatal: both its success and fail results lead to self-review$`, func() error {
		var step string
		for _, w := range src.wf.Wiring {
			if w.From == "test" && w.Result == "success" {
				step = w.To
			}
		}
		for _, res := range []string{"success", "fail"} {
			found := false
			for _, w := range src.wf.Wiring {
				if w.From == step && w.Result == res {
					found = true
					if w.To != "self-review" {
						return fmt.Errorf("%s:%s leads to %s, want self-review", step, res, w.To)
					}
				}
			}
			if !found {
				return fmt.Errorf("%s:%s is not wired", step, res)
			}
		}
		return nil
	})

	ctx.Step(`^a repo with a layer branch that has commits on top of its base branch$`, func() error { return srcNewRepo(true) })
	ctx.Step(`^a repo whose base branch does not exist$`, func() error {
		if err := srcNewRepo(true); err != nil {
			return err
		}
		src.base = "no-such-branch"
		return nil
	})
	ctx.Step(`^a repo with a layer branch identical to its base branch$`, func() error { return srcNewRepo(false) })
	ctx.Step(`^the context script runs$`, srcRunScript)

	ctx.Step(`^the context file contains the repo directory$`, func() error { return srcContains("repo directory", src.repo) })
	ctx.Step(`^the context file contains the layer branch name$`, func() error { return srcContains("layer branch", src.branch) })
	ctx.Step(`^the context file contains the base branch name$`, func() error { return srcContains("base branch", src.base) })
	ctx.Step(`^the context file contains the non-empty diff stat of the layer against its base$`, func() error {
		return srcContains("diff stat", "feature.go")
	})
	ctx.Step(`^the context file contains the test command$`, func() error { return srcContains("test command", "go test ./...") })

	ctx.Step(`^the self-review prompt$`, srcLoadPrompt)
	ctx.Step(`^it tells the agent to read the context file first$`, func() error {
		i := strings.Index(src.prompt, "self-review-context.md")
		j := strings.Index(src.prompt, "## What to look for")
		if i < 0 || j < 0 || i > j {
			return fmt.Errorf("prompt does not reference self-review-context.md before its review instructions")
		}
		return nil
	})
	ctx.Step(`^it tells the agent to cd into the repo directory named there$`, func() error {
		if !strings.Contains(src.prompt, "`cd` into the repo directory named there") {
			return fmt.Errorf("prompt does not tell the agent to cd into the repo directory")
		}
		return nil
	})
	ctx.Step(`^it still tells the agent how to find the base branch and diff when the context file is missing or unusable$`, func() error {
		for _, want := range []string{"missing or unusable", "clo get current_base_branch", "git diff"} {
			if !strings.Contains(src.prompt, want) {
				return fmt.Errorf("prompt lacks fallback text %q", want)
			}
		}
		return nil
	})

	ctx.Step(`^the script exits successfully$`, func() error {
		if !src.scriptDone {
			return fmt.Errorf("script was not run")
		}
		return src.scriptErr
	})
	ctx.Step(`^the context file is absent or marked unusable$`, srcAbsentOrUnusable)
}
