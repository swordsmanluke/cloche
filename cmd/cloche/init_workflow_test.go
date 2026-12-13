package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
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
	if strings.Contains(without+with, ".github/") {
		t.Error("prompt mentions .github/ paths")
	}
	for _, path := range []string{"AGENTS.md", "CLAUDE.md", ".claude/skills/", ".claude/commands/", ".claude/agents/", ".codex/prompts/", ".agents/skills/", ".cursor/rules/", ".cursorrules"} {
		if !strings.Contains(without, path) {
			t.Errorf("prompt does not list %q", path)
		}
	}
}

func TestProgressBar_ShowsElapsedAndTheSessionLimit(t *testing.T) {
	got := progressBar(0, 10*time.Minute)
	if !strings.HasPrefix(got, "\r[") || !strings.HasSuffix(got, "] 00:00 / 10:00 building workflow") {
		t.Errorf("first frame = %q", got)
	}
	if got := progressBar(5*time.Minute, 10*time.Minute); !strings.Contains(got, "05:00 / 10:00") {
		t.Errorf("halfway frame = %q", got)
	}
}

// agentProject makes a git project in a temp dir holding files, with HOME
// isolated and PATH limited to a few tools plus the stub agents (name -> shell
// body; each also records its invocations to <dir>/<name>.calls and its prompt
// to <dir>/<name>.prompt in stubs). It chdirs into the project.
type agentProject struct {
	dir, stubs string
}

func newAgentProject(t *testing.T, files map[string]string, agents map[string]string) *agentProject {
	t.Helper()
	root := t.TempDir()
	p := &agentProject{dir: filepath.Join(root, "proj"), stubs: filepath.Join(root, "stubs")}
	bin := filepath.Join(root, "bin")
	for _, d := range []string{p.dir, p.stubs, bin, filepath.Join(root, "home")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"git", "sh", "bash", "env", "sleep", "cp", "mkdir", "cat", "rm", "grep", "printf", "echo", "true", "dirname", "ssh-keygen"} {
		if path, err := exec.LookPath(tool); err == nil {
			os.Symlink(path, filepath.Join(bin, tool))
		}
	}
	for name, body := range agents {
		script := fmt.Sprintf("#!/bin/sh\necho \"$0 $*\" >> %s/%s.calls\ncat > %s/%s.prompt\n%s\n", p.stubs, name, p.stubs, name, body)
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv(initAgentTimeoutEnv, "")
	files["README.md"] = "# project\n"
	for rel, content := range files {
		full := filepath.Join(p.dir, rel)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "initial"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = p.dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	orig, _ := os.Getwd()
	if err := os.Chdir(p.dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(orig); stdinOverride = nil })
	return p
}

// answers feeds the interactive prompts of cmdInit, as typed in a terminal.
func answers(lines ...string) { stdinOverride = strings.NewReader(strings.Join(lines, "\n") + "\n") }

func (p *agentProject) calls(name string) string {
	b, _ := os.ReadFile(filepath.Join(p.stubs, name+".calls"))
	return string(b)
}

func (p *agentProject) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(p.dir, rel))
	return err == nil
}

func (p *agentProject) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p.dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func requireContains(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("output does not contain %q:\n%s", w, out)
		}
	}
}

func TestCmdInit_New_OffersAgentWorkflowAndListsOnlyAgentsOnPath(t *testing.T) {
	p := newAgentProject(t, map[string]string{".claude/commands/review.md": "x\n", "AGENTS.md": "x\n"},
		map[string]string{"claude": "true", "codex": "true"})
	// Accept the offer, take agent 1, decline home access and the push key.
	answers("y", "1", "n", "n")
	out := captureStderr(t, func() { cmdInit([]string{"--new", "--no-llm"}) })

	requireContains(t, out, "Found existing agent prompts, skills or commands",
		"Build the initial workflow from them with an agent? [Y/n]",
		"Which agent should build the workflow?", "1) claude", "2) codex")
	if strings.Contains(out, "opencode") {
		t.Errorf("agent that is not on PATH was listed:\n%s", out)
	}
	if !strings.Contains(p.calls("claude"), "-p") {
		t.Errorf("the chosen agent was not run: %q", p.calls("claude"))
	}
	prompt, _ := os.ReadFile(filepath.Join(p.stubs, "claude.prompt"))
	requireContains(t, string(prompt), "AGENTS.md", ".claude/commands/")
	requireContains(t, out, "/ 10:00 building workflow")
}

