package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func includeFixture(t *testing.T, include string) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, c := range map[string]string{"src/main.go": "package main", ".clocheinclude": include} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "src")
	run("commit", "-qm", "init")
	if err := os.WriteFile(filepath.Join(dir, "seed.db"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDoctorCheckClocheInclude(t *testing.T) {
	dir := includeFixture(t, "seed.db\nmissing.txt\nsrc/main.go\n")
	r, ok := (&doctorRunner{projectDir: dir}).checkClocheInclude()
	if !ok || r.status != checkWarning {
		t.Fatalf("want warning, got ok=%v status=%v", ok, r.status)
	}
	for _, want := range []string{"missing.txt", "matches no", "src/main.go", "tracked path"} {
		if !strings.Contains(r.detail, want) {
			t.Errorf("detail %q lacks %q", r.detail, want)
		}
	}

	dir = includeFixture(t, "seed.db\n")
	if r, ok := (&doctorRunner{projectDir: dir}).checkClocheInclude(); !ok || r.status != checkOK {
		t.Errorf("good file: ok=%v status=%v detail=%q", ok, r.status, r.detail)
	}

	if _, ok := (&doctorRunner{projectDir: t.TempDir()}).checkClocheInclude(); ok {
		t.Error("no .clocheinclude must add no check")
	}
}
