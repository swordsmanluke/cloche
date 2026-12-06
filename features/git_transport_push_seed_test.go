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

func (c *pushSeedCtx) commitInOtherRun() error {
	// Commits in the same object store that the base does not contain: a
	// descendant-free branch standing for another run's results.
	if _, err := c.git(c.repo, "checkout", "-q", "-b", "other-run"); err != nil {
		return err
	}
	if err := c.write(c.repo, "other.txt", "other run\n"); err != nil {
		return err
	}
	if _, err := c.git(c.repo, "add", "other.txt"); err != nil {
		return err
	}
	if _, err := c.git(c.repo, "commit", "-q", "-m", "other run"); err != nil {
		return err
	}
	var err error
	if c.otherSHA, err = c.git(c.repo, "rev-parse", "HEAD"); err != nil {
		return err
	}
	_, err = c.git(c.repo, "checkout", "-q", "master")
	return err
}

func (c *pushSeedCtx) threeCommits() error {
	if err := c.project("src/main.go", "", false); err != nil {
		return err
	}
	for _, msg := range []string{"two", "three"} {
		if err := c.write(c.repo, "src/main.go", msg+"\n"); err != nil {
			return err
		}
		if _, err := c.git(c.repo, "commit", "-q", "-am", msg); err != nil {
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
	if err := c.commitInOtherRun(); err != nil {
		return err
	}
	c.cfg.SeedPush.BaseSHA = c.tip
	return nil
}

func (c *pushSeedCtx) failedPushCause() error {
	if c.err == nil {
		return fmt.Errorf("the start succeeded; want a failure")
	}
	for _, want := range []string{"seed push", "CLOCHE-A236", "cannot exec receive-pack"} {
		if !strings.Contains(c.err.Error(), want) {
			return fmt.Errorf("error %q lacks %q", c.err, want)
		}
	}
	return nil
}

func (c *pushSeedCtx) failsBeforeFirstStep() error {
	if c.err == nil {
		return fmt.Errorf("the start succeeded; want a failure")
	}
	if c.callIndex("checkout") >= 0 {
		return fmt.Errorf("a checkout ran after the failed push")
	}
	if _, err := c.readWS("src/main.go"); err == nil {
		return fmt.Errorf("the failed seed left files in the workspace: the live tree must not be copied instead")
	}
	return nil
}

func (c *pushSeedCtx) inPlaceBeforeFirstStep() error {
	if c.err != nil {
		return c.err
	}
	// Start returns only after all of it, and the first step runs after Start.
	seed := c.callIndex("checkout")
	if seed < 0 {
		return fmt.Errorf("no checkout in %v", c.calls)
	}
	for name, rel := range map[string]string{
		"overrides":       "override.txt",
		"prompt":          ".cloche/runs/task1/prompt.txt",
		"external-module": "mods/ext/module.txt",
		".clocheinclude":  "local.env",
	} {
		if _, err := c.readWS(rel); err != nil {
			return fmt.Errorf("%s: %s missing from the workspace: %w", name, rel, err)
		}
	}
	for name, sub := range map[string]string{
		"manifest": "cp - " + psContainer + ":/etc",
		"auth":     psContainer + ":/home/agent/.claude/",
	} {
		i := c.callIndex(sub)
		if i < 0 {
			return fmt.Errorf("%s copy missing from %v", name, c.calls)
		}
		if i < seed {
			return fmt.Errorf("%s was copied before the seed", name)
		}
	}
	return nil
}

func (c *pushSeedCtx) agentLeftWorkspaceAlone() error {
	if c.err != nil {
		return c.err
	}
	// cloche-agent runs only once the start wrapper is released, and the runtime
	// releases it as its very last call, after the seed and every copy. (The fake
	// docker does not run the wrapper, so this checks the commands that gate it.)
	create := c.callIndex("create --workdir")
	if create < 0 || !strings.Contains(strings.Join(c.calls[create], " "), "/tmp/.cloche-workspace-ready") {
		return fmt.Errorf("the start wrapper does not wait for the workspace to be ready: %v", c.calls)
	}
	if release := c.callIndex("touch /tmp/.cloche-workspace-ready"); release != len(c.calls)-1 {
		return fmt.Errorf("the start wrapper is released at call %d of %d, not after everything else", release, len(c.calls))
	}
	// So nothing but the seed and the copies is in the tree: tracked files are the
	// base commit's, and nothing the agent writes (.cloche/output) exists yet.
	if out, err := c.git(c.ws, "diff", "HEAD", "--stat"); err != nil || out != "" {
		return fmt.Errorf("tracked files differ from the base commit: %q %v", out, err)
	}
	out, err := c.git(c.ws, "status", "--porcelain", "-uall")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "?? ") {
			return fmt.Errorf("tracked change in the workspace: %q", line)
		}
		if path := strings.TrimPrefix(line, "?? "); !c.isCopiedIn(path) {
			return fmt.Errorf("unexpected untracked path %q in the workspace", path)
		}
	}
	return nil
}

