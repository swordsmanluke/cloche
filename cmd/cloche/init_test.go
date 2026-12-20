package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	initdocs "github.com/swordsmanluke/cloche/docs/init"
	"github.com/swordsmanluke/cloche/internal/module"
)

// TestMain stubs the beads CLI hooks so tests never shell out to a real bd.
// Tests that exercise the bootstrap install their own recording stubs.
func TestMain(m *testing.M) {
	// Re-exec hook: run the real main() with the child's own args, before any
	// stubs are installed. Only set by tests that drive main() end to end.
	if os.Getenv("CLOCHE_TEST_RUN_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	bdLookPathFunc = func() (string, error) { return "", fmt.Errorf("bd not found (test stub)") }
	bdRunFunc = func(args ...string) (string, error) { return "", fmt.Errorf("bd disabled (test stub)") }
	// Never reach a real daemon from tests.
	registerProjectFunc = func(string) error { return fmt.Errorf("daemon disabled (test stub)") }
	registeredProjectsFunc = func() []string { return nil }
	createMailboxFunc = func(string) error { return nil }
	// Tests that run a cloche/clo/cloche-agent binary (or re-exec this one)
	// dial an unreachable address instead of the live daemon.
	os.Setenv("CLOCHE_ADDR", "127.0.0.1:1")
	os.Exit(m.Run())
}

func TestCmdInit_DefaultFlags(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	for _, path := range []string{
		filepath.Join(".cloche", "develop.cloche"),
		filepath.Join(".cloche", "Dockerfile"),
		filepath.Join(".cloche", "prompts", "implement.md"),
		filepath.Join(".cloche", "prompts", "fix-tests.md"),
		filepath.Join(".cloche", "config.toml"),
		filepath.Join(".cloche", "version"),
		filepath.Join(".cloche", "host.cloche"),
		filepath.Join(".cloche", "scripts", "get-tasks.py"),
		filepath.Join(".cloche", "scripts", "claim-task.py"),
		filepath.Join(".cloche", "scripts", "prepare-prompt.py"),
		filepath.Join(".cloche", "scripts", "close-task.py"),
		filepath.Join(".cloche", "scripts", "unclaim.py"),
		filepath.Join("cloche_init_test", "cloche", "test_cloche.py"),
	} {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			t.Errorf("expected %s to exist", path)
		}
	}

	// Replaced by the beads-backed scaffold or the merge module — must no
	// longer be generated.
	for _, path := range []string{
		filepath.Join(".cloche", "scripts", "merge.py"),
		filepath.Join(".cloche", "scripts", "cleanup.py"),
		filepath.Join(".cloche", "prompts", "fix-merge.md"),
		filepath.Join(".cloche", "scripts", "prepare-merge.py"),
		filepath.Join(".cloche", "scripts", "release-task.py"),
		filepath.Join(".cloche", "task_list.json"),
	} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("expected %s to NOT exist", path)
		}
	}

	data, _ := os.ReadFile(filepath.Join(".cloche", "develop.cloche"))
	if !strings.Contains(string(data), `workflow develop`) {
		t.Errorf("workflow file missing workflow name")
	}

	// Verify overrides directory was created
	if info, err := os.Stat(filepath.Join(".cloche", "overrides")); err != nil || !info.IsDir() {
		t.Error("expected .cloche/overrides/ directory to exist")
	}

	// Verify scripts directory was created
	if info, err := os.Stat(filepath.Join(".cloche", "scripts")); err != nil || !info.IsDir() {
		t.Error("expected .cloche/scripts/ directory to exist")
	}

	// Verify cloche_init_test/cloche/ directory was created
	if info, err := os.Stat(filepath.Join("cloche_init_test", "cloche")); err != nil || !info.IsDir() {
		t.Error("expected cloche_init_test/cloche/ directory to exist")
	}

	// Old v1 files should not be created
	for _, path := range []string{
		filepath.Join(".cloche", "scripts", "prepare-prompt.sh"),
		filepath.Join(".cloche", "prompts", "fix.md"),
		filepath.Join(".cloche", "prompts", "update-docs.md"),
	} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("expected %s to NOT exist", path)
		}
	}
}

func TestCmdInit_CustomFlags(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm", "--workflow", "build", "--base-image", "python:3.12"})

	if _, err := os.Stat(filepath.Join(".cloche", "build.cloche")); os.IsNotExist(err) {
		t.Error("expected .cloche/build.cloche to exist")
	}
	if _, err := os.Stat(filepath.Join(".cloche", "develop.cloche")); err == nil {
		t.Error(".cloche/develop.cloche should not exist with --workflow build")
	}

	data, _ := os.ReadFile(filepath.Join(".cloche", "Dockerfile"))
	if !strings.Contains(string(data), "FROM python:3.12") {
		t.Error("Dockerfile should contain custom base image")
	}

	data, _ = os.ReadFile(filepath.Join(".cloche", "build.cloche"))
	if !strings.Contains(string(data), `workflow build`) {
		t.Error("workflow file should contain custom workflow name")
	}
}

