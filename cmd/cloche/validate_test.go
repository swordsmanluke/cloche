package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/module"
)

func setupValidProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(filepath.Join(clocheDir, "prompts"), 0755)
	os.MkdirAll(filepath.Join(clocheDir, "scripts"), 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`active = true
[orchestration]
concurrency = 2
`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte(`workflow develop {
  step implement {
    prompt = file(".cloche/prompts/implement.md")
    results = [success, fail]
  }
  step test {
    run = "go test ./..."
    results = [success, fail]
  }
  implement:success -> test
  implement:fail -> abort
  test:success -> done
  test:fail -> abort
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "prompts", "implement.md"), []byte("implement prompt"), 0644)

	return dir
}

func TestValidateProject_Valid(t *testing.T) {
	dir := setupValidProject(t)
	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors, got: %v", errs)
	}
}

func TestValidateProject_NoClocheDir(t *testing.T) {
	dir := t.TempDir()
	errs := validateProject(dir, "")
	if len(errs) != 1 || !strings.Contains(errs[0], ".cloche directory not found") {
		t.Errorf("expected .cloche not found error, got: %v", errs)
	}
}

func TestValidateProject_InvalidConfig(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`invalid = [[[`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "config.toml") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected config.toml error, got: %v", errs)
	}
}

func TestValidateProject_MisplacedConfigKey(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	// A top-level concurrency parses cleanly but is ignored — the default
	// stays in force.
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte("active = true\nconcurrency = 2\n"), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, `unknown key "concurrency"`) && strings.Contains(e, "[orchestration]") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected misplaced-key error pointing at [orchestration], got: %v", errs)
	}
}

// A project left over from the removed Intent Continuity feature (an [intent]
// table, an intent_tracking key) validates without any complaint.
func TestValidateProject_LeftoverIntentIsIgnored(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(filepath.Join(clocheDir, "intent", "requirements"), 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte("active = true\n\n[intent]\nembedder = \"onnx\"\nscan_after_tasks = true\n"), 0644)
	os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(`workflow main {
  host {}
  intent_tracking = false
  step run {
    run = "echo run"
    intent_tracking = false
    results = [success]
  }
  run:success -> done
}`), 0644)

	if errs := validateProject(dir, ""); len(errs) != 0 {
		t.Errorf("expected no validation errors, got: %v", errs)
	}
	for _, w := range validateProjectWarnings(dir, "") {
		if strings.Contains(strings.ToLower(w), "intent") {
			t.Errorf("unexpected intent warning: %s", w)
		}
	}
}

func TestValidateProject_InvalidWorkflowSyntax(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "bad.cloche"), []byte(`not a valid workflow`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "bad.cloche") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected parse error for bad.cloche, got: %v", errs)
	}
}

func TestValidateProject_UnwiredResult(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "test.cloche"), []byte(`workflow test {
  step a {
    run = "echo hello"
    results = [success, fail]
  }
  a:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "not wired") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected unwired result error, got: %v", errs)
	}
}

func TestValidateProject_OrphanStep(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "test.cloche"), []byte(`workflow test {
  step a {
    run = "echo a"
    results = [success]
  }
  step orphan {
    run = "echo orphan"
    results = [success]
  }
  a:success -> done
  orphan:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "orphan") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected orphan step error, got: %v", errs)
	}
}

func TestValidateProject_MissingPromptFile(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "test.cloche"), []byte(`workflow test {
  step impl {
    prompt = file("prompts/missing.md")
    results = [success, fail]
  }
  impl:success -> done
  impl:fail -> abort
}`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "missing file") && strings.Contains(e, "prompts/missing.md") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected missing file reference error, got: %v", errs)
	}
}

func TestValidateProject_MissingScript(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "test.cloche"), []byte(`workflow test {
  step prep {
    run = "bash .cloche/scripts/missing.sh"
    results = [success, fail]
  }
  prep:success -> done
  prep:fail -> abort
}`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "missing script") && strings.Contains(e, "missing.sh") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected missing script error, got: %v", errs)
	}
}

func TestValidateProject_WorkflowFilter(t *testing.T) {
	dir := setupValidProject(t)

	// Filter to existing workflow — should pass
	errs := validateProject(dir, "develop")
	if len(errs) > 0 {
		t.Errorf("expected no errors for valid workflow filter, got: %v", errs)
	}

	// Filter to non-existent workflow
	errs = validateProject(dir, "nonexistent")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "not found") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected not found error for bad filter, got: %v", errs)
	}
}

func TestValidateProject_CrossFileWorkflowRef(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`active = true`), 0644)

	// Host workflow references a workflow that doesn't exist
	os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(`workflow main {
  host {}
  step dev {
    workflow_name = "nonexistent"
    results = [success, fail]
  }
  dev:success -> done
  dev:fail -> abort
}`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "undefined workflow") && strings.Contains(e, "nonexistent") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected undefined workflow reference error, got: %v", errs)
	}
}

func TestValidateProject_ValidHostWithContainerRef(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`active = true`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte(`workflow develop {
  step impl {
    run = "echo go"
    results = [success, fail]
  }
  impl:success -> done
  impl:fail -> abort
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(`workflow main {
  host {}
  step dev {
    workflow_name = "develop"
    results = [success, fail]
  }
  dev:success -> done
  dev:fail -> abort
}`), 0644)

	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors, got: %v", errs)
	}
}

func TestValidateProject_DuplicateWorkflowAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	wfContent := []byte(`workflow dup {
  step a {
    run = "echo a"
    results = [success]
  }
  a:success -> done
}`)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), wfContent, 0644)
	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), wfContent, 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "already defined") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected duplicate workflow error, got: %v", errs)
	}
}

