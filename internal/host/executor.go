package host

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/prompt"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/intent"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/promptrev"
	"github.com/swordsmanluke/cloche/internal/protocol"
	"github.com/swordsmanluke/cloche/internal/runcontext"
	"github.com/swordsmanluke/cloche/internal/stepinput"
)

// Executor implements engine.StepExecutor for host workflow steps (scripts and
// local agents). Workflow_name step dispatch is handled by the DaemonExecutor.
type Executor struct {
	// Silent holds step inputs in memory (see SilentInputs) instead of
	// writing them: a silent run leaves no rows unless it fails.
	Silent       bool
	silentMu     sync.Mutex
	silentInputs []*domain.StepInput

	ProjectDir        string
	MainDir           string // main branch worktree dir; scripts execute from here
	Store             ports.RunStore
	PollStore         ports.PollStore  // optional: persists poll step poll state
	PollCoord         *PollCoordinator // optional: loop-driven poll coordinator for poll steps
	OutputDir         string           // directory for step output files
	Wires             []domain.Wire    // workflow wiring (for previous-step output lookup)
	HostRunID         string           // ID of the parent host run (set on child runs)
	AgentCommands     []string         // workflow-level agent command fallback chain
	AgentArgs         []string         // workflow-level explicit agent args (overrides defaults)
	TaskID            string           // optional task ID assigned by the daemon loop
	AttemptID         string           // optional attempt ID for v2 tracking (propagated to child runs)
	WorkflowName      string           // workflow name for run context seeding
	Repos             []string         // the attempt's selected repos (domain.Attempt.Repos), used for intent domain scoping
	IntentTrackingOff bool             // workflow-level `intent_tracking = false`; opts every step in the workflow out of injection and collect-sources mining
	ExtraEnv          []string         // additional KEY=VALUE env vars for all steps
	ResumeStep        string           // step being resumed (for prompt conversation resume)

	seedOnce sync.Once // ensures SeedRunContext is called exactly once
}

// scriptDir returns the directory from which scripts should execute.
// Uses MainDir if set, otherwise falls back to ProjectDir.
func (e *Executor) scriptDir() string {
	if e.MainDir != "" {
		return e.MainDir
	}
	return e.ProjectDir
}

// gitIdentityEnv returns CLOCHE_GIT_AUTHOR_NAME / CLOCHE_GIT_AUTHOR_EMAIL /
// CLOCHE_GIT_SSH_COMMAND entries for scripts and agent steps to consume.
// Workflow scripts that push should invoke
//
//	GIT_SSH_COMMAND="$CLOCHE_GIT_SSH_COMMAND" git push …
//
// Empty slice when nothing is configured.
func (e *Executor) gitIdentityEnv() []string {
	cfg, err := config.LoadMerged(e.ProjectDir)
	if err != nil {
		log.Printf("host executor: loading git identity from config: %v", err)
		return nil
	}
	var out []string
	if cfg.Git.Name != "" {
		out = append(out, "CLOCHE_GIT_AUTHOR_NAME="+cfg.Git.Name)
	}
	if cfg.Git.Email != "" {
		out = append(out, "CLOCHE_GIT_AUTHOR_EMAIL="+cfg.Git.Email)
	}
	if cfg.Git.SSHKey != "" {
		out = append(out, "CLOCHE_GIT_SSH_COMMAND="+composeSSHCommand(cfg.Git.SSHKey))
	}
	return out
}

// composeSSHCommand builds a GIT_SSH_COMMAND value that uses the given key
// exclusively. "~" is expanded to the user's home directory.
func composeSSHCommand(keyPath string) string {
	if strings.HasPrefix(keyPath, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			keyPath = filepath.Join(home, keyPath[2:])
		}
	}
	return fmt.Sprintf("ssh -i %q -o IdentitiesOnly=yes", keyPath)
}

var _ engine.StepExecutor = (*Executor)(nil)

