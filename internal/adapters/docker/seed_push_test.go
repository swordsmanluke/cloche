package docker

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// seedRepo makes a repo with three commits, a.txt changing in each, and
// returns it with the tip.
func seedRepo(t *testing.T) (dir, tip string) {
	t.Helper()
	dir = t.TempDir()
	git(t, dir, "init", "-q", "-b", "master")
	for _, c := range []string{"one", "two", "three"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte(c), 0o644))
		git(t, dir, "add", "a.txt")
		git(t, dir, "commit", "-q", "-m", c)
	}
	return dir, git(t, dir, "rev-parse", "HEAD")
}

// fakeExecTransport is a SeedTransport whose "container" is a local directory
// standing in for /workspace: git runs for real, only the docker exec hop is
// faked. failPush makes the push fail the way a dead container would.
type fakeExecTransport struct {
	root     string
	failPush bool
	// failPushDir fails only the push into this container directory.
	failPushDir string
	calls       []string // "user: argv"
}

func (f *fakeExecTransport) Exec(ctx context.Context, user string, argv ...string) ([]byte, error) {
	return f.ExecStdin(ctx, user, nil, argv...)
}

func (f *fakeExecTransport) ExecStdin(ctx context.Context, user string, stdin io.Reader, argv ...string) ([]byte, error) {
	f.calls = append(f.calls, user+": "+strings.Join(argv, " "))
	if user == "root" { // chown and rm have nothing to do in a local dir
		return nil, nil
	}
	mapped := make([]string, len(argv))
	for i, a := range argv {
		mapped[i] = strings.Replace(a, "/workspace", f.root, 1)
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, mapped[0], mapped[1:]...)
	cmd.Stdin = stdin
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

func (f *fakeExecTransport) PushURL(dir string) string {
	if f.failPush || (f.failPushDir != "" && dir == f.failPushDir) {
		script := filepath.Join(filepath.Dir(f.root), "dead-container.sh")
		_ = os.WriteFile(script, []byte("#!/bin/sh\necho 'Error: container is not running' >&2\nexit 1\n"), 0o755)
		return "ext::" + script + " %s"
	}
	return seedPushURL("git", strings.Replace(dir, "/workspace", f.root, 1))
}

func TestSeedWorkspace_PushesTheTipOnly(t *testing.T) {
	repo, tip := seedRepo(t)
	// Another run's commit in the same object store, never pushed.
	git(t, repo, "checkout", "-q", "-b", "other-run")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "other.txt"), []byte("x"), 0o644))
	git(t, repo, "add", "other.txt")
	git(t, repo, "commit", "-q", "-m", "other run")
	other := git(t, repo, "rev-parse", "HEAD")
	git(t, repo, "checkout", "-q", "master")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("u"), 0o644))

	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr := &fakeExecTransport{root: root}
	require.NoError(t, SeedWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, nil))

	b, err := os.ReadFile(filepath.Join(root, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "three", string(b), "the base commit's content is checked out")
	assert.NoFileExists(t, filepath.Join(root, "untracked.txt"))
	assert.NoFileExists(t, filepath.Join(root, "other.txt"))
	assert.Equal(t, tip, git(t, root, "rev-parse", "HEAD"))
	assert.Equal(t, "master", git(t, root, "branch", "--show-current"))
	assert.Equal(t, "1", git(t, root, "rev-list", "--count", "--all"), "no history beyond the tip")
	assert.Equal(t, tip, git(t, root, "rev-parse", "--verify", "HEAD")) // and the shallow mark is the tip
	shallow, err := os.ReadFile(filepath.Join(root, ".git", "shallow"))
	require.NoError(t, err)
	assert.Equal(t, tip, strings.TrimSpace(string(shallow)))
	for _, sha := range []string{other, git(t, repo, "rev-parse", tip+"~1")} {
		err := exec.Command("git", "-C", root, "cat-file", "-e", sha).Run()
		assert.Error(t, err, "%s must not be readable in the container (G8)", sha[:8])
	}
	// git ran as the agent user for init and checkout, nothing but chown/rm as root.
	for _, c := range tr.calls {
		if strings.HasPrefix(c, "root:") {
			assert.True(t, strings.Contains(c, "chown") || strings.Contains(c, "rm -rf /workspace/.serena"), c)
		} else {
			assert.True(t, strings.HasPrefix(c, "agent: git"), c)
		}
	}
}