// isCopiedIn names the paths a start copies in after the seed.
func (c *pushSeedCtx) isCopiedIn(path string) bool {
	switch path {
	case "local.env", "override.txt", ".cloche/runs/task1/prompt.txt", ".cloche/dras/perf/notes.md":
		return true
	}
	return strings.HasPrefix(path, "mods/")
}

func (c *pushSeedCtx) ownedByAgent() error {
	if c.err != nil {
		return c.err
	}
	// Everything git wrote ran as the agent user ...
	for _, sub := range []string{"git init", "receive-pack", "checkout"} {
		i := c.callIndex(sub)
		if i < 0 {
			return fmt.Errorf("no %q call", sub)
		}
		if !strings.Contains(strings.Join(c.calls[i], " "), "-u agent") && !strings.Contains(strings.Join(c.calls[i], " "), "--user agent") {
			return fmt.Errorf("%q did not run as the agent user: %v", sub, c.calls[i])
		}
	}
	// ... and everything docker cp wrote afterwards was handed to it.
	in := c.fake.RootExecInput(psContainer)
	for _, want := range []string{"/workspace/override.txt", "/workspace/mods/ext", "/workspace/.cloche/runs/task1", "/home/agent/.claude"} {
		if !strings.Contains(in, want) {
			return fmt.Errorf("%s was not chowned to the agent user; chown list:\n%s", want, in)
		}
	}
	return nil
}

func (c *pushSeedCtx) noCheckoutOrTarPhase() error {
	if c.err != nil {
		return c.err
	}
	for _, p := range c.phases {
		if p == domain.PhaseCopy || p == domain.PhaseSnapshot {
			return fmt.Errorf("start phases %v include the host-side %q phase", c.phases, p)
		}
	}
	if len(c.phases) == 0 || c.phases[len(c.phases)-2] != domain.PhaseSeed {
		return fmt.Errorf("start phases %v do not show the seed phase before overrides/auth", c.phases)
	}
	return nil
}

func (c *pushSeedCtx) historyHoldsOnlyBase() error {
	if c.err != nil {
		return c.err
	}
	if n, err := c.git(c.ws, "rev-list", "--count", "--all"); err != nil || n != "1" {
		return fmt.Errorf("container history has %q commits (%v), want 1", n, err)
	}
	if head, err := c.git(c.ws, "rev-parse", "HEAD"); err != nil || head != c.tip {
		return fmt.Errorf("container HEAD = %q (%v), want the base %s", head, err, c.tip)
	}
	return nil
}

func (c *pushSeedCtx) otherObjectsUnreadable() error {
	for name, sha := range map[string]string{"another run's commit": c.otherSHA, "an older commit": c.parentSHA} {
		if err := exec.Command("git", "-C", c.ws, "cat-file", "-e", sha).Run(); err == nil {
			return fmt.Errorf("%s (%s) is readable in the container", name, sha[:8])
		}
	}
	return nil
}