func TestCmdInit_SkipsExistingFiles(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	os.MkdirAll(".cloche", 0755)
	os.WriteFile(filepath.Join(".cloche", "Dockerfile"), []byte("custom"), 0644)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "Dockerfile"))
	if string(data) != "custom" {
		t.Error("existing Dockerfile was overwritten")
	}

	if _, err := os.Stat(filepath.Join(".cloche", "develop.cloche")); os.IsNotExist(err) {
		t.Error(".cloche/develop.cloche should still be created")
	}
}

func TestCmdInit_GitignoreEntries(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--no-llm"})

	data, err := os.ReadFile(".gitignore")
	if err != nil {
		t.Fatalf("expected .gitignore to exist: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, ".cloche/logs/") {
		t.Error(".gitignore should contain .cloche/logs/")
	}
	if !strings.Contains(content, ".cloche/runs/") {
		t.Error(".gitignore should contain .cloche/runs/")
	}
	if !strings.Contains(content, ".gitworktrees/") {
		t.Error(".gitignore should contain .gitworktrees/")
	}
	if !strings.Contains(content, ".cloche/.loop-stopped") {
		t.Error(".gitignore should contain .cloche/.loop-stopped")
	}
	if strings.Contains(content, ".cloche/task_list.json") {
		t.Error(".gitignore should no longer contain .cloche/task_list.json")
	}
	// Old v1 entries should not be present
	for _, old := range []string{".cloche/*-*-*/", ".cloche/run-*/", ".cloche/attempt_count/"} {
		if strings.Contains(content, old) {
			t.Errorf(".gitignore should not contain old entry %q", old)
		}
	}
}

func TestCmdInit_GitignoreNoDuplicates(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	os.WriteFile(".gitignore", []byte(".cloche/logs/\n"), 0644)

	cmdInit([]string{"--no-llm"})

	data, _ := os.ReadFile(".gitignore")
	content := string(data)
	if strings.Count(content, ".cloche/logs/") != 1 {
		t.Error(".gitignore should not duplicate existing entries")
	}
	if !strings.Contains(content, ".gitworktrees/") {
		t.Error(".gitignore should still add missing entries")
	}
}

func TestCmdInit_DockerfileDefaultBaseImage(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "Dockerfile"))
	content := string(data)
	if !strings.Contains(content, "FROM cloche-agent:latest") {
		t.Error("Dockerfile should default to cloche-agent:latest base image")
	}
	if !strings.Contains(content, "TODO(cloche-init)") {
		t.Error("Dockerfile should contain TODO(cloche-init) placeholder")
	}
}

func TestCmdInit_DockerfileRuntimeExamples(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "Dockerfile"))
	content := string(data)
	for _, runtime := range []string{"python3", "nodejs", "golang", "default-jdk", "ruby"} {
		if !strings.Contains(content, runtime) {
			t.Errorf("Dockerfile should contain commented example for %s", runtime)
		}
	}
}

func TestCmdInit_WorkflowTestStepPlaceholder(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "develop.cloche"))
	content := string(data)
	if !strings.Contains(content, "TODO(cloche-init)") {
		t.Error("develop.cloche test step should contain TODO(cloche-init) placeholder")
	}
	if strings.Contains(content, "python3 -m unittest") {
		t.Error("develop.cloche test step should not contain hardcoded python3 unittest command")
	}
}

func TestCmdInit_ImplementPromptPlaceholder(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "prompts", "implement.md"))
	content := string(data)
	if !strings.Contains(content, "TODO(cloche-init)") {
		t.Error("implement.md should contain TODO(cloche-init) placeholder")
	}
	if !strings.Contains(content, "Project Context") {
		t.Error("implement.md should contain a Project Context section")
	}
	if strings.Contains(content, "{task_description}") {
		t.Error("implement.md should not use the deprecated {task_description} placeholder")
	}
	if !strings.Contains(content, "clo get task_prompt_path") {
		t.Error("implement.md should read the task via clo get task_prompt_path")
	}
}

func TestCmdInit_ConfigTOMLOrchestrationSection(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, "[orchestration]") {
		t.Error("config.toml should contain commented [orchestration] section")
	}
	if !strings.Contains(content, "concurrency") {
		t.Error("config.toml should contain concurrency setting")
	}
	if !strings.Contains(content, "[daemon]") {
		t.Error("config.toml should contain [daemon] section")
	}
	// Image name should be based on directory basename
	dirName := filepath.Base(dir)
	expectedImage := dirName + "-cloche-agent:latest"
	if !strings.Contains(content, expectedImage) {
		t.Errorf("config.toml should contain project-specific image %q, got:\n%s", expectedImage, content)
	}
}

func TestCmdInit_ConfigTOMLActiveTrue(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, "active = true") {
		t.Error("config.toml should contain active = true")
	}
	if strings.Contains(content, "active = false") {
		t.Error("config.toml should not contain active = false")
	}
}

func TestCmdInit_BareInit_CoreBehavior(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--no-llm"})

	// Core: .cloche/ directory exists
	if info, err := os.Stat(".cloche"); err != nil || !info.IsDir() {
		t.Error("expected .cloche/ directory to exist")
	}

	// Core: config.toml exists with active = true
	data, err := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	if err != nil {
		t.Fatal("expected .cloche/config.toml to exist")
	}
	if !strings.Contains(string(data), "active = true") {
		t.Error("config.toml should have active = true")
	}

	// Core: .gitignore entries added
	gitignore, err := os.ReadFile(".gitignore")
	if err != nil {
		t.Fatal("expected .gitignore to exist")
	}
	if !strings.Contains(string(gitignore), ".cloche/runs/") {
		t.Error(".gitignore should contain .cloche/runs/")
	}

	// Workflow files should NOT be created without --new
	for _, path := range []string{
		filepath.Join(".cloche", "develop.cloche"),
		filepath.Join(".cloche", "Dockerfile"),
		filepath.Join(".cloche", "host.cloche"),
		filepath.Join(".cloche", "prompts", "implement.md"),
	} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("expected %s to NOT exist without --new", path)
		}
	}
}