// Execute runs a single host workflow step.
func (e *Executor) Execute(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	// A step's "repository" pin (see domain.ValidateConfig's known step
	// config keys) is a signal that this host run touches that repo, even
	// when the workflow itself declares no repos (rule c of
	// domain.ResolveRunRepositories).
	if repoName := step.Config["repository"]; repoName != "" {
		e.recordTouchedRepository(ctx, repoName)
	}

	// Seed run-level context once on first use (logged but not fatal on error).
	if e.TaskID != "" && e.Store != nil {
		e.seedOnce.Do(func() {
			tempFileDir := filepath.Join(".cloche", "runs", e.HostRunID)
			if mkdirErr := os.MkdirAll(filepath.Join(e.ProjectDir, tempFileDir), 0755); mkdirErr != nil {
				log.Printf("host executor: creating temp_file_dir %q: %v", tempFileDir, mkdirErr)
			}
			pairs := [][2]string{
				{"task_id", e.TaskID},
				{"attempt_id", e.AttemptID},
				{"workflow", e.WorkflowName},
				{"run_id", e.HostRunID},
				{"temp_file_dir", tempFileDir},
			}
			for _, p := range pairs {
				if err := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, p[0], p[1]); err != nil {
					log.Printf("host executor: seeding run context key %q: %v", p[0], err)
				}
			}
		})
	}

	// Update workflow key on every step (handles workflow transitions).
	if e.TaskID != "" && e.Store != nil {
		if err := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, "workflow", e.WorkflowName); err != nil {
			log.Printf("host executor: updating workflow context key: %v", err)
		}
	}

	// Record the step trigger (prev_step / prev_step_exit) before dispatching.
	if e.TaskID != "" && e.Store != nil {
		trigger, _ := engine.GetStepTrigger(ctx)
		for _, kv := range [][2]string{
			{"prev_step", trigger.PrevStep},
			{"prev_step_exit", trigger.PrevResult},
		} {
			if err := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, kv[0], kv[1]); err != nil {
				log.Printf("host executor: setting %q context for step %q: %v", kv[0], step.Name, err)
			}
		}
	}

	// Skip check: if the step declares a skip command, run it before the real
	// step. Exit 0 → skip the step and route via the chosen wire (default
	// "success"). Non-zero, timeout, or any failure → run the step normally.
	if skipCmd, hasSkip := step.Config["skip"]; hasSkip && skipCmd != "" {
		if wire, skipped := e.runSkipScript(ctx, step, skipCmd); skipped {
			return domain.StepResult{Result: wire, Skipped: true}, nil
		}
	}

	var result domain.StepResult
	var err error
	switch step.Type {
	case domain.StepTypeScript:
		r, e2 := e.executeScript(ctx, step)
		result, err = domain.StepResult{Result: r}, e2
	case domain.StepTypeAgent:
		result, err = e.executeAgent(ctx, step)
	case domain.StepTypePoll:
		r, e2 := e.executePollStep(ctx, step)
		result, err = domain.StepResult{Result: r}, e2
	default:
		return domain.StepResult{}, fmt.Errorf("unsupported step type %q in host workflow", step.Type)
	}

	// Record the step result after execution.
	if e.TaskID != "" && e.Store != nil && err == nil && result.Result != "" {
		key := fmt.Sprintf("%s:%s:result", e.WorkflowName, step.Name)
		if setErr := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, key, result.Result); setErr != nil {
			log.Printf("host executor: setting step result context for %q: %v", step.Name, setErr)
		}
	}

	return result, err
}

// recordTouchedRepository appends repoName to the host run's persisted
// Repositories set (rule c of domain.ResolveRunRepositories), a no-op if
// it's already recorded or the run isn't persisted (e.g. list-tasks polling
// with SkipRunRecord).
func (e *Executor) recordTouchedRepository(ctx context.Context, repoName string) {
	if e.Store == nil || e.HostRunID == "" {
		return
	}
	run, err := e.Store.GetRun(ctx, e.HostRunID)
	if err != nil {
		return
	}
	resolved := domain.ResolveRunRepositories(run.Repository, "", append(run.Repositories, repoName), nil)
	if len(resolved) == len(run.Repositories) {
		return // already recorded
	}
	run.Repositories = resolved
	if err := e.Store.UpdateRun(ctx, run); err != nil {
		log.Printf("host executor: recording touched repository %q for run %s: %v", repoName, e.HostRunID, err)
	}
}