func TestCmdInit_New_NonInteractiveSkipsTheAgentAndNamesTheCommand(t *testing.T) {
	p := newAgentProject(t, map[string]string{".claude/commands/review.md": "x\n"}, map[string]string{"claude": "true"})
	out := captureStderr(t, func() { cmdInit([]string{"--new", "--non-interactive", "--no-llm"}) })

	if c := p.calls("claude"); c != "" {
		t.Errorf("agent was invoked: %s", c)
	}
	requireContains(t, out, "cloche init-workflow")
	if strings.Contains(out, "Which agent") || strings.Contains(out, "Build the initial workflow") {
		t.Errorf("init asked about the agent:\n%s", out)
	}
	for _, rel := range []string{".cloche/develop.cloche", ".cloche/host.cloche", ".cloche/prompts/implement.md", ".cloche/Dockerfile"} {
		if !p.exists(rel) {
			t.Errorf("%s missing from the standard scaffold", rel)
		}
	}
}

func TestCmdInit_Plain_OnlyHintsWhenItFindsAgentMaterial(t *testing.T) {
	p := newAgentProject(t, map[string]string{".claude/commands/review.md": "x\n"}, map[string]string{"claude": "true"})
	answers("n") // the push-key question
	out := captureStderr(t, func() { cmdInit(nil) })

	if c := p.calls("claude"); c != "" {
		t.Errorf("agent was invoked: %s", c)
	}
	requireContains(t, out, "cloche init-workflow")
	for _, rel := range []string{".cloche/develop.cloche", ".cloche/host.cloche", ".cloche/prompts/implement.md"} {
		if p.exists(rel) {
			t.Errorf("plain init generated %s", rel)
		}
	}
}

func TestCmdInit_New_InvalidAgentWorkflowIsDiscardedForTheScaffold(t *testing.T) {
	p := newAgentProject(t, map[string]string{
		".claude/commands/review.md":   "x\n",
		".cloche/prompts/implement.md": "MY OWN IMPLEMENT PROMPT\n",
	}, map[string]string{"claude": `printf 'workflow develop {\n  step broken {\n' > .cloche/develop.cloche
mkdir -p .cloche/prompts/claude_commands && cp .claude/commands/review.md .cloche/prompts/claude_commands/
echo AGENT-CLOBBER >> .cloche/prompts/implement.md`})
	answers("y", "1", "n", "n")
	out := captureStderr(t, func() { cmdInit([]string{"--new", "--no-llm"}) })

	requireContains(t, out, "the generated workflow is invalid")
	wf := p.read(t, ".cloche/develop.cloche")
	if strings.Contains(wf, "broken") || !strings.Contains(wf, "step fix-tests") {
		t.Errorf("develop.cloche is not the standard scaffold:\n%s", wf)
	}
	if p.exists(".cloche/prompts/claude_commands/review.md") {
		t.Error("files from the discarded run were kept")
	}
	if got := p.read(t, ".cloche/prompts/implement.md"); got != "MY OWN IMPLEMENT PROMPT\n" {
		t.Errorf("user file changed: %q", got)
	}
}

func TestCmdInit_New_AgentIsStoppedAtTheLimitAndInitFallsBackToTheScaffold(t *testing.T) {
	p := newAgentProject(t, map[string]string{".claude/commands/review.md": "x\n", ".cloche/prompts/implement.md": "MINE\n"},
		map[string]string{"claude": "echo $$ > \"$(dirname \"$0\")/../stubs/never.pid\"\nprintf 'workflow develop {\\n' > .cloche/develop.cloche\nexec sleep 1000"})
	t.Setenv(initAgentTimeoutEnv, "1s")
	answers("y", "1", "n", "n")
	out := captureStderr(t, func() { cmdInit([]string{"--new", "--no-llm"}) })

	requireContains(t, out, "the agent timed out")
	b, err := os.ReadFile(filepath.Join(p.stubs, "never.pid"))
	if err != nil {
		t.Fatalf("stub agent never started: %v\n%s", err, out)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		if st, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); strings.Contains(string(st), ") Z") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		if st, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); !strings.Contains(string(st), ") Z") {
			t.Errorf("stub agent process %d is still running", pid)
		}
	}
	if wf := p.read(t, ".cloche/develop.cloche"); !strings.Contains(wf, "step fix-tests") {
		t.Errorf("partial agent output kept:\n%s", wf)
	}
	if got := p.read(t, ".cloche/prompts/implement.md"); got != "MINE\n" {
		t.Errorf("existing file overwritten: %q", got)
	}
}

