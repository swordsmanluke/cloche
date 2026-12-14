package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const stepReposValidateConfig = `[[repositories]]
name = "mono"
path = "."
shared = ["go.mod"]

[[components]]
name = "billing"
repo = "mono"
paths = ["services/billing"]
`

// stepReposProject is a monorepo (a git repository tracking the component's
// path) whose workflow "check" is dispatched with a `repos` list, from a step
// of a host workflow or, with inContainer, of a container workflow.
func stepReposProject(t *testing.T, repos string, inContainer bool) string {
	t.Helper()
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	if err := os.MkdirAll(filepath.Join(dir, "services", "billing"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(clocheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "services", "billing", "b.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "services"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "x"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	dispatch := func(name string) string {
		return "  step " + name + " {\n    workflow_name = \"check\"\n    repos = [" + repos + "]\n    results = [success, fail]\n  }\n" +
			"  " + name + ":success -> done\n  " + name + ":fail -> abort\n"
	}
	files := map[string]string{
		"config.toml":  stepReposValidateConfig,
		"check.cloche": "workflow check {\n  step work {\n    run = \"true\"\n    results = [success, fail]\n  }\n  work:success -> done\n  work:fail -> abort\n}\n",
	}
	if inContainer {
		files["nested.cloche"] = "workflow nested {\n" + dispatch("inner") + "}\n"
	} else {
		files["host.cloche"] = "workflow main {\n  host {}\n" + dispatch("check") + "}\n"
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(clocheDir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestValidateProject_StepRepos(t *testing.T) {
	for _, tc := range []struct {
		name        string
		repos       string
		inContainer bool
		want        string // "" accepts
	}{
		{name: "repository and component", repos: `"mono", "billing"`},
		{name: "unknown name", repos: `"billng"`, want: "billng"},
		{name: "on a container workflow's step", repos: `"billing"`, inContainer: true},
		{name: "unknown name on a container workflow's step", repos: `"billng"`, inContainer: true, want: "repos:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := strings.Join(validateProject(stepReposProject(t, tc.repos, tc.inContainer), ""), "\n")
			if tc.want == "" && errs != "" {
				t.Fatalf("expected no errors, got: %s", errs)
			}
			if !strings.Contains(errs, tc.want) {
				t.Fatalf("expected an error mentioning %q, got: %q", tc.want, errs)
			}
		})
	}
}
