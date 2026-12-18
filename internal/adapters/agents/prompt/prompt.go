package prompt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/swordsmanluke/cloche/internal/config"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/spill"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/protocol"
	"github.com/swordsmanluke/cloche/internal/runcontext"
)

// defaultAgentArgs maps known agent commands to their default arguments.
// Commands not in this map receive no default arguments (prompt on stdin only).
var defaultAgentArgs = map[string][]string{
	"claude":   {"-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions", "--model", "sonnet"},
	"opencode": {"run", "--format", "json", "--dangerously-skip-permissions"},
}

type Adapter struct {
	Commands           []string // ordered fallback chain of agent commands
	ExplicitArgs       []string // if non-nil, overrides default args for all commands
	RunID              string
	TaskID             string                        // task ID for runtime state paths (.cloche/runs/<task-id>/)
	AttemptID          string                        // attempt ID; with TaskID, lets the adapter derive the per-attempt output dir
	StatusWriter       *protocol.StatusWriter        // optional: streams live output lines
	ResumeConversation bool                          // when true, resume previous conversation instead of starting new one
	UsageCommand       string                        // optional: shell command to run after step to capture token usage JSON
	PrevOutput         string                        // content of the immediate predecessor step's output log
	ExtraEnv           []string                      // additional KEY=VALUE env vars injected into the agent process
	KV                 KVReader                      // optional: KV store for {{ $var }} lookups; nil disables non-builtin vars
	OnInput            func(stepName, prompt string) // optional: receives the fully assembled prompt just before the agent is launched (see domain.StepInput)
	Resume             ResumeConfig                  // per-agent resume syntax overrides (see resumeArgs); zero value = built-in defaults
	KVWriter           KVWriter                      // optional: persists Claude's session_id so a later resume can `claude --resume`
	OutputDir          string                        // directory for step output logs and history. Empty = derive <workDir>/.cloche/logs/<TaskID>/<AttemptID> when both IDs are set (the per-attempt layout every host-side reader uses), else <workDir>/.cloche/output. In-container callers MUST pin this to the workspace's .cloche/output: that path is the container's public surface (daemon extraction, feedback flag, session streaming), and the container adapter has task/attempt IDs set too, so the derived default would move logs where nothing looks.
}

func New() *Adapter {
	return &Adapter{
		Commands: []string{"claude"},
	}
}

// kvAgentSessionID is written by this adapter as soon as Claude's session_id
// is observed, so a resumed step can continue the same conversation. The key
// keeps its historical "_help." prefix so sessions recorded by older versions
// still resume.
const kvAgentSessionID = "_help.agent_session_id"

func (a *Adapter) Name() string {
	return "prompt"
}

// argsFor returns the arguments for the given command. If ExplicitArgs is set,
// it is used as the base, but required flags for known agents are always
// included (e.g. --output-format stream-json for claude). Otherwise, known
// agents get their default args.
func (a *Adapter) argsFor(command string) []string {
	if a.ExplicitArgs != nil {
		args := a.ExplicitArgs
		// Ensure required flags for known agents are present.
		if filepath.Base(command) == "claude" {
			if !containsArg(args, "--output-format") {
				args = append(args, "--output-format", "stream-json")
			}
			if !containsArg(args, "--verbose") {
				args = append(args, "--verbose")
			}
		}
		if filepath.Base(command) == "opencode" {
			// opencode emits its TUI on stderr by default and only the final
			// model reply on stdout. --format json makes it emit structured
			// events (text deltas, tool_use, step_finish with usage) on
			// stdout so the streaming parser can pick them up.
			if !containsArg(args, "--format") {
				args = append(args, "--format", "json")
			}
		}
		return args
	}
	if args, ok := defaultAgentArgs[filepath.Base(command)]; ok {
		return args
	}
	return nil
}

// containsArg checks if an argument list contains a specific flag.
func containsArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// ParseCommands splits a comma-separated agent_command string into individual
// command names, trimming whitespace from each entry.
func ParseCommands(s string) []string {
	parts := strings.Split(s, ",")
	var cmds []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			cmds = append(cmds, p)
		}
	}
	return cmds
}

// Execute runs the step. Any error that stops the step before it produces a
// result (prompt assembly, agent failing to start) is also recorded in the
// status stream and the step log, so a failed start leaves something to debug.
func (a *Adapter) Execute(ctx context.Context, step *domain.Step, workDir string) (domain.StepResult, error) {
	res, err := a.execute(ctx, step, workDir)
	if err != nil {
		a.logStartError(step, workDir, err)
	}
	return res, err
}

// logStartError writes err to the StatusWriter (when set) and appends it to
// the step log file.
func (a *Adapter) logStartError(step *domain.Step, workDir string, err error) {
	if a.StatusWriter != nil {
		a.StatusWriter.Log(step.Name, err.Error())
	}
	dir, _ := a.resolveOutputDir(workDir)
	if os.MkdirAll(dir, 0755) == nil {
		appendStepLog(filepath.Join(dir, step.Name+".log"), []byte(err.Error()+"\n"))
	}
}

