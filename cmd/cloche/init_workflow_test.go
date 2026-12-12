package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestInitAgentTimeout_DefaultIsTenMinutes(t *testing.T) {
	t.Setenv(initAgentTimeoutEnv, "")
	if got := initAgentTimeout(); got != 10*time.Minute {
		t.Fatalf("default session limit = %v, want 10m", got)
	}
}

func TestFindAgentMaterial(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0755)
		os.WriteFile(p, []byte("x"), 0644)
	}
	if got := findAgentMaterial(dir); len(got) != 0 {
		t.Fatalf("empty project: got %v", got)
	}
	os.MkdirAll(filepath.Join(dir, ".claude", "skills"), 0755) // empty dir is not material
	write("pkg/sub/CLAUDE.md")
	write(".cursorrules")
	write(".cloche/AGENTS.md") // init's own files are not material
	write("node_modules/x/AGENTS.md")
	write(".github/copilot-instructions.md") // Copilot is out of scope
	got := findAgentMaterial(dir)
	want := []string{".cursorrules", "pkg/sub/CLAUDE.md"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAgentInvocation(t *testing.T) {
	name, args := agentInvocation("claude")
	if name != "claude" || !reflect.DeepEqual(args, []string{"-p", "--dangerously-skip-permissions"}) {
		t.Errorf("bare known agent: %q %v", name, args)
	}
	name, args = agentInvocation("/opt/my-agent --flag")
	if name != "/opt/my-agent" || !reflect.DeepEqual(args, []string{"--flag"}) {
		t.Errorf("custom command must run as given: %q %v", name, args)
	}
}

func TestSnapshotRestore_RemovesAddedAndRevertsChanged(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".cloche")
	os.MkdirAll(filepath.Join(dir, "prompts"), 0755)
	os.WriteFile(filepath.Join(dir, "prompts", "a.md"), []byte("orig"), 0644)
	snap := takeClocheSnapshot(dir)

	os.WriteFile(filepath.Join(dir, "prompts", "a.md"), []byte("changed"), 0644)
	os.MkdirAll(filepath.Join(dir, "prompts", "new_dir"), 0755)
	os.WriteFile(filepath.Join(dir, "prompts", "new_dir", "b.md"), []byte("b"), 0644)
	snap.restoreTo(dir)

	if b, _ := os.ReadFile(filepath.Join(dir, "prompts", "a.md")); string(b) != "orig" {
		t.Errorf("a.md = %q, want orig", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "prompts", "new_dir")); err == nil {
		t.Error("directory added by the agent was kept")
	}
}

func TestBuildWorkflowPrompt_HomePathsOnlyWithPermission(t *testing.T) {
	without := buildWorkflowPrompt(workflowBuildPlan{workflow: "develop"}, nil, nil)
	if strings.Contains(without, "~/") {
		t.Error("prompt mentions home paths without permission")
	}
	with := buildWorkflowPrompt(workflowBuildPlan{workflow: "develop", includeHome: true}, nil, nil)
	if !strings.Contains(with, "~/.claude/skills") || !strings.Contains(with, "~/.claude/commands") {
		t.Error("prompt omits home paths despite permission")
	}
	if strings.Contains(strings.ToLower(without+with), "copilot") {
		t.Error("prompt mentions Copilot")
	}
}
