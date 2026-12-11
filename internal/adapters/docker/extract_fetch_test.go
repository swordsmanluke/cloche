package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeContainer clones repoDir into a temp "container workspace", puts the
// fake docker first on PATH, and fails the test if anything is copied out.
func fakeContainer(t *testing.T, repoDir string) string {
	t.Helper()
	ws := filepath.Join(t.TempDir(), "ws")
	if out, err := exec.Command("git", "clone", "-q", repoDir, ws).CombinedOutput(); err != nil {
		t.Fatalf("clone: %s: %v", out, err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(LocalDockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_WS", ws)
	stubOverridesManifest(t, nil)
	orig := dockerCp
	dockerCp = func(context.Context, string, string) error {
		t.Error("docker cp must not be used by fetch-based extraction")
		return nil
	}
	t.Cleanup(func() { dockerCp = orig })
	return ws
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@x",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@x")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func fetchExtractFixture(t *testing.T) (repo, base, ws string, opts ExtractOptions) {
	t.Helper()
	repo, base = setupTestRepo(t)
	gitIn(t, repo, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "gone.txt"), []byte("gone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "more files")
	base = gitIn(t, repo, "rev-parse", "HEAD")
	ws = fakeContainer(t, repo)
	wt, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: base, Branch: "cloche/a-b"})
	if err != nil {
		t.Fatal(err)
	}
	return repo, base, ws, ExtractOptions{
		ContainerID: "c1", RepoDir: repo, Branch: wt.Branch, BaseSHA: base, RunID: "r1",
		WorkflowName: "develop", Result: "succeeded", ScopedDir: filepath.Join(t.TempDir(), "git", "repo.git"),
	}
}

func TestPrepareExtractBranchCreatesRefOnly(t *testing.T) {
	repo, base := setupTestRepo(t)
	wt, err := PrepareExtractBranch(context.Background(), PrepareOptions{
		ProjectDir: repo, BaseSHA: base, Branch: "cloche/x",
	})
	if err != nil {
		t.Fatal(err)
	}
	if wt.Branch != "cloche/x" {
		t.Errorf("Branch = %q", wt.Branch)
	}
	if got := gitIn(t, repo, "rev-parse", "cloche/x"); got != base {
		t.Errorf("branch at %s, want %s", got, base)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitworktrees")); !os.IsNotExist(err) {
		t.Errorf(".gitworktrees exists: %v", err)
	}
	if _, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: base, Branch: "cloche/x"}); err == nil {
		t.Error("second prepare of an existing branch should fail")
	}
}

func TestExtractFetchEditAddDeleteAndRmWithoutGitRm(t *testing.T) {
	repo, base, ws, opts := fetchExtractFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(ws, "keep.txt"), []byte("edited\n"), 0o644))
	must(os.WriteFile(filepath.Join(ws, "new.txt"), []byte("new\n"), 0o644))
	must(os.Remove(filepath.Join(ws, "gone.txt"))) // plain rm, never git rm
	// The agent commits under another author first; its history must not leak.
	gitIn(t, ws, "-c", "user.name=Other", "-c", "user.email=o@x", "commit", "-q", "-am", "Agent subject")

	res, err := ExtractResults(context.Background(), opts)
	if err != nil {
		t.Fatalf("ExtractResults: %v", err)
	}
	show := func(p string) string { return gitIn(t, repo, "show", opts.Branch+":"+p) }
	if show("keep.txt") != "edited" || show("new.txt") != "new" {
		t.Error("edit/add not on branch")
	}
	if out, err := exec.Command("git", "-C", repo, "cat-file", "-e", opts.Branch+":gone.txt").CombinedOutput(); err == nil {
		t.Errorf("gone.txt still on branch: %s", out)
	}
	if got := gitIn(t, repo, "rev-parse", opts.Branch); got != res.CommitSHA {
		t.Errorf("branch %s != result %s", got, res.CommitSHA)
	}
	if got := gitIn(t, repo, "rev-parse", opts.Branch+"^"); got != base {
		t.Errorf("parent %s, want base %s", got, base)
	}
	if got := gitIn(t, repo, "log", "-1", "--format=%an <%ae>|%cn", opts.Branch); got != "cloche <cloche@local>|cloche" {
		t.Errorf("identity = %q", got)
	}
	if msg := gitIn(t, repo, "log", "-1", "--format=%B", opts.Branch); !strings.HasPrefix(msg, "Agent subject") || !strings.Contains(msg, "cloche run r1: develop (succeeded)") {
		t.Errorf("message = %q", msg)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitworktrees")); !os.IsNotExist(err) {
		t.Error("a worktree directory was created")
	}
	if len(res.Timings) == 0 {
		t.Error("no phase timings reported")
	}
	// The live repo's own checkout is untouched.
	if b, _ := os.ReadFile(filepath.Join(repo, "gone.txt")); string(b) != "gone\n" {
		t.Error("live working tree was modified")
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// onBranch returns the content of path on the branch, and whether it exists.
func onBranch(t *testing.T, repo, branch, path string) (string, bool) {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "show", branch+":"+path).Output()
	return strings.TrimSpace(string(out)), err == nil
}