func (a *Adapter) execute(ctx context.Context, step *domain.Step, workDir string) (domain.StepResult, error) {
	// Check attempt count for retry limiting
	if maxStr, ok := step.Config["max_attempts"]; ok {
		max, err := strconv.Atoi(maxStr)
		if err == nil {
			count := readAttemptCount(workDir, a.TaskID, step.Name)
			if count >= max {
				return domain.StepResult{Result: "give-up"}, nil
			}
		}
	}
	incrementAttemptCount(workDir, a.TaskID, step.Name)
	if rc := resumeConfigFrom(step.Config); rc != (ResumeConfig{}) {
		// Step config applies to this step only: the adapter is reused across steps.
		defer func(prev ResumeConfig) { a.Resume = prev }(a.Resume)
		a.Resume = rc
	}

	// A per-step nonce frames the CLOCHE_RESULT marker out-of-band so a
	// transcript that merely quotes "CLOCHE_RESULT:success" (grepping code,
	// editing test fixtures, discussing the protocol) can't poison its own
	// classification: only a line carrying this run's random nonce counts.
	// Persisted to disk (not just held in memory) so a resumed invocation of
	// the same step — which is given a short "retry" prompt, not the full
	// instructions again — still submits a marker the classifier recognizes.
	nonce := resultNonce(workDir, a.TaskID, step.Name)

	// Build the full prompt
	var fullPrompt string
	var resumeSessionID string
	if a.ResumeConversation {
		resumeSessionID, fullPrompt = a.buildResumePrompt(ctx)
	} else {
		var err error
		fullPrompt, err = a.assemblePrompt(ctx, step, workDir, nonce)
		if err != nil {
			return domain.StepResult{}, fmt.Errorf("assembling prompt: %w", err)
		}
	}

	// Persist exactly what the agent is given, next to its transcript, so
	// "what was in the prompt" (injected requirements included) is a file
	// read rather than a reconstruction. Overwritten on every attempt.
	if promptDir, _ := a.resolveOutputDir(workDir); os.MkdirAll(promptDir, 0755) == nil {
		if werr := os.WriteFile(filepath.Join(promptDir, step.Name+".prompt.md"), []byte(fullPrompt), 0644); werr != nil {
			log.Printf("prompt: could not record %s prompt: %v", step.Name, werr)
		}
	}
	// Hand the same text to the caller for durable recording as run
	// metadata (the daemon's step_inputs), where it survives log cleanup and
	// every attempt is kept rather than overwritten.
	if a.OnInput != nil {
		a.OnInput(step.Name, fullPrompt)
	}

	// Try each command in the fallback chain
	var lastResult string
	var lastStdout []byte
	var lastUsage *domain.TokenUsage
	var lastErr error
	var lastCommand string
	ran := false

	for _, command := range a.Commands {
		result, stdout, usage, fallbackErr := a.tryCommand(ctx, command, fullPrompt, workDir, step.Name, resumeSessionID, nonce, step.Results)
		lastResult = result
		lastStdout = stdout
		lastUsage = usage
		lastErr = fallbackErr
		lastCommand = command

		if fallbackErr == nil {
			// Definitive result — agent completed (exit 0 or exit non-zero with marker)
			break
		}
		if stdout != nil {
			ran = true
		}
		// Fallback-eligible — try next command
	}

	if lastErr != nil && !ran && lastStdout == nil {
		// All commands failed to produce any output (e.g., all not found)
		return domain.StepResult{}, lastErr
	}

	result := lastResult
	if lastErr != nil {
		// Last command in chain crashed without a result marker
		result = "fail"
	}

	// If no usage was captured from the agent output stream, try usage_command.
	// Step config takes precedence over the adapter-level field.
	if lastUsage == nil {
		usageCmd := a.UsageCommand
		if v := step.Config["usage_command"]; v != "" {
			usageCmd = v
		}
		if usageCmd != "" {
			lastUsage = runUsageCommand(ctx, usageCmd, workDir)
			if lastUsage != nil {
				lastUsage.AgentName = lastCommand
			}
		}
	}

	// Reset attempt counter on success so give-up only triggers after
	// consecutive failures, not after successful fixes whose downstream
	// tests fail for unrelated reasons.
	if result == "success" {
		resetAttemptCount(workDir, a.TaskID, step.Name)
	}

	// Append output file, preserving history across loop iterations. Strip
	// standalone CLOCHE_RESULT marker lines first: this file feeds later
	// steps' {previous_output} prompts, and re-injected markers could be
	// echoed into a future transcript and picked up by the classifier.
	outputDir, legacyLayout := a.resolveOutputDir(workDir)
	_, cleanStdout, _ := protocol.ExtractNoncedResult(lastStdout, nonce)
	if mkErr := os.MkdirAll(outputDir, 0755); mkErr == nil {
		appendStepLog(filepath.Join(outputDir, step.Name+".log"), cleanStdout)
	}
	if legacyLayout {
		protocol.AppendHistory(workDir, step.Name, result, true, nil)
	} else {
		protocol.AppendHistoryTo(filepath.Join(outputDir, "history.log"), step.Name, result, true, nil)
	}
	return domain.StepResult{Result: result, Usage: lastUsage}, nil
}

// resolveOutputDir returns the directory for step output logs and whether the
// legacy shared layout (<workDir>/.cloche/output + .cloche/history.log) is in
// effect. An explicit OutputDir always wins (host runs pass their per-attempt
// dir, or a temp dir for taskless runs; containers pin .cloche/output). With
// no override, the per-attempt logs dir is derived from TaskID/AttemptID so a
// caller that forgets to set OutputDir gets partitioned logs, not the shared
// file that caused cross-run contamination (cloche-1or8).
func (a *Adapter) resolveOutputDir(workDir string) (dir string, legacyLayout bool) {
	legacyDir := filepath.Join(workDir, ".cloche", "output")
	if a.OutputDir != "" {
		return a.OutputDir, a.OutputDir == legacyDir
	}
	if a.TaskID != "" && a.AttemptID != "" {
		return filepath.Join(workDir, ".cloche", "logs", a.TaskID, a.AttemptID), false
	}
	return legacyDir, true
}

// buildResumePrompt returns the Claude session id to resume (empty if none
// was captured) and the prompt to deliver as the next turn. Without a captured
// session id the resume falls back to a bare "retry" (no specific session, via
// `-c`).
func (a *Adapter) buildResumePrompt(ctx context.Context) (sessionID, prompt string) {
	if a.KV == nil {
		return "", "retry"
	}
	sessionID, _, _ = a.KV.Get(ctx, kvAgentSessionID)
	return sessionID, "retry"
}

// captureSessionID persists Claude's session_id to KV the first time it's
// observed in a step's output, so a later resume can `claude --resume`
// this exact conversation. No-op when no KVWriter is configured, the command
// isn't claude, or no session_id is found.
func (a *Adapter) captureSessionID(ctx context.Context, command string, output []byte) {
	if a.KVWriter == nil || filepath.Base(command) != "claude" {
		return
	}
	sid := findSessionID(output)
	if sid == "" {
		return
	}
	if err := a.KVWriter.Set(ctx, kvAgentSessionID, sid); err != nil {
		log.Printf("prompt: failed to persist session_id: %v", err)
	}
}