// executeScript runs a shell command on the host.
func (e *Executor) executeScript(ctx context.Context, step *domain.Step) (string, error) {
	cmdStr := step.Config["run"]
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdStr)
	cmd.Dir = e.scriptDir()
	nonce := protocol.GenerateNonce()
	// Build env from parent, filtering out CLOCHE_* vars so they don't
	// leak from the container environment when they are not explicitly set.
	var baseEnv []string
	for _, ev := range os.Environ() {
		if strings.HasPrefix(ev, "CLOCHE_RUN_ID=") ||
			strings.HasPrefix(ev, "CLOCHE_TASK_ID=") ||
			strings.HasPrefix(ev, "CLOCHE_ATTEMPT_ID=") {
			continue
		}
		baseEnv = append(baseEnv, ev)
	}
	cmd.Env = append(baseEnv,
		"CLOCHE_PROJECT_DIR="+e.ProjectDir,
	)
	cmd.Env = append(cmd.Env, e.gitIdentityEnv()...)

	// Pass run ID for identification
	if e.HostRunID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_RUN_ID="+e.HostRunID)
	}

	// Pass daemon-assigned task and attempt IDs if available
	if e.TaskID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_TASK_ID="+e.TaskID)
	}
	if e.AttemptID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_ATTEMPT_ID="+e.AttemptID)
	}

	// Pass extra env vars
	if len(e.ExtraEnv) > 0 {
		cmd.Env = append(cmd.Env, e.ExtraEnv...)
	}

	// Per-call env from a module `with` block and CLOCHE_MODULE_DIR.
	cmd.Env = append(cmd.Env, module.EnvList(module.EnvFromContext(ctx))...)

	// Pass previous step output if available
	if prevOutput := e.findPrevOutput(ctx, step); prevOutput != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_PREV_OUTPUT="+prevOutput)
	}

	// Per-invocation nonce so a CLI the script shells out to (e.g. `cloche
	// intent collect-sources`) can frame its result marker out-of-band,
	// immune to unrelated "CLOCHE_RESULT:" text the script's own output may
	// contain (collected docs/commits, echoed source, etc.).
	cmd.Env = append(cmd.Env, "CLOCHE_RESULT_NONCE="+nonce)

	e.recordStepInput(ctx, step.Name, domain.StepInputScript, stepinput.Script(cmdStr, cmd.Env, e.kvKeys(ctx)))

	output, err := cmd.CombinedOutput()

	// Extract result marker: prefer the nonce-framed marker, falling back to
	// a bare marker for scripts that don't know about CLOCHE_RESULT_NONCE.
	markerResult, cleanOutput, found := protocol.ExtractNoncedResult(output, nonce)
	if !found {
		markerResult, cleanOutput, found = protocol.ExtractResult(output)
	}

	// Append output to file, preserving history across loop iterations.
	if mkErr := os.MkdirAll(e.stepDir(ctx), 0755); mkErr == nil {
		appendStepLog(e.stepOutputFile(ctx, step.Name), cleanOutput)
		writeLatestOutput(e.stepOutputFile(ctx, step.Name), cleanOutput)
	}

	if err != nil {
		if ctx.Err() != nil {
			return "timeout", nil
		}
		if _, ok := err.(*exec.ExitError); ok {
			result := "fail"
			if found {
				result = markerResult
			}
			return result, nil
		}
		return "", err
	}

	result := "success"
	if found {
		result = markerResult
	}
	return result, nil
}

// skipTimeout is the maximum time allowed for a skip script to run.
// Any script that exceeds this is terminated and the step runs normally.
const skipTimeout = 90 * time.Second

// runSkipScript runs the skip shell command for a step. It returns
// (wire, true) when the step should be skipped, or ("", false) when the
// step should execute normally. Skip output is captured to
// step.<name>.skip.log. Any failure (timeout, non-zero exit, crash) is
// treated as "run the step normally".
func (e *Executor) runSkipScript(ctx context.Context, step *domain.Step, skipCmd string) (string, bool) {
	skipCtx, cancel := context.WithTimeout(ctx, skipTimeout)
	defer cancel()
	// A poll step's skip script is script time like any other.
	defer engine.CountWork(ctx)()

	cmd := exec.CommandContext(skipCtx, "sh", "-c", skipCmd)
	cmd.Dir = e.scriptDir()

	var baseEnv []string
	for _, ev := range os.Environ() {
		if strings.HasPrefix(ev, "CLOCHE_RUN_ID=") ||
			strings.HasPrefix(ev, "CLOCHE_TASK_ID=") ||
			strings.HasPrefix(ev, "CLOCHE_ATTEMPT_ID=") {
			continue
		}
		baseEnv = append(baseEnv, ev)
	}
	cmd.Env = append(baseEnv, "CLOCHE_PROJECT_DIR="+e.ProjectDir)
	cmd.Env = append(cmd.Env, e.gitIdentityEnv()...)
	if e.HostRunID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_RUN_ID="+e.HostRunID)
	}
	if e.TaskID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_TASK_ID="+e.TaskID)
	}
	if e.AttemptID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_ATTEMPT_ID="+e.AttemptID)
	}
	if len(e.ExtraEnv) > 0 {
		cmd.Env = append(cmd.Env, e.ExtraEnv...)
	}
	cmd.Env = append(cmd.Env, module.EnvList(module.EnvFromContext(ctx))...)

	output, err := cmd.CombinedOutput()
	markerResult, cleanOutput, found := protocol.ExtractResult(output)

	// Capture skip output to step.<name>.skip.log regardless of outcome.
	if mkErr := os.MkdirAll(e.stepDir(ctx), 0755); mkErr == nil {
		appendStepLog(e.skipOutputFile(ctx, step.Name), cleanOutput)
	}

	if err != nil {
		// Timeout, non-zero exit, or crash: run the step normally.
		return "", false
	}

	// Exit 0: skip the step.
	wire := "success"
	if found {
		wire = markerResult
	}
	return wire, true
}

// stepDir is where the running workflow's step logs go: OutputDir, nested one
// directory per calling step, so same-named steps of different calls never
// share a file.
func (e *Executor) stepDir(ctx context.Context) string {
	return filepath.Join(append([]string{e.OutputDir}, engine.CallPath(ctx)...)...)
}

// skipOutputFile returns the path for a step's skip script output file.
func (e *Executor) skipOutputFile(ctx context.Context, stepName string) string {
	return filepath.Join(e.stepDir(ctx), stepName+".skip.log")
}

// hostKVReader adapts a RunStore into the prompt.KVReader port, bound to a
// specific task/attempt/run triple so the resolver can look up KV values that
// earlier steps wrote via `cloche set` or the host executor's seeding path.
type hostKVReader struct {
	store     ports.RunStore
	taskID    string
	attemptID string
	runID     string
}