func TestCmdInit_BareInit_UpdatesActiveTrue(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Pre-create a config.toml with active = false
	os.MkdirAll(".cloche", 0755)
	existing := "# Cloche project configuration\nactive = false\n\n[daemon]\nimage = \"myproject-cloche-agent:latest\"\n"
	os.WriteFile(filepath.Join(".cloche", "config.toml"), []byte(existing), 0644)

	cmdInit([]string{"--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, "active = true") {
		t.Error("config.toml should have active = true after bare init")
	}
	if strings.Contains(content, "active = false") {
		t.Error("config.toml should not contain active = false after bare init")
	}
	// Other content should be preserved
	if !strings.Contains(content, "myproject-cloche-agent:latest") {
		t.Error("existing config.toml content should be preserved")
	}
}

func TestCmdInit_BareInit_IdempotentActiveTrue(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Pre-create a config.toml that already has active = true
	os.MkdirAll(".cloche", 0755)
	existing := "# Cloche project configuration\nactive = true\n\n[daemon]\nimage = \"myproject-cloche-agent:latest\"\n"
	os.WriteFile(filepath.Join(".cloche", "config.toml"), []byte(existing), 0644)

	cmdInit([]string{"--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	// Should still be active = true, not duplicated
	if strings.Count(content, "active = true") != 1 {
		t.Errorf("config.toml should have exactly one active = true, got:\n%s", content)
	}
	// Content should be preserved
	if !strings.Contains(content, "myproject-cloche-agent:latest") {
		t.Error("existing config.toml content should be preserved")
	}
}

func TestCmdInit_NewFlag_CreatesWorkflowFiles(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	for _, path := range []string{
		filepath.Join(".cloche", "develop.cloche"),
		filepath.Join(".cloche", "Dockerfile"),
		filepath.Join(".cloche", "host.cloche"),
		filepath.Join(".cloche", "prompts", "implement.md"),
	} {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			t.Errorf("expected %s to exist with --new", path)
		}
	}
}

func TestCmdInit_NewFlag_NoLeftoverIgnoreFile(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	if _, err := os.Stat(".clocheignore"); !os.IsNotExist(err) {
		t.Errorf("init must not create .clocheignore (stat err = %v)", err)
	}
}

func TestCmdInit_ShortNewFlag(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"-n", "--no-llm"})

	// -n is equivalent to --new
	if _, err := os.Stat(filepath.Join(".cloche", "develop.cloche")); os.IsNotExist(err) {
		t.Error("expected develop.cloche to exist with -n flag")
	}
}

func TestCmdInit_InstallShellHelpers_CreatesCompletionScripts(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	home := t.TempDir()
	t.Setenv("HOME", home)

	cmdInit([]string{"--install-shell-helpers", "--no-llm"})

	// Completion scripts should be created
	completionsDir := filepath.Join(home, ".cloche", "completions")
	for _, script := range []string{"cloche.bash", "cloche.zsh"} {
		if _, err := os.Stat(filepath.Join(completionsDir, script)); os.IsNotExist(err) {
			t.Errorf("expected %s to exist with --install-shell-helpers", script)
		}
	}
}

func TestCmdInit_NoInstallShellHelpers_NoCompletionScripts(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	home := t.TempDir()
	t.Setenv("HOME", home)

	// Bare init without --install-shell-helpers
	cmdInit([]string{"--no-llm"})

	completionsDir := filepath.Join(home, ".cloche", "completions")
	if _, err := os.Stat(completionsDir); err == nil {
		t.Error("completions directory should not be created without --install-shell-helpers")
	}
}

func TestCmdInit_VersionContent(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, err := os.ReadFile(filepath.Join(".cloche", "version"))
	if err != nil {
		t.Fatal("expected .cloche/version to exist")
	}
	if string(data) != "1\n" {
		t.Errorf("expected version content %q, got %q", "1\n", string(data))
	}
}

func TestCmdInit_ScriptsExecutable(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	for _, path := range []string{
		filepath.Join(".cloche", "scripts", "get-tasks.py"),
		filepath.Join(".cloche", "scripts", "claim-task.py"),
		filepath.Join(".cloche", "scripts", "prepare-prompt.py"),
		filepath.Join(".cloche", "scripts", "close-task.py"),
		filepath.Join(".cloche", "scripts", "unclaim.py"),
	} {
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			t.Errorf("expected %s to exist", path)
			continue
		}
		if info.Mode()&0111 == 0 {
			t.Errorf("expected %s to be executable", path)
		}
	}
}