// findSessionID scans output line-by-line for a session_id (see
// extractSessionID), returning the first one found or "".
func findSessionID(output []byte) string {
	for _, line := range bytes.Split(output, []byte("\n")) {
		if sid := extractSessionID(line); sid != "" {
			return sid
		}
	}
	return ""
}

// extractSessionID looks for a top-level "session_id" field on a streaming-JSON
// event line (Claude Code's "system"/"init" event carries one, but the field
// is matched regardless of envelope shape so this doesn't depend on the exact
// init event schema).
func extractSessionID(line []byte) string {
	if !bytes.Contains(line, []byte(`"session_id"`)) {
		return ""
	}
	var envelope struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(line, &envelope) != nil {
		return ""
	}
	return envelope.SessionID
}

// tryCommand executes a single agent command and returns:
//   - result: the step result name (e.g. "success", "fail")
//   - stdout: captured stdout bytes
//   - usage: token usage extracted from result event (nil if not available)
//   - fallbackErr: nil if the result is definitive, non-nil if fallback-eligible
//
// Fallback-eligible conditions:
//   - Command not found or failed to start (stdout will be nil)
//   - Command exited non-zero without a CLOCHE_RESULT marker
//   - Command exited 0 but produced no output, reported
//     error_during_execution, or produced no CLOCHE_RESULT marker
//
// Definitive (non-fallback) conditions:
//   - Command exited 0 and produced a CLOCHE_RESULT marker
//   - Command exited non-zero but produced a CLOCHE_RESULT marker
func (a *Adapter) tryCommand(ctx context.Context, command string, prompt string, workDir string, stepName string, resumeSessionID string, nonce string, declaredResults []string) (result string, stdout []byte, usage *domain.TokenUsage, fallbackErr error) {
	args := a.argsFor(command)
	// Resume mode: continue the exact prior session when one was captured
	// (see buildResumePrompt); otherwise fall back to -c (resume whatever
	// conversation is latest in workDir).
	if a.ResumeConversation {
		args = append(resumeArgs(command, resumeSessionID, a.Resume, a.discoveredResumeArgs(ctx, command, nil)), args...)
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = workDir
	cmd.Stdin = strings.NewReader(prompt)
	// CLOCHE_RESULT_NONCE lets a custom agent command construct its own
	// nonce-framed marker (see resultNonce) instead of relying solely on the
	// instructions baked into the assembled prompt.
	cmd.Env = append(os.Environ(), "CLOCHE_RESULT_NONCE="+nonce)
	if len(a.ExtraEnv) > 0 {
		cmd.Env = append(cmd.Env, a.ExtraEnv...)
	}

	// If we have a StatusWriter, stream stdout line-by-line; otherwise buffer.
	if a.StatusWriter == nil {
		var stdoutBuf, stderrBuf bytes.Buffer
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf

		runErr := cmd.Run()
		stdoutBytes := stdoutBuf.Bytes()

		// Mirror the streaming path below: check the raw output for
		// agent-level errors before classifying extracted text, since
		// "error_during_execution" is a JSON field that extracted plain text
		// never contains.
		if bytes.Contains(stdoutBytes, []byte(`"error_during_execution"`)) {
			result, fallbackErr = "fail", fmt.Errorf("command %q reported error_during_execution", command)
		} else {
			// Prefer extracted text (stream-json) for result classification,
			// same as the streaming path: a CLOCHE_RESULT marker can be
			// embedded inside a JSON string (e.g. the "result" event's
			// "result" field) where a raw line-based scan would never see it.
			// Fall back to raw output for non-JSON commands (scripts,
			// non-claude agents).
			classifyBuf := extractStreamOutputText(stdoutBytes, nonce)
			if len(bytes.TrimSpace(classifyBuf)) == 0 {
				classifyBuf = stdoutBytes
			}
			result, _, fallbackErr = a.classifyResult(command, classifyBuf, runErr, nonce)
		}
		usage = scanOutputForUsage(stdoutBytes)
		if usage != nil {
			usage.AgentName = command
		}
		a.captureSessionID(ctx, command, stdoutBytes)
		a.captureResumeCommand(ctx, stdoutBytes)

		result, stdout, usage, fallbackErr = a.maybeRecoverMissingMarker(ctx, command, workDir, stepName, nonce, declaredResults, stdoutBytes, runErr, result, usage, fallbackErr)
		return
	}

	// Streaming path: pipe stdout through a scanner so we can emit lines live.
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", nil, nil, fmt.Errorf("command %q stdout pipe: %w", command, err)
	}
	cmd.Stderr = nil // discard stderr

	if err := cmd.Start(); err != nil {
		return "", nil, nil, fmt.Errorf("command %q failed to start: %w", command, err)
	}

	// textBuf accumulates extracted text content for result extraction.
	// rawBuf accumulates raw stdout for the output log file.
	var textBuf, rawBuf bytes.Buffer
	// lineBuf accumulates text deltas into lines for streaming.
	var lineBuf strings.Builder

	// interimUsage accumulates a running token total from per-turn events
	// (Claude "assistant" messages, opencode "step_finish") so a long step
	// reports a live, growing usage figure instead of reading zero until the
	// final "result" event arrives at process exit. It is streamed to the
	// daemon via StatusWriter.Usage and superseded by the definitive `usage`
	// captured from extractResultUsage once the step completes.
	var interimUsage domain.TokenUsage

	// A line over the limit (an image Read's tool result) goes to a file in
	// the step's output dir; the stream carries its path. Reading never stops,
	// so the agent can't block on a full pipe.
	spillDir, _ := a.resolveOutputDir(workDir)
	spillDir = filepath.Join(spillDir, "large")
	scanErr := spill.Lines(pipe, spill.DefaultLimit, spillDir, stepName, func(raw []byte) {
		rawBuf.Write(raw)
		rawBuf.WriteByte('\n')

		// Capture token usage from result events.
		if u := extractResultUsage(raw); u != nil {
			u.AgentName = command
			usage = u
		}

		if u := extractInterimUsage(raw); u != nil {
			interimUsage.InputTokens += u.InputTokens
			interimUsage.OutputTokens += u.OutputTokens
			interimUsage.AgentName = command
			snapshot := interimUsage
			a.StatusWriter.Usage(stepName, &snapshot)
		}

		text := extractStreamText(raw)
		if text == "" {
			return
		}
		if sep := markerBoundary(textBuf.Bytes(), nonce); sep != "" {
			textBuf.WriteString(sep)
			lineBuf.WriteString(sep)
		}
		textBuf.WriteString(text)

		// Stream complete lines to StatusWriter as they form.
		lineBuf.WriteString(text)
		for {
			s := lineBuf.String()
			idx := strings.IndexByte(s, '\n')
			if idx < 0 {
				break
			}
			a.StatusWriter.Log(stepName, s[:idx])
			lineBuf.Reset()
			lineBuf.WriteString(s[idx+1:])
		}
	})
	// Flush any remaining partial line.
	if lineBuf.Len() > 0 {
		a.StatusWriter.Log(stepName, lineBuf.String())
	}
	if scanErr != nil {
		a.StatusWriter.Log(stepName, fmt.Sprintf("[scan error: %v]", scanErr))
	}

	waitErr := cmd.Wait()
	a.captureSessionID(ctx, command, rawBuf.Bytes())
	a.captureResumeCommand(ctx, rawBuf.Bytes())
	rawStdout := rawBuf.Bytes()
	// Check raw output for agent-level errors (e.g. error_during_execution
	// from rate limits) before classifying the extracted text.
	if bytes.Contains(rawStdout, []byte(`"error_during_execution"`)) {
		result, fallbackErr = "fail", fmt.Errorf("command %q reported error_during_execution", command)
	} else {
		// Prefer extracted text (stream-json) for result classification; fall
		// back to raw output for non-JSON commands (scripts, non-claude
		// agents).
		classifyBuf := textBuf.Bytes()
		if len(bytes.TrimSpace(classifyBuf)) == 0 {
			classifyBuf = rawStdout
		}
		result, _, fallbackErr = a.classifyResult(command, classifyBuf, waitErr, nonce)
	}
	result, stdout, usage, fallbackErr = a.maybeRecoverMissingMarker(ctx, command, workDir, stepName, nonce, declaredResults, rawStdout, waitErr, result, usage, fallbackErr)
	return result, stdout, usage, fallbackErr
}

