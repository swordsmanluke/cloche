package grpc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// initSnapshotTestRepo creates a git repo in t.TempDir with two commits:
//
//	commit 1: A=v1
//	commit 2: A=v2, B=b
//
// then dirties the working tree (A=v3 on disk, untracked C). It returns the
// repo dir and the HEAD sha (the v2 commit).
func initSnapshotTestRepo(t *testing.T) (repoDir, headSHA string) {
	t.Helper()
	dir := t.TempDir()

	env := append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
	)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cmd %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	run("git", "init")
	run("git", "config", "user.email", "test@test.com")
	run("git", "config", "user.name", "Test User")

	write("A", "v1")
	run("git", "add", "A")
	run("git", "commit", "-m", "A v1")

	write("A", "v2")
	write("B", "b")
	run("git", "add", "A", "B")
	run("git", "commit", "-m", "A v2 + B")

	headSHA = run("git", "rev-parse", "HEAD")

	// Dirty the working tree: A=v3 on disk, untracked C.
	write("A", "v3")
	write("C", "untracked")

	return dir, headSHA
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// initNestedRepo creates a gitignored nested git repo at parent/<rel> with one
// committed file F=committed and a dirty working-tree change (F=dirty on disk).
// Returns the nested repo's HEAD.
func initNestedRepo(t *testing.T, parent, rel string) string {
	t.Helper()
	dir := filepath.Join(parent, rel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cmd %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	run("git", "init")
	run("git", "config", "user.email", "test@test.com")
	run("git", "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(dir, "F"), []byte("committed"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", "F")
	run("git", "commit", "-m", "F")
	head := run("git", "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "F"), []byte("dirty"), 0o644); err != nil {
		t.Fatal(err)
	}
	return head
}

func TestChildRepoSeeds_ResolvesDeclaredRepos(t *testing.T) {
	repo, _ := initSnapshotTestRepo(t)
	childHead := initNestedRepo(t, repo, filepath.Join("repos", "child"))

	if err := os.MkdirAll(filepath.Join(repo, ".cloche"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgToml := "[[repositories]]\nname = \"child\"\npath = \"./repos/child\"\n" +
		"[[repositories]]\nname = \"uncloned\"\npath = \"./repos/uncloned\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".cloche", "config.toml"), []byte(cfgToml), 0o644); err != nil {
		t.Fatal(err)
	}

	seeds, err := childRepoSeeds(repo)
	if err != nil {
		t.Fatalf("childRepoSeeds: %v", err)
	}
	if len(seeds) != 1 {
		t.Fatalf("seeds = %+v, want exactly the cloned child", seeds)
	}
	if seeds[0].Path != filepath.Join("repos", "child") || seeds[0].Seed.SHA != childHead {
		t.Errorf("seed = %+v, want {repos/child %s}", seeds[0], childHead)
	}
}

func TestChildRepoSeeds_NonRepoCheckoutIsError(t *testing.T) {
	repo, _ := initSnapshotTestRepo(t)

	// Declared path exists on disk but is not a git repo.
	if err := os.MkdirAll(filepath.Join(repo, "repos", "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".cloche"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgToml := "[[repositories]]\nname = \"plain\"\npath = \"./repos/plain\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".cloche", "config.toml"), []byte(cfgToml), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := childRepoSeeds(repo); err == nil {
		t.Fatal("expected error for existing non-repo checkout, got nil")
	}
}

func TestFilterChildSeeds(t *testing.T) {
	children := []ChildRepoSeed{
		{Name: "a", Path: "repos/a"},
		{Name: "b", Path: "repos/b"},
	}

	// nil names → no restriction, everything included.
	if got := filterChildSeeds(children, nil); len(got) != 2 {
		t.Fatalf("nil names: got %+v, want all children", got)
	}
	// Subset selection by name.
	got := filterChildSeeds(children, []string{"b"})
	if len(got) != 1 || got[0].Name != "b" {
		t.Fatalf("[b]: got %+v, want just b", got)
	}
	// Names without a matching child (declared but not cloned) are ignored.
	got = filterChildSeeds(children, []string{"a", "uncloned"})
	if len(got) != 1 || got[0].Name != "a" {
		t.Fatalf("[a uncloned]: got %+v, want just a", got)
	}
	// Empty (non-nil) names → no children at all.
	if got := filterChildSeeds(children, []string{}); len(got) != 0 {
		t.Fatalf("empty names: got %+v, want none", got)
	}
}

func TestBuildPushSeed(t *testing.T) {
	children := []ChildRepoSeed{
		{Name: "root", Path: ".", Seed: RepoSeed{SHA: "rootsha"}},
		{Name: "core", Path: filepath.Join("libs", "core"), Seed: RepoSeed{SHA: "coresha", Branch: "trunk"}},
		{Name: "unborn", Path: "libs/unborn"},
	}
	seed := buildPushSeed("/proj", RepoSeed{SHA: "base", Branch: "main"}, children, "shallow")
	if seed == nil || seed.RepoDir != "/proj" || seed.BaseSHA != "base" || seed.Branch != "main" || seed.FullHistory {
		t.Fatalf("root seed = %+v", seed)
	}
	if len(seed.Nested) != 1 {
		t.Fatalf("nested = %+v, want only libs/core (the root entry and an unborn repo are not nested)", seed.Nested)
	}
	if n := seed.Nested[0]; n.Path != "libs/core" || n.RepoDir != filepath.Join("/proj", "libs", "core") || n.BaseSHA != "coresha" || n.Branch != "trunk" {
		t.Fatalf("nested seed = %+v", n)
	}
	if !buildPushSeed("/proj", RepoSeed{SHA: "base"}, nil, "full").FullHistory {
		t.Fatal("git_history = full must send history")
	}
	if buildPushSeed("/proj", RepoSeed{}, children, "shallow") != nil {
		t.Fatal("no base commit: no seed, so the start fails instead of copying the live tree")
	}
}