func TestExtractFetchIdentity(t *testing.T) {
	repo, _, _, opts := fetchExtractFixture(t)
	res, err := ExtractResults(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, repo, "show", "-s", "--format=%an <%ae>", res.CommitSHA); got != "cloche <cloche@local>" {
		t.Errorf("default identity = %q", got)
	}
	repo2, _, _, opts2 := fetchExtractFixture(t)
	opts2.AuthorName, opts2.AuthorEmail = "cloche-bot", "bot@example.com"
	res, err = ExtractResults(context.Background(), opts2)
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, repo2, "show", "-s", "--format=%an <%ae>", res.CommitSHA); got != "cloche-bot <bot@example.com>" {
		t.Errorf("configured identity = %q", got)
	}
}

func TestExtractFetchRefusesEscapingSymlinks(t *testing.T) {
	repo, _, ws, opts := fetchExtractFixture(t)
	// A symlink the base already tracks, even an escaping one, is the project's own.
	if err := os.Symlink("../outside", filepath.Join(repo, "own-link")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "base symlink")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, ws, "pull", "-q")
	opts.BaseSHA = base
	// Recreate the branch at the new base.
	gitIn(t, repo, "branch", "-f", opts.Branch, base)

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Symlink("/etc/passwd", filepath.Join(ws, "abs-link")))
	must(os.Symlink("../../escape", filepath.Join(ws, "keep.txt.link")))
	must(os.MkdirAll(filepath.Join(ws, "d"), 0o755))
	must(os.Symlink("../../escape", filepath.Join(ws, "d", "deep-link")))
	must(os.Symlink("../keep.txt", filepath.Join(ws, "d", "inside-link")))
	writeFile(t, filepath.Join(ws, "work.txt"), "work\n")

	res, err := ExtractResults(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"abs-link", "d/deep-link", "keep.txt.link"}
	if strings.Join(res.Refused, ",") != strings.Join(want, ",") {
		t.Errorf("Refused = %v, want %v", res.Refused, want)
	}
	for _, p := range want {
		if _, ok := onBranch(t, repo, opts.Branch, p); ok {
			t.Errorf("%s was published", p)
		}
	}
	if got, ok := onBranch(t, repo, opts.Branch, "d/inside-link"); !ok || got != "../keep.txt" {
		t.Errorf("contained symlink = %q (present=%v), want kept", got, ok)
	}
	if got, ok := onBranch(t, repo, opts.Branch, "own-link"); !ok || got != "../outside" {
		t.Errorf("base symlink = %q (present=%v), want kept", got, ok)
	}
	if got, _ := onBranch(t, repo, opts.Branch, "work.txt"); got != "work" {
		t.Errorf("other changes not published: work.txt = %q", got)
	}
}