func TestExtractFileRef(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{`file("prompts/implement.md")`, "prompts/implement.md"},
		{`file("prompts/fix.md")`, "prompts/fix.md"},
		{`"just a string"`, ""},
		{`something_else`, ""},
		{`file("")`, ""},
	}

	for _, tt := range tests {
		got := extractFileRef(tt.input)
		if got != tt.expected {
			t.Errorf("extractFileRef(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestExtractScriptRef(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{`bash .cloche/scripts/prepare.sh`, ".cloche/scripts/prepare.sh"},
		{`.cloche/scripts/run.sh`, ".cloche/scripts/run.sh"},
		{`go test ./...`, ""},
		{`echo hello`, ""},
	}

	for _, tt := range tests {
		got := extractScriptRef(tt.input)
		if got != tt.expected {
			t.Errorf("extractScriptRef(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestValidateProject_ValidScriptRef(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(filepath.Join(clocheDir, "scripts"), 0755)

	os.WriteFile(filepath.Join(clocheDir, "scripts", "prepare.sh"), []byte("#!/bin/bash\necho hi"), 0644)

	os.WriteFile(filepath.Join(clocheDir, "test.cloche"), []byte(`workflow test {
  step prep {
    run = "bash .cloche/scripts/prepare.sh"
    results = [success, fail]
  }
  prep:success -> done
  prep:fail -> abort
}`), 0644)

	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors for valid script ref, got: %v", errs)
	}
}

func TestValidateProject_NoConfigFile(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "test.cloche"), []byte(`workflow test {
  step a {
    run = "echo a"
    results = [success]
  }
  a:success -> done
}`), 0644)

	// Should pass even without config.toml
	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors without config.toml, got: %v", errs)
	}
}

// --- Cross-container ID validation tests ---

func TestValidateProject_ContainerID_MatchingConfig(t *testing.T) {
	// Case (a): two workflows share the same container id with identical configs — valid.
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), []byte(`workflow dev {
  container {
    id = "shared"
    image = "myimage:latest"
  }
  step code {
    run = "echo a"
    results = [success]
  }
  code:success -> done
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), []byte(`workflow test {
  container {
    id = "shared"
    image = "myimage:latest"
  }
  step run {
    run = "echo b"
    results = [success]
  }
  run:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors for matching container configs, got: %v", errs)
	}
}

func TestValidateProject_ContainerID_OneFullOneIDOnly(t *testing.T) {
	// Case (b): one workflow has full config, the other only declares id — valid.
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), []byte(`workflow dev {
  container {
    id = "shared"
    image = "myimage:latest"
  }
  step code {
    run = "echo a"
    results = [success]
  }
  code:success -> done
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), []byte(`workflow test {
  container {
    id = "shared"
  }
  step run {
    run = "echo b"
    results = [success]
  }
  run:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors for one full config + one id-only, got: %v", errs)
	}
}

