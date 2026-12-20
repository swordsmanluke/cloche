package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/domain"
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

	origLookup := lookupMailboxFunc
	defer func() { lookupMailboxFunc = origLookup }()
	lookups := 0
	lookupMailboxFunc = func(n string) (string, string, error) {
		lookups++
		return n, string(domain.MailboxGeneral), nil
	}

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
		lookups = 0
		var out strings.Builder
		createProjectMailbox(&out, dir)
		if wantLookups := map[bool]int{true: 0, false: 1}[c.message]; lookups != wantLookups {
			t.Errorf("err %v: lookups = %d, want %d", c.err, lookups, wantLookups)
		}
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
	origLookup := lookupMailboxFunc
	lookupMailboxFunc = func(n string) (string, string, error) { return n, string(domain.MailboxGeneral), nil }
	defer func() { createMailboxFunc = orig; lookupMailboxFunc = origLookup }()

	cmdInit([]string{"--new", "--no-llm", "--non-interactive"})
	if len(calls) != 1 || calls[0] != "initrepo" {
		t.Errorf("calls = %v, want [initrepo]", calls)
	}
}

func mkProj(t *testing.T, name string, cloche bool) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), name)
	sub := d
	if cloche {
		sub = filepath.Join(d, ".cloche")
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestValidateMailboxWarnings(t *testing.T) {
	nameOf := func(d string) (string, error) { return filepath.Base(d), nil }
	a, y, x := mkProj(t, "x", true), mkProj(t, "y", true), mkProj(t, "x", true)
	if w := validateMailboxWarnings(a, []string{a, y}, nameOf); len(w) != 0 {
		t.Errorf("distinct names warned: %v", w)
	}
	w := validateMailboxWarnings(a, []string{a, x}, nameOf)
	if len(w) != 1 || !strings.Contains(w[0], `"x"`) || !strings.Contains(w[0], x) {
		t.Errorf("warnings = %v", w)
	}
	if w := validateMailboxWarnings(a, nil, nameOf); len(w) != 0 {
		t.Errorf("daemon down warned: %v", w)
	}
}

func TestValidateMailboxWarnings_SkipsStaleDirs(t *testing.T) {
	nameOf := func(d string) (string, error) { return filepath.Base(d), nil }
	a := mkProj(t, "x", true)
	gone := filepath.Join(t.TempDir(), "x")
	noCloche := mkProj(t, "x", false)
	if w := validateMailboxWarnings(a, []string{a, gone, noCloche}, nameOf); len(w) != 0 {
		t.Errorf("stale dirs warned: %v", w)
	}
}

func TestValidateMailboxWarnings_SurfacesConfigError(t *testing.T) {
	a, bad := mkProj(t, "x", true), mkProj(t, "x", true)
	if err := os.WriteFile(filepath.Join(bad, ".cloche", "config.toml"), []byte("[mail\nname = "), 0o644); err != nil {
		t.Fatal(err)
	}
	w := validateMailboxWarnings(a, []string{a, bad}, projectMailboxNameOf)
	if len(w) != 1 || !strings.Contains(w[0], bad) || !strings.Contains(w[0], "could not load") {
		t.Errorf("warnings = %v", w)
	}
}

func TestValidateProject_SharedMailboxWarnsButSucceeds(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "p", "same")
	other := filepath.Join(root, "q", "same")
	os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755)
	os.MkdirAll(filepath.Join(other, ".cloche"), 0o755)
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

func TestClassifyExisting(t *testing.T) {
	gen, qa := string(domain.MailboxGeneral), string(domain.MailboxQA)
	for _, c := range []struct {
		name, gotName, gotType string
		err                    error
		shareable              bool
		reasonHas              string
	}{
		{"x", "x", gen, nil, true, ""},
		{"x", "other", gen, nil, false, "other"},
		{"x", "x", qa, nil, false, qa},
		{"x", "", "", fmt.Errorf("boom"), false, "boom"},
		{"x", "", "", status.Error(codes.NotFound, "none"), false, "none"},
	} {
		ok, reason := classifyExisting(c.name, c.gotName, c.gotType, c.err)
		if ok != c.shareable || !strings.Contains(reason, c.reasonHas) || (!ok && reason == "") {
			t.Errorf("%+v: got (%v, %q)", c, ok, reason)
		}
	}
}

