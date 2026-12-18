package docker

import (
	"os"
	"path/filepath"
	"testing"
)

func putUF(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readUF(t *testing.T, path string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(path)
	return string(b), err == nil
}

func TestStageUserFiles(t *testing.T) {
	project, user, stage := t.TempDir(), t.TempDir(), t.TempDir()
	putUF(t, filepath.Join(user, "only.cloche"), "user-only")
	putUF(t, filepath.Join(user, "main.cloche"), "user-main")
	putUF(t, filepath.Join(project, ".cloche", "main.cloche"), "project-main")
	putUF(t, filepath.Join(user, "scripts", "x.sh"), "user-x")
	putUF(t, filepath.Join(user, "scripts", "shared.sh"), "user-shared")
	putUF(t, filepath.Join(project, ".cloche", "scripts", "shared.sh"), "project-shared")
	putUF(t, filepath.Join(user, "prompts", "p.md"), "user-p")
	putUF(t, filepath.Join(user, "prompts", "o.md"), "user-o")
	putUF(t, filepath.Join(stage, ".cloche", "prompts", "o.md"), "override-o")
	putUF(t, filepath.Join(user, "config.toml"), "secret")

	if err := stageUserFiles(project, user, stage); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		".cloche/only.cloche":  "user-only",
		".cloche/main.cloche":  "user-main", // user workflow replaces the project one
		".cloche/scripts/x.sh": "user-x",
		".cloche/prompts/p.md": "user-p",
		".cloche/prompts/o.md": "override-o", // an override wins
	}
	for rel, body := range want {
		if got, ok := readUF(t, filepath.Join(stage, rel)); !ok || got != body {
			t.Errorf("%s = %q (found %v), want %q", rel, got, ok, body)
		}
	}
	if _, ok := readUF(t, filepath.Join(stage, ".cloche", "scripts", "shared.sh")); ok {
		t.Error("project script was shadowed by the user's copy")
	}
	if _, ok := readUF(t, filepath.Join(stage, ".cloche", "config.toml")); ok {
		t.Error("config.toml was staged")
	}
}

func TestStageUserFilesAbsentDirStagesNothing(t *testing.T) {
	stage := t.TempDir()
	for _, u := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		if err := stageUserFiles(t.TempDir(), u, stage); err != nil {
			t.Fatal(err)
		}
	}
	if entries, _ := os.ReadDir(stage); len(entries) != 0 {
		t.Errorf("staged %v", entries)
	}
}