// resume starts a container from a committed image through the pool.
func (c *pushSeedCtx) committedRun() error {
	if err := c.project("src/main.go", "", false); err != nil {
		return err
	}
	if err := c.mustStart(); err != nil { // the original run, seeded
		return err
	}
	c.firstWS = c.ws
	if err := c.fake.AddImage("cloche-resume:att1", nil); err != nil {
		return err
	}
	// The first container is gone; a resume starts a new one from the image.
	return c.fake.RemoveContainer(psContainer)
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

func (c *pushSeedCtx) resumedIntact() error {
	if c.err != nil {
		return c.err
	}
	if c.callIndex("start "+psContainer) < 0 {
		return fmt.Errorf("the resumed container was not started: %v", c.calls)
	}
	// The image holds the workspace: nothing is seeded or copied into it, so
	// nothing of the committed state is overwritten.
	// Only git and cp into /workspace seed or change its content (create's bind
	// mount of the run dir is not a copy; auth goes to the agent's home). The
	// execs left are the ownership fix of the directories docker creates as
	// root and the release of the start wrapper.
	for _, call := range c.calls {
		joined := strings.Join(call, " ")
		switch {
		case call[0] == "exec" && (strings.Contains(joined, "git") || strings.Contains(joined, "receive-pack")):
			return fmt.Errorf("a resume ran %v against the committed workspace", call)
		case call[0] == "cp" && strings.Contains(joined, psContainer+":/workspace"):
			return fmt.Errorf("a resume ran %v against the committed workspace", call)
		}
	}
	if !strings.Contains(strings.Join(c.calls[c.callIndex("create --workdir")], " "), "cloche-resume:att1") {
		return fmt.Errorf("the container was not created from the committed image")
	}
	return nil
}

// draProject builds a locked (read-only project) start. The project is seeded
// by push like any other: the wrapper waits for the seed, then locks /workspace.
func (c *pushSeedCtx) draProject() error {
	if err := c.project("src/main.go", "", false); err != nil {
		return err
	}
	// The DRA's notes are untracked: they reach the container as a named file.
	if err := c.write(c.repo, ".cloche/dras/perf/notes.md", "earlier notes\n"); err != nil {
		return err
	}
	c.cfg.Locked = docker.DRAProfile(".cloche/dras/perf/notes.md")
	c.locked = true
	out, err := c.git(c.repo, "ls-files")
	c.hostLines = out
	return err
}

func (c *pushSeedCtx) draStarts() error {
	if err := c.fake.ResetCalls(); err != nil {
		return err
	}
	return c.start()
}

func (c *pushSeedCtx) draRunning() error {
	if c.err != nil {
		return c.err
	}
	cont, ok := c.fake.Container(psContainer)
	if !ok || !cont.Running {
		return fmt.Errorf("the DRA container is not running: %+v", cont)
	}
	if err := c.workspaceHas("src/main.go"); err != nil {
		return err
	}
	if got, err := c.readWS(".cloche/dras/perf/notes.md"); err != nil || got != "earlier notes\n" {
		return fmt.Errorf("the DRA's notes did not reach the workspace: %q %v", got, err)
	}
	// The lock-down waits for the seed: the wrapper gates on the marker the
	// runtime creates last.
	create := c.callIndex("create --workdir")
	if create < 0 || !strings.Contains(strings.Join(c.calls[create], " "), "/tmp/.cloche-workspace-ready") || !strings.Contains(strings.Join(c.calls[create], " "), "find /workspace") {
		return fmt.Errorf("the locked wrapper does not wait for the seed: %v", c.calls)
	}
	release := c.callIndex("touch /tmp/.cloche-workspace-ready")
	if release < c.callIndex("checkout") {
		return fmt.Errorf("the lock-down is released before the seed is complete: %v", c.calls)
	}
	// Once released, the runtime only watches the lock-down settle (inspect).
	for _, call := range c.calls[release+1:] {
		if call[0] != "inspect" {
			return fmt.Errorf("%v after the lock-down was released", call)
		}
	}
	out, err := c.git(c.repo, "ls-files")
	if err != nil || out != c.hostLines {
		return fmt.Errorf("the project on the host changed: %q vs %q (%v)", out, c.hostLines, err)
	}
	if out, err := c.git(c.repo, "status", "--porcelain", "--untracked-files=no"); err != nil || out != "" {
		return fmt.Errorf("the host project is dirty: %q %v", out, err)
	}
	return nil
}

func (c *pushSeedCtx) lookAtTrackedGo() error {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return err
	}
	out, err := exec.Command("git", "-C", strings.TrimSpace(string(top)), "ls-files", "*.go").Output()
	if err != nil {
		return err
	}
	c.trackedGo = strings.Fields(string(out))
	if len(c.trackedGo) == 0 {
		return fmt.Errorf("no tracked Go files")
	}
	return nil
}

