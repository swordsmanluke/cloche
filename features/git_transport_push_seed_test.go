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
	"github.com/swordsmanluke/cloche/internal/ports"
)

// BDD plan for git-transport 4 (push-seeded container workspace). Steps marked
// "pending: L<n>" stay pending until that layer implements them. (L2 left none.)
//
// Starts run through the real Runtime and the fake docker CLI, whose /workspace
// is a directory (fakedocker.EnableWorkspace): git push, init and checkout run
// for real, only the docker exec hop is faked.

const psContainer = "att1-develop" // the name Runtime.Start gives the container

type pushSeedCtx struct {
	fake      *fakedocker.Fake
	repo      string
	tip       string
	otherSHA  string // a commit of another run, in the same object store
	parentSHA string // a commit older than the tip
	ws        string // the directory standing in for the container's /workspace
	extSrc    string // an external-module dir to copy in
	hostLines string // listing of the project dir, to prove it was left alone

	cfg    ports.ContainerConfig
	locked bool
	pool   *docker.ContainerPool
	err    error
	phases []domain.StartPhase
	calls  [][]string

	failPush  bool
	savedEnv  map[string]*string
	tmpDirs   []string
	resumed   bool
	firstWS   string
	trackedGo []string

	excluded  []string // tracked paths the run hides
	secretSHA string   // a blob of an excluded path
	nestedDir string
	nestedTip string
	repoRoot  string // the repository's top level
}

func (c *pushSeedCtx) tmp() string {
	d, err := os.MkdirTemp("", "push-seed")
	if err != nil {
		panic(err)
	}
	c.tmpDirs = append(c.tmpDirs, d)
	return d
}

func (c *pushSeedCtx) setenv(k, v string) {
	if c.savedEnv == nil {
		c.savedEnv = map[string]*string{}
	}
	if _, seen := c.savedEnv[k]; !seen {
		if old, ok := os.LookupEnv(k); ok {
			c.savedEnv[k] = &old
		} else {
			c.savedEnv[k] = nil
		}
	}
	os.Setenv(k, v)
}

func (c *pushSeedCtx) cleanup() {
	for k, v := range c.savedEnv {
		if v == nil {
			os.Unsetenv(k)
		} else {
			os.Setenv(k, *v)
		}
	}
	for _, d := range c.tmpDirs {
		os.RemoveAll(d)
	}
	*c = pushSeedCtx{}
}