func TestSeedWorkspace_FailedPushFailsWithClearError(t *testing.T) {
	repo, tip := seedRepo(t)
	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr := &fakeExecTransport{root: root, failPush: true}

	err := SeedWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "seed push")
	assert.Contains(t, err.Error(), "CLOCHE-A236")
	assert.Contains(t, err.Error(), "container is not running", "the underlying cause is kept")
	assert.NoFileExists(t, filepath.Join(root, "a.txt"), "nothing is copied in instead")
	for _, c := range tr.calls {
		assert.NotContains(t, c, "checkout", "no checkout after a failed push")
	}
}

func TestSeedWorkspace_RequiresABase(t *testing.T) {
	err := SeedWorkspace(context.Background(), &fakeExecTransport{root: t.TempDir()}, ports.PushSeed{RepoDir: t.TempDir()}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CLOCHE-A236")
}

func TestSeedPlanned(t *testing.T) {
	base := ports.ContainerConfig{ProjectDir: "/r", SeedPush: &ports.PushSeed{RepoDir: "/r", BaseSHA: "abc"}}
	ok, err := seedPlanned(base, true)
	require.NoError(t, err)
	assert.True(t, ok)

	// A resume from a committed image has its workspace already.
	ok, err = seedPlanned(ports.ContainerConfig{}, true)
	require.NoError(t, err)
	assert.False(t, ok)

	// A project without a seed is refused, never copied instead.
	_, err = seedPlanned(ports.ContainerConfig{ProjectDir: "/r"}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CLOCHE-A236")

	// Exclusions, copy-only, locked and interactive starts are all seeded.
	for name, mut := range map[string]func(*ports.ContainerConfig){
		"interactive": func(c *ports.ContainerConfig) { c.Interactive = true },
		"locked":      func(c *ports.ContainerConfig) { c.Locked = &ports.LockedConfig{} },
		"exclusions":  func(c *ports.ContainerConfig) { c.ExcludePaths = []string{"libs/core"} },
		"copy only":   func(c *ports.ContainerConfig) { c.CopyOnly = []string{"libs/core"} },
	} {
		c := base
		mut(&c)
		ok, err := seedPlanned(c, true)
		require.NoError(t, err, name)
		assert.True(t, ok, name)
	}
	_, err = seedPlanned(base, false)
	assert.Error(t, err, "custom command without the agent wrapper")
}

// excludedRepo makes a repo whose tip tracks secrets/key.pem and vendor/lib.go
// next to src/main.go, over an older commit that also holds the secret.
func excludedRepo(t *testing.T) (repo, tip, parent string) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, "init", "-q", "-b", "master")
	put := func(rel, content string) {
		full := filepath.Join(repo, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	}
	put("secrets/key.pem", "PRIVATE v1\n")
	put("src/main.go", "package main\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "first")
	put("secrets/key.pem", "PRIVATE v2\n")
	put("vendor/lib.go", "package lib\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "second")
	return repo, git(t, repo, "rev-parse", "HEAD"), git(t, repo, "rev-parse", "HEAD~1")
}

func TestSeedWorkspace_FilteredPackKeepsTheRealBase(t *testing.T) {
	repo, tip, parent := excludedRepo(t)
	filter := SeedFilter(ports.ContainerConfig{ProjectDir: repo, ExcludePaths: []string{"secrets", "vendor"}})

	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr := &fakeExecTransport{root: root}
	require.NoError(t, SeedWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, filter))

	assert.Equal(t, "package main\n", mustRead(t, filepath.Join(root, "src/main.go")))
	assert.NoFileExists(t, filepath.Join(root, "secrets/key.pem"))
	assert.NoFileExists(t, filepath.Join(root, "vendor/lib.go"))

	assert.Equal(t, tip, git(t, root, "rev-parse", "HEAD"), "HEAD is the host's base commit, not a synthetic one")
	assert.Equal(t, "master", git(t, root, "branch", "--show-current"))
	assert.Empty(t, git(t, root, "status", "--porcelain"), "git status is clean")
	assert.Equal(t, "secrets/key.pem\nsrc/main.go\nvendor/lib.go", git(t, root, "ls-files"), "hidden paths stay listed (skip-worktree)")
	assert.Equal(t, "1", git(t, root, "rev-list", "--count", "--all"), "the parent is cut off by the shallow mark")
	assert.Contains(t, git(t, root, "config", "extensions.partialClone"), "origin")
	assert.Equal(t, "src", git(t, root, "sparse-checkout", "list"))
	// The parent's objects are not readable; the tip's trees are, its hidden blobs are not.
	assert.Error(t, exec.Command("git", "-C", root, "cat-file", "-e", parent).Run(), "parent commit must not be readable")
	assert.NoError(t, exec.Command("git", "-C", root, "cat-file", "-e", tip).Run())
	for _, blob := range []string{
		git(t, repo, "rev-parse", tip+":secrets/key.pem"), git(t, repo, "rev-parse", parent+":secrets/key.pem"),
		git(t, repo, "rev-parse", tip+":vendor/lib.go"),
	} {
		assert.Error(t, exec.Command("git", "-C", root, "-c", "core.repositoryformatversion=1", "cat-file", "-e", blob).Run(), "hidden blob %s reached the container", blob[:8])
	}
	for _, c := range tr.calls {
		assert.Contains(t, []string{"root", "agent"}, strings.SplitN(c, ":", 2)[0], c)
	}
}

func TestSeedWorkspace_FilteredCommitKeepsHiddenEntries(t *testing.T) {
	repo, tip, _ := excludedRepo(t)
	filter := SeedFilter(ports.ContainerConfig{ProjectDir: repo, ExcludePaths: []string{"secrets", "vendor"}})
	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, SeedWorkspace(context.Background(), &fakeExecTransport{root: root}, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, filter))

	require.NoError(t, os.WriteFile(filepath.Join(root, "src/main.go"), []byte("package main // edited\n"), 0o644))
	git(t, root, "commit", "-q", "-am", "edit")
	assert.Equal(t, tip, git(t, root, "rev-parse", "HEAD~1"), "a container commit is a child of the real base")
	assert.Equal(t, "", git(t, root, "diff", "--name-only", "HEAD~1", "--", "secrets", "vendor"), "the hidden tree entries are unchanged")
	assert.Equal(t, git(t, repo, "rev-parse", tip+":secrets"), git(t, root, "rev-parse", "HEAD:secrets"))
}

func TestSeedCone(t *testing.T) {
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "master")
	for _, f := range []string{"README.md", "app/a.go", "app/sub/b.go", "libs/core/c.go", "libs/util/d.go", "libs/e.go", "secrets/k"} {
		full := filepath.Join(repo, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(f), 0o644))
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "x")
	sha := git(t, repo, "rev-parse", "HEAD")
	filter := SeedFilter(ports.ContainerConfig{ExcludePaths: []string{"secrets", "libs/core"}})

	keep, hidden, err := seedCone(context.Background(), repo, sha, "", filter)
	require.NoError(t, err)
	assert.True(t, hidden)
	assert.Equal(t, []string{"app", "libs/util"}, keep, "topmost wholly-kept directories; libs mixes kept and hidden")

	keep, hidden, err = seedCone(context.Background(), repo, sha, "", SeedFilter(ports.ContainerConfig{}))
	require.NoError(t, err)
	assert.False(t, hidden)
	assert.Empty(t, keep)

	assert.Equal(t, "/*\n!/*/\n/app/\n/libs/*\n!/libs/*/\n/libs/util/\n", conePatterns(keep2(keep, "app", "libs/util")))
}