func TestCmdInit_UsesMergeModule(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	host, _ := os.ReadFile(filepath.Join(".cloche", "host.cloche"))
	for _, want := range []string{`workflow_name = "merge-result"`, `workflow_name = "discard-result"`, "merge-result   = merge", "discard-result = merge"} {
		if !strings.Contains(string(host), want) {
			t.Errorf("host.cloche should contain %q", want)
		}
	}
	for _, f := range []string{"module.toml", "README.md", "merge.cloche", filepath.Join("scripts", "merge-result.sh"), filepath.Join("scripts", "discard-result.sh")} {
		if _, err := os.Stat(filepath.Join(".cloche", "modules", "merge", f)); err != nil {
			t.Errorf("merge module file %s not vendored: %v", f, err)
		}
	}

	reg, err := module.Load(".")
	if err != nil {
		t.Fatal(err)
	}
	if m := reg.Modules["merge"]; m == nil || m.Interface != "merge" {
		t.Errorf("vendored merge module should declare interface merge: %+v", m)
	}
	os.WriteFile(filepath.Join(".cloche", module.ProjectFile), []byte("module merge { }\nbind merge = merge\n"), 0o644)
	if rep := module.Check(".", nil, nil); len(rep.Errors) > 0 {
		t.Errorf("bind merge = merge should be accepted: %v", rep.Errors)
	}
}

func TestCmdInit_ScaffoldedPromptsIncludeResultMarkerProtocol(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	for _, name := range []string{"implement.md", "fix-tests.md"} {
		data, err := os.ReadFile(filepath.Join(".cloche", "prompts", name))
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		content := string(data)
		if !strings.Contains(content, "CLOCHE_RESULT:{{ $result_nonce }}:success") {
			t.Errorf("%s should instruct the agent to print CLOCHE_RESULT:{{ $result_nonce }}:success", name)
		}
		if !strings.Contains(content, "CLOCHE_RESULT:{{ $result_nonce }}:fail") {
			t.Errorf("%s should instruct the agent to print CLOCHE_RESULT:{{ $result_nonce }}:fail", name)
		}
	}
}

func TestCmdInit_WorkflowTemplateV2(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "develop.cloche"))
	content := string(data)
	if !strings.Contains(content, `file(".cloche/prompts/implement.md")`) {
		t.Error("workflow template should reference .cloche/prompts/implement.md")
	}
	if !strings.Contains(content, `file(".cloche/prompts/fix-tests.md")`) {
		t.Error("workflow template should reference .cloche/prompts/fix-tests.md")
	}
	if !strings.Contains(content, "step commit") {
		t.Error("workflow template should have a commit step")
	}
	if !strings.Contains(content, "step test") {
		t.Error("workflow template should have a test step")
	}
	if !strings.Contains(content, "step fix-tests") {
		t.Error("workflow template should have a fix-tests step")
	}
	// Old v1 steps should not be present
	if strings.Contains(content, "step update-docs") {
		t.Error("workflow template should not have update-docs step")
	}
}

func TestCmdInit_HostWorkflowV2(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "host.cloche"))
	content := string(data)
	if !strings.Contains(content, `workflow list-tasks`) {
		t.Error("host.cloche should contain list-tasks workflow")
	}
	if !strings.Contains(content, `workflow main`) {
		t.Error("host.cloche should contain main workflow")
	}
	if !strings.Contains(content, "prepare-prompt.py") {
		t.Error("host.cloche main workflow should contain prepare-prompt step")
	}
	if !strings.Contains(content, "close-task.py") {
		t.Error("host.cloche main workflow should contain close-task step")
	}
	if !strings.Contains(content, "get-tasks.py") {
		t.Error("host.cloche should reference get-tasks.py")
	}
	if !strings.Contains(content, "claim-task.py") {
		t.Error("host.cloche should reference claim-task.py")
	}
	if !strings.Contains(content, "unclaim.py") {
		t.Error("host.cloche should reference unclaim.py")
	}
	if !strings.Contains(content, `workflow_name = "develop"`) {
		t.Error("host.cloche develop step should reference the workflow name")
	}
	// The daemon pre-creates worktrees; there is no prepare-merge step anymore.
	if strings.Contains(content, "prepare-merge") {
		t.Error("host.cloche should not contain a prepare-merge step")
	}
	if strings.Contains(content, "release-task") {
		t.Error("host.cloche should not contain a release-task step")
	}
}

func TestCmdInit_HostWorkflowCustomName(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm", "--workflow", "build"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "host.cloche"))
	if !strings.Contains(string(data), `workflow_name = "build"`) {
		t.Error("host.cloche develop step should reference the custom workflow name")
	}
}

// recordBeads installs recording bd stubs and returns the recorded calls.
// Each bd create returns a distinct fake issue ID (task-1, task-2, ...).
func recordBeads(t *testing.T) *[][]string {
	t.Helper()
	calls := &[][]string{}
	origLook, origRun := bdLookPathFunc, bdRunFunc
	bdLookPathFunc = func() (string, error) { return "/usr/bin/bd", nil }
	created := 0
	bdRunFunc = func(args ...string) (string, error) {
		*calls = append(*calls, args)
		if len(args) > 0 && args[0] == "create" {
			created++
			return fmt.Sprintf("task-%d", created), nil
		}
		return "", nil
	}
	t.Cleanup(func() { bdLookPathFunc, bdRunFunc = origLook, origRun })
	return calls
}