func TestRunAgentSession_TimeoutReturnsErrAgentTimeout(t *testing.T) {
	newAgentProject(t, map[string]string{}, map[string]string{"sleeper": "exec sleep 1000"})
	err := runAgentSession("sleeper", "prompt", ".", 500*time.Millisecond, false)
	if !errors.Is(err, errAgentTimeout) {
		t.Fatalf("err = %v, want errAgentTimeout", err)
	}
}

func TestRestoreProtected_PutsBackExistingFilesAndKeepsNewOnes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".cloche")
	custom := map[string]string{
		"develop.cloche":       "custom workflow\n",
		"Dockerfile":           "custom dockerfile\n",
		"prompts/implement.md": "custom prompt\n",
	}
	for rel, content := range custom {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0755)
		os.WriteFile(filepath.Join(dir, rel), []byte(content), 0644)
	}
	protect := takeClocheSnapshot(dir)

	// The agent rewrites all three files and adds new ones.
	for rel := range custom {
		os.WriteFile(filepath.Join(dir, rel), []byte("rewritten by the agent\n"), 0644)
	}
	os.WriteFile(filepath.Join(dir, "extra.cloche"), []byte("new workflow\n"), 0644)
	os.MkdirAll(filepath.Join(dir, "prompts", "claude_commands"), 0755)
	os.WriteFile(filepath.Join(dir, "prompts", "claude_commands", "review.md"), []byte("new prompt\n"), 0644)

	out := captureStderr(t, func() { restoreProtected(dir, protect) })

	for rel, want := range custom {
		if got, _ := os.ReadFile(filepath.Join(dir, rel)); string(got) != want {
			t.Errorf("%s = %q, want the original %q", rel, got, want)
		}
		requireContains(t, out, ".cloche/"+rel+" (existing file left unchanged)")
	}
	for _, rel := range []string{"extra.cloche", "prompts/claude_commands/review.md"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Errorf("new file %s was not kept: %v", rel, err)
		}
	}
}

func TestReportOutsideChanges_WarnsOnSuccessAndRevertsOnFailure(t *testing.T) {
	for _, revert := range []bool{false, true} {
		t.Run(fmt.Sprintf("revert=%v", revert), func(t *testing.T) {
			dir := guardRepo(t)
			before := takeOutsideSnapshot(dir)
			os.WriteFile(filepath.Join(dir, "src/a.go"), []byte("agent edit\n"), 0644)
			os.MkdirAll(filepath.Join(dir, ".cloche"), 0755)
			os.WriteFile(filepath.Join(dir, ".cloche", "extra.cloche"), []byte("ok"), 0644)

			var changed []string
			out := captureStderr(t, func() { changed = reportOutsideChanges(dir, before, revert) })

			if !reflect.DeepEqual(changed, []string{"src/a.go"}) {
				t.Errorf("changed = %v, want only src/a.go", changed)
			}
			requireContains(t, out, "changed files outside .cloche/", "\n  src/a.go\n")
			got, _ := os.ReadFile(filepath.Join(dir, "src/a.go"))
			if revert != (string(got) == "a\n") {
				t.Errorf("revert=%v but src/a.go = %q", revert, got)
			}
			if _, err := os.Stat(filepath.Join(dir, ".cloche", "extra.cloche")); err != nil {
				t.Errorf("a file inside .cloche/ must be left alone: %v", err)
			}
		})
	}

	t.Run("an agent that stays inside .cloche/ draws no warning", func(t *testing.T) {
		dir := guardRepo(t)
		before := takeOutsideSnapshot(dir)
		os.MkdirAll(filepath.Join(dir, ".cloche"), 0755)
		os.WriteFile(filepath.Join(dir, ".cloche", "extra.cloche"), []byte("ok"), 0644)
		if out := captureStderr(t, func() { reportOutsideChanges(dir, before, false) }); out != "" {
			t.Errorf("unexpected output: %q", out)
		}
	})
}
