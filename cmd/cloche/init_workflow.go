package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// defaultInitAgentTimeout is the hard limit for one workflow-building agent
// session.
const defaultInitAgentTimeout = 10 * time.Minute

// initAgentTimeoutEnv overrides the session limit. It exists so tests can
// exercise the timeout without waiting ten minutes.
const initAgentTimeoutEnv = "CLOCHE_INIT_AGENT_TIMEOUT"

func initAgentTimeout() time.Duration {
	if v := os.Getenv(initAgentTimeoutEnv); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return defaultInitAgentTimeout
}

// errAgentTimeout is returned by runAgentSession when the time limit stopped it.
var errAgentTimeout = errors.New("agent session timed out")

// projectAgentPaths are the project-relative places the workflow-building
// agent is told to look for existing agent prompts, skills and commands.
var projectAgentPaths = []string{
	"AGENTS.md", "CLAUDE.md",
	".claude/skills/", ".claude/commands/", ".claude/agents/",
	".codex/prompts/", ".agents/skills/",
	".cursor/rules/", ".cursorrules",
}

// homeAgentPaths are only given to the agent with explicit permission.
var homeAgentPaths = []string{
	"~/.claude/skills", "~/.claude/commands", "~/.claude/plugins",
}

// knownInitAgents are the agents init looks for on PATH, with the arguments
// that make each run a full non-interactive session reading the prompt from stdin.
var knownInitAgents = []struct {
	name string
	args []string
}{
	{"claude", []string{"-p", "--dangerously-skip-permissions"}},
	{"codex", []string{"exec", "--full-auto"}},
	{"opencode", []string{"run", "--dangerously-skip-permissions"}},
}

// agentsOnPath returns the known agents found on PATH, in a stable order.
func agentsOnPath() []string {
	var found []string
	for _, a := range knownInitAgents {
		if _, err := exec.LookPath(a.name); err == nil {
			found = append(found, a.name)
		}
	}
	return found
}

// agentInvocation splits an agent command line and adds the session arguments
// for a bare known agent name.
func agentInvocation(cmdline string) (string, []string) {
	parts := strings.Fields(cmdline)
	if len(parts) == 0 {
		return "", nil
	}
	args := append([]string(nil), parts[1:]...)
	if len(parts) == 1 {
		for _, a := range knownInitAgents {
			if a.name == filepath.Base(parts[0]) {
				args = append(args, a.args...)
			}
		}
	}
	return parts[0], args
}

// findAgentMaterial returns the project-relative agent prompt/skill/command
// locations that exist under root. The home directory is never consulted.
func findAgentMaterial(root string) []string {
	var found []string
	skipDir := map[string]bool{".git": true, "node_modules": true, ".cloche": true, ".gitworktrees": true, "vendor": true}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if skipDir[d.Name()] && rel != "." {
				return filepath.SkipDir
			}
			if strings.Count(rel, string(filepath.Separator)) >= 4 {
				return filepath.SkipDir
			}
			return nil
		}
		if n := d.Name(); n == "AGENTS.md" || n == "CLAUDE.md" {
			found = append(found, rel)
		}
		return nil
	})
	for _, dir := range []string{".claude/skills", ".claude/commands", ".claude/agents", ".codex/prompts", ".agents/skills", ".cursor/rules"} {
		if entries, err := os.ReadDir(filepath.Join(root, dir)); err == nil && len(entries) > 0 {
			found = append(found, dir+"/")
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".cursorrules")); err == nil {
		found = append(found, ".cursorrules")
	}
	sort.Strings(found)
	return found
}

var stdinReader struct {
	src io.Reader
	r   *bufio.Reader
}

// sharedStdin returns one buffered reader per stdin source so that successive
// prompts never lose input a previous prompt buffered.
func sharedStdin() *bufio.Reader {
	src := getStdin()
	if stdinReader.r == nil || stdinReader.src != src {
		stdinReader.src, stdinReader.r = src, bufio.NewReader(src)
	}
	return stdinReader.r
}

func askLine(prompt string) string {
	fmt.Fprint(os.Stderr, prompt)
	line, _ := sharedStdin().ReadString('\n')
	return strings.TrimSpace(line)
}

// chooseAgent prompts for one of the agents found on PATH.
// Returns "" when there is nothing to choose or the answer is not valid.
func chooseAgent(found []string) string {
	if len(found) == 0 {
		fmt.Fprintf(os.Stderr, "No known agent (%s) found on PATH.\n", knownAgentNames())
		return ""
	}
	fmt.Fprintf(os.Stderr, "\nAgents found on PATH:\n")
	for i, a := range found {
		fmt.Fprintf(os.Stderr, "  %d) %s\n", i+1, a)
	}
	ans := askLine(fmt.Sprintf("Which agent should build the workflow? [1-%d, default 1] ", len(found)))
	if ans == "" {
		return found[0]
	}
	if n, err := strconv.Atoi(ans); err == nil && n >= 1 && n <= len(found) {
		return found[n-1]
	}
	for _, a := range found {
		if a == ans {
			return a
		}
	}
	fmt.Fprintf(os.Stderr, "warning: %q is not one of the listed agents.\n", ans)
	return ""
}