func TestValidateProject_ContainerID_AllIDOnly(t *testing.T) {
	// Case (c): all workflows only declare id — valid.
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), []byte(`workflow dev {
  container {
    id = "shared"
  }
  step code {
    run = "echo a"
    results = [success]
  }
  code:success -> done
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), []byte(`workflow test {
  container {
    id = "shared"
  }
  step run {
    run = "echo b"
    results = [success]
  }
  run:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors for all id-only, got: %v", errs)
	}
}

func TestValidateProject_ContainerID_ConflictingConfig(t *testing.T) {
	// Invalid: two workflows share the same container id and image with
	// different configs.
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), []byte(`workflow dev {
  container {
    id = "shared"
    image = "image-a:latest"
    agent_command = "claude"
  }
  step code {
    run = "echo a"
    results = [success]
  }
  code:success -> done
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), []byte(`workflow test {
  container {
    id = "shared"
    image = "image-a:latest"
    agent_command = "codex"
  }
  step run {
    run = "echo b"
    results = [success]
  }
  run:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "container id") && strings.Contains(e, "conflicts") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected container id conflict error, got: %v", errs)
	}
}

func TestValidateProject_ContainerID_DefaultSharedValid(t *testing.T) {
	// Multiple container workflows with no explicit id share _default — valid when one has config.
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), []byte(`workflow dev {
  container {
    image = "myimage:latest"
  }
  step code {
    run = "echo a"
    results = [success]
  }
  code:success -> done
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), []byte(`workflow test {
  step run {
    run = "echo b"
    results = [success]
  }
  run:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors for default container id, got: %v", errs)
	}
}

func TestValidateProject_ContainerID_DefaultConflict(t *testing.T) {
	// Multiple container workflows with no explicit id and the same image,
	// conflicting configs — invalid.
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), []byte(`workflow dev {
  container {
    image = "image-a:latest"
    agent_command = "claude"
  }
  step code {
    run = "echo a"
    results = [success]
  }
  code:success -> done
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), []byte(`workflow test {
  container {
    image = "image-a:latest"
    agent_command = "codex"
  }
  step run {
    run = "echo b"
    results = [success]
  }
  run:success -> done
}`), 0644)

	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		if strings.Contains(e, "container id") && strings.Contains(e, "conflicts") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected container id conflict error for default id, got: %v", errs)
	}
}

// TestValidateProject_ContainerID_DifferentImagesValid: the cross-workflow
// rules apply per (container id, image) pair, and each pair runs in its own
// container, so workflows sharing an id with different images (and other
// settings) do not conflict.
func TestValidateProject_ContainerID_DifferentImagesValid(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "a.cloche"), []byte(`workflow dev {
  container {
    id = "shared"
    image = "image-a:latest"
    agent_command = "claude"
  }
  step code {
    run = "echo a"
    results = [success]
  }
  code:success -> done
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "b.cloche"), []byte(`workflow test {
  container {
    id = "shared"
    image = "image-b:latest"
    agent_command = "codex"
  }
  step run {
    run = "echo b"
    results = [success]
  }
  run:success -> done
}`), 0644)

	if errs := validateProject(dir, ""); len(errs) > 0 {
		t.Errorf("expected no errors for different images under one container id, got: %v", errs)
	}
}