func TestExtractFetchRefusesNewSubmodulesKeepsBaseOnes(t *testing.T) {
	repo, _, ws, opts := fetchExtractFixture(t)
	someSHA := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+someSHA+",basesub")
	gitIn(t, repo, "commit", "-q", "-m", "base submodule")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "branch", "-f", opts.Branch, base)
	opts.BaseSHA = base
	gitIn(t, ws, "pull", "-q")
	if got := gitIn(t, ws, "ls-files", "-s", "basesub"); !strings.HasPrefix(got, "160000") {
		t.Fatalf("container lacks the base submodule entry: %q", got)
	}

	// A new nested repository becomes a gitlink under git add -A.
	nested := filepath.Join(ws, "newsub")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, nested, "init", "-q")
	writeFile(t, filepath.Join(nested, "f"), "x")
	gitIn(t, nested, "add", ".")
	gitIn(t, nested, "-c", "user.name=a", "-c", "user.email=a@a", "commit", "-q", "-m", "n")
	writeFile(t, filepath.Join(ws, "work.txt"), "work\n")

	res, err := ExtractResults(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Refused, ",") != "newsub" {
		t.Errorf("Refused = %v, want [newsub]", res.Refused)
	}
	if got := gitIn(t, repo, "ls-tree", opts.Branch, "newsub"); got != "" {
		t.Errorf("new submodule published: %s", got)
	}
	if got := gitIn(t, repo, "ls-tree", opts.Branch, "basesub"); !strings.HasPrefix(got, "160000 commit "+someSHA) {
		t.Errorf("base submodule changed: %q", got)
	}
	if got, _ := onBranch(t, repo, opts.Branch, "work.txt"); got != "work" {
		t.Error("other changes not published")
	}
}

func TestExtractFetchDamagedGitFallsBackWithoutWritingWorkspace(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, ws string){
		"missing":      func(t *testing.T, ws string) { os.RemoveAll(filepath.Join(ws, ".git")) },
		"corrupt HEAD": func(t *testing.T, ws string) { writeFile(t, filepath.Join(ws, ".git", "HEAD"), "garbage\n") },
		"not a repo": func(t *testing.T, ws string) {
			os.RemoveAll(filepath.Join(ws, ".git"))
			writeFile(t, filepath.Join(ws, ".git"), "gitdir: /nonexistent\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, base, ws, opts := fetchExtractFixture(t)
			writeFile(t, filepath.Join(ws, "keep.txt"), "edited\n")
			writeFile(t, filepath.Join(ws, "new.txt"), "new\n")
			os.Remove(filepath.Join(ws, "gone.txt"))
			damage(t, ws)
			before := listFiles(t, ws)

			res, err := ExtractResults(context.Background(), opts)
			if err != nil {
				t.Fatalf("ExtractResults: %v", err)
			}
			if got, _ := onBranch(t, repo, opts.Branch, "keep.txt"); got != "edited" {
				t.Errorf("keep.txt = %q", got)
			}
			if got, _ := onBranch(t, repo, opts.Branch, "new.txt"); got != "new" {
				t.Errorf("new.txt = %q", got)
			}
			if _, ok := onBranch(t, repo, opts.Branch, "gone.txt"); ok {
				t.Error("gone.txt still on branch")
			}
			if _, ok := onBranch(t, repo, opts.Branch, ".git"); ok {
				t.Error(".git published")
			}
			if got := gitIn(t, repo, "rev-parse", res.CommitSHA+"^"); got != base {
				t.Errorf("parent = %s, want base", got)
			}
			if after := listFiles(t, ws); strings.Join(after, "\n") != strings.Join(before, "\n") {
				t.Errorf("fallback changed /workspace:\nbefore %v\nafter  %v", before, after)
			}
			if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "cloche-extract-*")); len(left) != 0 {
				t.Errorf("throwaway git dir left behind: %v", left)
			}
		})
	}
}

// listFiles lists every path under dir with its size, for before/after checks.
func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, _ := d.Info()
		out = append(out, p+":"+info.ModTime().String()+":"+strconv.FormatInt(info.Size(), 10))
		return nil
	})
	return out
}

