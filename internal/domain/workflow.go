package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	StepDone  = "done"
	StepAbort = "abort"

	// StepStatusSkipped is recorded on a StepExecution when the step's skip
	// script exits 0 and the step is bypassed without executing.
	StepStatusSkipped = "skipped"

	// StepParked is a reserved step result (like done/abort) produced when a
	// step is parked and torn down. Workflows cannot declare or wire it; the
	// engine treats it as a graceful suspension of the run rather than a
	// completion or failure.
	StepParked = "parked"
)

type StepType string

const (
	StepTypeAgent    StepType = "agent"
	StepTypeScript   StepType = "script"
	StepTypeWorkflow StepType = "workflow"
	StepTypePoll     StepType = "poll"
)

// DefaultPollStepTimeout is the default timeout for poll steps when no
// explicit timeout is configured. Poll steps wait for external input (e.g.
// code review, approval) so they use a much longer default than other step types.
const DefaultPollStepTimeout = 72 * time.Hour

// WorkflowStepTimeoutOverhead is added on top of a child workflow's own step
// timeouts when deriving a default timeout for the workflow_name step that
// dispatches it (see Workflow.SumStepTimeouts), to account for
// container/worktree setup and extraction time that isn't attributable to
// any single child step.
const WorkflowStepTimeoutOverhead = 5 * time.Minute

// WorkflowLocation indicates where a workflow is intended to run.
type WorkflowLocation string

const (
	// LocationContainer is for workflows that run inside a Docker container.
	// This is the default for workflows without a "host { }" block.
	LocationContainer WorkflowLocation = "container"

	// LocationHost is for workflows that run on the host machine.
	// A workflow declares itself as host by including a "host { }" block.
	LocationHost WorkflowLocation = "host"
)

type Step struct {
	Name    string
	Type    StepType
	Results []string
	Config  map[string]string
	// Description documents what the step does and why (`description = "..."`).
	// It is documentation only and never reaches Config.
	Description string

	// Repos is a workflow step's `repos` list: the repositories and components
	// its sub-workflow's containers hold, instead of the dispatching run's
	// selection. Nil means inherit that selection.
	Repos []string

	// With remaps inputs and outputs at a `workflow = <slot>` call site.
	With []WithEntry
	// Binds are step-scoped slot binds; they apply to this step's call only.
	Binds []Bind
}

// Bind maps a slot (the workflow name used at a call site) to a concrete
// workflow. Target is the raw right-hand side: "name" or "module:workflow".
// Force marks a `bind!`, which wins over every bind beneath it.
//
// An interface bind (`bind qa = saga`) is written the same way: when the target
// module declares Slot as its interface, the bind covers every export of that
// module. Only the module registry can tell (see internal/module). Env holds
// the literal settings from the bind's `{ env.X = "..." }` block.
type Bind struct {
	Slot   string
	Target string
	Force  bool
	Env    map[string]string
}

// ModuleBlock is a top-level `module <name> { env.X = "literal" }` statement of
// .cloche/project.cloche. It loads the installed module Name.
type ModuleBlock struct {
	Name string
	Env  map[string]string
	// Description documents what the module is for (`description = "..."`).
	Description string
}

// DefaultImageName is the implicit image built from .cloche/Dockerfile. An
// `image` block may not redeclare it.
const DefaultImageName = "default"

// Image is a named image declared by a top-level `image <name> { ... }`
// block. Dockerfile and Context are relative to the project root; Context
// defaults to "." (the project root). Args are the `args.X = "..."` build
// args. Prewarm is parsed and validated but has no effect yet (CLOCHE-A205).
// SourceFile is the path of the .cloche file that declared the image.
type Image struct {
	Name       string
	Dockerfile string
	Context    string
	Args       map[string]string
	Prewarm    int
	SourceFile string
}

// DefaultServiceReadyTimeout is how long a service's ready command may keep
// failing before the service counts as never ready, when the block sets no
// ready_timeout.
const DefaultServiceReadyTimeout = 60 * time.Second

// Service is a workflow's `service <name> { ... }` block: a support
// container (e.g. postgres) started once per attempt on the attempt's
// network, reachable from the agent containers by Name. Image is a declared
// image name or a raw Docker reference, resolved like container { image }.
// Env holds the `env.X = "..."` keys. Ready, when set, is a command run
// inside the service until it exits 0; ReadyTimeout bounds that wait
// (DefaultServiceReadyTimeout when the block sets none).
type Service struct {
	Name         string
	Image        string
	Env          map[string]string
	Ready        string
	ReadyTimeout time.Duration
}