func (h *hostKVReader) Get(ctx context.Context, key string) (string, bool, error) {
	return h.store.GetContextKey(ctx, h.taskID, h.attemptID, h.runID, key)
}

// NewKVReader returns the reader host prompt templates resolve {{ $key }}
// against, bound to the run KV scope (taskID, attemptID, runID). Other
// consumers of run KV — the daemon's templated container { image } — use it
// so they see exactly what a host prompt would.
func NewKVReader(store ports.RunStore, taskID, attemptID, runID string) ports.KVReader {
	return &hostKVReader{store: store, taskID: taskID, attemptID: attemptID, runID: runID}
}

// executeAgent runs an agent command on the host using the prompt adapter.
func (e *Executor) executeAgent(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	adapter := prompt.New()

	// Apply workflow-level agent config
	if len(e.AgentCommands) > 0 {
		adapter.Commands = e.AgentCommands
	}
	if len(e.AgentArgs) > 0 {
		adapter.ExplicitArgs = e.AgentArgs
	}

	// Step-level overrides
	if cmd := step.Config["agent_command"]; cmd != "" {
		adapter.Commands = prompt.ParseCommands(cmd)
	}
	if args := step.Config["agent_args"]; args != "" {
		adapter.ExplicitArgs = strings.Fields(args)
	}

	// Populate usage_command from config.toml [agents.codex] if the agent is codex.
	if cfg, err := config.Load(e.ProjectDir); err == nil {
		if cfg.Agents.Codex.UsageCommand != "" && isCodexCommand(adapter.Commands) {
			adapter.UsageCommand = cfg.Agents.Codex.UsageCommand
		}
	}

	adapter.RunID = e.HostRunID
	adapter.TaskID = e.TaskID
	adapter.AttemptID = e.AttemptID
	// Route the adapter's step log and history into this run's output dir. The
	// adapter could derive the per-attempt logs dir from task/attempt itself,
	// but the explicit path also covers taskless runs, whose output dir is a
	// temp dir outside the project (see runner.go). On the host the shared
	// .cloche/output default is never safe: same-named steps of concurrent
	// runs would append to one file and contaminate each other's logs and
	// {previous_output} prompts (cloche-1or8).
	adapter.OutputDir = e.stepDir(ctx)

	// Wire the real KVReader so {{ $var }} directives can resolve KV-store values.
	if e.Store != nil && e.TaskID != "" {
		adapter.KV = NewKVReader(e.Store, e.TaskID, e.AttemptID, e.HostRunID)
		e.seedIntentKV(ctx, step)
		e.recordPromptRevisionKV(ctx, step)
	}
	adapter.OnInput = func(stepName, fullPrompt string) {
		e.recordStepInput(ctx, stepName, domain.StepInputPrompt, fullPrompt)
	}

	// Pass CLOCHE_* vars so the agent process can invoke `cloche get/set`.
	var agentEnv []string
	if e.ProjectDir != "" {
		agentEnv = append(agentEnv, "CLOCHE_PROJECT_DIR="+e.ProjectDir)
	}
	if e.HostRunID != "" {
		agentEnv = append(agentEnv, "CLOCHE_RUN_ID="+e.HostRunID)
	}
	if e.TaskID != "" {
		agentEnv = append(agentEnv, "CLOCHE_TASK_ID="+e.TaskID)
	}
	if e.AttemptID != "" {
		agentEnv = append(agentEnv, "CLOCHE_ATTEMPT_ID="+e.AttemptID)
	}
	agentEnv = append(agentEnv, e.ExtraEnv...)
	agentEnv = append(agentEnv, module.EnvList(module.EnvFromContext(ctx))...)
	adapter.ExtraEnv = agentEnv

	// Resume mode: if this is the step being resumed, use conversation resume
	if e.ResumeStep == engine.StepID(ctx, step.Name) {
		adapter.ResumeConversation = true
	}

	// Write previous step output as user prompt so the adapter can pick it up.
	// Also set PrevOutput on the adapter so {previous_output} in templates
	// substitutes only the immediate predecessor's log content. An agent
	// predecessor's log is a raw stream-json transcript; only its final text
	// is forwarded (see prompt.CondensePrevOutput).
	var promptContent string
	promptSource := step.Config["prompt_step"]
	if promptSource != "" {
		if data, err := os.ReadFile(e.prevOutputFile(ctx, promptSource)); err == nil {
			promptContent = prompt.CondensePrevOutput(data)
		}
	} else if prev := e.findPrevOutput(ctx, step); prev != "" {
		if data, err := os.ReadFile(prev); err == nil {
			promptContent = prompt.CondensePrevOutput(data)
		}
	}

	adapter.PrevOutput = promptContent

	if promptContent != "" {
		promptPath := filepath.Join(e.ProjectDir, ".cloche", "runs", e.TaskID, "prompt.txt")
		_ = os.MkdirAll(filepath.Dir(promptPath), 0755)
		_ = os.WriteFile(promptPath, []byte(promptContent), 0644)
	}

	sr, err := adapter.Execute(ctx, step, e.ProjectDir)
	if err != nil {
		if ctx.Err() != nil {
			return domain.StepResult{Result: "timeout"}, nil
		}
		return domain.StepResult{}, err
	}

	// The adapter appended its output directly to e.OutputDir/<step>.log via
	// adapter.OutputDir above, so there is nothing to copy here.
	return sr, nil
}

