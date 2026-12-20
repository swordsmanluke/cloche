package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/swordsmanluke/cloche/internal/config"
)

func TestProjectMailboxName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "myrepo")
	os.MkdirAll(dir, 0o755)
	if got := projectMailboxName(dir, &config.Config{}); got != "myrepo" {
		t.Errorf("default = %q, want myrepo", got)
	}
	cfg := &config.Config{Mail: config.MailConfig{Name: "ops"}}
	if got := projectMailboxName(dir, cfg); got != "ops" {
		t.Errorf("configured = %q, want ops", got)
	}
}

func TestRepoNameFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/o/cloche.git": "cloche",
		"git@github.com:o/cloche.git":     "cloche",
		"git@github.com:o/cloche":         "cloche",
		"/srv/git/cloche/":                "cloche",
	} {
		if got := repoNameFromURL(in); got != want {
			t.Errorf("repoNameFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRepositoryName_CheckoutsOfOneRepositoryAgree(t *testing.T) {
	root := t.TempDir()
	var names []string
	for _, d := range []string{"a", "b-copy"} {
		dir := filepath.Join(root, d)
		os.MkdirAll(dir, 0o755)
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "git@github.com:o/shared.git"}} {
			if out, err := runGit(dir, args...); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		names = append(names, repositoryName(dir))
	}
	if names[0] != "shared" || names[1] != "shared" {
		t.Errorf("names = %v, want both shared", names)
	}
}

func TestCreateProjectMailbox(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755)
	orig := createMailboxFunc
	defer func() { createMailboxFunc = orig }()

	var calls []string
	createMailboxFunc = func(n string) error { calls = append(calls, n); return nil }
	var sb strings.Builder
	createProjectMailbox(&sb, dir)
	if len(calls) != 1 || calls[0] != "proj" {
		t.Fatalf("calls = %v, want [proj]", calls)
	}

	os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte("[mail]\nname = \"ops\"\n"), 0o644)
	calls = nil
	createProjectMailbox(&sb, dir)
	if len(calls) != 1 || calls[0] != "ops" {
		t.Fatalf("calls = %v, want [ops]", calls)
	}

	for _, c := range []struct {
		err     error
		message bool
	}{
		{errMailboxExists, false},
		{status.Error(codes.AlreadyExists, "x"), false},
		{fmt.Errorf("connection refused"), true},
	} {
		createMailboxFunc = func(string) error { return c.err }
		var out strings.Builder
		createProjectMailbox(&out, dir)
		if got := strings.Contains(out.String(), "not created"); got != c.message {
			t.Errorf("err %v: failure message = %v, want %v (%q)", c.err, got, c.message, out.String())
		}
	}
}

func TestCmdInit_CreatesMailbox(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "initrepo")
	os.MkdirAll(dir, 0o755)
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	var calls []string
	orig := createMailboxFunc
	createMailboxFunc = func(n string) error { calls = append(calls, n); return errMailboxExists }
	defer func() { createMailboxFunc = orig }()

	cmdInit([]string{"--new", "--no-llm", "--non-interactive"})
	if len(calls) != 1 || calls[0] != "initrepo" {
		t.Errorf("calls = %v, want [initrepo]", calls)
	}
}

func TestValidateMailboxWarnings(t *testing.T) {
	nameOf := func(d string) string { return filepath.Base(d) }
	if w := validateMailboxWarnings("/a/x", []string{"/a/x", "/b/y"}, nameOf); len(w) != 0 {
		t.Errorf("distinct names warned: %v", w)
	}
	w := validateMailboxWarnings("/a/x", []string{"/a/x", "/b/x"}, nameOf)
	if len(w) != 1 || !strings.Contains(w[0], `"x"`) || !strings.Contains(w[0], "/b/x") {
		t.Errorf("warnings = %v", w)
	}
	if w := validateMailboxWarnings("/a/x", nil, nameOf); len(w) != 0 {
		t.Errorf("daemon down warned: %v", w)
	}
}

func TestValidateProject_SharedMailboxWarnsButSucceeds(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "p", "same")
	other := filepath.Join(root, "q", "same")
	os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755)
	orig := registeredProjectsFunc
	registeredProjectsFunc = func() []string { return []string{dir, other} }
	defer func() { registeredProjectsFunc = orig }()

	if errs := validateProject(dir, ""); len(errs) != 0 {
		t.Errorf("errors: %v", errs)
	}
	found := false
	for _, w := range validateProjectWarnings(dir, "") {
		if strings.Contains(w, "mailbox") && strings.Contains(w, other) {
			found = true
		}
	}
	if !found {
		t.Error("no shared-mailbox warning")
	}
}

func runGit(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	return string(out), err
}