func knownAgentNames() string {
	var n []string
	for _, a := range knownInitAgents {
		n = append(n, a.name)
	}
	return strings.Join(n, ", ")
}

func yesNo(prompt string, def bool) bool {
	ans := strings.ToLower(askLine(prompt))
	if ans == "" {
		return def
	}
	return ans == "y" || ans == "yes"
}

// workflowBuildPlan is everything needed to run one workflow-building session.
type workflowBuildPlan struct {
	agent       string // agent command line
	workflow    string
	includeHome bool
	interactive bool
	// protect lists files (relative, under .cloche/) that existed before init and
	// must be left as they were.
	protect clocheSnapshot
}

const buildWorkflowIntro = `You are setting up the first Cloche workflow for this project, built from the
agent prompts, skills and commands the project's users already have.
Cloche runs coding agents in containers through workflows (see .cloche/docs/init/
and docs/workflows.md if present). Do the work yourself: discover, copy, edit.`

// buildWorkflowPrompt renders the built-in "workflow building" prompt.
func buildWorkflowPrompt(p workflowBuildPlan, scaffoldFiles []string, protected []string) string {
	var sb strings.Builder
	sb.WriteString(buildWorkflowIntro + "\n\n")
	sb.WriteString("## Where to look for existing agent material\n\n")
	for _, path := range projectAgentPaths {
		sb.WriteString("- " + path + "\n")
	}
	sb.WriteString("\n`AGENTS.md` and `CLAUDE.md` may also appear in nested directories.\n")
	if p.includeHome {
		sb.WriteString("\nThe user also granted access to these personal locations:\n\n")
		for _, path := range homeAgentPaths {
			sb.WriteString("- " + path + "\n")
		}
	}
	sb.WriteString("\n## What to copy\n\nCopy only the prompts, skills and commands the workflow actually uses into\n`.cloche/prompts/`, in a subdirectory named for where each came from:\n\n")
	sb.WriteString("- `.cloche/prompts/claude_commands/<name>.md` from `.claude/commands/`\n")
	sb.WriteString("- `.cloche/prompts/claude_skills/<skill name>/` (whole skill directory) from `.claude/skills/`\n")
	sb.WriteString("- `.cloche/prompts/claude_agents/` from `.claude/agents/`\n")
	sb.WriteString("- `.cloche/prompts/codex_prompts/` from `.codex/prompts/`\n")
	sb.WriteString("- `.cloche/prompts/agents_skills/<skill name>/` from `.agents/skills/`\n")
	sb.WriteString("- `.cloche/prompts/cursor_rules/` from `.cursor/rules/` and `.cursorrules`\n")
	if p.includeHome {
		sb.WriteString("- the same names apply to material copied from the personal locations above\n")
	}
	sb.WriteString("\nAdapt the copies so they work as Cloche step prompts: replace tool-specific\nplaceholders such as `$ARGUMENTS` (task text reaches a step via\n`cat /workspace/$(clo get task_prompt_path)`, previous step output via\n`{{ $prev_output }}`), and end each prompt with the result marker instructions:\n`CLOCHE_RESULT:{{ $result_nonce }}:success` / `CLOCHE_RESULT:{{ $result_nonce }}:fail`.\nThe goal is a Cloche workflow based on the user's existing tools, not one tied to them.\n")
	sb.WriteString("\n## What to build\n\nThe standard scaffold has just been written:\n\n")
	for _, f := range scaffoldFiles {
		sb.WriteString("- " + f + "\n")
	}
	fmt.Fprintf(&sb, "\nStart from `.cloche/%s.cloche`: a dev -> test -> [fix -> test, review] -> done loop.\nPoint its steps at the copied prompts. Extend the structure when you find prompts\nfor other task types or further stages (compilation, linters, ...). Configure\nsetup or cleanup steps if the project needs them.\n", p.workflow)
	sb.WriteString("\nKeep `.cloche/host.cloche`, `.cloche/scripts/` and `.cloche/modules/merge` as they are so the\nresult still runs under `cloche loop`.\n")
	if len(protected) > 0 {
		sb.WriteString("\nThese files existed before init; do NOT modify them:\n\n")
		for _, f := range protected {
			sb.WriteString("- " + f + "\n")
		}
	}
	sb.WriteString("\n## Rules\n\n- Only write inside `.cloche/`. Do not run git commit; the user reviews the result.\n- Run `cloche validate` when done and fix any errors it reports.\n")
	fmt.Fprintf(&sb, "- You have %s; the session is stopped after that.\n", initAgentTimeout())
	sb.WriteString("- Finish by summarising what you copied and built.\n")
	return sb.String()
}