// seedIntentKV computes this step's injected requirements block (see
// intent.Resolve) and writes it into run KV as "intent", so prompt.go's
// {{ $intent }} resolution and auto-prepend — which read it via the same
// hostKVReader wired onto adapter.KV above — see a value. This is the host
// half of the design's KV-seeding mechanism; DaemonExecutor.seedIntentKV
// does the equivalent for container steps. Opted out by workflow/step
// `intent_tracking = false` or config.toml's `intent.inject = "off"`; a
// project with no .cloche/intent/ directory gets no KV writes at all (the
// dormancy guarantee — intent.Resolve reports active=false).
func (e *Executor) seedIntentKV(ctx context.Context, step *domain.Step) {
	if e.IntentTrackingOff || step.Config["intent_tracking"] == "false" {
		return
	}
	cfg, err := config.Load(e.ProjectDir)
	if err != nil {
		log.Printf("host executor: loading config for intent injection: %v", err)
		return
	}
	if cfg.Intent.Inject == "off" {
		return
	}

	// Task text comes from the task_prompt_path KV file (pipelines) or the
	// prompt.txt `cloche run --prompt` writes; see the daemon executor's
	// taskTextForIntent for the same rule.
	var taskDescription string
	if e.Store != nil {
		if p, ok, _ := e.Store.GetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, "task_prompt_path"); ok && p != "" {
			if !filepath.IsAbs(p) {
				p = filepath.Join(e.ProjectDir, p)
			}
			if data, readErr := os.ReadFile(p); readErr == nil && len(data) > 0 {
				taskDescription = string(data)
			}
		}
	}
	if taskDescription == "" {
		if data, readErr := os.ReadFile(runcontext.PromptPath(e.ProjectDir, e.TaskID)); readErr == nil {
			taskDescription = string(data)
		}
	}
	query := intent.Query{
		TaskDescription: taskDescription,
		StepPromptName:  step.Name,
		WorkflowName:    e.WorkflowName,
		Repos:           e.Repos,
		RepoNames:       e.Repos,
	}
	opts := intent.Options{TokenBudget: cfg.Intent.TokenBudget}

	injection, active, err := intent.Resolve(ctx, e.ProjectDir, query, opts, cfg.Intent.Embedder)
	if err != nil {
		log.Printf("ERROR intent: injection unavailable for project %s task %s step %q — the run continues without requirements: %v", e.ProjectDir, e.TaskID, step.Name, err)
		return
	}
	if !active {
		return
	}
	if setErr := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, "intent", injection.Block); setErr != nil {
		log.Printf("ERROR intent: seeding intent KV for project %s task %s step %q: %v", e.ProjectDir, e.TaskID, step.Name, setErr)
	}
	key := fmt.Sprintf("%s:%s:intent", e.WorkflowName, step.Name)
	if setErr := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, key, strings.Join(injection.IDs, ",")); setErr != nil {
		log.Printf("ERROR intent: recording injected intent IDs for project %s task %s step %q: %v", e.ProjectDir, e.TaskID, step.Name, setErr)
	}
	// IDs only — the block itself is KV content and is not logged.
	log.Printf("intent: injected %d requirement(s) into project %s task %s step %q: %s (task text: %d bytes)",
		len(injection.IDs), e.ProjectDir, e.TaskID, step.Name, strings.Join(injection.IDs, ","), len(taskDescription))
}

// recordPromptRevisionKV records which prompt file (if any) this step's
// `prompt` config resolves to, and the git commit that last touched it as of
// dispatch time, under the same "<workflow>:<step>:" key prefix seedIntentKV
// uses for injected requirement IDs. This lets the ledger view (see
// internal/adapters/web/handler_ledger.go) join attempts to the prompt
// revision their agent steps ran with. Best-effort: git/lookup failures are
// silently skipped, same as seedIntentKV's degrade-gracefully approach.
func (e *Executor) recordPromptRevisionKV(ctx context.Context, step *domain.Step) {
	relPath, ok := promptrev.ResolveFile(step.Config["prompt"])
	if !ok {
		return
	}
	rev := promptrev.GitRevision(e.ProjectDir, relPath)
	if rev == "" {
		return
	}
	prefix := fmt.Sprintf("%s:%s", e.WorkflowName, step.Name)
	if setErr := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, prefix+":prompt_file", relPath); setErr != nil {
		log.Printf("host executor: recording prompt file for step %q: %v", step.Name, setErr)
	}
	if setErr := e.Store.SetContextKey(ctx, e.TaskID, e.AttemptID, e.HostRunID, prefix+":prompt_rev", rev); setErr != nil {
		log.Printf("host executor: recording prompt revision for step %q: %v", step.Name, setErr)
	}
}