// Contract is a workflow's declared signature: the KV keys and env vars it
// reads and the KV keys it writes when it ends in done.
type Contract struct {
	KV  []string
	Env []string
	Out []string
}

// WithSource says where a WithEntry's value comes from.
type WithSource string

const (
	// WithLiteral is a quoted literal: `env.X = "lit"`.
	WithLiteral WithSource = "literal"
	// WithKV reads a caller KV key: `a from b`.
	WithKV WithSource = "kv"
	// WithOut reads a key the child writes: `k from out.o`.
	WithOut WithSource = "out"
)

// WithEntry is one line of a step's `with { }` block.
//
//	task_id       from ticket_id   -> {Key: task_id, Source: WithKV, Value: ticket_id}
//	env.MODEL     = "opus"         -> {Key: MODEL, Env: true, Source: WithLiteral, Value: opus}
//	env.URL       from jira_url    -> {Key: URL, Env: true, Source: WithKV, Value: jira_url}
//	feedback_path from out.review  -> {Key: feedback_path, Source: WithOut, Value: review}
type WithEntry struct {
	Key    string
	Env    bool
	Source WithSource
	Value  string
}

// EffectiveTimeout returns the step's configured timeout (Config["timeout"]),
// falling back to defaultTimeout when unset or unparseable. Poll steps
// without an explicit timeout get DefaultPollStepTimeout instead, since they
// wait on external input rather than doing bounded work.
func (s *Step) EffectiveTimeout(defaultTimeout time.Duration) time.Duration {
	if raw, ok := s.Config["timeout"]; ok {
		if d, err := time.ParseDuration(raw); err == nil {
			return d
		}
	}
	if s.Type == StepTypePoll {
		return DefaultPollStepTimeout
	}
	return defaultTimeout
}

type Wire struct {
	From     string
	Result   string
	To       string
	Implicit bool
}

type CollectMode string

const (
	CollectAll CollectMode = "all"
	CollectAny CollectMode = "any"
)

type WireCondition struct {
	Step   string
	Result string
}

type Collect struct {
	Mode       CollectMode
	Conditions []WireCondition
	To         string
}

// Agent declares a named agent with a command and arguments.
// Steps reference agents by identifier via the "agent" config key.
type Agent struct {
	Name    string
	Command string
	Args    string
}

// DefaultContainerID is the implicit container id for container workflows that do not
// specify an explicit id. All container workflows using the default share one container
// per attempt.
const DefaultContainerID = "_default"

type Workflow struct {
	Name      string
	Location  WorkflowLocation // host or container
	Steps     map[string]*Step
	Agents    map[string]*Agent // declared agents, keyed by identifier
	Wiring    []Wire
	Collects  []Collect
	EntryStep string
	// Description documents what the workflow does and why.
	Description string
	Config      map[string]string // workflow-level config (e.g. "container.image")
	// DeclaresRepos records a `repos = [...]` field in the source. The field
	// no longer has any effect; see DeprecationWarnings.
	DeclaresRepos bool
	Builtin       bool // true for workflows constructed in Go and registered via internal/builtin, rather than parsed from a project's .cloche files

	Contract   *Contract // declared contract { }; nil when the workflow makes no static claims
	Binds      []Bind    // workflow-scoped binds
	SourceFile string    // file the workflow was parsed from; "" when unknown
	Module     string    // name of the module that provides the workflow; "" for project workflows

	// Services are the workflow's `service <name> { ... }` blocks, in
	// declaration order. Duplicates are kept so validate can report them.
	Services []Service

	// Mail is the workflow's `mail` block; zero when it has none.
	Mail MailConfig
}

// SingleRepo returns the one repository name in repos, or "" when repos is
// empty or names more than one — used to set Run.Repository at dispatch time,
// since a run can only be unambiguously attributed to a single repo's sub-tab.
func SingleRepo(repos []string) string {
	if len(repos) == 1 {
		return repos[0]
	}
	return ""
}

