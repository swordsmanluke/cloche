package dra

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// A wake-up is an ordinary run: a generated host workflow that dispatches
// container workflows in the DRA image. Each container workflow is
//
//	wake     --success--> done      --asked--> ask      --fail--> abort
//	ask      --success/fail/timeout--> answered
//	answered --success--> done      --asked--> ask      --fail--> abort
//	answered --give-up--> done      (no rounds left)
//
// "ask" is the project's own "ask" workflow, run on the host while the
// container idles; "answered" continues the session "wake" used. Neither a
// failed ask nor running out of rounds fails the container workflow, so
// neither starts the fallback below.
//
//	resume --success--> done          (only when a session id is stored)
//	resume --fail-----> fresh
//	fresh  --success--> done
//
// "fresh" starts a new named session. It runs first when the DRA has no
// session yet, and as the fallback when resuming fails (the session is gone,
// compacted away, or the volume was lost). The session is disposable; the
// notes are the memory, so both prompts say to read notes.md first and
// update it before stopping. A stopped wake-up (cloche stop, budget park)
// does not fall back: the daemon starts no further agent once the run is
// cancelled (see DaemonExecutor.haltDispatch).

// Wake-up request protocol over the RunWorkflow RPC (the proto has no
// dedicated message): WorkflowName is WakeRequest, Env carries the DRA's name
// and the message.
const (
	WakeRequest    = "dra-wake"
	WakeEnvDRA     = "dra"
	WakeEnvMessage = "message"
)

const (
	// WakeWorkflowPrefix prefixes the host workflow (and run) name of a
	// wake-up: "dra-wake-<name>".
	WakeWorkflowPrefix = "dra-wake-"
	// SessionHome is where the Claude Code session files live in the
	// container; the per-DRA volume is mounted here.
	SessionHome = "/home/agent/.claude"
	// MessageFile is the file, in the run's directory, holding the wake-up
	// message. It is a file, not prompt text, so a message containing `{{`
	// is never read as a template.
	MessageFile = "wake-message.md"

	// AskWorkflow is the workflow slot the "ask" step calls.
	AskWorkflow = "ask"
	// NoAnswerPromptKey is the config key of the "answered" step holding the
	// prompt the daemon sends instead of "prompt" when "ask" did not succeed.
	NoAnswerPromptKey = "prompt_no_answer"

	wakeContainerID = "dra"
	wakeTimeout     = 60 * time.Minute
	// maxAnswerRounds is the max_attempts of "answered".
	maxAnswerRounds = 5
	// hostStepTimeout bounds a whole container workflow: every agent step at
	// its limit, plus 30m of work for each ask (waits at poll steps do not
	// count) and the usual dispatch overhead.
	defaultHostStepTimeout = (1+maxAnswerRounds)*(wakeTimeout+30*time.Minute) + domain.WorkflowStepTimeoutOverhead
)

// hostStepTimeout is the limit of the host step that calls a wake-up's
// container workflow; a variable only so scenarios can shrink it (see
// SetHostStepTimeout).
var hostStepTimeout = defaultHostStepTimeout

// SetHostStepTimeout replaces the limit of the host step that calls a wake-up's
// container workflow and returns a func that restores it. It exists so a
// scenario can show that a wait outlasting this limit does not end the wake-up
// (the limit pauses while an ask waits at a poll step) without waiting hours.
func SetHostStepTimeout(d time.Duration) (restore func()) {
	old := hostStepTimeout
	hostStepTimeout = d
	return func() { hostStepTimeout = old }
}

// WorkflowName is the host workflow / run name of a DRA's wake-ups.
func WorkflowName(name string) string { return WakeWorkflowPrefix + name }

// VolumeName is the Docker volume holding the DRA's session files. It is
// per DRA and per project, so sessions survive between runs.
func VolumeName(projectDir, name string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(projectDir)))
	return "cloche-dra-" + hex.EncodeToString(sum[:4]) + "-" + name
}

// NotesRel is the project-relative path of the DRA's notes file.
func NotesRel(name string) string {
	return filepath.ToSlash(filepath.Join(".cloche", DirName, name, NotesFile))
}

// WakeSpec describes one wake-up.
type WakeSpec struct {
	Name string
	// RunID is the wake-up's run id; the message file lives in its run dir.
	RunID string
	// ResumeID is the stored session to resume ("" when there is none).
	ResumeID string
	// NewID is the session id a fresh start will use.
	NewID string
}

// TempFileDir is the project-relative temp_file_dir of the wake-up's run,
// where the question and answers files live.
func (w WakeSpec) TempFileDir() string { return ".cloche/runs/" + w.RunID }