// classifyResult interprets the command's exit status and stdout to determine
// the step result. The nonce ties classification to the marker instructions
// this invocation's prompt actually carried (see resultNonce / assemblePrompt);
// a marker missing or bearing a different nonce is never honored.
func (a *Adapter) classifyResult(command string, stdoutBytes []byte, runErr error, nonce string) (string, []byte, error) {
	if runErr != nil {
		if _, ok := runErr.(*exec.ExitError); !ok {
			// Command failed to start (not found, permission denied, etc.)
			return "", nil, fmt.Errorf("command %q failed to start: %w", command, runErr)
		}
		// Command ran but exited non-zero
		markerResult, _, found := protocol.ExtractNoncedResult(stdoutBytes, nonce)
		if found {
			return markerResult, stdoutBytes, nil
		}
		return "fail", stdoutBytes, fmt.Errorf("command %q exited with error: %w", command, runErr)
	}

	// Command succeeded (exit 0)
	if len(bytes.TrimSpace(stdoutBytes)) == 0 {
		return "fail", stdoutBytes, fmt.Errorf("command %q exited 0 but produced no output (auth/config issue?)", command)
	}
	// Detect agent errors that exit 0 but indicate failure in the stream
	// (e.g. rate limit exhaustion, internal errors).
	if bytes.Contains(stdoutBytes, []byte(`"error_during_execution"`)) {
		return "fail", stdoutBytes, fmt.Errorf("command %q reported error_during_execution", command)
	}
	markerResult, _, found := protocol.ExtractNoncedResult(stdoutBytes, nonce)
	if !found {
		// Conservative default: an agent that exits 0 without emitting a
		// recognizable CLOCHE_RESULT marker must never be classified as
		// success. A missing marker means we can't tell what the agent
		// actually did (e.g. it aborted early and only said so in prose), so
		// treat it as a failure rather than letting it ride the merge path.
		return "fail", stdoutBytes, fmt.Errorf("command %q exited 0 but produced no CLOCHE_RESULT marker", command)
	}
	return markerResult, stdoutBytes, nil
}

// maybeRecoverMissingMarker checks whether the invocation that just finished
// is eligible for the missing-marker recovery turn — exited 0, produced
// substantive output, but no CLOCHE_RESULT marker (the failure mode long
// agent sessions systematically hit: the trailing "## Result Selection"
// instruction gets dropped after many turns even though the work itself is
// complete — see cloche-usjb, cloche-fnn6). When eligible, issues exactly
// one follow-up invocation resuming the same session (see runRecoveryTurn)
// and folds its output into rawStdout for logging/history. When not
// eligible, or the recovery turn still has no marker, returns the inputs
// unchanged so the caller keeps the existing conservative fail (cloche-anu5).
func (a *Adapter) maybeRecoverMissingMarker(ctx context.Context, command, workDir, stepName, nonce string, declaredResults []string, rawStdout []byte, runErr error, result string, usage *domain.TokenUsage, fallbackErr error) (string, []byte, *domain.TokenUsage, error) {
	if fallbackErr == nil || runErr != nil {
		// Not eligible: either already definitive, or the command didn't
		// exit 0 (a nonzero exit without a marker is left to the existing
		// fallback/fail path unchanged).
		return result, rawStdout, usage, fallbackErr
	}
	if bytes.Contains(rawStdout, []byte(`"error_during_execution"`)) {
		return result, rawStdout, usage, fallbackErr
	}
	classifyBuf := extractStreamOutputText(rawStdout, nonce)
	if len(bytes.TrimSpace(classifyBuf)) == 0 {
		classifyBuf = rawStdout
	}
	if len(bytes.TrimSpace(classifyBuf)) == 0 {
		// Exited 0 with no output at all (auth/config issue) — a different
		// failure mode than "did real work but forgot the marker"; a
		// recovery turn has nothing to resume.
		return result, rawStdout, usage, fallbackErr
	}

	sessionID := findSessionID(rawStdout)
	recResult, recRaw, recUsage, found := a.runRecoveryTurn(ctx, command, workDir, stepName, nonce, sessionID, rawStdout, declaredResults)
	combined := append(append([]byte{}, rawStdout...), recRaw...)
	if !found {
		return result, combined, usage, fallbackErr
	}
	if recUsage != nil {
		usage = recUsage
	}
	return recResult, combined, usage, nil
}

