package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func guardRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	os.MkdirAll(filepath.Join(dir, "src"), 0755)
	os.WriteFile(filepath.Join(dir, "src/a.go"), []byte("a\n"), 0644)
	os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("clean\n"), 0644)
	run("add", "-A")
	run("commit", "-qm", "init")
	return dir
}

// A file the user had already edited before init must survive a revert with
// the user's edit, not be reset to HEAD.
func TestRevertOutsideKeepsPreexistingUserEdits(t *testing.T) {
	dir := guardRepo(t)
	os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("user edit\n"), 0644)
	before := takeOutsideSnapshot(dir)

	os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("agent edit\n"), 0644)
	os.WriteFile(filepath.Join(dir, "src/a.go"), []byte("agent\n"), 0644)
	os.MkdirAll(filepath.Join(dir, "newdir"), 0755)
	os.WriteFile(filepath.Join(dir, "newdir/x.txt"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(dir, ".cloche-ignored"), nil, 0644)
	os.MkdirAll(filepath.Join(dir, ".cloche"), 0755)
	os.WriteFile(filepath.Join(dir, ".cloche/new.cloche"), []byte("ok"), 0644)

	changed := takeOutsideSnapshot(dir).changedSince(before)
	want := []string{".cloche-ignored", "dirty.txt", "newdir/x.txt", "src/a.go"}
	if !reflect.DeepEqual(changed, want) {
		t.Fatalf("changed = %v, want %v", changed, want)
	}
	revertOutside(dir, before, changed)

	if b, _ := os.ReadFile(filepath.Join(dir, "dirty.txt")); string(b) != "user edit\n" {
		t.Errorf("dirty.txt = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "src/a.go")); string(b) != "a\n" {
		t.Errorf("src/a.go = %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "newdir")); err == nil {
		t.Errorf("newdir should have been removed")
	}
	if _, err := os.Stat(filepath.Join(dir, ".cloche/new.cloche")); err != nil {
		t.Errorf("files inside .cloche/ must be left alone: %v", err)
	}
}

func TestOutsideSnapshotOutsideGitIsNil(t *testing.T) {
	if s := takeOutsideSnapshot(t.TempDir()); s != nil {
		t.Fatalf("want nil outside a git repository, got %v", s)
	}
}

// With the project in a subdirectory of the repository, paths are judged
// relative to the project: .cloche/ is excluded and tracked edits revert.
func TestGuardInRepoSubdirectory(t *testing.T) {
	root := guardRepo(t)
	sub := filepath.Join(root, "mono", "service")
	if err := os.MkdirAll(filepath.Join(sub, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "src/main.go"), []byte("orig\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	c := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "sub", "--allow-empty")
	c.Dir = root
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}

	before := takeOutsideSnapshot(sub)
	if before == nil {
		t.Fatal("snapshot is nil in a git subdirectory")
	}
	os.MkdirAll(filepath.Join(sub, ".cloche"), 0755)
	os.WriteFile(filepath.Join(sub, ".cloche/w.cloche"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(sub, "src/main.go"), []byte("agent\n"), 0644)
	os.WriteFile(filepath.Join(sub, "stray.txt"), []byte("s"), 0644)
	os.WriteFile(filepath.Join(root, "dirty.txt"), []byte("outside project\n"), 0644)

	changed := takeOutsideSnapshot(sub).changedSince(before)
	if want := []string{"src/main.go", "stray.txt"}; !reflect.DeepEqual(changed, want) {
		t.Fatalf("changed = %v, want %v", changed, want)
	}
	revertOutside(sub, before, changed)
	if b, _ := os.ReadFile(filepath.Join(sub, "src/main.go")); string(b) != "orig\n" {
		t.Errorf("tracked edit not reverted: %q", b)
	}
	if _, err := os.Stat(filepath.Join(sub, "stray.txt")); err == nil {
		t.Error("stray.txt not removed")
	}
}
