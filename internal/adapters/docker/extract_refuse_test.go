package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func TestRefuseUnsafeEntries(t *testing.T) {
	repoDir, baseSHA := setupTestRepo(t)
	wt := prepareForTest(t, repoDir, baseSHA, "refuse").Dir
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(filepath.Join(wt, "sub"), 0o755))
	must(os.Symlink("../README.md", filepath.Join(wt, "sub", "inside")))  // stays inside
	must(os.Symlink("/etc/passwd", filepath.Join(wt, "abs")))             // absolute
	must(os.Symlink("../../outside", filepath.Join(wt, "sub", "escape"))) // escapes
	must(syscall.Mkfifo(filepath.Join(wt, "pipe"), 0o644))                // special file

	got, err := refuseUnsafeEntries(context.Background(), wt, baseSHA)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"abs", "pipe", "sub/escape"}; !reflect.DeepEqual(got, want) {
		t.Errorf("refused = %v, want %v", got, want)
	}
	for _, keep := range []string{"README.md", "sub/inside"} {
		if _, err := os.Lstat(filepath.Join(wt, keep)); err != nil {
			t.Errorf("%s was removed: %v", keep, err)
		}
	}
}

// A symlink the base commit already tracks is the project's own and is kept;
// the same path retargeted is refused.
func TestRefuseUnsafeEntries_KeepsSymlinkTrackedAtBase(t *testing.T) {
	repoDir, _ := setupTestRepo(t)
	if err := os.Symlink("/usr/share/common", filepath.Join(repoDir, "tracked-link")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-m", "add link"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = repoDir
	out, _ := cmd.Output()
	base := strings.TrimSpace(string(out))

	wt := prepareForTest(t, repoDir, base, "tracked").Dir
	if err := os.Remove(filepath.Join(wt, "tracked-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/share/common", filepath.Join(wt, "tracked-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/share/other", filepath.Join(wt, "retargeted")); err != nil {
		t.Fatal(err)
	}
	got, err := refuseUnsafeEntries(context.Background(), wt, base)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"retargeted"}) {
		t.Errorf("refused = %v, want [retargeted]", got)
	}
}