// stepOutputFile returns the path for a step's output file.
func (e *Executor) stepOutputFile(ctx context.Context, stepName string) string {
	return filepath.Join(e.stepDir(ctx), stepName+".log")
}

// prevOutputFile is the file holding what stepName produced last, for a
// following step: the script/poll step's latest-invocation file when it has
// one (see writeLatestOutput), else its step log. An agent step's log needs
// no such file: CondensePrevOutput already keeps only its final result.
func (e *Executor) prevOutputFile(ctx context.Context, stepName string) string {
	latest := e.stepOutputFile(ctx, stepName) + latestSuffix
	if _, err := os.Stat(latest); err == nil {
		return latest
	}
	return e.stepOutputFile(ctx, stepName)
}

// latestSuffix names the file next to a step log that holds only the step's
// most recent invocation. It does not end in ".log", so readers that collect
// a run's *.log files leave it alone.
const latestSuffix = ".latest"

// writeLatestOutput replaces <log>.latest with one invocation's output. The
// step log itself accumulates every invocation (a check step in a repair
// loop, or one run per intent scan pass), and handing all of that to the
// next step would show it stale problems next to the current ones.
func writeLatestOutput(logPath string, data []byte) {
	_ = os.WriteFile(logPath+latestSuffix, data, 0644)
}

// appendStepLog appends data to the step log file, preserving prior invocations.
func appendStepLog(path string, data []byte) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	_, _ = f.Write(data)
	_ = f.Close()
}

// isCodexCommand reports whether any command in the chain is "codex".
func isCodexCommand(commands []string) bool {
	for _, c := range commands {
		if strings.HasSuffix(c, "codex") || strings.Contains(c, "codex") {
			return true
		}
	}
	return false
}

// findPrevOutput finds the output file from the step that wires into this one.
// It checks prompt_step config first, then walks the wiring graph to find the
// source step. The graph is that of the workflow the engine is running (from
// ctx): a host sub-workflow (a workflow_name step dispatched by the daemon
// executor) shares this executor, whose Wires are the top-level workflow's,
// and its steps would otherwise never find their own predecessors — the
// intent scan's repair steps got an empty validator report that way.
func (e *Executor) findPrevOutput(ctx context.Context, step *domain.Step) string {
	// Explicit prompt_step config takes priority
	if ps := step.Config["prompt_step"]; ps != "" {
		path := e.prevOutputFile(ctx, ps)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}

	// Walk wiring to find the step that feeds into this one
	wires := e.Wires
	if wf, ok := engine.WorkflowFromContext(ctx); ok && wf != nil {
		wires = wf.Wiring
	}
	for _, w := range wires {
		if w.To == step.Name {
			path := e.prevOutputFile(ctx, w.From)
			if _, err := os.Stat(path); err == nil {
				return path
			}
		}
	}
	return ""
}