// excludedProject makes a project with two commits whose tracked tree holds
// secrets/key.pem (hidden by .clocheignore) and vendor/lib.go (a repo the run
// did not select, so in ExcludePaths).
func (c *pushSeedCtx) excludedProject(viaIgnore, viaExclude string) error {
	c.repo = c.tmp()
	steps := []func() error{
		func() error { _, err := c.git(c.repo, "init", "-q", "-b", "master"); return err },
		func() error { return c.write(c.repo, "src/main.go", "package main\n") },
		func() error { return c.write(c.repo, viaIgnore, "PRIVATE v1\n") },
		func() error { return c.write(c.repo, viaExclude, "package lib\n") },
		func() error { _, err := c.git(c.repo, "add", "-A"); return err },
		func() error { _, err := c.git(c.repo, "commit", "-q", "-m", "first"); return err },
		func() error { return c.write(c.repo, viaIgnore, "PRIVATE v2\n") },
		func() error { return c.write(c.repo, ".clocheignore", filepath.Dir(viaIgnore)+"/\n") },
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
	if c.secretSHA, err = c.git(c.repo, "rev-parse", c.tip+":"+viaIgnore); err != nil {
		return err
	}
	c.excluded = []string{viaIgnore, viaExclude}
	if err := c.prepareStart(); err != nil {
		return err
	}
	c.cfg.ExcludePaths = []string{filepath.Dir(viaExclude)}
	return nil
}

func (c *pushSeedCtx) equalsBaseMinusExcluded() error {
	if c.err != nil {
		return c.err
	}
	listed, err := c.git(c.repo, "ls-tree", "-r", "--name-only", c.tip)
	if err != nil {
		return err
	}
	hidden := map[string]bool{}
	for _, p := range c.excluded {
		hidden[p] = true
	}
	var want []string
	for _, p := range strings.Split(listed, "\n") {
		if !hidden[p] {
			want = append(want, p)
		}
	}
	got, err := c.git(c.ws, "ls-files")
	if err != nil {
		return err
	}
	if strings.Join(want, "\n") != got {
		return fmt.Errorf("workspace tracks %q, want the base commit's files minus the excluded paths %q", got, want)
	}
	for _, p := range want {
		if err := c.workspaceHas(p); err != nil {
			return err
		}
	}
	for _, p := range c.excluded {
		if _, err := os.Stat(filepath.Join(c.ws, p)); err == nil {
			return fmt.Errorf("excluded path %s is in the workspace", p)
		}
	}
	return nil
}

func (c *pushSeedCtx) seedCommitKeepsParents() error {
	if c.err != nil {
		return c.err
	}
	head, err := c.git(c.ws, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head == c.tip {
		return fmt.Errorf("HEAD is the base commit; with excluded tracked paths it must be a seed commit")
	}
	// The seed commit names the base's own parent (so history can be deepened
	// later), though the shallow mark means the container cannot read it.
	raw, err := c.git(c.ws, "cat-file", "-p", head)
	if err != nil {
		return err
	}
	if !strings.Contains(raw, "parent "+c.parentSHA) {
		return fmt.Errorf("seed commit does not carry the base's parent %s:\n%s", c.parentSHA, raw)
	}
	if n, err := c.git(c.ws, "rev-list", "--count", "--all"); err != nil || n != "1" {
		return fmt.Errorf("container history has %q commits (%v), want only the seed commit", n, err)
	}
	// None of the excluded content crossed, in any commit.
	older, err := c.git(c.repo, "rev-parse", c.parentSHA+":"+c.excluded[0])
	if err != nil {
		return err
	}
	for _, blob := range []string{c.secretSHA, older} {
		if exec.Command("git", "-C", c.ws, "cat-file", "-e", blob).Run() == nil {
			return fmt.Errorf("excluded blob %s is readable in the container", blob[:8])
		}
	}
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

func (c *pushSeedCtx) nestedAtItsBase(path string) error {
	if c.err != nil {
		return c.err
	}
	dir := filepath.Join(c.ws, filepath.FromSlash(path))
	if top, err := c.git(dir, "rev-parse", "--show-toplevel"); err != nil || top != dir {
		return fmt.Errorf("%s is not its own repository (toplevel %q, %v)", path, top, err)
	}
	if head, err := c.git(dir, "rev-parse", "HEAD"); err != nil || head != c.nestedTip {
		return fmt.Errorf("nested HEAD = %q (%v), want its own base %s", head, err, c.nestedTip)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "core.go")); err != nil || string(got) != "package core // two\n" {
		return fmt.Errorf("nested core.go = %q (%v)", got, err)
	}
	if n, err := c.git(dir, "rev-list", "--count", "--all"); err != nil || n != "1" {
		return fmt.Errorf("nested history has %q commits (%v), want 1", n, err)
	}
	// And the outer repository does not hold the nested one's files.
	if out, err := c.git(c.ws, "ls-files"); err != nil || strings.Contains(out, "core.go") {
		return fmt.Errorf("the outer repository tracks the nested one's files: %q %v", out, err)
	}
	return nil
}

// removedNames are what the push seed replaced.
var removedNames = []string{"materializeCleanSnapshot", "cloneAt", "shallowFetch", "containerSeedDirs", "containerSeedTried", "containerSeedCleanups", "containerProjectDir", "copyProjectToContainer"}

func (c *pushSeedCtx) noRemovedReferences() error {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return err
	}
	root := strings.TrimSpace(string(top))
	for _, f := range c.trackedGo {
		// This file names them to look for them.
		if f == "features/git_transport_push_seed_test.go" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return err
		}
		for _, name := range removedNames {
			if strings.Contains(string(b), name) {
				return fmt.Errorf("%s still references %s", f, name)
			}
		}
	}
	return nil
}