// recoveryPrompt is the minimal follow-up prompt issued by runRecoveryTurn.
// results are the step's declared result names; they are listed as the only
// valid choices.
func recoveryPrompt(nonce string, results []string) string {
	p := fmt.Sprintf("Print exactly one result marker line now: %s%s:<result-name>.", protocol.ResultPrefix, nonce)
	if len(results) > 0 {
		p += fmt.Sprintf(" The only valid result names are: %s. No other result name is valid.", strings.Join(results, ", "))
	}
	return p + " Nothing else."
}

// runRecoveryTurn issues the single follow-up invocation for a missing
// marker (see maybeRecoverMissingMarker), resuming the session that just ran
// when one was captured — falling back to the generic "-c" continue flag
// otherwise, mirroring the ResumeConversation convention tryCommand already
// uses for park+resume. The caller (maybeRecoverMissingMarker) is what caps
// this to exactly one call per step invocation; this function itself never
// recurses.
func (a *Adapter) runRecoveryTurn(ctx context.Context, command, workDir, stepName, nonce, sessionID string, firstOutput []byte, results []string) (result string, rawOutput []byte, usage *domain.TokenUsage, found bool) {
	if a.StatusWriter != nil {
		a.StatusWriter.Log(stepName, "no CLOCHE_RESULT marker found; issuing one recovery turn")
	} else {
		log.Printf("prompt: step %q exited 0 with no CLOCHE_RESULT marker; issuing one recovery turn", stepName)
	}

	args := a.argsFor(command)
	args = append(resumeArgs(command, sessionID, a.Resume, a.discoveredResumeArgs(ctx, command, firstOutput)), args...)

	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = workDir
	cmd.Stdin = strings.NewReader(recoveryPrompt(nonce, results))
	cmd.Env = append(os.Environ(), "CLOCHE_RESULT_NONCE="+nonce)
	if len(a.ExtraEnv) > 0 {
		cmd.Env = append(cmd.Env, a.ExtraEnv...)
	}

	var stdoutBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	runErr := cmd.Run()
	rawOutput = stdoutBuf.Bytes()

	classifyBuf := extractStreamOutputText(rawOutput, nonce)
	if len(bytes.TrimSpace(classifyBuf)) == 0 {
		classifyBuf = rawOutput
	}
	usage = scanOutputForUsage(rawOutput)
	if usage != nil {
		usage.AgentName = command
	}
	a.captureSessionID(ctx, command, rawOutput)
	a.captureResumeCommand(ctx, rawOutput)

	if runErr != nil {
		if a.StatusWriter != nil {
			a.StatusWriter.Log(stepName, fmt.Sprintf("recovery turn failed to run: %v", runErr))
		}
		return "", rawOutput, usage, false
	}

	markerResult, _, ok := protocol.ExtractNoncedResult(classifyBuf, nonce)
	if !ok {
		if a.StatusWriter != nil {
			a.StatusWriter.Log(stepName, "recovery turn still produced no CLOCHE_RESULT marker")
		}
		return "", rawOutput, usage, false
	}
	if len(results) > 0 && !slices.Contains(results, markerResult) {
		// The agent answered with a name the step doesn't declare (e.g.
		// "done"). Returning it would make the engine abort the run with
		// "undeclared result"; treat it like a missing marker instead so the
		// caller's conservative fail result applies and the fail wire runs.
		if a.StatusWriter != nil {
			a.StatusWriter.Log(stepName, fmt.Sprintf("recovery turn answered undeclared result %q (declared: %s); treating as missing marker", markerResult, strings.Join(results, ", ")))
		}
		return "", rawOutput, usage, false
	}
	return markerResult, rawOutput, usage, true
}

// runUsageCommand executes a shell command and parses its JSON output as token usage.
// Returns nil if the command fails or the output cannot be parsed.
func runUsageCommand(ctx context.Context, cmd string, workDir string) *domain.TokenUsage {
	out, err := exec.CommandContext(ctx, "sh", "-c", cmd).Output()
	if err != nil {
		log.Printf("warning: usage_command %q failed: %v", cmd, err)
		return nil
	}
	var data struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	}
	if err := json.Unmarshal(out, &data); err != nil {
		log.Printf("warning: usage_command %q output not parseable: %v", cmd, err)
		return nil
	}
	return &domain.TokenUsage{
		InputTokens:  data.InputTokens,
		OutputTokens: data.OutputTokens,
	}
}

// markerBoundary returns "\n" when the accumulated text ends in an
// unterminated line holding a complete CLOCHE_RESULT marker, so the next text event
// (opencode deltas are concatenated verbatim) cannot glue prose onto the
// marker's result name. Otherwise it returns "".
func markerBoundary(acc []byte, nonce string) string {
	if len(acc) == 0 || acc[len(acc)-1] == '\n' {
		return ""
	}
	last := acc[bytes.LastIndexByte(acc, '\n')+1:]
	// Only a complete nonced marker (prefix, this step's nonce, ":" and at
	// least one name character) counts; a marker still being assembled from
	// split deltas must be left intact.
	pfx := []byte(protocol.ResultPrefix + nonce + ":")
	if i := bytes.LastIndex(last, pfx); i >= 0 && len(last) > i+len(pfx) {
		return "\n"
	}
	return ""
}