func (c *pushSeedCtx) git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(string(out)), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (c *pushSeedCtx) write(dir, rel, content string) error {
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

// project makes a git project with a committed file, optional untracked and
// .clocheinclude files, and the small per-run inputs a start copies in.
func (c *pushSeedCtx) project(committed, untracked string, included bool) error {
	c.repo = c.tmp()
	steps := []func() error{
		func() error { _, err := c.git(c.repo, "init", "-q", "-b", "master"); return err },
		func() error { return c.write(c.repo, committed, "committed content\n") },
		func() error { return c.write(c.repo, ".cloche/overrides/override.txt", "override\n") },
	}
	if included {
		steps = append(steps, func() error { return c.write(c.repo, ".clocheinclude", untracked+"\n") })
	}
	for _, f := range steps {
		if err := f(); err != nil {
			return err
		}
	}
	if _, err := c.git(c.repo, "add", "-A"); err != nil {
		return err
	}
	if _, err := c.git(c.repo, "commit", "-q", "-m", "base"); err != nil {
		return err
	}
	var err error
	if c.tip, err = c.git(c.repo, "rev-parse", "HEAD"); err != nil {
		return err
	}
	if untracked != "" {
		if err := c.write(c.repo, untracked, "host contents\n"); err != nil {
			return err
		}
	}
	return c.prepareStart()
}

// prepareStart installs the fake docker and the config for the start.
func (c *pushSeedCtx) prepareStart() error {
	fake, err := fakedocker.Install(c.tmp())
	if err != nil {
		return err
	}
	c.fake = fake
	c.setenv("PATH", fake.BinDir()+":"+os.Getenv("PATH"))
	home := c.tmp()
	c.setenv("HOME", home)
	if err := c.write(home, ".claude/.credentials.json", "{}"); err != nil {
		return err
	}
	if c.ws, err = fake.EnableWorkspace(psContainer); err != nil {
		return err
	}
	c.extSrc = c.tmp()
	if err := c.write(c.extSrc, "module.txt", "external module\n"); err != nil {
		return err
	}
	c.cfg = ports.ContainerConfig{
		Image: "cloche-agent:latest", WorkflowName: "develop",
		ProjectDir: c.repo, HostProjectDir: c.repo,
		RunID: "run1", AttemptID: "att1", TaskID: "task1", Cmd: []string{"cloche-agent"},
		Prompt:    "do the thing",
		ExtraDirs: []ports.ExtraDir{{Src: c.extSrc, Dst: "mods/ext"}},
		SeedPush:  &ports.PushSeed{RepoDir: c.repo, BaseSHA: c.tip, Branch: "master"},
	}
	return fake.AddImage("cloche-agent:latest", nil)
}

// start runs Runtime.Start with a start timer.
func (c *pushSeedCtx) start() error {
	if c.failPush {
		if err := c.fake.FailPush(psContainer); err != nil {
			return err
		}
	}
	timer := domain.NewStartTimer(nil)
	_, c.err = (&docker.Runtime{}).Start(domain.WithStartTimer(context.Background(), timer), c.cfg)
	c.phases = nil
	for _, p := range timer.Finish().Phases {
		c.phases = append(c.phases, p.Phase)
	}
	var err error
	c.calls, err = c.fake.Calls()
	return err
}

func (c *pushSeedCtx) mustStart() error {
	if err := c.start(); err != nil {
		return err
	}
	return c.err
}

func (c *pushSeedCtx) readWS(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(c.ws, rel))
	return string(b), err
}

func (c *pushSeedCtx) callIndex(sub string) int {
	for i, call := range c.calls {
		if strings.Contains(strings.Join(call, " "), sub) {
			return i
		}
	}
	return -1
}

func (c *pushSeedCtx) workspaceHas(rel string) error {
	got, err := c.readWS(rel)
	if err != nil {
		return fmt.Errorf("workspace is missing %s: %w", rel, err)
	}
	want, err := c.git(c.repo, "show", c.tip+":"+rel)
	if err != nil {
		return err
	}
	if strings.TrimSpace(got) != want {
		return fmt.Errorf("%s = %q, want the base commit's %q", rel, got, want)
	}
	return nil
}

// isCopiedIn names the paths a start copies in after the seed.
func (c *pushSeedCtx) isCopiedIn(path string) bool {
	switch path {
	case "local.env", "override.txt", ".cloche/runs/task1/prompt.txt":
		return true
	}
	return strings.HasPrefix(path, "mods/")
}

func (c *pushSeedCtx) resume() error {
	if err := c.fake.ResetCalls(); err != nil {
		return err
	}
	// The small per-start copies (prompt, external-module dirs) are not the
	// subject here; leave them out so any workspace copy or exec is the seed.
	c.cfg.Prompt, c.cfg.ExtraDirs = "", nil
	c.pool = docker.NewContainerPool(&docker.Runtime{})
	c.pool.NotifyReady(psContainer)
	_, c.err = c.pool.StartFromImage(context.Background(), "att1:develop:img", "cloche-resume:att1", c.cfg)
	var err error
	c.calls, err = c.fake.Calls()
	c.resumed = true
	return err
}

// lockedProject builds a locked (read-only project) start. The project is seeded
// by push like any other: the wrapper waits for the seed, then locks /workspace.
func (c *pushSeedCtx) lockedProject() error {
	if err := c.project("src/main.go", "", false); err != nil {
		return err
	}
	if err := docker.ApplyLockdown(&c.cfg, map[string]string{"container.locked": "true"}); err != nil {
		return err
	}
	c.locked = true
	out, err := c.git(c.repo, "ls-files")
	c.hostLines = out
	return err
}