// MessagePath is the container-side path of the wake-up message.
func (w WakeSpec) MessagePath() string {
	return w.TempFileDir() + "/" + MessageFile
}

// Prompt is the prompt of a wake-up step. fresh means a new session, which
// cannot remember anything, so it is told to rebuild its context from the
// charter and the notes.
func (w WakeSpec) Prompt(fresh bool) string {
	charter := filepath.ToSlash(filepath.Join(".cloche", DirName, w.Name, CharterFile))
	var b strings.Builder
	fmt.Fprintf(&b, "You are the Domain Responsible Agent for the %q domain. You have just been woken up.\n\n", w.Name)
	fmt.Fprintf(&b, "What happened is in %s. Read it.\n\n", w.MessagePath())
	fmt.Fprintf(&b, "Read %s (your charter) and %s (your notes, your memory between wake-ups) first.\n", charter, NotesRel(w.Name))
	if fresh {
		b.WriteString("This is a new session: you remember nothing from before. The charter and the notes are all you have, so rely on them.\n")
	}
	b.WriteString("Then do what the charter says is yours to do about what happened.\n")
	b.WriteString("\n" + askInstructions + "\n")
	b.WriteString(w.closing())
	return b.String()
}

// askInstructions is how a wake-up agent asks. It holds no "{{", which the
// prompt resolver would read as a template.
const askInstructions = `If you need a ruling before you can go on, ask for it instead of guessing:

    dir=$(clo get temp_file_dir)
    # write your questions to $dir/questions.json
    clo set questions_file "$dir/questions.json"

then end with result "asked". You stay awake until the answer arrives and continue in this
session. The question file is JSON {"title", "context", "questions": [{"prompt", "detail",
"options": [{"label", "description", "recommended"}]}]} with no other keys; "title", each
"prompt" and each option's "label" are required.
`

// closing ends every wake-up prompt.
func (w WakeSpec) closing() string {
	return fmt.Sprintf("Before you stop, update %s with whatever the next wake-up needs to know: this session may be lost.\n", NotesRel(w.Name)) +
		"You manage work; you never change code or stop or delete runs.\n"
}

// AnsweredPrompt is the prompt of the "answered" step, which continues the
// session that asked. answered is false when the ask failed or timed out.
func (w WakeSpec) AnsweredPrompt(answered bool) string {
	var b strings.Builder
	if answered {
		b.WriteString("Your questions have been answered. `clo get answers_path` names this round's answers file (JSON); " +
			"it is one of the answers-*.json files in `clo get temp_file_dir`, where earlier rounds' files stay too. " +
			"Read it and carry on with what your charter says is yours to do.\n")
	} else {
		b.WriteString("No answer came: asking your questions failed or timed out. Do not assume what the answer " +
			"would have been, and do not take an answers-*.json file from an earlier round for it. " +
			"Do what does not depend on the answer, and record the open question in your notes.\n")
	}
	b.WriteString("\n" + askInstructions)
	fmt.Fprintf(&b, "This wake-up reads at most %d rounds of replies: a question asked after the last one is never read back to you.\n\n", maxAnswerRounds)
	b.WriteString(w.closing())
	return b.String()
}

func (w WakeSpec) containerWorkflow(name string, fresh bool) *domain.Workflow {
	const baseArgs = "-p --output-format stream-json --verbose --dangerously-skip-permissions --model sonnet"
	session := w.ResumeID
	wakeArgs := baseArgs + " --resume " + session
	if fresh {
		session = w.NewID
		wakeArgs = baseArgs + " --session-id " + session
	}
	agentStep := func(name, prompt, args string) *domain.Step {
		return &domain.Step{
			Name: name,
			Type: domain.StepTypeAgent,
			Config: map[string]string{
				"prompt":     prompt,
				"agent_args": args,
				"timeout":    wakeTimeout.String(),
			},
			Results: []string{"success", "asked", "fail"},
		}
	}
	answered := agentStep("answered", w.AnsweredPrompt(true), baseArgs+" --resume "+session)
	answered.Config[NoAnswerPromptKey] = w.AnsweredPrompt(false)
	answered.Config["max_attempts"] = strconv.Itoa(maxAnswerRounds)
	answered.Results = append(answered.Results, "give-up")
	return &domain.Workflow{
		Name:     name,
		Location: domain.LocationContainer,
		Builtin:  true,
		Config: map[string]string{
			"_location_block":   "container",
			"container.id":      wakeContainerID,
			"container.profile": "dra",
			"container.dra":     w.Name,
			"container.notes":   NotesRel(w.Name),
		},
		EntryStep: "wake",
		Steps: map[string]*domain.Step{
			"wake": agentStep("wake", w.Prompt(fresh), wakeArgs),
			"ask": {
				Name:    "ask",
				Type:    domain.StepTypeWorkflow,
				Config:  map[string]string{"workflow_name": AskWorkflow},
				Results: []string{"success", "fail", "timeout"},
			},
			"answered": answered,
		},
		Wiring: []domain.Wire{
			{From: "wake", Result: "success", To: domain.StepDone},
			{From: "wake", Result: "asked", To: "ask"},
			{From: "wake", Result: "fail", To: domain.StepAbort},
			{From: "ask", Result: "success", To: "answered"},
			{From: "ask", Result: "fail", To: "answered"},
			{From: "ask", Result: "timeout", To: "answered"},
			{From: "answered", Result: "success", To: domain.StepDone},
			{From: "answered", Result: "asked", To: "ask"},
			{From: "answered", Result: "fail", To: domain.StepAbort},
			{From: "answered", Result: "give-up", To: domain.StepDone},
		},
	}
}