func TestCmdInit_BeadsBootstrap_Fresh(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	calls := recordBeads(t)

	cmdInit([]string{"--new", "--no-llm"})

	if len(*calls) != 3 {
		t.Fatalf("expected 3 bd calls (init + 2 creates), got %d: %v", len(*calls), *calls)
	}
	if (*calls)[0][0] != "init" {
		t.Errorf("first bd call should be init, got %v", (*calls)[0])
	}
	first := strings.Join((*calls)[1], " ")
	if !strings.Contains(first, "create Validate Agent works") || !strings.Contains(first, "--silent") {
		t.Errorf("second bd call should create the validation task with --silent, got %v", (*calls)[1])
	}
	second := strings.Join((*calls)[2], " ")
	if !strings.Contains(second, "create Clean up cloche test files") {
		t.Errorf("third bd call should create the cleanup task, got %v", (*calls)[2])
	}
	if !strings.Contains(second, "--deps task-1") {
		t.Errorf("cleanup task should depend on the validation task, got %v", (*calls)[2])
	}
}

func TestCmdInit_BeadsBootstrap_SkipsExistingBeads(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	os.MkdirAll(".beads", 0755)
	calls := recordBeads(t)

	cmdInit([]string{"--new", "--no-llm"})

	if len(*calls) != 0 {
		t.Errorf("expected no bd calls when .beads/ exists, got %v", *calls)
	}
}

// initGitRepo turns the current directory into a git repo with an identity
// configured, so the scaffold auto-commit can run.
func initGitRepo(t *testing.T) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "test"},
	} {
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func gitOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, _ := exec.Command("git", args...).CombinedOutput()
	return strings.TrimSpace(string(out))
}

func TestCmdInit_ScaffoldCommit(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)
	initGitRepo(t)

	cmdInit([]string{"--new", "--no-llm"})

	if got := gitOutput(t, "log", "--format=%s", "-1"); got != "Add cloche scaffold" {
		t.Fatalf("expected scaffold commit, got log entry %q", got)
	}
	tracked := gitOutput(t, "ls-files")
	for _, want := range []string{".cloche/host.cloche", ".cloche/scripts/get-tasks.py"} {
		if !strings.Contains(tracked, want) {
			t.Errorf("scaffold commit should track %s", want)
		}
	}
	if strings.Contains(tracked, ".cloche/runs") {
		t.Error("runtime state should not be committed")
	}
}

func TestCmdInit_ScaffoldCommit_NoCommitFlag(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)
	initGitRepo(t)

	cmdInit([]string{"--new", "--no-llm", "--no-commit"})

	if got := gitOutput(t, "log", "--format=%s", "-1"); strings.Contains(got, "scaffold") {
		t.Errorf("--no-commit should not create a commit, got %q", got)
	}
}

func TestCmdInit_ScaffoldCommit_SkipsWithStagedChanges(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)
	initGitRepo(t)

	os.WriteFile("user-file.txt", []byte("user work"), 0644)
	exec.Command("git", "add", "user-file.txt").Run()

	cmdInit([]string{"--new", "--no-llm"})

	if got := gitOutput(t, "log", "--format=%s", "-1"); strings.Contains(got, "scaffold") {
		t.Errorf("auto-commit should be skipped with staged changes, got %q", got)
	}
	// The user's staged file must still be staged, untouched.
	staged := gitOutput(t, "diff", "--cached", "--name-only")
	if !strings.Contains(staged, "user-file.txt") {
		t.Error("user's staged changes should remain staged")
	}
}

func TestCmdInit_BeadsBootstrap_MissingBd(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// TestMain's default stubs simulate a missing bd CLI.
	origStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	cmdInit([]string{"--new", "--no-llm"})

	w.Close()
	os.Stderr = origStderr
	var buf strings.Builder
	io.Copy(&buf, r)
	stderrOutput := buf.String()

	if !strings.Contains(stderrOutput, "beads CLI (bd) was not found") {
		t.Errorf("expected a missing-bd warning, stderr:\n%s", stderrOutput)
	}
	// The scaffold must still be generated.
	if _, err := os.Stat(filepath.Join(".cloche", "host.cloche")); os.IsNotExist(err) {
		t.Error("scaffold should be generated even when bd is missing")
	}
	if _, err := os.Stat(".beads"); err == nil {
		t.Error(".beads/ should not be created when bd is missing")
	}
}

func TestCmdInit_BundlesInitDocs(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	entries, err := initdocs.FS.ReadDir(".")
	if err != nil {
		t.Fatalf("reading embedded init docs: %v", err)
	}
	var docCount int
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		docCount++
		path := filepath.Join(".cloche", "docs", "init", entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("expected bundled tutorial %s: %v", path, err)
			continue
		}
		want, _ := initdocs.FS.ReadFile(entry.Name())
		if string(data) != string(want) {
			t.Errorf("bundled %s differs from embedded copy", path)
		}
	}
	if docCount < 7 {
		t.Errorf("expected at least 7 embedded tutorials (README + 6), got %d", docCount)
	}
}