// clocheSnapshot captures the contents of files under .cloche/ (runtime state excluded).
type clocheSnapshot map[string]snapFile

type snapFile struct {
	data []byte
	mode os.FileMode
}

func takeClocheSnapshot(clocheDir string) clocheSnapshot {
	snap := clocheSnapshot{}
	filepath.WalkDir(clocheDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(clocheDir, p)
		if d.IsDir() {
			switch rel {
			case "runs", "logs", "output":
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if data, err := os.ReadFile(p); err == nil {
			info, _ := d.Info()
			mode := os.FileMode(0644)
			if info != nil {
				mode = info.Mode().Perm()
			}
			snap[rel] = snapFile{data, mode}
		}
		return nil
	})
	return snap
}

// restoreTo makes .cloche/ match snap again: files the agent added are removed,
// changed or deleted files are put back.
func (snap clocheSnapshot) restoreTo(clocheDir string) {
	cur := takeClocheSnapshot(clocheDir)
	for rel := range cur {
		if _, ok := snap[rel]; !ok {
			if err := os.Remove(filepath.Join(clocheDir, rel)); err != nil {
				fmt.Fprintf(os.Stderr, "warning: could not remove .cloche/%s: %v\n", rel, err)
			}
		}
	}
	for rel, f := range snap {
		if c, ok := cur[rel]; ok && bytes.Equal(c.data, f.data) {
			continue
		}
		writeSnapFile(filepath.Join(clocheDir, rel), rel, f)
	}
	pruneEmptyDirs(clocheDir)
}

// writeSnapFile writes a snapshotted file back, warning when that fails.
func writeSnapFile(p, rel string, f snapFile) {
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not restore .cloche/%s: %v\n", rel, err)
		return
	}
	if err := os.WriteFile(p, f.data, f.mode); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not restore .cloche/%s: %v\n", rel, err)
	}
}

func pruneEmptyDirs(root string) {
	var dirs []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Remove(dirs[i]) // fails (harmlessly) when not empty
	}
}

// restoreProtected puts back the listed files only (successful runs).
func restoreProtected(clocheDir string, protect clocheSnapshot) {
	for rel, f := range protect {
		p := filepath.Join(clocheDir, rel)
		if cur, err := os.ReadFile(p); err == nil && bytes.Equal(cur, f.data) {
			continue
		}
		writeSnapFile(p, rel, f)
		fmt.Fprintf(os.Stderr, "  restore .cloche/%s (existing file left unchanged)\n", rel)
	}
}