// excludedProject makes a project with two commits whose tracked tree holds
// secrets/key.pem (outside the copy-only paths) and vendor/lib.go (a repo the
// run did not select, so in ExcludePaths).
func (c *pushSeedCtx) excludedProject(viaCopyOnly, viaExclude string) error {
	c.repo = c.tmp()
	steps := []func() error{
		func() error { _, err := c.git(c.repo, "init", "-q", "-b", "master"); return err },
		func() error { return c.write(c.repo, "src/main.go", "package main\n") },
		func() error { return c.write(c.repo, viaCopyOnly, "PRIVATE v1\n") },
		func() error { return c.write(c.repo, viaExclude, "package lib\n") },
		func() error { _, err := c.git(c.repo, "add", "-A"); return err },
		func() error { _, err := c.git(c.repo, "commit", "-q", "-m", "first"); return err },
		func() error { return c.write(c.repo, viaCopyOnly, "PRIVATE v2\n") },
		func() error { _, err := c.git(c.repo, "add", "-A"); return err },
		func() error { _, err := c.git(c.repo, "commit", "-q", "-m", "second"); return err },
	}
	for _, f := range steps {
		if err := f(); err != nil {
			return err
		}
	}
	var err error
	if c.tip, err = c.git(c.repo, "rev-parse", "HEAD"); err != nil {
		return err
	}
	if c.parentSHA, err = c.git(c.repo, "rev-parse", "HEAD~1"); err != nil {
		return err
	}
	if c.secretSHA, err = c.git(c.repo, "rev-parse", c.tip+":"+viaCopyOnly); err != nil {
		return err
	}
	c.excluded = []string{viaCopyOnly, viaExclude}
	if err := c.prepareStart(); err != nil {
		return err
	}
	c.cfg.ExcludePaths = []string{filepath.Dir(viaExclude)}
	c.cfg.CopyOnly = []string{"src", filepath.Dir(viaExclude)}
	return nil
}

// nestedProject makes an outer repository that ignores libs/core and a
// separate repository checked out there, both committed.
func (c *pushSeedCtx) nestedProject(path string) error {
	if err := c.project("src/main.go", "", false); err != nil {
		return err
	}
	if err := c.write(c.repo, ".gitignore", path+"/\n"); err != nil {
		return err
	}
	if _, err := c.git(c.repo, "add", ".gitignore"); err != nil {
		return err
	}
	if _, err := c.git(c.repo, "commit", "-q", "-m", "ignore nested"); err != nil {
		return err
	}
	var err error
	if c.tip, err = c.git(c.repo, "rev-parse", "HEAD"); err != nil {
		return err
	}
	c.nestedDir = filepath.Join(c.repo, filepath.FromSlash(path))
	if err := os.MkdirAll(c.nestedDir, 0o755); err != nil {
		return err
	}
	if _, err := c.git(c.nestedDir, "init", "-q", "-b", "trunk"); err != nil {
		return err
	}
	for _, v := range []string{"one", "two"} {
		if err := c.write(c.nestedDir, "core.go", "package core // "+v+"\n"); err != nil {
			return err
		}
		if _, err := c.git(c.nestedDir, "add", "-A"); err != nil {
			return err
		}
		if _, err := c.git(c.nestedDir, "commit", "-q", "-m", v); err != nil {
			return err
		}
	}
	if c.nestedTip, err = c.git(c.nestedDir, "rev-parse", "HEAD"); err != nil {
		return err
	}
	c.cfg.SeedPush = &ports.PushSeed{
		RepoDir: c.repo, BaseSHA: c.tip, Branch: "master",
		Nested: []ports.PushSeedRepo{{Path: path, RepoDir: c.nestedDir, BaseSHA: c.nestedTip, Branch: "trunk"}},
	}
	return nil
}

// removedNames are what the push seed replaced.
var removedNames = []string{"materializeCleanSnapshot", "cloneAt", "shallowFetch", "containerSeedDirs", "containerSeedTried", "containerSeedCleanups", "containerProjectDir", "copyProjectToContainer"}

func init() { registerScenarios(initGitTransportPushSeedScenarios) }

func initGitTransportPushSeedScenarios(ctx *godog.ScenarioContext) {
	c := &pushSeedCtx{}
	ctx.After(func(cx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		c.cleanup()
		return cx, nil
	})

}