func keep2(_ []string, k ...string) []string { return k }

func TestSeedWorkspace_NothingHiddenIsPushedWhole(t *testing.T) {
	repo, tip := seedRepo(t)
	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr := &fakeExecTransport{root: root}
	filter := SeedFilter(ports.ContainerConfig{ProjectDir: repo, ExcludePaths: []string{"nowhere"}})
	require.NoError(t, SeedWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, filter))
	assert.Equal(t, tip, git(t, root, "rev-parse", "HEAD"))
	out, _ := exec.Command("git", "-C", root, "config", "extensions.partialClone").Output()
	assert.Empty(t, strings.TrimSpace(string(out)), "no partial clone")
	out, _ = exec.Command("git", "-C", root, "sparse-checkout", "list").CombinedOutput()
	assert.NotContains(t, string(out), "master")
	for _, c := range tr.calls {
		assert.NotContains(t, c, "index-pack")
	}
}

func TestSeedFilter_ExclusionSources(t *testing.T) {
	repo, _, _ := excludedRepo(t)
	f := SeedFilter(ports.ContainerConfig{ProjectDir: repo, ExcludePaths: []string{"libs/core"}, CopyOnly: []string{"src", "libs"}})
	assert.False(t, f("src/main.go"))
	assert.True(t, f("libs/core/x.go"), "ExcludePaths")
	assert.True(t, f("README.md"), "outside CopyOnly")
}