// extractStreamOutputText applies extractStreamText to every line of a
// complete (non-streaming) output buffer and concatenates the results. Used
// by the buffered execution path (tryCommand, no StatusWriter) so it
// classifies the same extracted text the streaming path does, rather than
// scanning raw stream-json lines where a CLOCHE_RESULT marker embedded inside
// a JSON string (e.g. the "result" event's "result" field) would never match.
func extractStreamOutputText(output []byte, nonce string) []byte {
	var buf bytes.Buffer
	for _, line := range bytes.Split(output, []byte("\n")) {
		text := extractStreamText(line)
		if text != "" {
			buf.WriteString(markerBoundary(buf.Bytes(), nonce))
		}
		buf.WriteString(text)
	}
	return buf.Bytes()
}

// extractStreamText parses a streaming-JSON event line and returns text content.
//
// Supported producers and their event types:
//   - Claude Code stream-json:
//     "assistant" — one per turn, message.content[] with text and tool_use blocks
//     "result"    — final event with the full result text (contains CLOCHE_RESULT marker)
//   - Opencode --format json:
//     "text"      — incremental text delta (part.text)
//     "tool_use"  — tool invocation (part.tool, part.state.input, part.state.output)
//
// For tool_use events we emit a short "--- Tool: name(arg) ---" summary so
// the live log mirrors the user's view of the agent's actions.
func extractStreamText(line []byte) string {
	// Fast path: skip lines that can't contain content we care about.
	if !bytes.Contains(line, []byte(`"type"`)) {
		return ""
	}

	var envelope struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &envelope) != nil {
		return ""
	}

	switch envelope.Type {
	case "assistant":
		return extractAssistantText(line)
	case "result":
		return extractResultText(line)
	case "text":
		return extractOpencodeText(line)
	case "tool_use":
		return extractOpencodeToolUse(line)
	}
	return ""
}

// extractOpencodeText extracts the text delta from an opencode "text" event.
// Shape: {"type":"text","part":{"text":"..."}}
//
// Opencode streams text as small deltas (often without trailing newlines).
// Unlike Claude's assistant events — which are complete turns and warrant
// a synthetic trailing \n — opencode deltas must be returned verbatim so the
// caller's line-buffer can reassemble them into natural lines.
func extractOpencodeText(line []byte) string {
	var event struct {
		Part struct {
			Text string `json:"text"`
		} `json:"part"`
	}
	if json.Unmarshal(line, &event) != nil {
		return ""
	}
	return event.Part.Text
}

// extractOpencodeToolUse renders an opencode "tool_use" event as a "--- Tool: ... ---"
// line, mirroring the format extractAssistantText uses for Claude tool_use blocks.
// Shape: {"type":"tool_use","part":{"tool":"write","state":{"input":{...}}}}
func extractOpencodeToolUse(line []byte) string {
	var event struct {
		Part struct {
			Tool  string `json:"tool"`
			State struct {
				Input json.RawMessage `json:"input"`
			} `json:"state"`
		} `json:"part"`
	}
	if json.Unmarshal(line, &event) != nil {
		return ""
	}
	if event.Part.Tool == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("--- Tool: ")
	b.WriteString(event.Part.Tool)
	b.WriteString(toolInputSummary(event.Part.State.Input))
	b.WriteString(" ---\n")
	return b.String()
}