func TestCmdInit_TestClocheScript(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, err := os.ReadFile(filepath.Join("cloche_init_test", "cloche", "test_cloche.py"))
	if err != nil {
		t.Fatal("expected cloche_init_test/cloche/test_cloche.py to exist")
	}
	content := string(data)
	if !strings.Contains(content, "TestAgentSetup") {
		t.Error("test_cloche.py should contain TestAgentSetup class")
	}
	if !strings.Contains(content, "agent_test") {
		t.Error("test_cloche.py should reference agent_test file")
	}
	if !strings.Contains(content, "I exist!") {
		t.Error("test_cloche.py should check for 'I exist!' content")
	}
}

func TestCmdInit_GetTasksContent(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "scripts", "get-tasks.py"))
	content := string(data)
	if !strings.Contains(content, "bd") || !strings.Contains(content, "ready") {
		t.Error("get-tasks.py should read ready tasks from beads (bd ready)")
	}
	if strings.Contains(content, "task_list.json") {
		t.Error("get-tasks.py should no longer reference task_list.json")
	}
	if !strings.Contains(content, "print(") {
		t.Error("get-tasks.py should print tasks to stdout")
	}
	if !strings.Contains(content, `"open"`) {
		t.Error("get-tasks.py should filter for open tasks")
	}
	if !strings.Contains(content, "docs/init/6-swapping-the-task-tracker.md") {
		t.Error("get-tasks.py should point at the tracker-swap tutorial")
	}
}

func TestCmdInit_CreatesGlobalConfig(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	home := t.TempDir()
	t.Setenv("HOME", home)

	cmdInit([]string{})

	cfgPath := filepath.Join(home, ".config", "cloche", "config")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("expected global config at %s to exist: %v", cfgPath, err)
	}
	content := string(data)
	if !strings.Contains(content, "localhost:8080") {
		t.Error("global config should contain localhost:8080 for the web UI")
	}
	if !strings.Contains(content, "[daemon]") {
		t.Error("global config should contain [daemon] section")
	}
}

func TestCmdInit_SkipsExistingGlobalConfig(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	home := t.TempDir()
	t.Setenv("HOME", home)

	// Pre-create a custom global config
	cfgDir := filepath.Join(home, ".config", "cloche")
	os.MkdirAll(cfgDir, 0755)
	cfgPath := filepath.Join(cfgDir, "config")
	os.WriteFile(cfgPath, []byte("custom"), 0644)

	cmdInit([]string{})

	data, _ := os.ReadFile(cfgPath)
	if string(data) != "custom" {
		t.Error("existing global config should not be overwritten")
	}
}

func TestCmdInit_UnclaimContent(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "scripts", "unclaim.py"))
	content := string(data)
	if !strings.Contains(content, "loop") {
		t.Error("unclaim.py should stop the loop")
	}
	if !strings.Contains(content, `"bd", "update"`) || !strings.Contains(content, `"open"`) {
		t.Error("unclaim.py should reset the beads task to open")
	}
}

func TestCmdInit_CoreOnly_NoWorkflowFiles(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Bare init without --new should NOT create workflow files or Dockerfile.
	cmdInit([]string{})

	for _, path := range []string{
		filepath.Join(".cloche", "develop.cloche"),
		filepath.Join(".cloche", "Dockerfile"),
		filepath.Join(".cloche", "host.cloche"),
		filepath.Join(".cloche", "version"),
		filepath.Join("cloche_init_test", "cloche", "test_cloche.py"),
	} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("expected %s to NOT exist without --new flag", path)
		}
	}

	// Core directories should be created.
	for _, d := range []string{
		".cloche",
		filepath.Join(".cloche", "prompts"),
		filepath.Join(".cloche", "overrides"),
		filepath.Join(".cloche", "scripts"),
	} {
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			t.Errorf("expected core directory %s to exist", d)
		}
	}

	// config.toml should be created.
	if _, err := os.Stat(filepath.Join(".cloche", "config.toml")); os.IsNotExist(err) {
		t.Error("expected .cloche/config.toml to exist from core init")
	}
}

func TestCmdInit_EnsuresConfigActive_UpdatesExistingConfig(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Pre-create config with active = false.
	os.MkdirAll(".cloche", 0755)
	os.WriteFile(filepath.Join(".cloche", "config.toml"), []byte("active = false\n[daemon]\nimage = \"test\"\n"), 0644)

	cmdInit([]string{})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, "active = true") {
		t.Error("existing config should be updated to active = true")
	}
	if strings.Contains(content, "active = false") {
		t.Error("config should not contain active = false after update")
	}
}

func TestCmdInit_NewFlag_SkipsExistingWorkflow(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	os.MkdirAll(".cloche", 0755)
	os.WriteFile(filepath.Join(".cloche", "develop.cloche"), []byte("existing workflow"), 0644)

	// --new on a project with an existing workflow file should skip (not error).
	cmdInit([]string{"--new", "--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "develop.cloche"))
	if string(data) != "existing workflow" {
		t.Error("--new should skip existing workflow file, not overwrite it")
	}
}

func TestCmdInit_ConfigTOMLGitSection(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--non-interactive"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, "[git]") {
		t.Error("config.toml should contain [git] section")
	}
	if !strings.Contains(content, "# ssh_key") {
		t.Error("config.toml should contain commented ssh_key")
	}
	if !strings.Contains(content, "# name") {
		t.Error("config.toml should contain commented name")
	}
	if !strings.Contains(content, "# email") {
		t.Error("config.toml should contain commented email")
	}
}

func TestCmdInit_NonInteractiveWithSSHKey(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Create a fake SSH key file.
	keyPath := filepath.Join(dir, "id_ed25519")
	os.WriteFile(keyPath, []byte("fake key"), 0600)

	cmdInit([]string{"--non-interactive", "--ssh-key", keyPath})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, `ssh_key = "`+keyPath+`"`) {
		t.Errorf("config.toml should contain uncommented ssh_key = %q, got:\n%s", keyPath, content)
	}
	// name and email should remain commented.
	if !strings.Contains(content, "# name") {
		t.Error("name should remain commented when only ssh_key is provided")
	}
	if !strings.Contains(content, "# email") {
		t.Error("email should remain commented when only ssh_key is provided")
	}
}

