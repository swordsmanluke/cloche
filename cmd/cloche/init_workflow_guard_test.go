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