func TestSeedWorkspace_NestedRepositoriesEachInTheirOwnPlace(t *testing.T) {
	outer, outerTip := seedRepo(t)
	child := filepath.Join(outer, "libs", "core")
	require.NoError(t, os.MkdirAll(child, 0o755))
	git(t, child, "init", "-q", "-b", "trunk")
	require.NoError(t, os.WriteFile(filepath.Join(child, "core.go"), []byte("package core\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(child, "private"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(child, "private", "p.txt"), []byte("hidden\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(child, "pub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(child, "pub", "q.txt"), []byte("public\n"), 0o644))
	git(t, child, "add", "-A")
	git(t, child, "commit", "-q", "-m", "core one")
	require.NoError(t, os.WriteFile(filepath.Join(child, "core.go"), []byte("package core // v2\n"), 0o644))
	git(t, child, "commit", "-q", "-am", "core two")
	childTip := git(t, child, "rev-parse", "HEAD")

	// A filter hiding one tracked directory of the nested repo, by its project path.
	filter := func(rel string) bool { return strings.HasPrefix(rel, "libs/core/private/") }
	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr := &fakeExecTransport{root: root}
	require.NoError(t, SeedWorkspace(context.Background(), tr, ports.PushSeed{
		RepoDir: outer, BaseSHA: outerTip, Branch: "master",
		Nested: []ports.PushSeedRepo{{Path: "libs/core", RepoDir: child, BaseSHA: childTip, Branch: "trunk"}},
	}, filter))

	assert.Equal(t, outerTip, git(t, root, "rev-parse", "HEAD"), "the outer repository is at its base")
	nested := filepath.Join(root, "libs", "core")
	assert.Equal(t, "package core // v2\n", mustRead(t, filepath.Join(nested, "core.go")))
	assert.NoFileExists(t, filepath.Join(nested, "private", "p.txt"))
	assert.FileExists(t, filepath.Join(nested, "pub", "q.txt"))
	assert.Equal(t, childTip, git(t, nested, "rev-parse", "HEAD"), "the nested repo is at its real base")
	assert.Equal(t, "trunk", git(t, nested, "branch", "--show-current"))
	assert.Equal(t, "1", git(t, nested, "rev-list", "--count", "--all"), "the nested repo is shallow too")
	assert.Equal(t, git(t, nested, "rev-parse", "--show-toplevel"), nested, "its own repository, not the outer one")
	for _, c := range tr.calls {
		if !strings.HasPrefix(c, "root:") {
			assert.True(t, strings.HasPrefix(c, "agent: git") || strings.HasPrefix(c, "agent: sh -c"), c)
		}
	}
}

func TestSeedWorkspace_FailedNestedPushFailsTheSeed(t *testing.T) {
	outer, outerTip := seedRepo(t)
	child, childTip := seedRepo(t)
	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	// Only the nested push fails: the outer one goes through first.
	tr := &fakeExecTransport{root: root, failPushDir: "/workspace/libs/core"}
	err := SeedWorkspace(context.Background(), tr, ports.PushSeed{
		RepoDir: outer, BaseSHA: outerTip, Branch: "master",
		Nested: []ports.PushSeedRepo{{Path: "libs/core", RepoDir: child, BaseSHA: childTip, Branch: "master"}},
	}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "seed push of libs/core")
	assert.Contains(t, err.Error(), "container is not running")
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(b)
}

// seededStart runs Runtime.Start through the fake docker CLI with the
// container's /workspace backed by a directory.
func seededStart(t *testing.T, repo, tip string, mutate func(*ports.ContainerConfig, *fakedocker.Fake)) (ws string, calls [][]string, phases []domain.StartPhase, err error) {
	t.Helper()
	fake, ferr := fakedocker.Install(t.TempDir())
	require.NoError(t, ferr)
	t.Setenv("PATH", fake.BinDir()+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	ws, ferr = fake.EnableWorkspace("att1-develop")
	require.NoError(t, ferr)
	cfg := ports.ContainerConfig{
		Image: "cloche-agent:latest", WorkflowName: "develop", ProjectDir: repo, HostProjectDir: repo,
		RunID: "run1", AttemptID: "att1", TaskID: "task1", Cmd: []string{"cloche-agent"},
		Prompt:   "do the thing",
		SeedPush: &ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"},
	}
	if mutate != nil {
		mutate(&cfg, fake)
	}
	timer := domain.NewStartTimer(nil)
	_, err = (&Runtime{}).Start(domain.WithStartTimer(context.Background(), timer), cfg)
	for _, p := range timer.Finish().Phases {
		phases = append(phases, p.Phase)
	}
	calls, cerr := fake.Calls()
	require.NoError(t, cerr)
	return ws, calls, phases, err
}

func TestRuntimeStart_SeedsAfterStartThenSmallCopies(t *testing.T) {
	repo, tip := seedRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "local.env"), []byte("SECRET=1\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".clocheinclude"), []byte("local.env\n"), 0o644))
	git(t, repo, "add", ".clocheinclude")
	git(t, repo, "commit", "-q", "-m", "include")
	tip = git(t, repo, "rev-parse", "HEAD")

	ws, calls, phases, err := seededStart(t, repo, tip, nil)
	require.NoError(t, err)

	// No host-side checkout or tar of the repository: no snapshot or copy phase.
	assert.NotContains(t, phases, domain.PhaseCopy)
	assert.NotContains(t, phases, domain.PhaseSnapshot)
	assert.Equal(t, []domain.StartPhase{domain.PhaseCreate, domain.PhaseStart, domain.PhaseRunning, domain.PhaseSeed, domain.PhaseOverrides}, phases)

	// create, start, init, push, checkout, then the small copies and the chown.
	idx := func(sub ...string) int {
		for i, c := range calls {
			if strings.Contains(strings.Join(c, " "), strings.Join(sub, " ")) {
				return i
			}
		}
		return -1
	}
	create, start := idx("create"), idx("start att1-develop")
	initI, push, checkout := idx("git init"), idx("receive-pack"), idx("checkout")
	prompt, chown := idx("cp", filepath.Join(os.TempDir(), "cloche-prompt-run1")), idx("chown -h agent:agent")
	for name, i := range map[string]int{"create": create, "start": start, "init": initI, "push": push, "checkout": checkout, "prompt": prompt, "chown": chown} {
		require.GreaterOrEqual(t, i, 0, "%s call missing in %v", name, calls)
	}
	release := idx("touch " + workspaceReadyFile)
	require.GreaterOrEqual(t, release, 0, "the ready marker was never created: %v", calls)
	assert.True(t, create < start && start < initI && initI < push && push < checkout && checkout < prompt && prompt < chown && chown < release, "order: %v", calls)
	assert.Equal(t, len(calls)-1, release, "the start wrapper is released last, after every copy")

	// The workspace is the base commit plus the .clocheinclude file.
	b, err := os.ReadFile(filepath.Join(ws, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "three", string(b))
	b, err = os.ReadFile(filepath.Join(ws, "local.env"))
	require.NoError(t, err)
	assert.Equal(t, "SECRET=1\n", string(b))
	assert.Equal(t, tip, git(t, ws, "rev-parse", "HEAD"))
}

func TestRuntimeStart_FailedPushFailsTheStart(t *testing.T) {
	repo, tip := seedRepo(t)
	ws, calls, _, err := seededStart(t, repo, tip, func(_ *ports.ContainerConfig, f *fakedocker.Fake) {
		require.NoError(t, f.FailPush("att1-develop"))
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "seed push")
	assert.NoFileExists(t, filepath.Join(ws, "a.txt"))
	for _, c := range calls {
		joined := strings.Join(c, " ")
		assert.False(t, c[0] == "cp" && strings.Contains(joined, "/workspace"), "no copy into the workspace after a failed push: %s", joined)
	}
}

func TestRuntimeStart_WithoutASeedFailsRatherThanCopyTheLiveTree(t *testing.T) {
	repo, tip := seedRepo(t)
	ws, calls, _, err := seededStart(t, repo, tip, func(c *ports.ContainerConfig, _ *fakedocker.Fake) { c.SeedPush = nil })
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CLOCHE-A236")
	assert.Empty(t, calls, "nothing is created, started or copied")
	assert.NoFileExists(t, filepath.Join(ws, "a.txt"))
}

func TestRuntimeStart_ExclusionsAndCopyOnlyArePushedAsAFilteredPack(t *testing.T) {
	repo, tip, _ := excludedRepo(t)
	ws, _, _, err := seededStart(t, repo, tip, func(c *ports.ContainerConfig, _ *fakedocker.Fake) {
		c.ExcludePaths = []string{"vendor"}
		c.CopyOnly = []string{"src", "vendor"}
	})
	require.NoError(t, err)
	// CopyOnly leaves secrets/ out, and ExcludePaths hides vendor/ although
	// CopyOnly names it; only src/ is checked out, and git still lists the rest.
	assert.FileExists(t, filepath.Join(ws, "src/main.go"))
	assert.NoFileExists(t, filepath.Join(ws, "secrets/key.pem"))
	assert.NoFileExists(t, filepath.Join(ws, "vendor/lib.go"))
	assert.Equal(t, tip, git(t, ws, "rev-parse", "HEAD"), "HEAD is the host's base commit")
}

func TestRuntimeStart_LockedContainerIsSeededBeforeTheLockDown(t *testing.T) {
	repo, tip := seedRepo(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".cloche/dras/perf"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".cloche/dras/perf/notes.md"), []byte("earlier notes\n"), 0o644))
	ws, calls, _, err := seededStart(t, repo, tip, func(c *ports.ContainerConfig, _ *fakedocker.Fake) {
		c.Locked = &ports.LockedConfig{WritablePaths: []string{".cloche/dras/perf/notes.md"}}
	})
	require.NoError(t, err)

	assert.Equal(t, "three", mustRead(t, filepath.Join(ws, "a.txt")))
	assert.Equal(t, "earlier notes\n", mustRead(t, filepath.Join(ws, ".cloche/dras/perf/notes.md")), "the untracked notes file is copied in")
	var create, release string
	for _, c := range calls {
		joined := strings.Join(c, " ")
		if c[0] == "create" && strings.Contains(joined, "--workdir") {
			create = joined
		}
		if strings.Contains(joined, "touch "+workspaceReadyFile) {
			release = joined
		}
	}
	require.NotEmpty(t, create)
	assert.Less(t, strings.Index(create, workspaceReadyFile), strings.Index(create, "find /workspace"), "the wrapper waits for the marker before it locks /workspace")
	assert.NotEmpty(t, release, "the lock-down is released after the seed")
}

func TestRuntimeStart_ResumeFromImageSeedsNothing(t *testing.T) {
	repo, tip := seedRepo(t)
	_, calls, phases, err := seededStart(t, repo, tip, func(c *ports.ContainerConfig, _ *fakedocker.Fake) {
		c.ProjectDir, c.SeedPush, c.Prompt = "", nil, ""
	})
	require.NoError(t, err)
	assert.NotContains(t, phases, domain.PhaseSeed)
	for _, c := range calls {
		joined := strings.Join(c, " ")
		assert.NotContains(t, joined, "git", "a resume pushes and checks out nothing")
		assert.False(t, c[0] == "cp" && strings.Contains(joined, ":/workspace"), joined)
	}
}

func TestWrapperDoesNotWalkTheWorkspace(t *testing.T) {
	assert.NotRegexp(t, `chown -R agent:agent /workspace(["\s&;]|$)`, WorkspacePrepScript)
	assert.NotContains(t, workspaceGate, "/workspace")
}

func TestRuntimeStart_InteractiveConsoleIsReleasedWhenAttached(t *testing.T) {
	repo, tip := seedRepo(t)
	ws, calls, _, err := seededStart(t, repo, tip, func(c *ports.ContainerConfig, _ *fakedocker.Fake) {
		c.Interactive = true
		c.Cmd = []string{"claude"}
	})
	require.NoError(t, err)
	assert.Equal(t, "three", mustRead(t, filepath.Join(ws, "a.txt")), "seeded at start")
	for _, c := range calls {
		assert.NotContains(t, strings.Join(c, " "), "touch "+workspaceReadyFile, "the console's agent starts only once it is attached")
	}
}

func TestSeedFilter_SubsetScopes(t *testing.T) {
	filter := SeedFilter(ports.ContainerConfig{SubsetScopes: map[string][]string{
		"repos/mono": {"services/billing", "libs/money", "go.mod", "tools/gen.sh"},
		"":           {"app"},
	}})
	for rel, hidden := range map[string]bool{
		"repos/mono/go.mod":                      false,
		"repos/mono/README.md":                   false, // root files are always checked out
		"repos/mono/services/billing/main.go":    false,
		"repos/mono/services/billing/x/y.go":     false,
		"repos/mono/libs/money/m.go":             false,
		"repos/mono/tools/gen.sh":                false,
		"repos/mono/services/ledger/main.go":     true,
		"repos/mono/services/billingx/main.go":   true,
		"repos/mono/libs/other/o.go":             true,
		"app/a.go":                               false,
		"docs/a.md":                              true,
		"repos/monolith/services/ledger/main.go": true, // a different checkout under the root scope
	} {
		assert.Equal(t, hidden, filter(rel), rel)
	}
}

func TestSeedWorkspace_SubsetPathSetIsAFilteredPackOfTheRealBase(t *testing.T) {
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "master")
	for _, f := range []string{"go.mod", "services/billing/b.go", "libs/money/m.go", "services/ledger/l.go"} {
		full := filepath.Join(repo, f)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte("content of "+f+"\n"), 0o644))
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "x")
	tip := git(t, repo, "rev-parse", "HEAD")
	filter := SeedFilter(ports.ContainerConfig{SubsetScopes: map[string][]string{"": {"services/billing", "libs/money", "go.mod"}}})

	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, SeedWorkspace(context.Background(), &fakeExecTransport{root: root}, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, filter))

	assert.FileExists(t, filepath.Join(root, "services/billing/b.go"))
	assert.FileExists(t, filepath.Join(root, "libs/money/m.go"))
	assert.FileExists(t, filepath.Join(root, "go.mod"))
	assert.NoFileExists(t, filepath.Join(root, "services/ledger/l.go"))
	assert.Equal(t, tip, git(t, root, "rev-parse", "HEAD"))
	assert.Empty(t, git(t, root, "status", "--porcelain"))
	assert.Contains(t, git(t, root, "ls-files"), "services/ledger/l.go")
	blob := git(t, repo, "rev-parse", tip+":services/ledger/l.go")
	assert.Error(t, exec.Command("git", "-C", root, "-c", "core.repositoryformatversion=1", "cat-file", "-e", blob).Run())
}