func TestCmdInit_NonInteractiveAlone(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	cmdInit([]string{"--non-interactive"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	// All [git] fields should remain commented.
	if !strings.Contains(content, "# name") {
		t.Error("name should be commented in non-interactive mode")
	}
	if !strings.Contains(content, "# email") {
		t.Error("email should be commented in non-interactive mode")
	}
	if !strings.Contains(content, "# ssh_key") {
		t.Error("ssh_key should be commented in non-interactive mode without --ssh-key flag")
	}
	// No uncommented ssh_key line should exist.
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "ssh_key =") {
			t.Errorf("unexpected uncommented ssh_key line: %q", line)
		}
	}
}

func TestCmdInit_SSHKeyFlagMissingFile(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Provide a path that does not exist; config should not be updated with it.
	cmdInit([]string{"--non-interactive", "--ssh-key", "/nonexistent/key"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if strings.Contains(content, "/nonexistent/key") {
		t.Error("config.toml should not contain path to a missing key file")
	}
	if !strings.Contains(content, "# ssh_key") {
		t.Error("ssh_key should remain commented when the provided key path does not exist")
	}
}

func TestCmdInit_InteractiveGenerate_NoGitHub(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".ssh"), 0700)

	// Stub ssh-keygen to write a fake key pair.
	generatedKeyFile := ""
	origKeygen := sshKeygenFunc
	sshKeygenFunc = func(keyFile, comment string) error {
		generatedKeyFile = keyFile
		os.WriteFile(keyFile, []byte("fake private key"), 0600)
		os.WriteFile(keyFile+".pub", []byte("ssh-ed25519 AAAA fake-pub-key cloche-bot@testdir"), 0644)
		return nil
	}
	defer func() { sshKeygenFunc = origKeygen }()

	// Stub git origin to return a non-GitHub URL.
	origGitOrigin := gitOriginURLFunc
	gitOriginURLFunc = func() (string, error) {
		return "", fmt.Errorf("no remote")
	}
	defer func() { gitOriginURLFunc = origGitOrigin }()

	// Inject fake stdin: answer "y", then "generate".
	stdinOverride = strings.NewReader("y\ngenerate\n")
	defer func() { stdinOverride = nil }()

	cmdInit([]string{"--no-llm"})

	if generatedKeyFile == "" {
		t.Fatal("ssh-keygen should have been called")
	}

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, `ssh_key = "`+generatedKeyFile+`"`) {
		t.Errorf("config.toml should contain generated key path %q, got:\n%s", generatedKeyFile, content)
	}
}

func TestCmdInit_InteractiveGenerate_WithGitHub(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".ssh"), 0700)

	origKeygen := sshKeygenFunc
	sshKeygenFunc = func(keyFile, comment string) error {
		os.WriteFile(keyFile, []byte("fake private key"), 0600)
		os.WriteFile(keyFile+".pub", []byte("ssh-ed25519 AAAA fake cloche-bot@testdir"), 0644)
		return nil
	}
	defer func() { sshKeygenFunc = origKeygen }()

	// Stub git origin to return a GitHub HTTPS URL.
	origGitOrigin := gitOriginURLFunc
	gitOriginURLFunc = func() (string, error) {
		return "https://github.com/acme/myrepo.git", nil
	}
	defer func() { gitOriginURLFunc = origGitOrigin }()

	stdinOverride = strings.NewReader("y\ngenerate\n")
	defer func() { stdinOverride = nil }()

	// Capture stderr to verify the deploy-key URL is printed.
	origStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	cmdInit([]string{"--no-llm"})

	w.Close()
	os.Stderr = origStderr
	var buf strings.Builder
	io.Copy(&buf, r)
	stderrOutput := buf.String()

	if !strings.Contains(stderrOutput, "https://github.com/acme/myrepo/settings/keys") {
		t.Errorf("should print deploy-key URL for GitHub repo, stderr:\n%s", stderrOutput)
	}
	// Should NOT print the user key URL when deploy-key URL is available.
	if strings.Contains(stderrOutput, "github.com/settings/ssh/new") {
		t.Errorf("should not print user-key URL when deploy-key URL is available, stderr:\n%s", stderrOutput)
	}
}