func TestExtractFetchMultiRepoEachOnItsOwnBranch(t *testing.T) {
	parent := t.TempDir() // /workspace: not itself a repository
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(LocalDockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_WS", parent)
	stubOverridesManifest(t, nil)

	type repoFix struct{ repo, base, sub string }
	var fixes []repoFix
	for _, name := range []string{"a", "b"} {
		repo, base := setupTestRepo(t)
		writeFile(t, filepath.Join(repo, name+".txt"), name+"\n")
		gitIn(t, repo, "add", ".")
		gitIn(t, repo, "commit", "-q", "-m", name)
		base = gitIn(t, repo, "rev-parse", "HEAD")
		sub := "repos/" + name
		gitIn(t, parent, "clone", "-q", repo, filepath.Join(parent, sub))
		if _, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: base, Branch: "cloche/x"}); err != nil {
			t.Fatal(err)
		}
		fixes = append(fixes, repoFix{repo, base, sub})
		writeFile(t, filepath.Join(parent, sub, "changed-"+name+".txt"), name+" change\n")
	}
	for _, f := range fixes {
		if _, err := ExtractResults(context.Background(), ExtractOptions{
			ContainerID: "c1", RepoDir: f.repo, Branch: "cloche/x", BaseSHA: f.base, RunID: "r", ContainerSubPath: f.sub,
			ScopedDir: filepath.Join(t.TempDir(), "repo.git"),
		}); err != nil {
			t.Fatalf("%s: %v", f.sub, err)
		}
	}
	for i, f := range fixes {
		other := fixes[1-i]
		own := "changed-" + filepath.Base(f.sub) + ".txt"
		otherFile := "changed-" + filepath.Base(other.sub) + ".txt"
		if got, _ := onBranch(t, f.repo, "cloche/x", own); got == "" {
			t.Errorf("%s: own change %s missing", f.sub, own)
		}
		if _, ok := onBranch(t, f.repo, "cloche/x", otherFile); ok {
			t.Errorf("%s: contains the other repository's %s", f.sub, otherFile)
		}
		if got := gitIn(t, f.repo, "diff", "--name-only", f.base, "cloche/x"); got != own {
			t.Errorf("%s: diff vs base = %q, want only %s", f.sub, got, own)
		}
	}
}

// A child repository whose own .git is gone must not make git climb to the
// enclosing repository and publish that one's tree.
func TestExtractFetchSubPathWithoutOwnGitDoesNotClimb(t *testing.T) {
	repo, base, ws, opts := fetchExtractFixture(t)
	// ws is the parent repository; repos/app is a plain directory inside it.
	writeFile(t, filepath.Join(ws, "repos", "app", "main.go"), "package main\n")
	opts.ContainerSubPath = "repos/app"
	if _, err := ExtractResults(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, repo, "ls-tree", "-r", "--name-only", opts.Branch); got != "main.go" {
		t.Errorf("branch tree = %q, want only the sub path's main.go", got)
	}
	_ = base
}

func TestExtractFetchResetsOverrides(t *testing.T) {
	repo, _, ws, opts := fetchExtractFixture(t)
	writeFile(t, filepath.Join(repo, "CLAUDE.md"), "host rules\n")
	writeFile(t, filepath.Join(repo, "EDITED.md"), "host edited\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "override and edited files")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "branch", "-f", opts.Branch, base)
	opts.BaseSHA = base

	// Overrides rewrote two files and created one; the agent edited one of them
	// and deleted another.
	gitIn(t, ws, "pull", "-q")
	writeFile(t, filepath.Join(ws, "CLAUDE.md"), "container rules\n")
	writeFile(t, filepath.Join(ws, "EDITED.md"), "agent edit\n")
	writeFile(t, filepath.Join(ws, ".claude", "settings.json"), "{}")
	writeFile(t, filepath.Join(ws, "result.txt"), "agent output\n")
	stubOverridesManifest(t, &overridesManifest{Version: 1, Files: map[string]string{
		"CLAUDE.md":             digestOf("container rules\n"),
		"EDITED.md":             digestOf("override content\n"),
		".claude/settings.json": digestOf("{}"),
		"deleted.md":            digestOf("x"),
	}})

	if _, err := ExtractResults(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, repo, "diff", "--name-status", "--no-renames", base, opts.Branch); got != "M\tEDITED.md\nA\tresult.txt" {
		t.Errorf("diff vs base =\n%s\nwant EDITED.md modified and result.txt added only", got)
	}
}

func TestUntouchedOverridesSubPathFilter(t *testing.T) {
	repo, _ := setupTestRepo(t)
	writeFile(t, filepath.Join(repo, "CLAUDE.md"), "container rules\n")
	writeFile(t, filepath.Join(repo, "mine.md"), "edited\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "x")
	tree := gitIn(t, repo, "rev-parse", "HEAD^{tree}")
	m := overridesManifest{Version: 1, Files: map[string]string{
		"repos/app/CLAUDE.md":   digestOf("container rules\n"),
		"repos/app/mine.md":     digestOf("override\n"),
		"CLAUDE.md":             digestOf("container rules\n"), // root level: not this repo's
		"repos/other/CLAUDE.md": digestOf("container rules\n"),
	}}
	got, err := untouchedOverrides(context.Background(), repo, os.Environ(), tree, m, "repos/app")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "CLAUDE.md" {
		t.Errorf("untouched = %v, want [CLAUDE.md]", got)
	}
}

func TestExtractFetchFailsOnBadManifest(t *testing.T) {
	for name, m := range map[string]*overridesManifest{
		"version": {Version: 99, Files: map[string]string{}},
		"path":    {Version: 1, Files: map[string]string{"../escape": digestOf("x")}},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, opts := fetchExtractFixture(t)
			stubOverridesManifest(t, m)
			if _, err := ExtractResults(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "overrides manifest") {
				t.Fatalf("want overrides manifest error, got %v", err)
			}
		})
	}
}