// ContainerID returns the container id for this workflow.
// For host workflows this returns an empty string.
// For container workflows it returns the explicit id from the container block,
// or DefaultContainerID when no id is set.
func (w *Workflow) ContainerID() string {
	if w.Location == LocationHost {
		return ""
	}
	if id, ok := w.Config["container.id"]; ok && id != "" {
		return id
	}
	return DefaultContainerID
}

// SumStepTimeouts returns the sum of this workflow's steps' effective
// timeouts (via Step.EffectiveTimeout), a conservative worst-case-sequential
// upper bound. It is used to derive a default timeout for a workflow_name
// step that dispatches this workflow, so the dispatching step's own timeout
// doesn't silently cap this workflow's own step timeouts (a step with no
// explicit timeout otherwise falls back to a single leaf-step default,
// applied to the entire sub-workflow run).
//
// nested, when non-nil, supplies the default for a workflow_name step among
// these steps (derived from that step's own target); without it, or when it
// reports false, such a step counts as defaultTimeout. An explicit timeout
// always wins.
func (w *Workflow) SumStepTimeouts(defaultTimeout time.Duration, nested func(*Step) (time.Duration, bool)) time.Duration {
	var total time.Duration
	for _, s := range w.Steps {
		fallback := defaultTimeout
		if _, explicit := s.Config["timeout"]; !explicit && s.Type == StepTypeWorkflow && nested != nil {
			if d, ok := nested(s); ok {
				fallback = d
			}
		}
		total += s.EffectiveTimeout(fallback)
	}
	return total
}

