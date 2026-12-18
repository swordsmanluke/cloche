package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUserDirFor(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(t.TempDir(), "myproj")
	if got := UserDirFor(home, proj); got != "" {
		t.Fatalf("absent dir should give none, got %q", got)
	}
	want := filepath.Join(home, ".config", "cloche", "myproj")
	if err := os.MkdirAll(want, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := UserDirFor(home, proj); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := UserDirFor("", proj); got != "" {
		t.Fatalf("unknown home should give none, got %q", got)
	}
}

func setup(t *testing.T, projectToml, userToml string) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := filepath.Join(t.TempDir(), "proj")
	write(t, filepath.Join(proj, ".cloche", "config.toml"), projectToml)
	if userToml != "" {
		write(t, filepath.Join(home, ".config", "cloche", "proj", "config.toml"), userToml)
	}
	return proj
}

func TestLoadUserOverrides(t *testing.T) {
	proj := setup(t, "[orchestration]\nconcurrency = 2\nstop_on_error = true\n[git]\nname = \"team\"\n",
		"[orchestration]\nconcurrency = 5\nstop_on_error = false\n")
	cfg, err := Load(proj)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Orchestration.Concurrency != 5 {
		t.Errorf("concurrency = %d", cfg.Orchestration.Concurrency)
	}
	if cfg.Orchestration.StopOnError {
		t.Errorf("zero-value override ignored")
	}
	if cfg.Git.Name != "team" {
		t.Errorf("git name lost: %q", cfg.Git.Name)
	}
	if cfg.Orchestration.MaxConsecutiveFailures != 3 {
		t.Errorf("default lost")
	}
}

func TestLoadUserExtendsRepos(t *testing.T) {
	proj := setup(t,
		"[[repositories]]\nname = \"a\"\npath = \"a\"\n[[repositories]]\nname = \"b\"\npath = \"b\"\n",
		"[[repositories]]\nname = \"b\"\npath = \"b2\"\n[[repositories]]\nname = \"c\"\npath = \"c\"\n")
	cfg, err := Load(proj)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range cfg.Repositories {
		got[r.Name] = r.Path
	}
	if len(cfg.Repositories) != 3 || got["a"] != "a" || got["b"] != "b2" || got["c"] != "c" {
		t.Errorf("repos = %+v", cfg.Repositories)
	}
}

func TestLoadNoUserDirUnchanged(t *testing.T) {
	proj := setup(t, "[orchestration]\nconcurrency = 2\n", "")
	cfg, err := Load(proj)
	if err != nil || cfg.Orchestration.Concurrency != 2 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestLoadUserOnlyNoProjectConfig(t *testing.T) {
	proj := setup(t, "", "[orchestration]\nconcurrency = 7\n")
	os.Remove(filepath.Join(proj, ".cloche", "config.toml"))
	cfg, err := Load(proj)
	if err != nil || cfg.Orchestration.Concurrency != 7 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestLoadMalformedUserConfigNamesUserPath(t *testing.T) {
	proj := setup(t, "[orchestration]\nconcurrency = 2\n", "this is = = bad\n")
	_, err := Load(proj)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), filepath.Join(".config", "cloche", "proj", "config.toml")) {
		t.Errorf("error does not name user file: %v", err)
	}
}

func TestUndecodedKeysInUserFile(t *testing.T) {
	proj := setup(t, "", "concurrency = 2\n")
	keys := UndecodedKeysIn(UserConfigPath(proj))
	if len(keys) != 1 || keys[0] != "concurrency" {
		t.Errorf("keys = %v", keys)
	}
}