func TestCmdInit_InteractiveGenerate_GitHubSSHURL(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".ssh"), 0700)

	origKeygen := sshKeygenFunc
	sshKeygenFunc = func(keyFile, comment string) error {
		os.WriteFile(keyFile, []byte("fake private key"), 0600)
		os.WriteFile(keyFile+".pub", []byte("ssh-ed25519 AAAA fake cloche-bot@testdir"), 0644)
		return nil
	}
	defer func() { sshKeygenFunc = origKeygen }()

	// Stub git origin to return a GitHub SSH URL.
	origGitOrigin := gitOriginURLFunc
	gitOriginURLFunc = func() (string, error) {
		return "git@github.com:acme/myrepo.git", nil
	}
	defer func() { gitOriginURLFunc = origGitOrigin }()

	stdinOverride = strings.NewReader("y\ngenerate\n")
	defer func() { stdinOverride = nil }()

	origStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	cmdInit([]string{"--no-llm"})

	w.Close()
	os.Stderr = origStderr
	var buf strings.Builder
	io.Copy(&buf, r)
	stderrOutput := buf.String()

	if !strings.Contains(stderrOutput, "https://github.com/acme/myrepo/settings/keys") {
		t.Errorf("should print deploy-key URL for GitHub SSH remote, stderr:\n%s", stderrOutput)
	}
}

func TestCmdInit_InteractiveExisting(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Create a fake existing key file.
	keyPath := filepath.Join(dir, "existing_key")
	os.WriteFile(keyPath, []byte("fake key"), 0600)

	stdinOverride = strings.NewReader("y\nexisting\n" + keyPath + "\n")
	defer func() { stdinOverride = nil }()

	cmdInit([]string{"--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, `ssh_key = "`+keyPath+`"`) {
		t.Errorf("config.toml should contain existing key path %q, got:\n%s", keyPath, content)
	}
}

func TestCmdInit_InteractiveSkip(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Answer "y" then "skip" — no key should be configured.
	stdinOverride = strings.NewReader("y\nskip\n")
	defer func() { stdinOverride = nil }()

	cmdInit([]string{"--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, "# ssh_key") {
		t.Error("ssh_key should remain commented when user skips")
	}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "ssh_key =") {
			t.Errorf("unexpected uncommented ssh_key line: %q", line)
		}
	}
}

func TestCmdInit_InteractiveDeclineAtFirstPrompt(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	// Answer "n" at the first prompt — no key should be configured.
	stdinOverride = strings.NewReader("n\n")
	defer func() { stdinOverride = nil }()

	cmdInit([]string{"--no-llm"})

	data, _ := os.ReadFile(filepath.Join(".cloche", "config.toml"))
	content := string(data)
	if !strings.Contains(content, "# ssh_key") {
		t.Error("ssh_key should remain commented when user declines")
	}
}

func TestParseGitHubOwnerRepo(t *testing.T) {
	cases := []struct {
		url       string
		wantOwner string
		wantRepo  string
	}{
		{"https://github.com/acme/myrepo.git", "acme", "myrepo"},
		{"https://github.com/acme/myrepo", "acme", "myrepo"},
		{"git@github.com:acme/myrepo.git", "acme", "myrepo"},
		{"git@github.com:acme/myrepo", "acme", "myrepo"},
		{"https://gitlab.com/acme/myrepo.git", "", ""},
		{"not-a-url", "", ""},
		{"https://github.com/acme", "", ""},
	}
	for _, c := range cases {
		owner, repo := parseGitHubOwnerRepo(c.url)
		if owner != c.wantOwner || repo != c.wantRepo {
			t.Errorf("parseGitHubOwnerRepo(%q) = (%q, %q), want (%q, %q)",
				c.url, owner, repo, c.wantOwner, c.wantRepo)
		}
	}
}

func TestSanitizeProjectBasename(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"myproject", "myproject"},
		{"my-project", "my_project"},
		{"my.project", "my_project"},
		{"my project", "my_project"},
		{"MyProject123", "MyProject123"},
		{"foo/bar", "foo_bar"},
	}
	for _, c := range cases {
		got := sanitizeProjectBasename(c.input)
		if got != c.want {
			t.Errorf("sanitizeProjectBasename(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

func TestCmdInit_RegistersProjectAfterScaffolding(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	var calls []string
	scaffolded := false
	orig := registerProjectFunc
	registerProjectFunc = func(d string) error {
		calls = append(calls, d)
		_, err := os.Stat(filepath.Join(d, ".cloche", "config.toml"))
		scaffolded = err == nil
		return nil
	}
	defer func() { registerProjectFunc = orig }()

	cmdInit([]string{"--new", "--no-llm", "--non-interactive"})

	cwd, _ := os.Getwd()
	if len(calls) != 1 || calls[0] != cwd {
		t.Fatalf("registrar calls = %v, want one call with %q", calls, cwd)
	}
	if !scaffolded {
		t.Error("registrar ran before .cloche/ was scaffolded")
	}
}

func TestCmdInit_DaemonDown_StillSucceedsAndSaysHow(t *testing.T) {
	dir := t.TempDir()
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	orig := registerProjectFunc
	registerProjectFunc = func(string) error { return fmt.Errorf("connection refused") }
	defer func() { registerProjectFunc = orig }()

	out := captureStderr(t, func() { cmdInit([]string{"--new", "--no-llm", "--non-interactive"}) })

	if _, err := os.Stat(filepath.Join(".cloche", "develop.cloche")); err != nil {
		t.Errorf("init should still scaffold files: %v", err)
	}
	for _, want := range []string{"not registered", "next 'cloche init'"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "first 'cloche' command") {
		t.Errorf("output must not claim other commands register the project:\n%s", out)
	}
}