// Workflows returns the host workflow of a wake-up and the container
// workflows it calls, to be made resolvable by name.
func (w WakeSpec) Workflows() (hostWF *domain.Workflow, containers map[string]*domain.Workflow) {
	resumeName := WakeWorkflowPrefix + w.Name + "-resume"
	freshName := WakeWorkflowPrefix + w.Name + "-fresh"
	containers = map[string]*domain.Workflow{
		freshName: w.containerWorkflow(freshName, true),
	}
	step := func(name, target string) *domain.Step {
		return &domain.Step{
			Name:    name,
			Type:    domain.StepTypeWorkflow,
			Config:  map[string]string{"workflow_name": target, "timeout": hostStepTimeout.String()},
			Results: []string{"success", "fail"},
		}
	}
	hostWF = &domain.Workflow{
		Name:     WorkflowName(w.Name),
		Location: domain.LocationHost,
		Builtin:  true,
		Config:   map[string]string{"_location_block": "host"},
		Steps:    map[string]*domain.Step{"fresh": step("fresh", freshName)},
		Wiring: []domain.Wire{
			{From: "fresh", Result: "success", To: domain.StepDone},
			{From: "fresh", Result: "fail", To: domain.StepAbort},
		},
		EntryStep: "fresh",
	}
	if w.ResumeID != "" {
		containers[resumeName] = w.containerWorkflow(resumeName, false)
		hostWF.Steps["resume"] = step("resume", resumeName)
		hostWF.EntryStep = "resume"
		hostWF.Wiring = append(hostWF.Wiring,
			domain.Wire{From: "resume", Result: "success", To: domain.StepDone},
			domain.Wire{From: "resume", Result: "fail", To: "fresh"},
		)
	}
	return hostWF, containers
}

// WriteMessage writes the wake-up message into the run's directory (which
// the runtime mounts into the container).
func WriteMessage(projectDir, runID, message string) error {
	dir := filepath.Join(projectDir, ".cloche", "runs", runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, MessageFile), []byte(message+"\n"), 0o644)
}

// Find returns the named DRA of a project, or an error if it is missing or
// invalid.
func Find(projectDir, name string) (DRA, error) {
	ds, err := List(projectDir)
	if err != nil {
		return DRA{}, err
	}
	for _, d := range ds {
		if d.Name == name {
			if !d.Valid() {
				return d, fmt.Errorf("DRA %q is invalid: %s", name, strings.Join(d.Problems, "; "))
			}
			return d, nil
		}
	}
	return DRA{}, fmt.Errorf("no DRA %q in %s", name, Root(projectDir))
}

// Outcome works out, from the host run's step records, the session to store
// and how it was obtained. "fresh" having run means a new session was
// started under spec.NewID (first wake-up, or the fallback after "resume"
// failed); "resume" succeeding means the stored session continues.
func (w WakeSpec) Outcome(steps []*domain.StepExecution) (sessionID, mode string) {
	var resumed, resumeFailed, fresh bool
	for _, s := range steps {
		switch {
		case s.Skipped:
		case s.StepName == "resume":
			resumed = true
			resumeFailed = s.Result != "success"
		case s.StepName == "fresh":
			fresh = true
		}
	}
	switch {
	case fresh && resumed && resumeFailed:
		return w.NewID, ModeFallback
	case fresh:
		return w.NewID, ModeCreated
	case resumed && !resumeFailed:
		return w.ResumeID, ModeResumed
	}
	return w.ResumeID, ""
}
