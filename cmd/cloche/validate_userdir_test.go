package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const userHostWF = `workflow main {
  host {}
  step dev {
    workflow_name = "mine"
    results = [success, fail]
  }
  dev:success -> done
  dev:fail -> abort
}`

const simpleWF = `workflow %s {
  step t {
    run = "%s"
    results = [success, fail]
  }
  t:success -> done
  t:fail -> abort
}`

func wf(name, run string) string {
	return strings.Replace(strings.Replace(simpleWF, "%s", name, 1), "%s", run, 1)
}

func put(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0755)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// userProject makes a project named "proj" and an isolated HOME with the
// matching user dir; returns both.
func userProject(t *testing.T) (project, user string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	project = filepath.Join(t.TempDir(), "proj")
	user = filepath.Join(home, ".config", "cloche", "proj")
	os.MkdirAll(user, 0755)
	put(t, filepath.Join(project, ".cloche", "config.toml"), "active = true\n")
	return
}

func TestParseWorkflowDirs_UserOverridesAndExtends(t *testing.T) {
	project, user := userProject(t)
	put(t, filepath.Join(project, ".cloche", "develop.cloche"), wf("develop", "project-cmd"))
	put(t, filepath.Join(user, "develop.cloche"), wf("develop", "user-cmd"))
	put(t, filepath.Join(user, "mine.cloche"), wf("mine", "x"))

	wfs, errs := parseWorkflowDirs(filepath.Join(project, ".cloche"), user)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if wfs["mine"] == nil || wfs["develop"] == nil {
		t.Fatalf("workflows: %v", wfs)
	}
	if got := wfs["develop"].workflow.Steps["t"].Config["run"]; got != "user-cmd" {
		t.Errorf("develop not overridden, run=%q", got)
	}
}

func TestValidateFileReferences_UserDir(t *testing.T) {
	project, user := userProject(t)
	clocheDir := filepath.Join(project, ".cloche")
	put(t, filepath.Join(clocheDir, "scripts", "p.sh"), "")
	put(t, filepath.Join(user, "scripts", "u.sh"), "")
	put(t, filepath.Join(user, "prompts", "u.md"), "")
	w := func(run, prompt string) []string {
		step := `run = "bash ` + run + `"`
		if prompt != "" {
			step = `prompt = file("` + prompt + `")`
		}
		put(t, filepath.Join(clocheDir, "a.cloche"), "workflow a {\n step s {\n "+step+"\n results = [success, fail]\n }\n s:success -> done\n s:fail -> abort\n}")
		wfs, _ := parseAllWorkflowFiles(clocheDir)
		return validateFileReferences(wfs["a"].workflow, "a.cloche", clocheDir, user)
	}
	if e := w(".cloche/scripts/p.sh", ""); len(e) != 0 {
		t.Errorf("project script: %v", e)
	}
	if e := w(".cloche/scripts/u.sh", ""); len(e) != 0 {
		t.Errorf("user script: %v", e)
	}
	if e := w("", ".cloche/prompts/u.md"); len(e) != 0 {
		t.Errorf("user prompt: %v", e)
	}
	if e := w(".cloche/scripts/none.sh", ""); len(e) != 1 {
		t.Errorf("missing script should error: %v", e)
	}
}

func TestValidate_ProjectRefToUserWorkflowWarns(t *testing.T) {
	project, user := userProject(t)
	put(t, filepath.Join(project, ".cloche", "host.cloche"), userHostWF)
	put(t, filepath.Join(user, "mine.cloche"), wf("mine", "x"))

	if errs := validateProject(project, ""); len(errs) != 0 {
		t.Errorf("expected no errors, got %v", errs)
	}
	warns := validateProjectWarnings(project, "")
	found := false
	for _, w := range warns {
		if strings.Contains(w, "main") && strings.Contains(w, "mine") && strings.Contains(w, "user") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected user-workflow warning, got %v", warns)
	}
}

func TestValidate_RefToNowhereStillErrors(t *testing.T) {
	project, _ := userProject(t)
	put(t, filepath.Join(project, ".cloche", "host.cloche"), userHostWF)
	errs := validateProject(project, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "undefined workflow") && strings.Contains(e, "mine") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected undefined workflow error, got %v", errs)
	}
}

func TestValidateConfig_UserMisplacedKey(t *testing.T) {
	project, user := userProject(t)
	put(t, filepath.Join(user, "config.toml"), "concurrency = 4\n")
	errs := validateConfig(project)
	if len(errs) != 1 || !strings.Contains(errs[0], "concurrency") || !strings.Contains(errs[0], filepath.Join(user, "config.toml")) {
		t.Errorf("errs = %v", errs)
	}
}