// executePollStep handles a poll step. When a PollCoordinator is configured
// (production/loop-driven mode), the executor registers a session and blocks
// on a result channel — each session arms its own timer after the first poll (see PollCoordinator).
//
// When no coordinator is set (standalone/test mode), a self-contained polling
// loop is used for backward compatibility.
//
// The step's timeout (default 72h) is enforced by the context passed in from
// the engine.
func (e *Executor) executePollStep(ctx context.Context, step *domain.Step) (string, error) {
	intervalStr := step.Config["interval"]
	interval, err := time.ParseDuration(intervalStr)
	if err != nil {
		return "", fmt.Errorf("poll step %q: invalid interval %q: %w", step.Name, intervalStr, err)
	}
	e.recordStepInput(ctx, step.Name, domain.StepInputPoll, stepinput.Poll(intervalStr, step.Config["poll"]))

	// Waiting here does not count against enclosing workflow_name steps.
	// Deferred first, so it also covers reacquiring a concurrency slot.
	defer engine.PauseClocks(ctx)()

	// Mark the run as waiting so cloche list/status surfaces it distinctly.
	if e.Store != nil && e.HostRunID != "" {
		if run, getErr := e.Store.GetRun(ctx, e.HostRunID); getErr == nil {
			run.State = domain.RunStateWaiting
			if updateErr := e.Store.UpdateRun(ctx, run); updateErr != nil {
				log.Printf("host executor: setting run %q to waiting: %v", e.HostRunID, updateErr)
			}
		}
		// Restore to running once the poll resolves (decision or timeout) and
		// the workflow continues, so list/status show the run as active again
		// under "Runs" instead of remaining stuck as "waiting".
		defer func() {
			if run, getErr := e.Store.GetRun(context.Background(), e.HostRunID); getErr == nil && run.State == domain.RunStateWaiting {
				run.State = domain.RunStateRunning
				if updateErr := e.Store.UpdateRun(context.Background(), run); updateErr != nil {
					log.Printf("host executor: restoring run %q to running: %v", e.HostRunID, updateErr)
				}
			}
		}()
	}

	// The poll session and its record are keyed by call path, so two calls
	// in one run (or an inner step named like a caller's) wait separately.
	key := engine.StepID(ctx, step.Name)

	// Record poll state in PollStore for observability.
	if e.PollStore != nil && e.HostRunID != "" {
		// The record is only for observability: failing to keep it is logged,
		// not a step failure.
		if err := e.PollStore.UpsertPoll(ctx, &ports.PollRecord{
			RunID:      e.HostRunID,
			StepName:   key,
			StartedAt:  time.Now(),
			LastPollAt: time.Now(),
		}); err != nil {
			log.Printf("host executor: recording poll of step %s: %v", key, err)
		}
		defer func() {
			if err := e.PollStore.DeletePoll(context.Background(), e.HostRunID, key); err != nil {
				log.Printf("host executor: removing poll record of step %s: %v", key, err)
			}
		}()
	}

	// An invocation may run on a context of the coordinator's own, so carry
	// the step's module env (CLOCHE_MODULE_DIR, bind and `with` settings) and
	// call path over.
	callEnv := module.EnvFromContext(ctx)
	invokeFn := func(invCtx context.Context) (string, error) {
		return e.runPollScript(module.WithEnv(engine.CarryCallPath(invCtx, ctx), callEnv), step)
	}

	if e.PollCoord != nil {
		// Loop-driven mode: register session and block until the coordinator
		// delivers a decision. The coordinator times the polls itself, so
		// the wait finishes even if the orchestration loop is stopped.
		e.PollCoord.useStore(e.PollStore)
		resultCh := e.PollCoord.Register(e.HostRunID, key, invokeFn, interval)
		defer e.PollCoord.Unregister(e.HostRunID, key)

		// Give up this run's concurrency slot for the duration of the poll —
		// the orchestration loop can use it for other work while this run
		// waits — and reacquire one (ahead of brand-new task launches) once a
		// decision is ready, before the session/poll record are cleaned up
		// above and the workflow continues.
		loop := e.PollCoord.ReleaseSlot(e.ProjectDir)
		defer e.PollCoord.ReacquireSlot(e.ProjectDir, e.HostRunID, key, loop)

		select {
		case result := <-resultCh:
			return result, nil
		case <-ctx.Done():
			return "timeout", nil
		}
	}

	// Standalone mode (no coordinator): self-contained polling loop.
	// Used when no orchestration loop is configured (e.g. a direct or
	// resumed run).
	return e.executePollStepStandalone(ctx, step, interval, func(invCtx context.Context) (string, error) {
		result, err := invokeFn(invCtx)
		if err == nil && result == "" && e.PollStore != nil && e.HostRunID != "" {
			recordPoll(e.PollStore, e.HostRunID, key, time.Now())
		}
		return result, err
	})
}

// executePollStepStandalone is the self-contained polling loop used when no
// PollCoordinator is configured.
func (e *Executor) executePollStepStandalone(
	ctx context.Context,
	step *domain.Step,
	interval time.Duration,
	invokeFn func(context.Context) (string, error),
) (string, error) {
	return PollStandalone(ctx, step.Name, interval, invokeFn, nil)
}

// PollStandalone invokes invokeFn every interval until it returns a decision,
// handling 4× overage failure and ctx cancellation (timeout). It sleeps until
// the next poll is due rather than waking on a coarse check interval, so the
// cadence is the configured interval. clk nil means the real clock.
func PollStandalone(
	ctx context.Context,
	name string,
	interval time.Duration,
	invokeFn func(context.Context) (string, error),
	clk PollClock,
) (string, error) {
	if clk == nil {
		clk = realPollClock{}
	}
	// Maximum time allowed for a single invocation before the step is failed.
	maxInvocationTime := 4 * interval

	type pollResult struct {
		result string
		err    error
	}
	// Buffered so the goroutine never blocks if we exit early.
	pollCh := make(chan pollResult, 1)

	invocationRunning := false
	var invocationStart time.Time

	// Set last poll to interval ago so the first poll fires immediately.
	lastPoll := clk.Now().Add(-interval)

	for {
		now := clk.Now()
		var wait time.Duration
		if invocationRunning {
			if now.Sub(invocationStart) > maxInvocationTime {
				log.Printf("poll step %q: invocation has been running for %v (>4× interval %v), failing step",
					name, now.Sub(invocationStart).Round(time.Second), interval)
				return "fail", nil
			}
			wait = invocationStart.Add(maxInvocationTime).Sub(now) + time.Millisecond
		} else if now.Sub(lastPoll) >= interval {
			invocationRunning = true
			invocationStart = now
			log.Printf("poll step %q: polling (last=%s interval=%s)", name, lastPoll.Format(time.RFC3339), interval)
			go func() {
				result, pollErr := invokeFn(ctx)
				pollCh <- pollResult{result: result, err: pollErr}
			}()
			wait = maxInvocationTime + time.Millisecond
		} else {
			wait = lastPoll.Add(interval).Sub(now)
		}

		tick := make(chan struct{}, 1)
		stop := clk.AfterFunc(wait, func() { tick <- struct{}{} })
		select {
		case <-ctx.Done():
			stop()
			return "timeout", nil
		case pr := <-pollCh:
			stop()
			invocationRunning = false
			lastPoll = clk.Now()
			if pr.err != nil {
				return "", pr.err
			}
			if pr.result != "" {
				return pr.result, nil
			}
		case <-tick:
		}
	}
}