func (w *Workflow) Validate() error {
	if w.EntryStep == "" {
		return fmt.Errorf("workflow %q: no entry step defined", w.Name)
	}
	if _, ok := w.Steps[w.EntryStep]; !ok {
		return fmt.Errorf("workflow %q: entry step %q not found", w.Name, w.EntryStep)
	}

	for _, e := range w.Mail.Send {
		if IsTaskAddress(e) {
			return fmt.Errorf("workflow %q: mail send entry %q is a task address; a step may reply to a message it received but may not send to a task address", w.Name, e)
		}
	}
	for _, e := range w.Mail.Read {
		if IsTaskAddress(e) {
			return fmt.Errorf("workflow %q: mail read entry %q is a task address; a step always reads its own, and no other", w.Name, e)
		}
	}

	wired := make(map[string]map[string]bool)
	reachable := map[string]bool{w.EntryStep: true}
	for _, wire := range w.Wiring {
		if wired[wire.From] == nil {
			wired[wire.From] = make(map[string]bool)
		}
		wired[wire.From][wire.Result] = true
		if wire.To != StepDone && wire.To != StepAbort {
			reachable[wire.To] = true
		}
	}

	// Validate collects and count their results as wired
	for _, c := range w.Collects {
		// Validate target step exists
		if c.To != StepDone && c.To != StepAbort {
			if _, ok := w.Steps[c.To]; !ok {
				return fmt.Errorf("workflow %q: collect target step %q not found", w.Name, c.To)
			}
			reachable[c.To] = true
		}

		for _, cond := range c.Conditions {
			// Validate condition step exists
			step, ok := w.Steps[cond.Step]
			if !ok {
				return fmt.Errorf("workflow %q: collect references unknown step %q", w.Name, cond.Step)
			}
			// Validate condition result is declared
			found := false
			for _, r := range step.Results {
				if r == cond.Result {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("workflow %q: collect references undeclared result %q on step %q", w.Name, cond.Result, cond.Step)
			}
			// Mark as wired so the "every result must be wired" check passes
			if wired[cond.Step] == nil {
				wired[cond.Step] = make(map[string]bool)
			}
			wired[cond.Step][cond.Result] = true
		}
	}

	for name, step := range w.Steps {
		for _, result := range step.Results {
			if result == StepParked {
				return fmt.Errorf("workflow %q: step %q declares reserved result %q; it is reserved for parked steps and cannot be declared or wired", w.Name, name, result)
			}
			if !wired[name][result] {
				return fmt.Errorf("workflow %q: step %q result %q is not wired", w.Name, name, result)
			}
		}
	}

	for name := range w.Steps {
		if !reachable[name] {
			return fmt.Errorf("workflow %q: step %q is orphaned (unreachable)", w.Name, name)
		}
	}

	// Validate agent references
	for name, step := range w.Steps {
		if agentRef, ok := step.Config["agent"]; ok {
			if len(w.Agents) == 0 || w.Agents[agentRef] == nil {
				return fmt.Errorf("workflow %q: step %q references undeclared agent %q", w.Name, name, agentRef)
			}
			if step.Type != StepTypeAgent {
				return fmt.Errorf("workflow %q: step %q references agent %q but is not a prompt step", w.Name, name, agentRef)
			}
		}
	}

	return nil
}

// ResolveAgents expands agent references in steps to agent_command/agent_args config.
// Must be called after Validate to ensure references are valid.
func (w *Workflow) ResolveAgents() {
	for _, step := range w.Steps {
		agentRef, ok := step.Config["agent"]
		if !ok {
			continue
		}
		agent := w.Agents[agentRef]
		if agent == nil {
			continue
		}
		// Only set if not already explicitly overridden at step level
		if _, has := step.Config["agent_command"]; !has && agent.Command != "" {
			step.Config["agent_command"] = agent.Command
		}
		if _, has := step.Config["agent_args"]; !has && agent.Args != "" {
			step.Config["agent_args"] = agent.Args
		}
	}
}

// ValidateLocation checks that step types are compatible with the workflow location.
// workflow_name steps are allowed in both host and container workflows.
func (w *Workflow) ValidateLocation() error {
	return nil
}

// knownStepConfigKeys lists recognized step-level config keys.
// Keys with a "container." prefix are also allowed.
var knownStepConfigKeys = map[string]bool{
	"prompt":        true,
	"resume_args":   true,
	"continue_args": true,
	"run":           true,
	"max_attempts":  true,
	"timeout":       true,
	"agent_command": true,
	"agent_args":    true,
	"agent":         true,
	"results":       true,
	"workflow_name": true,
	"prompt_step":   true,
	"usage_command": true,
	"repository":    true,
	// poll step keys
	"poll":     true,
	"interval": true,
	// skip script: optional shell command run before the step; exit 0 means skip
	"skip":        true,
	"token-limit": true,
	// git_history = "shallow" | "full": how much git history the workflow's
	// shared container clone carries (see ResolveGitHistory)
	"git_history": true,
}

// Git history modes for a workflow's container clone.
const (
	GitHistoryShallow = "shallow"
	GitHistoryFull    = "full"
)

// ValidateGitHistory returns an error for every step whose git_history is
// neither "shallow" nor "full". An unset key is valid (it means shallow).
func (w *Workflow) ValidateGitHistory() []string {
	var errs []string
	for _, name := range sortedStepNames(w.Steps) {
		v, ok := w.Steps[name].Config["git_history"]
		if !ok || v == GitHistoryShallow || v == GitHistoryFull {
			continue
		}
		errs = append(errs, fmt.Sprintf(
			"workflow %q: step %q: git_history must be %q or %q, got %q",
			w.Name, name, GitHistoryShallow, GitHistoryFull, v))
	}
	return errs
}

// ResolveGitHistory returns the history mode for the workflow's container.
// Steps share one container, so "full" if any step sets it, else "shallow".
func (w *Workflow) ResolveGitHistory() string {
	for _, s := range w.Steps {
		if s.Config["git_history"] == GitHistoryFull {
			return GitHistoryFull
		}
	}
	return GitHistoryShallow
}

func sortedStepNames(steps map[string]*Step) []string {
	names := make([]string, 0, len(steps))
	for n := range steps {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// DeprecationWarnings returns non-fatal warnings about syntax that is accepted
// but no longer has any effect.
func (w *Workflow) DeprecationWarnings() []string {
	if !w.DeclaresRepos {
		return nil
	}
	return []string{fmt.Sprintf(
		"workflow %q: `repos` is no longer supported and is ignored; a task's `repos` field or `cloche run --repos` chooses a run's repos", w.Name)}
}

// MinPollInterval is the smallest poll-step interval the validator accepts.
// The standalone poll loop never wakes more often than once a second, so a
// shorter interval cannot be honoured and would silently stretch.
const MinPollInterval = time.Second

// ValidateConfig checks step config keys against known keys and returns
// warnings for any unrecognized keys (likely typos).
func (w *Workflow) ValidateConfig() []string {
	var warnings []string
	for name, step := range w.Steps {
		for key := range step.Config {
			if knownStepConfigKeys[key] {
				continue
			}
			if strings.HasPrefix(key, "container.") || strings.HasPrefix(key, "host.") {
				continue
			}
			warnings = append(warnings, fmt.Sprintf(
				"workflow %q: step %q has unrecognized config key %q", w.Name, name, key))
		}
		if step.Type == StepTypePoll {
			if d, err := time.ParseDuration(step.Config["interval"]); err == nil && d < MinPollInterval {
				warnings = append(warnings, fmt.Sprintf(
					"workflow %q: step %q poll interval %s is below the minimum poll interval %s",
					w.Name, name, d, MinPollInterval))
			}
		}
	}
	return warnings
}

// ValidateServices returns the errors in the workflow's service blocks: a
// name declared twice, a missing image, services in a host workflow (they
// start with the attempt's containers), and services in a locked = true
// workflow (a locked container sits behind the egress sidecar on an internal
// network, which services cannot join).
func (w *Workflow) ValidateServices() []string {
	if len(w.Services) == 0 {
		return nil
	}
	var errs []string
	if w.Config["container.locked"] == "true" {
		errs = append(errs, fmt.Sprintf(
			"workflow %q: a container { locked = true } workflow may not declare services (locked containers run on the egress sidecar's internal network); remove its service blocks", w.Name))
	}
	if na := strings.TrimSpace(w.Config["container.network_allow"]); na != "" && na != "*" && w.Config["container.locked"] != "true" {
		errs = append(errs, fmt.Sprintf(
			"workflow %q: a workflow with container { network_allow = [...] } may not declare services (its container sits behind the egress sidecar on an internal network, which services cannot join); remove its service blocks or the network_allow list", w.Name))
	}
	if w.Location == LocationHost {
		errs = append(errs, fmt.Sprintf(
			"workflow %q: services are only supported in container workflows; a host workflow may not declare them", w.Name))
	}
	seen := map[string]bool{}
	for _, svc := range w.Services {
		if seen[svc.Name] {
			errs = append(errs, fmt.Sprintf("workflow %q: service %q is declared more than once", w.Name, svc.Name))
			continue
		}
		seen[svc.Name] = true
		if svc.Image == "" {
			errs = append(errs, fmt.Sprintf("workflow %q: service %q: image is required (a declared image name or a raw Docker reference)", w.Name, svc.Name))
		}
	}
	return errs
}

// NextSteps returns all target step names wired from the given (stepName, result) pair.
// Multiple targets indicate fanout — parallel branches launched by the engine.
func (w *Workflow) NextSteps(stepName, result string) ([]string, error) {
	var targets []string
	for _, wire := range w.Wiring {
		if wire.From == stepName && wire.Result == result {
			targets = append(targets, wire.To)
		}
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("workflow %q: no wiring for step %q result %q", w.Name, stepName, result)
	}
	return targets, nil
}

// Deprecated: NextStep returns the first target only. Use NextSteps for fanout support.
func (w *Workflow) NextStep(stepName, result string) (string, error) {
	targets, err := w.NextSteps(stepName, result)
	if err != nil {
		return "", err
	}
	return targets[0], nil
}

// PrevCandidate is a step whose output log may feed {{ $prev_output }}, with
// its type (empty when it is not a step of this workflow).
type PrevCandidate struct {
	Name string
	Type StepType
}

// PrevCandidates lists, in preference order, the steps whose output log may
// feed step's {{ $prev_output }}: the step named by its prompt_step config
// when the workflow has it, then the source of every wire into step in wiring
// order (without repeats). Whether a log exists is for the executor to check:
// it takes the first candidate that has one. Empty for a first step.
func (w *Workflow) PrevCandidates(step *Step) []PrevCandidate {
	if w == nil || step == nil {
		return nil
	}
	var out []PrevCandidate
	seen := map[string]bool{}
	add := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		c := PrevCandidate{Name: name}
		if s, ok := w.Steps[name]; ok && s != nil {
			c.Type = s.Type
		}
		out = append(out, c)
	}
	if ps := step.Config["prompt_step"]; ps != "" {
		if s, ok := w.Steps[ps]; ok && s != nil {
			add(ps)
		}
	}
	for _, wire := range w.Wiring {
		if wire.To == step.Name {
			add(wire.From)
		}
	}
	return out
}