var recursiveWorkspaceChown = regexp.MustCompile(`chown -R agent:agent /workspace(["\s&;]|$)`)

func (c *pushSeedCtx) noRecursiveChown() error {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return err
	}
	root := strings.TrimSpace(string(top))
	for _, f := range c.trackedGo {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return err
		}
		if recursiveWorkspaceChown.Match(b) {
			return fmt.Errorf("%s still runs a recursive chown of /workspace", f)
		}
	}
	return nil
}

func init() { registerScenarios(initGitTransportPushSeedScenarios) }

func initGitTransportPushSeedScenarios(ctx *godog.ScenarioContext) {
	c := &pushSeedCtx{}
	ctx.After(func(cx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		c.cleanup()
		return cx, nil
	})

	ctx.Step(`^a push-seed project with a committed file "([^"]*)" and an untracked file "([^"]*)"$`, func(committed, untracked string) error {
		return c.project(committed, untracked, false)
	})
	ctx.Step(`^a push-seed run starts its container$`, c.start)
	ctx.Step(`^the push-seed workspace contains "([^"]*)" exactly as committed at the base commit$`, c.workspaceHas)
	ctx.Step(`^the push-seed workspace does not contain "([^"]*)"$`, func(rel string) error {
		if c.err != nil {
			return c.err
		}
		if _, err := os.Stat(filepath.Join(c.ws, rel)); err == nil {
			return fmt.Errorf("the workspace contains %s", rel)
		}
		return nil
	})
	ctx.Step(`^every push-seed workspace file is owned by the agent user$`, c.ownedByAgent)
	ctx.Step(`^the push-seed start timings show no host-side checkout or tar phase$`, c.noCheckoutOrTarPhase)
	ctx.Step(`^a push-seed project with a committed file "([^"]*)" and an untracked file "([^"]*)" named in .clocheinclude$`, func(committed, untracked string) error {
		return c.project(committed, untracked, true)
	})
	ctx.Step(`^the push-seed workspace contains "([^"]*)" with its host contents$`, func(rel string) error {
		if c.err != nil {
			return c.err
		}
		got, err := c.readWS(rel)
		if err != nil {
			return err
		}
		if got != "host contents\n" {
			return fmt.Errorf("%s = %q, want its host contents", rel, got)
		}
		return nil
	})
	ctx.Step(`^a push-seed project with three commits and a second run that has created its own commits$`, c.threeCommits)
	ctx.Step(`^the push-seed container history holds only the base commit$`, c.historyHoldsOnlyBase)
	ctx.Step(`^objects created by the other run are not readable in the push-seed container$`, c.otherObjectsUnreadable)
	ctx.Step(`^a push-seed project whose tracked paths "([^"]*)" and "([^"]*)" are excluded$`, c.excludedProject)
	ctx.Step(`^the push-seed workspace equals the base commit minus the excluded paths$`, c.equalsBaseMinusExcluded)
	ctx.Step(`^the push-seed container history keeps the base commit's parents but not the excluded content$`, c.seedCommitKeepsParents)
	ctx.Step(`^a push-seed project with a nested "([^"]*)" entry at "([^"]*)"$`, func(_, path string) error {
		return c.nestedProject(path)
	})
	ctx.Step(`^the push-seed workspace contains the outer repository at its base commit$`, func() error {
		if c.err != nil {
			return c.err
		}
		if head, err := c.git(c.ws, "rev-parse", "HEAD"); err != nil || head != c.tip {
			return fmt.Errorf("workspace HEAD = %q (%v), want the base %s", head, err, c.tip)
		}
		return nil
	})
	ctx.Step(`^the push-seed workspace contains the nested repository at "([^"]*)" at its own base commit$`, c.nestedAtItsBase)
	ctx.Step(`^a push-seed project with a committed file "([^"]*)"$`, func(committed string) error {
		return c.project(committed, "", false)
	})
	ctx.Step(`^the push into the container will fail$`, func() error {
		c.failPush = true
		return nil
	})
	ctx.Step(`^the push-seed run fails before its first step$`, c.failsBeforeFirstStep)
	ctx.Step(`^the push-seed failure message names the seed push and the underlying cause$`, c.failedPushCause)
	ctx.Step(`^the seed, overrides, manifest, prompt, external-module dirs, .clocheinclude files and auth are in place before the first step$`, c.inPlaceBeforeFirstStep)
	ctx.Step(`^cloche-agent made no change to the push-seed workspace before its first step$`, c.agentLeftWorkspaceAlone)
	ctx.Step(`^a push-seed run that was committed to an image after its first step$`, c.committedRun)
	ctx.Step(`^the push-seed run is resumed from that image$`, c.resume)
	ctx.Step(`^the push-seed resumed container starts with its workspace intact$`, c.resumedIntact)
	ctx.Step(`^a push-seed project mounted read-only for a DRA container$`, c.draProject)
	ctx.Step(`^a push-seed DRA container starts$`, c.draStarts)
	ctx.Step(`^the push-seed DRA container is running and the project on the host is unchanged$`, c.draRunning)
	ctx.Step(`^the repository's tracked source files$`, c.lookAtTrackedGo)
	ctx.Step(`^no tracked Go file references materializeCleanSnapshot, cloneAt, shallowFetch or the seed-dir memo$`, c.noRemovedReferences)
	ctx.Step(`^the container wrapper no longer runs a recursive chown of the workspace$`, c.noRecursiveChown)
}