func progressBar(elapsed, limit time.Duration) string {
	const width = 30
	frac := float64(elapsed) / float64(limit)
	if frac > 1 {
		frac = 1
	}
	filled := int(frac * width)
	bar := strings.Repeat("=", filled)
	if filled < width {
		bar += ">" + strings.Repeat(" ", width-filled-1)
	}
	mmss := func(d time.Duration) string {
		d = d.Round(time.Second)
		return fmt.Sprintf("%02d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("\r[%s] %s / %s building workflow", bar, mmss(elapsed), mmss(limit))
}

// runAgentSession runs the agent with the prompt on stdin in dir. It returns
// errAgentTimeout when the limit stopped the session.
func runAgentSession(agent, prompt, dir string, limit time.Duration, progress bool) error {
	name, args := agentInvocation(agent)
	if name == "" {
		return errors.New("empty agent command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CLAUDECODE=") {
			cmd.Env = append(cmd.Env, e)
		}
	}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if !progress {
			return
		}
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		fmt.Fprint(os.Stderr, progressBar(0, limit))
		for {
			select {
			case <-done:
				fmt.Fprint(os.Stderr, progressBar(time.Since(start), limit)+"\n")
				return
			case <-t.C:
				fmt.Fprint(os.Stderr, progressBar(time.Since(start), limit))
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	<-finished
	if ctx.Err() == context.DeadlineExceeded {
		return errAgentTimeout
	}
	if err != nil {
		tail := strings.TrimSpace(out.String())
		if len(tail) > 500 {
			tail = tail[len(tail)-500:]
		}
		return fmt.Errorf("%v\n%s", err, tail)
	}
	return nil
}

// buildWorkflowWithAgent runs the session and checks its result. It returns
// true when the agent's workflow was kept. On any failure the project is put
// back to the standard scaffold with a warning.
func buildWorkflowWithAgent(p workflowBuildPlan) bool {
	clocheDir := ".cloche"
	cwd, _ := os.Getwd()
	before := takeClocheSnapshot(clocheDir)
	var scaffold, protected []string
	for rel := range before {
		if strings.HasPrefix(rel, "docs/") || strings.HasPrefix(rel, "modules/") {
			continue
		}
		scaffold = append(scaffold, ".cloche/"+rel)
	}
	sort.Strings(scaffold)
	for rel := range p.protect {
		protected = append(protected, ".cloche/"+rel)
	}
	sort.Strings(protected)

	baseline := validateProject(cwd, "")
	outsideBefore := takeOutsideSnapshot(cwd)
	prompt := buildWorkflowPrompt(p, scaffold, protected)
	fmt.Fprintf(os.Stderr, "\nBuilding the workflow with %s (time limit %s)...\n", p.agent, initAgentTimeout())

	err := runAgentSession(p.agent, prompt, cwd, initAgentTimeout(), p.interactive)
	if err != nil {
		if errors.Is(err, errAgentTimeout) {
			fmt.Fprintf(os.Stderr, "warning: the agent timed out after %s; keeping the standard scaffold.\n", initAgentTimeout())
		} else {
			fmt.Fprintf(os.Stderr, "warning: the agent failed: %v; keeping the standard scaffold.\n", err)
		}
		before.restoreTo(clocheDir)
		reportOutsideChanges(cwd, outsideBefore, true)
		return false
	}

	if len(p.protect) > 0 {
		restoreProtected(clocheDir, p.protect)
	}
	known := map[string]bool{}
	for _, e := range baseline {
		known[e] = true
	}
	var bad []string
	for _, e := range validateProject(cwd, "") {
		if !known[e] {
			bad = append(bad, e)
		}
	}
	if len(bad) > 0 {
		fmt.Fprintf(os.Stderr, "warning: the generated workflow is invalid; discarding it and keeping the standard scaffold:\n")
		for _, e := range bad {
			fmt.Fprintf(os.Stderr, "  %s\n", e)
		}
		before.restoreTo(clocheDir)
		reportOutsideChanges(cwd, outsideBefore, true)
		return false
	}
	reportOutsideChanges(cwd, outsideBefore, false)
	fmt.Fprintf(os.Stderr, "  workflow built from existing agent material\n")
	return true
}

const reviewAndCommitNote = "\nThe generated files are NOT committed. Review them with 'git status' and 'git diff',\nthen commit them: containers only see committed files.\n"

const initWorkflowHint = "cloche init-workflow"

func printGenerateHint(material []string) {
	fmt.Fprintf(os.Stderr, "\nFound existing agent prompts, skills or commands (%s).\n", strings.Join(material, ", "))
	fmt.Fprintf(os.Stderr, "To have an agent build the initial workflow from them, run: %s\n", initWorkflowHint)
}

// cmdInitWorkflow implements 'cloche init-workflow'.
func cmdInitWorkflow(args []string) {
	workflow := "develop"
	agent := ""
	includeHome := false
	nonInteractive := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--agent":
			if i+1 < len(args) {
				i++
				agent = args[i]
			}
		case "--workflow":
			if i+1 < len(args) {
				i++
				workflow = args[i]
			}
		case "--include-home-directory":
			includeHome = true
		case "--non-interactive":
			nonInteractive = true
		default:
			fmt.Fprintf(os.Stderr, "error: unknown flag %q\nRun 'cloche init-workflow --help' for usage.\n", args[i])
			os.Exit(1)
		}
	}
	if info, err := os.Stat(".cloche"); err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "error: no .cloche/ directory here; run 'cloche init --new' first.\n")
		os.Exit(1)
	}
	interactive := !nonInteractive && (stdinOverride != nil || isTerminal(os.Stdin))
	if agent == "" {
		if interactive {
			agent = chooseAgent(agentsOnPath())
		} else if c, ok := resolveLLMCommand(""); ok {
			agent = c
		}
	}
	if agent == "" {
		fmt.Fprintf(os.Stderr, "error: no agent to use; pass --agent <command>.\n")
		os.Exit(1)
	}
	if interactive && !includeHome {
		includeHome = askHomePermission()
	}
	// Files already in .cloche/ are the user's: the agent may add files but
	// never change or remove these.
	protect := takeClocheSnapshot(".cloche")
	if !buildWorkflowWithAgent(workflowBuildPlan{agent: agent, workflow: workflow, includeHome: includeHome, interactive: interactive, protect: protect}) {
		os.Exit(1)
	}
	fmt.Fprint(os.Stderr, reviewAndCommitNote)
}

func askHomePermission() bool {
	return yesNo("\nAlso look in your home directory ("+strings.Join(homeAgentPaths, ", ")+")? [y/N] ", false)
}