// TestValidateProjectWarnings_WorkflowNameTimeoutTooShort verifies that a
// workflow_name step with an explicit timeout shorter than the target
// workflow's own step timeouts summed produces a warning — the dispatch
// step would kill the sub-workflow before its own steps' declared timeouts
// can ever be reached (the manager run zdye-tune failure mode).
func TestValidateProjectWarnings_WorkflowNameTimeoutTooShort(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "balance-tune.cloche"), []byte(`workflow balance-tune {
  step sweep {
    run = "echo sweep"
    timeout = "45m"
    results = [success, fail]
  }
  step analyze {
    run = "echo analyze"
    timeout = "1h"
    results = [success, fail]
  }
  sweep:success -> analyze
  sweep:fail -> abort
  analyze:success -> done
  analyze:fail -> abort
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(`workflow main {
  host {}
  step tune {
    workflow_name = "balance-tune"
    timeout = "30m"
    results = [success, fail]
  }
  tune:success -> done
  tune:fail -> abort
}`), 0644)

	warnings := validateProjectWarnings(dir, "")
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "tune") && strings.Contains(w, "balance-tune") && strings.Contains(w, "shorter than") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a timeout-too-short warning, got: %v", warnings)
	}

	// This is a warning, not an error: it must not fail `cloche validate`.
	errs := validateProject(dir, "")
	if len(errs) > 0 {
		t.Errorf("expected no errors (warning-only), got: %v", errs)
	}
}

// TestValidateProjectWarnings_WorkflowNameTimeoutFits verifies that no
// warning is produced when the dispatch step's explicit timeout is long
// enough to fit the target workflow's summed step timeouts.
func TestValidateProjectWarnings_WorkflowNameTimeoutFits(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "balance-tune.cloche"), []byte(`workflow balance-tune {
  step sweep {
    run = "echo sweep"
    timeout = "45m"
    results = [success, fail]
  }
  step analyze {
    run = "echo analyze"
    timeout = "1h"
    results = [success, fail]
  }
  sweep:success -> analyze
  sweep:fail -> abort
  analyze:success -> done
  analyze:fail -> abort
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(`workflow main {
  host {}
  step tune {
    workflow_name = "balance-tune"
    timeout = "2h"
    results = [success, fail]
  }
  tune:success -> done
  tune:fail -> abort
}`), 0644)

	warnings := validateProjectWarnings(dir, "")
	if len(warnings) > 0 {
		t.Errorf("expected no warnings, got: %v", warnings)
	}
}

// TestValidateProjectWarnings_WorkflowNameNoExplicitTimeout verifies that a
// workflow_name step with no explicit timeout never produces a warning: the
// engine derives its default from the same sum the warning check uses (plus
// overhead), so it can't exhibit this problem.
func TestValidateProjectWarnings_WorkflowNameNoExplicitTimeout(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)

	os.WriteFile(filepath.Join(clocheDir, "balance-tune.cloche"), []byte(`workflow balance-tune {
  step sweep {
    run = "echo sweep"
    timeout = "45m"
    results = [success, fail]
  }
  step analyze {
    run = "echo analyze"
    timeout = "1h"
    results = [success, fail]
  }
  sweep:success -> analyze
  sweep:fail -> abort
  analyze:success -> done
  analyze:fail -> abort
}`), 0644)

	os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(`workflow main {
  host {}
  step tune {
    workflow_name = "balance-tune"
    results = [success, fail]
  }
  tune:success -> done
  tune:fail -> abort
}`), 0644)

	warnings := validateProjectWarnings(dir, "")
	if len(warnings) > 0 {
		t.Errorf("expected no warnings for a step with no explicit timeout, got: %v", warnings)
	}
}

func TestValidateProject_BoundSlotAndProjectFile(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	mod := filepath.Join(clocheDir, "modules", "trk")
	os.MkdirAll(mod, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`active = true`), 0644)
	os.WriteFile(filepath.Join(clocheDir, "project.cloche"), []byte("bind close-task = trk\n"), 0644)
	os.WriteFile(filepath.Join(clocheDir, "host.cloche"), []byte(`workflow main {
  host {}
  step close {
    workflow_name = "close-task"
    results = [success, fail]
  }
  close:success -> done
  close:fail    -> abort
}
`), 0644)
	os.WriteFile(filepath.Join(mod, "module.toml"), []byte("name = \"trk\"\nexports = [\"close-task\"]\n"), 0644)
	os.WriteFile(filepath.Join(mod, "README.md"), []byte("# trk\n"), 0644)
	os.WriteFile(filepath.Join(mod, "t.cloche"), []byte(`workflow close-task {
  contract {
    kv: task_id
  }
  host {}
  step c {
    run = "true"
    results = [success, fail]
  }
  c:success -> done
  c:fail    -> abort
}
`), 0644)

	for _, e := range validateProject(dir, "") {
		t.Errorf("unexpected error: %s", e)
	}
}