func TestCreateProjectMailbox_AlreadyExists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755)
	origC, origL := createMailboxFunc, lookupMailboxFunc
	defer func() { createMailboxFunc, lookupMailboxFunc = origC, origL }()
	createMailboxFunc = func(string) error { return status.Error(codes.AlreadyExists, "x") }

	for _, c := range []struct {
		desc, gotName, gotType string
		err                    error
		sharing                bool
		mention                string
	}{
		{"general", "proj", string(domain.MailboxGeneral), nil, true, ""},
		{"address held by another", "elsewhere", string(domain.MailboxGeneral), nil, false, "elsewhere"},
		{"qa mailbox", "proj", string(domain.MailboxQA), nil, false, string(domain.MailboxQA)},
		{"lookup fails", "", "", fmt.Errorf("daemon down"), false, "daemon down"},
	} {
		lookupMailboxFunc = func(n string) (string, string, error) { return c.gotName, c.gotType, c.err }
		var out strings.Builder
		createProjectMailbox(&out, dir)
		got := out.String()
		if strings.Contains(got, "sharing it") != c.sharing {
			t.Errorf("%s: sharing = %v, want %v (%q)", c.desc, !c.sharing, c.sharing, got)
		}
		if !c.sharing && (!strings.Contains(got, "Warning") || !strings.Contains(got, c.mention)) {
			t.Errorf("%s: want warning mentioning %q, got %q", c.desc, c.mention, got)
		}
	}
}

func TestValidateMailBlockWarnings(t *testing.T) {
	wfs := map[string]*workflowFileInfo{
		"dev": {file: "dev.cloche", workflow: &domain.Workflow{Mail: domain.MailConfig{
			Send: []string{"@alerts", "ghost-send"},
			Read: []string{"notes", "@ghost-read", "proj"},
		}}},
	}
	known := map[string]bool{"alerts": true, "notes": true}
	w := validateMailBlockWarnings(wfs, "proj", known)
	if len(w) != 2 {
		t.Fatalf("warnings = %v", w)
	}
	for i, want := range []string{"ghost-send", "ghost-read"} {
		if !strings.Contains(w[i], want) || !strings.Contains(w[i], `"dev"`) || !strings.Contains(w[i], "mail block") {
			t.Errorf("warning %d = %q", i, w[i])
		}
	}
	known["ghost-send"], known["ghost-read"] = true, true
	if w := validateMailBlockWarnings(wfs, "proj", known); len(w) != 0 {
		t.Errorf("all mailboxes exist, got %v", w)
	}
}

func TestValidateProject_MailBlockNamingMissingMailbox(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755)
	os.WriteFile(filepath.Join(dir, ".cloche", "dev.cloche"), []byte(`workflow dev {
  mail {
    send = ["ghost"]
  }
  step a {
    run = "true"
    results = [done]
  }
  a:done -> done
}
`), 0o644)
	origReg, origKnown := registeredProjectsFunc, knownMailboxNamesFunc
	registeredProjectsFunc = func() []string { return nil }
	defer func() { registeredProjectsFunc, knownMailboxNamesFunc = origReg, origKnown }()

	knownMailboxNamesFunc = func() (map[string]bool, bool) { return map[string]bool{}, true }
	found := false
	for _, w := range validateProjectWarnings(dir, "") {
		found = found || strings.Contains(w, "ghost")
	}
	if !found {
		t.Error("no warning for a mail block naming a missing mailbox")
	}
	knownMailboxNamesFunc = func() (map[string]bool, bool) { return nil, false }
	for _, w := range validateProjectWarnings(dir, "") {
		if strings.Contains(w, "ghost") {
			t.Errorf("daemon down still reported: %s", w)
		}
	}
}