// runPollScript runs a single invocation of the poll step's polling script.
// It returns the wire name if a result marker was found, an empty string when the
// script exited 0 with no marker (pending), or "fail" on non-zero exit with no marker.
func (e *Executor) runPollScript(ctx context.Context, step *domain.Step) (string, error) {
	scriptCmd := step.Config["poll"]
	cmd := exec.CommandContext(ctx, "sh", "-c", scriptCmd)
	cmd.Dir = e.scriptDir()

	var baseEnv []string
	for _, ev := range os.Environ() {
		if strings.HasPrefix(ev, "CLOCHE_RUN_ID=") ||
			strings.HasPrefix(ev, "CLOCHE_TASK_ID=") ||
			strings.HasPrefix(ev, "CLOCHE_ATTEMPT_ID=") {
			continue
		}
		baseEnv = append(baseEnv, ev)
	}
	cmd.Env = append(baseEnv,
		"CLOCHE_PROJECT_DIR="+e.ProjectDir,
	)
	cmd.Env = append(cmd.Env, e.gitIdentityEnv()...)
	if e.HostRunID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_RUN_ID="+e.HostRunID)
	}
	if e.TaskID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_TASK_ID="+e.TaskID)
	}
	if e.AttemptID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_ATTEMPT_ID="+e.AttemptID)
	}
	if len(e.ExtraEnv) > 0 {
		cmd.Env = append(cmd.Env, e.ExtraEnv...)
	}
	cmd.Env = append(cmd.Env, module.EnvList(module.EnvFromContext(ctx))...)

	output, err := cmd.CombinedOutput()

	markerResult, cleanOutput, found := protocol.ExtractResult(output)

	// Append output to file, preserving history across poll invocations.
	if mkErr := os.MkdirAll(e.stepDir(ctx), 0755); mkErr == nil {
		appendStepLog(e.stepOutputFile(ctx, step.Name), cleanOutput)
		writeLatestOutput(e.stepOutputFile(ctx, step.Name), cleanOutput)
	}

	if err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			if found {
				return markerResult, nil
			}
			return "fail", nil
		}
		return "", err
	}

	if found {
		return markerResult, nil
	}
	// Exit 0, no marker: pending.
	return "", nil
}

// MainWorktreeDir returns the path of the main (non-linked) git worktree for
// the repository containing projectDir. If projectDir is already the main
// worktree, it returns projectDir unchanged. Falls back to projectDir on any
// error (e.g. not a git repo).
func MainWorktreeDir(projectDir string) string {
	cmd := exec.Command("git", "-C", projectDir, "worktree", "list", "--porcelain")
	out, err := cmd.Output()
	if err != nil {
		return projectDir
	}
	// The first "worktree <path>" line is always the main worktree.
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "worktree ") {
			return strings.TrimPrefix(line, "worktree ")
		}
	}
	return projectDir
}

// recordStepInput persists the input a step of this host run is about to run
// with (see domain.StepInput), when the store keeps step inputs. Best-effort:
// a failure is logged, never fatal to the step.
func (e *Executor) recordStepInput(ctx context.Context, stepName string, kind domain.StepInputKind, content string) {
	sis, ok := e.Store.(ports.StepInputStore)
	if !ok || e.HostRunID == "" {
		return
	}
	stepName = engine.StepID(ctx, stepName)
	in := &domain.StepInput{RunID: e.HostRunID, StepName: stepName, Kind: kind, Content: content}
	if e.Silent {
		e.silentMu.Lock()
		e.silentInputs = append(e.silentInputs, in)
		e.silentMu.Unlock()
		return
	}
	if err := sis.SaveStepInput(ctx, in); err != nil {
		log.Printf("host executor: recording %s input for step %s: %v", kind, stepName, err)
	}
}

// SilentInputs returns the step inputs held back while Silent.
func (e *Executor) SilentInputs() []*domain.StepInput {
	e.silentMu.Lock()
	defer e.silentMu.Unlock()
	return append([]*domain.StepInput(nil), e.silentInputs...)
}

// kvKeys lists the KV keys a script step of this run could `cloche get`, for
// the recorded input. Best-effort: no store or an error yields no keys.
func (e *Executor) kvKeys(ctx context.Context) []string {
	if e.Store == nil || e.TaskID == "" {
		return nil
	}
	keys, err := e.Store.ListContextKeys(ctx, e.TaskID, e.AttemptID, e.HostRunID)
	if err != nil {
		return nil
	}
	return keys
}