// publishFixture is a live repo with a result branch at base and a scoped repo
// for building commits.
func publishFixture(t *testing.T) (repo, base, scoped string, opts ExtractOptions, env []string) {
	t.Helper()
	repo, base = setupTestRepo(t)
	if _, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: base, Branch: "cloche/p"}); err != nil {
		t.Fatal(err)
	}
	env = hostGitEnv("cloche", "cloche@local")
	scoped = filepath.Join(t.TempDir(), "repo.git")
	if err := initScopedRepo(context.Background(), repo, scoped, base, env); err != nil {
		t.Fatal(err)
	}
	return repo, base, scoped, ExtractOptions{RepoDir: repo, Branch: "cloche/p", RunID: "p"}, env
}

// treeWith returns a tree holding base's files plus the given files.
func treeWith(t *testing.T, scoped, base string, env []string, files map[string]string) string {
	t.Helper()
	idx := filepath.Join(t.TempDir(), "idx")
	ienv := append(append([]string{}, env...), "GIT_INDEX_FILE="+idx)
	if _, err := gitOutput(context.Background(), scoped, ienv, "read-tree", base); err != nil {
		t.Fatal(err)
	}
	for p, c := range files {
		cmd := exec.Command("git", "hash-object", "-w", "--stdin")
		cmd.Dir, cmd.Stdin = scoped, strings.NewReader(c)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := gitOutput(context.Background(), scoped, ienv, "update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(string(out))+","+p); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := gitOutput(context.Background(), scoped, ienv, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestPublishCommitMergesWhenBranchMovedUnderIt(t *testing.T) {
	repo, base, scoped, opts, env := publishFixture(t)
	ctx := context.Background()
	commitA, err := commitTree(ctx, scoped, env, treeWith(t, scoped, base, env, map[string]string{"a.txt": "a\n"}), base, "A")
	if err != nil {
		t.Fatal(err)
	}
	commitB, err := commitTree(ctx, scoped, env, treeWith(t, scoped, base, env, map[string]string{"b.txt": "b\n"}), base, "B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishCommit(ctx, opts, scoped, commitA, base, "A", env); err != nil {
		t.Fatal(err)
	}
	// B was built on base, but the branch is at A now: the swap against base
	// fails and B is merged onto A.
	got, err := publishCommit(ctx, opts, scoped, commitB, base, "B", env)
	if err != nil {
		t.Fatalf("publish B: %v", err)
	}
	if tip := gitIn(t, repo, "rev-parse", "cloche/p"); tip != got {
		t.Errorf("branch at %s, publish returned %s", tip, got)
	}
	if parent := gitIn(t, repo, "rev-parse", got+"^"); parent != commitA {
		t.Errorf("merged commit's parent = %s, want A %s", parent, commitA)
	}
	for _, f := range []string{"a.txt", "b.txt"} {
		if _, ok := onBranch(t, repo, "cloche/p", f); !ok {
			t.Errorf("%s missing after both extractions", f)
		}
	}
	if n := gitIn(t, repo, "rev-list", "--count", base+"..cloche/p"); n != "2" {
		t.Errorf("%s commits on the branch, want 2", n)
	}
	if left := gitIn(t, repo, "for-each-ref", "refs/cloche/"); left != "" {
		t.Errorf("temporary refs left in the live repo:\n%s", left)
	}
}

func TestPublishCommitConflictingResultsFailWithoutOverwriting(t *testing.T) {
	repo, base, scoped, opts, env := publishFixture(t)
	ctx := context.Background()
	mk := func(c, msg string) string {
		sha, err := commitTree(ctx, scoped, env, treeWith(t, scoped, base, env, map[string]string{"README.md": c}), base, msg)
		if err != nil {
			t.Fatal(err)
		}
		return sha
	}
	a, b := mk("one\n", "A"), mk("two\n", "B")
	if _, err := publishCommit(ctx, opts, scoped, a, base, "A", env); err != nil {
		t.Fatal(err)
	}
	if _, err := publishCommit(ctx, opts, scoped, b, base, "B", env); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("want conflict error, got %v", err)
	}
	if tip := gitIn(t, repo, "rev-parse", "cloche/p"); tip != a {
		t.Errorf("branch moved to %s, want A %s to stay", tip, a)
	}
}

func TestExtractFetchParallelIntoOneRepo(t *testing.T) {
	repo, base := setupTestRepo(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(LocalDockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	stubOverridesManifest(t, nil)
	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		ws := filepath.Join(t.TempDir(), "ws")
		gitIn(t, filepath.Dir(ws), "clone", "-q", repo, ws)
		writeFile(t, filepath.Join(ws, fmt.Sprintf("f%d.txt", i)), "x\n")
		cid := fmt.Sprintf("c%d", i)
		t.Setenv("FAKE_WS_"+cid, ws)
		branch := fmt.Sprintf("cloche/par-%d", i)
		if _, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: base, Branch: branch}); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = ExtractResults(context.Background(), ExtractOptions{
				ContainerID: cid, RepoDir: repo, Branch: branch, BaseSHA: base, RunID: cid,
				ScopedDir: filepath.Join(t.TempDir(), "repo.git"),
			})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("extraction %d: %v", i, err)
		}
		if _, ok := onBranch(t, repo, fmt.Sprintf("cloche/par-%d", i), fmt.Sprintf("f%d.txt", i)); !ok {
			t.Errorf("branch %d lacks its file", i)
		}
	}
}