// extractAssistantText extracts text and tool-use summaries from an assistant event.
func extractAssistantText(line []byte) string {
	var event struct {
		Message struct {
			Content []struct {
				Type  string          `json:"type"`
				Text  string          `json:"text"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &event) != nil {
		return ""
	}

	var b strings.Builder
	for _, c := range event.Message.Content {
		switch c.Type {
		case "text":
			if c.Text != "" {
				b.WriteString(c.Text)
				if !strings.HasSuffix(c.Text, "\n") {
					b.WriteByte('\n')
				}
			}
		case "tool_use":
			b.WriteString("--- Tool: ")
			b.WriteString(c.Name)
			b.WriteString(toolInputSummary(c.Input))
			b.WriteString(" ---\n")
		}
	}
	return b.String()
}

// extractResultText extracts the final result text (contains CLOCHE_RESULT marker).
func extractResultText(line []byte) string {
	if !bytes.Contains(line, []byte(`"subtype"`)) {
		return ""
	}
	var event struct {
		Type   string `json:"type"`
		Result string `json:"result"`
	}
	if json.Unmarshal(line, &event) == nil && event.Type == "result" {
		return event.Result
	}
	return ""
}

// extractResultUsage parses a streaming-JSON event line and returns token
// usage if present. Returns nil if the line carries no recognised usage data.
//
// Supported event shapes:
//   - Claude "result": top-level `usage.{input_tokens,output_tokens}`
//   - Opencode "step_finish": nested `part.tokens.{input,output}`
func extractResultUsage(line []byte) *domain.TokenUsage {
	// Quick filter: Claude uses "usage", opencode uses "tokens" inside step_finish.
	if !bytes.Contains(line, []byte(`"usage"`)) && !bytes.Contains(line, []byte(`"tokens"`)) {
		return nil
	}
	var envelope struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &envelope) != nil {
		return nil
	}
	switch envelope.Type {
	case "result":
		var event struct {
			Usage *struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(line, &event) != nil || event.Usage == nil {
			return nil
		}
		return &domain.TokenUsage{
			InputTokens:  event.Usage.InputTokens,
			OutputTokens: event.Usage.OutputTokens,
		}
	case "step_finish":
		var event struct {
			Part struct {
				Tokens *struct {
					Input  int64 `json:"input"`
					Output int64 `json:"output"`
				} `json:"tokens"`
			} `json:"part"`
		}
		if json.Unmarshal(line, &event) != nil || event.Part.Tokens == nil {
			return nil
		}
		return &domain.TokenUsage{
			InputTokens:  event.Part.Tokens.Input,
			OutputTokens: event.Part.Tokens.Output,
		}
	}
	return nil
}

// extractInterimUsage parses a streaming-JSON event line for a per-turn usage
// delta to accumulate into a running total while a step is still executing.
// Unlike extractResultUsage (Claude's "result" event, which is the step's
// single authoritative total but only appears once the whole invocation
// exits), this recognizes events that fire once per conversational turn —
// Claude's "assistant" event and opencode's "step_finish" — so a long
// multi-turn step has a live, growing figure well before it completes.
//
// Summing each turn's usage is an approximation, not an exact replica of the
// final total (Claude's per-turn input_tokens reflects that turn's full
// resent context, not just the newly added tokens), but it only needs to be
// a reasonable live estimate: the final StepResult usage always supersedes
// it once the step completes.
func extractInterimUsage(line []byte) *domain.TokenUsage {
	if !bytes.Contains(line, []byte(`"usage"`)) && !bytes.Contains(line, []byte(`"tokens"`)) {
		return nil
	}
	var envelope struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &envelope) != nil {
		return nil
	}
	switch envelope.Type {
	case "assistant":
		var event struct {
			Message struct {
				Usage *struct {
					InputTokens  int64 `json:"input_tokens"`
					OutputTokens int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &event) != nil || event.Message.Usage == nil {
			return nil
		}
		return &domain.TokenUsage{
			InputTokens:  event.Message.Usage.InputTokens,
			OutputTokens: event.Message.Usage.OutputTokens,
		}
	case "step_finish":
		return extractResultUsage(line)
	}
	return nil
}

// scanOutputForUsage scans buffered (non-streaming) output for a result event
// containing token usage data. Returns the first usage found, or nil.
func scanOutputForUsage(output []byte) *domain.TokenUsage {
	for _, line := range bytes.Split(output, []byte("\n")) {
		if u := extractResultUsage(line); u != nil {
			return u
		}
	}
	return nil
}

// toolInputSummary returns a short parenthesized summary of a tool's input.
func toolInputSummary(input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(input, &m) != nil {
		return ""
	}
	// Pick the most informative single argument to show. The first two keys
	// in each pair are Claude/opencode variants of the same field (snake/
	// camelCase). Order matters: tools that take a path get the path shown
	// over a longer command field.
	for _, key := range []string{"file_path", "filePath", "command", "pattern", "prompt", "skill"} {
		if v, ok := m[key]; ok {
			var s string
			if json.Unmarshal(v, &s) == nil {
				if len(s) > 60 {
					s = s[:57] + "..."
				}
				return "('" + s + "')"
			}
		}
	}
	return ""
}

// AssemblePrompt returns the full prompt Execute would send for step: template
// resolved, scope notices and result protocol added. It runs no agent.
// subsetPaths is the paths the step's container holds: the list the daemon
// widened it to for this step ("env.CLOCHE_SUBSET_PATHS" in the step config:
// the container's own environment is fixed when it starts), else the
// container's.
func subsetPaths(step *domain.Step) string {
	if v, ok := step.Config["env."+domain.SubsetPathsEnvVar]; ok {
		return v
	}
	return os.Getenv(domain.SubsetPathsEnvVar)
}

func (a *Adapter) AssemblePrompt(ctx context.Context, step *domain.Step, workDir, nonce string) (string, error) {
	return a.assemblePrompt(ctx, step, workDir, nonce)
}

func (a *Adapter) assemblePrompt(ctx context.Context, step *domain.Step, workDir string, nonce string) (string, error) {
	var parts []string

	userPrompt := readUserPrompt(workDir, a.TaskID)

	// 1. Read system template from step config
	if tmpl, ok := step.Config["prompt"]; ok {
		content, err := resolveContent(tmpl, workDir)
		if err != nil {
			return "", fmt.Errorf("reading prompt template: %w", err)
		}

		// New {{ }} resolver pass.
		resolver := &Resolver{
			Builtins: map[string]string{
				"task_id":          a.TaskID,
				"run_id":           a.RunID,
				"step_name":        step.Name,
				"workdir":          workDir,
				"prev_output":      a.PrevOutput,
				"task_description": userPrompt,
				"result_nonce":     nonce,
				"repos":            os.Getenv(domain.ReposEnvVar),
				"subset_paths":     subsetPaths(step),
			},
			KV:      a.KV,
			WorkDir: workDir,
		}
		content, err = resolver.Resolve(ctx, content)
		if err != nil {
			return "", fmt.Errorf("prompt template: %w", err)
		}

		// Legacy single-brace pass with deprecation warnings (once per pattern).
		warnFn := func(pattern string) {
			newName := legacyToNewName(pattern)
			msg := fmt.Sprintf("WARN [step=%s] %s is deprecated; use {{ $%s }}", step.Name, pattern, newName)
			if a.StatusWriter != nil {
				a.StatusWriter.Log(step.Name, msg)
			} else {
				log.Printf("%s", msg)
			}
		}
		taskDescConsumed := strings.Contains(content, "{task_description}")
		content = LegacySubstitute(content, userPrompt, a.PrevOutput, warnFn)
		if taskDescConsumed {
			userPrompt = "" // consumed — don't append again below
		}

		parts = append(parts, content)
	}

	// 2. Append user prompt if not already substituted into template
	if userPrompt != "" {
		parts = append(parts, "## User Request\n"+userPrompt)
	}

	// 3. Result selection instructions
	if len(step.Results) > 0 {
		var resultLines []string
		resultLines = append(resultLines, "## Result Selection")
		resultLines = append(resultLines, "When you are finished, output exactly one of the following on its own line:")
		for _, r := range step.Results {
			resultLines = append(resultLines, protocol.FormatNoncedMarker(nonce, r))
		}
		parts = append(parts, strings.Join(resultLines, "\n"))
	}

	// Belt-and-braces: classifyResult unconditionally fails an exit-0 run
	// that never printed a CLOCHE_RESULT marker (cloche-anu5), regardless of
	// whether this step declared `results` — but the "## Result Selection"
	// section above only fires when it did. A step with no declared results,
	// or an out-of-tree project's prompt template written before this
	// protocol existed, would otherwise fail every run with no instruction
	// telling the agent why. Append a generic reminder whenever nothing in
	// the assembled prompt already mentions the marker.
	if repos := os.Getenv(domain.ReposEnvVar); repos != "" {
		parts = append(parts, repoScopeNotice(repos))
	}
	if paths := subsetPaths(step); paths != "" {
		parts = append(parts, subsetScopeNotice(paths))
	}

	joined := strings.Join(parts, "\n\n")
	if !strings.Contains(joined, protocol.ResultPrefix) {
		joined += "\n\n" + markerProtocolReminder(nonce)
	}

	return joined, nil
}

// repoScopeNotice tells an agent which repos its container holds, and what to do
// when the task turns out to need another one.
func repoScopeNotice(repos string) string {
	return "## Repositories in this container\n\n" +
		"This run has only these repositories: " + strings.ReplaceAll(repos, ",", ", ") + ". " +
		"The project's other repositories are not in this container. If the task needs one of them, " +
		"don't work around its absence: report failure and name the repository you need, so the task can be corrected."
}

// subsetScopeNotice is the preamble of a run whose container holds only a
// subset of a repository's tree (CLOCHE_SUBSET_PATHS).
func subsetScopeNotice(paths string) string {
	return "## Paths in this container\n\n" +
		"This run holds only part of the repository's tree: " + strings.ReplaceAll(paths, ",", ", ") + ", plus the repository's root files. " +
		"`git ls-files` still lists other paths, but they are not checked out and their contents are not in this container. " +
		"If the task needs a path or component that is not listed, end the step with the fail result and name the path or component you need, so the task can be corrected. " +
		"Never recreate, stub or vendor files from outside the listed paths. " +
		"Do not run `git sparse-checkout add` (or `set`, or `disable`) to fetch more of the tree; it cannot work here."
}

// markerProtocolReminder is appended to the assembled prompt when nothing in
// it already mentions the CLOCHE_RESULT marker protocol (see assemblePrompt).
func markerProtocolReminder(nonce string) string {
	return `## Reporting your result (required)

When you are completely done, print exactly one of these markers as the final line of your output:

- "` + protocol.FormatNoncedMarker(nonce, "success") + `" — the task is complete (and tests pass, where applicable)
- "` + protocol.FormatNoncedMarker(nonce, "fail") + `" — you could not complete the task

An agent that exits without printing a marker is treated as failed, regardless of what the prose says.`
}

// legacyToNewName maps a legacy placeholder name to the equivalent new-style variable name.
func legacyToNewName(pattern string) string {
	switch pattern {
	case "{task_description}":
		return "task_description"
	case "{previous_output}":
		return "prev_output"
	default:
		return strings.Trim(pattern, "{}")
	}
}

// resolveContent handles file("path") syntax or returns the string directly.
func resolveContent(value string, workDir string) (string, error) {
	// Check for file("path") syntax from DSL parser
	if strings.HasPrefix(value, `file("`) && strings.HasSuffix(value, `")`) {
		path := value[6 : len(value)-2]
		full := path
		if !filepath.IsAbs(full) { // module file() refs resolve to absolute host paths
			full = filepath.Join(workDir, path)
			// A prompt the project lacks may be in the user's mirror of .cloche.
			if rel, ok := strings.CutPrefix(filepath.ToSlash(filepath.Clean(path)), ".cloche/"); ok {
				if _, err := os.Stat(full); err != nil {
					if u, found := config.ResolveFile(workDir, config.UserDir(workDir), rel); found {
						full = u
					}
				}
			}
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return "", fmt.Errorf("reading file %q: %w", path, err)
		}
		return string(data), nil
	}
	return value, nil
}

func readAttemptCount(workDir, taskID, stepName string) int {
	path := filepath.Join(workDir, ".cloche", "runs", taskID, "attempt_count", stepName)
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return n
}

// ComposeUserPrompt joins the user's original request with the previous
// step's output (prompt.txt). The request comes first. When both are the same
// text (the container path stores the request in prompt.txt too) it appears once.
func ComposeUserPrompt(request, prevOutput string) string {
	switch {
	case request == "":
		return prevOutput
	case prevOutput == "" || prevOutput == request:
		return request
	}
	return request + "\n\n" + prevOutput
}

// readUserPrompt composes the task's stored request (request.txt) with
// prompt.txt, which holds the previous step's output.
func readUserPrompt(workDir, taskID string) string {
	if taskID == "" {
		return ""
	}
	// Either file may legitimately be absent (no --prompt, or no predecessor yet).
	request, _ := os.ReadFile(runcontext.RequestPath(workDir, taskID))
	prev, _ := os.ReadFile(runcontext.PromptPath(workDir, taskID))
	return ComposeUserPrompt(string(request), string(prev))
}

func resetAttemptCount(workDir, taskID, stepName string) {
	path := filepath.Join(workDir, ".cloche", "runs", taskID, "attempt_count", stepName)
	_ = os.Remove(path)
}

func incrementAttemptCount(workDir, taskID, stepName string) {
	dir := filepath.Join(workDir, ".cloche", "runs", taskID, "attempt_count")
	_ = os.MkdirAll(dir, 0755)
	count := readAttemptCount(workDir, taskID, stepName) + 1
	_ = os.WriteFile(filepath.Join(dir, stepName), []byte(strconv.Itoa(count)), 0644)
}

// resultNonce returns the per-step nonce that frames this step's
// CLOCHE_RESULT marker, generating and persisting one to disk on first use.
// Later calls for the same (workDir, taskID, stepName) — including a
// resumed invocation, whose prompt is just "retry"/"answer" text and never
// restates the marker instructions — reuse the same value, since the agent
// on the other end only ever learned the nonce once, in the first prompt.
func resultNonce(workDir, taskID, stepName string) string {
	path := filepath.Join(workDir, ".cloche", "runs", taskID, "result_nonce", stepName)
	if data, err := os.ReadFile(path); err == nil {
		if nonce := strings.TrimSpace(string(data)); nonce != "" {
			return nonce
		}
	}
	nonce := protocol.GenerateNonce()
	if mkErr := os.MkdirAll(filepath.Dir(path), 0755); mkErr == nil {
		_ = os.WriteFile(path, []byte(nonce), 0644)
	}
	return nonce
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