func TestValidateProject_RepoDependencyCycleIsAnError(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	if err := os.MkdirAll(clocheDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := "[[repositories]]\nname = \"a\"\npath = \"./a\"\ndepends_on = [\"b\"]\n\n[[repositories]]\nname = \"b\"\npath = \"./b\"\ndepends_on = [\"a\"]\n"
	if err := os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(cfg), 0644); err != nil {
		t.Fatal(err)
	}

	errs := validateProject(dir, "")

	if !strings.Contains(strings.Join(errs, "\n"), "cycle") {
		t.Errorf("expected a cycle error, got %v", errs)
	}
}

func TestValidateProjectWarnings_WorkflowReposFieldWarnsButIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	if err := os.MkdirAll(clocheDir, 0755); err != nil {
		t.Fatal(err)
	}
	wf := "workflow develop {\n  repos = [\"a\"]\n  step build {\n    run = \"true\"\n    results = [success, fail]\n  }\n  build:success -> done\n  build:fail -> abort\n}\n"
	if err := os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte(wf), 0644); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(strings.Join(validateProjectWarnings(dir, ""), "\n"), "`repos` is no longer supported") {
		t.Errorf("expected a deprecation warning, got %v", validateProjectWarnings(dir, ""))
	}
	if errs := strings.Join(validateProject(dir, ""), "\n"); strings.Contains(errs, "repos") {
		t.Errorf("the repos field must not be a validation error, got: %s", errs)
	}
}

func TestSplitRepoList(t *testing.T) {
	got := splitRepoList(" pickup, ,anarkana,")
	if len(got) != 2 || got[0] != "pickup" || got[1] != "anarkana" {
		t.Errorf("got %v", got)
	}
}

// A leftover .clocheignore draws a warning, never an error; a project without
// one gets none.
func TestValidateProject_LeftoverClocheignoreWarns(t *testing.T) {
	const want = ".clocheignore is no longer read; delete it"
	for _, tc := range []struct {
		name    string
		file    bool
		wantMsg bool
	}{
		{"leftover file", true, true},
		{"no file", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupValidProject(t)
			if tc.file {
				os.WriteFile(filepath.Join(dir, ".clocheignore"), []byte("secrets/\n"), 0644)
			}
			if errs := validateProject(dir, ""); len(errs) != 0 {
				t.Errorf("a leftover .clocheignore must not fail validation, got: %v", errs)
			}
			got := strings.Join(validateProjectWarnings(dir, ""), "\n")
			if strings.Contains(got, want) != tc.wantMsg {
				t.Errorf("warnings = %q, want %q present = %v", got, want, tc.wantMsg)
			}
		})
	}
}

// validate reports a missing or wrong qa mailbox of `bind qa = mail`, with the
// daemon's mailboxes stood in by a lookup, and fails (the errors gate the exit).
func TestValidateProject_ReportsAWrongQAMailbox(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(filepath.Join(clocheDir, "modules"), 0755)
	if out, err := exec.Command("cp", "-R", filepath.Join("..", "..", ".cloche", "modules", "mail"), filepath.Join(clocheDir, "modules", "mail")).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`active = true`), 0644)
	os.WriteFile(filepath.Join(clocheDir, "project.cloche"), []byte("bind qa = mail { env.QA_MAILBOX = \"notes\" }\n"), 0644)

	orig := mailboxLookupFunc
	defer func() { mailboxLookupFunc = orig }()
	mailboxLookupFunc = func() module.MailboxLookup {
		return func(name string) (string, bool, error) { return "general", name == "notes", nil }
	}
	errs := validateProject(dir, "")
	found := false
	for _, e := range errs {
		found = found || strings.Contains(e, `mailbox "notes" is a general mailbox, not a qa mailbox`)
	}
	if !found {
		t.Errorf("no error for a general mailbox; got %v", errs)
	}

	mailboxLookupFunc = func() module.MailboxLookup {
		return func(name string) (string, bool, error) { return "qa", name == "notes", nil }
	}
	for _, e := range validateProject(dir, "") {
		if strings.Contains(e, "mailbox") {
			t.Errorf("unexpected error: %s", e)
		}
	}
}