func TestExtractFetchFallbackKeepsPathsOutsideTheSparseCone(t *testing.T) {
	repo, _ := setupTestRepo(t)
	gitIn(t, repo, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(repo, "keep.txt"), "keep\n")
	writeFile(t, filepath.Join(repo, "app", "a.txt"), "a\n")
	writeFile(t, filepath.Join(repo, "sec", "s.txt"), "secret\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "tree")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	ws := fakeContainer(t, repo)
	// The container checked out only app/ (cone mode): sec/ is not on disk.
	os.RemoveAll(filepath.Join(ws, "sec"))
	writeFile(t, filepath.Join(ws, ".git", "info", "sparse-checkout"), conePatterns([]string{"app"}))
	writeFile(t, filepath.Join(ws, "app", "a.txt"), "edited\n")
	writeFile(t, filepath.Join(ws, ".git", "HEAD"), "garbage\n") // forces the fallback
	if _, err := PrepareExtractBranch(context.Background(), PrepareOptions{ProjectDir: repo, BaseSHA: base, Branch: "cloche/sp"}); err != nil {
		t.Fatal(err)
	}
	opts := ExtractOptions{ContainerID: "c1", RepoDir: repo, Branch: "cloche/sp", BaseSHA: base, RunID: "r1",
		Result: "succeeded", ScopedDir: filepath.Join(t.TempDir(), "git", "repo.git")}
	if _, err := ExtractResults(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if got, _ := onBranch(t, repo, "cloche/sp", "app/a.txt"); got != "edited" {
		t.Errorf("app/a.txt = %q", got)
	}
	if got, ok := onBranch(t, repo, "cloche/sp", "sec/s.txt"); !ok || got != "secret" {
		t.Errorf("sec/s.txt = %q (present %v): recorded as deleted", got, ok)
	}
}
