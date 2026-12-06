package grpc

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/builtin"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dra"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/intent"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/promptrev"
	"github.com/swordsmanluke/cloche/internal/runcontext"
)

// DaemonExecutor implements engine.StepExecutor and routes steps based on the
// workflow's location. Host steps are delegated to the embedded host.Executor.
// Container steps are dispatched to the in-container agent via the ContainerPool.
// Workflow_name steps look up the target workflow and run it recursively using
// the appropriate executor.
type DaemonExecutor struct {
	// hostExec handles script and agent steps in host workflows.
	hostExec *host.Executor

	// pool manages container sessions for container workflow steps.
	pool *docker.ContainerPool

	// projectDir is the project root directory, used to look up workflows and
	// build container configs.
	projectDir string

	// attemptID identifies the current attempt, used as the pool session key.
	attemptID string

	// image is the container image to use when starting new containers.
	image string

	// allWFs is the full set of workflows (host and container) for the project,
	// keyed by name. Used to resolve workflow_name step targets.
	allWFs map[string]*domain.Workflow

	// modules holds installed modules and bind scopes; may be nil.
	modules *module.Registry

	// store is used to set child_run_id in the KV store after extracting
	// container results to a git branch, and to record which repos a host
	// run's container sub-workflows touched (see recordTouchedRepositories).
	store ports.RunStore

	// logStore is used to index extracted container step log files so the web
	// UI can serve them by step name. Optional: indexing is skipped when nil.
	logStore ports.LogStore

	// captures persists per-step token usage so `cloche status`/GetUsage see
	// steps run inside nested host sub-workflows. Optional: persistence is
	// skipped when nil (matches pre-existing behavior in that case).
	captures ports.CaptureStore

	// logBroadcast is used to publish live log lines for nested sub-workflow
	// steps so that cloche logs -f and the web UI show them in real time.
	// Optional: broadcasting is skipped when nil.
	logBroadcast *logstream.Broadcaster

	// taskID is the task ID for KV store operations.
	taskID string

	// resumeMode, when true, sets the resume flag on all ExecuteStep messages
	// so the in-container agent continues an existing LLM conversation.
	resumeMode bool

	// parkedContainerID, when non-empty, identifies the workflow container id
	// (domain.Workflow.ContainerID()) that was parked and should be resumed
	// from parkedImage instead of started fresh. Set only when this executor
	// was constructed to resume a parked run.
	parkedContainerID string
	// parkedImage is the committed image tag to start the parked container
	// id's session from (see parkedContainerID).
	parkedImage string
	// parkedImageName is the image name (poolImageName) of the parked
	// container. Only steps of parkedContainerID on that image start from
	// parkedImage. Empty (a run parked before per-image pool keys) matches
	// any image.
	parkedImageName string

	// workspaceSyncer copies /workspace between the containers of one
	// container id when consecutive steps switch images.
	workspaceSyncer WorkspaceSyncer
	// workspaceOwners maps "<attempt>:<container id>" (workspaceSlot) to the
	// pool key of the container that ran the most recent step of that
	// container id. Extraction reads the owner.
	workspaceOwners map[string]string
	// extractResults extracts a container's workspace to a branch;
	// docker.ExtractResults unless the config substitutes one.
	extractResults func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error)

	// imageKV, when non-nil, is the KV a templated container { image }
	// resolves against instead of this run's own (see imageKVReader).
	imageKV ports.KVReader

	// onContainerStart is called after a container is started with (containerID).
	// The server uses this to register the container → run mapping so the
	// AgentSession handler can route StepLog messages to the right run.
	onContainerStart func(containerID string)

	// poolKeys tracks container pool keys used by this executor so Close()
	// can clean them all up after the host workflow finishes.
	poolKeys map[string]bool

	// worktrees tracks pre-created extraction worktrees keyed by
	// workspaceSlot. One slice per container id — shared across sub-workflows
	// (and per-image containers) that use the same container.id within an
	// attempt. Each slice has one entry per
	// repo the workflow extracts into (legacy single-tree projects produce a
	// single-element slice with an unnamed repo).
	worktrees map[string][]repoWorktree

	// containerSeed pins the state projectDir was at when this executor was
	// constructed — captured before any host workflow step has had a chance
	// to run. Container sub-workflow copies seed from a clean snapshot at
	// this state rather than the live projectDir; see containerProjectDir.
	containerSeed RepoSeed

	// containerSeedChildren are the [[repositories]] checkouts (captured
	// alongside containerSeed) available to materialize into clean snapshots —
	// the parent repo cannot see inside nested repos. Which subset actually
	// lands in a given snapshot depends on the workflow's `repos` declaration;
	// see containerProjectDir.
	containerSeedChildren []ChildRepoSeed

	// containerSeedDirs caches lazily-materialized snapshot directories keyed
	// by repo-set (see containerProjectDir): workflows that need different
	// repo subsets get different snapshots, so a container only receives the
	// repos its workflows declare. containerSeedCleanups removes them;
	// containerSeedTried guards against retrying a failed snapshot on every
	// container step for the same repo-set.
	containerSeedDirs     map[string]string
	containerSeedCleanups map[string]func()
	containerSeedTried    map[string]bool

	// sessionContainers maps each pool key this executor obtained a session
	// for to that session's container ID, so cleanup can tell which
	// containers the pool kept (see cleanupPoolKey).
	sessionContainers map[string]string
	// sessionErrs holds, per pool key, why the pool could not give a
	// container step an agent session (the container exited or never became
	// ready). The error carries the container's last output, which
	// executeWorkflowStep writes to the step log so it reaches the run log.
	sessionErrs map[string]error
	// keptContainer is set once cleanup has left a stopped container behind
	// for debugging; Close flags the host run ContainerKept so the console's
	// containers dashboard lists it and can prune it.
	keptContainer bool
	// keepContainer is the run's --keep-container flag: the pool keeps the
	// attempt's containers and services after a successful run too.
	keepContainer bool

	// closed tracks whether Close() has already been called.
	closed bool

	// haltDispatch, when set, is the run's own context: once it is done no
	// further sub-workflow starts. The engine keeps walking fail wires after
	// a cancel (with a fresh context, so cleanup steps like unclaim run);
	// for a DRA wake-up the fail wire of "resume" leads to "fresh", a new
	// agent, which a stopped wake must not launch. Only WakeDRA sets it.
	haltDispatch context.Context

	// teardownCtx, when set, is the context container cleanup runs with
	// instead of context.Background(). WakeDRA sets it to one carrying a
	// docker.WriteBackGate, cancelled (and the gate closed) when a stopped
	// wake-up's teardown outlives its bounded wait, so the abandoned
	// teardown cannot copy notes.md over a newer wake-up's.
	teardownCtx context.Context
}

// cleanupCtx is the context container cleanup runs with: teardownCtx if set,
// else context.Background() (the run's own ctx may already be cancelled).
func (d *DaemonExecutor) cleanupCtx() context.Context {
	if d.teardownCtx != nil {
		return d.teardownCtx
	}
	return context.Background()
}

// DaemonExecutorConfig holds configuration for constructing a DaemonExecutor.
type DaemonExecutorConfig struct {
	HostExec     *host.Executor
	Pool         *docker.ContainerPool
	Store        ports.RunStore
	LogStore     ports.LogStore
	Captures     ports.CaptureStore
	LogBroadcast *logstream.Broadcaster
	ProjectDir   string
	TaskID       string
	AttemptID    string
	Image        string
	AllWFs       map[string]*domain.Workflow
	// Modules is the project's module registry (installed modules and bind
	// scopes). Nil means no modules: slots resolve to project workflows and
	// built-ins only.
	Modules *module.Registry
	// ContainerSeed, when its SHA is non-empty, pins the state ProjectDir was
	// at when this config was built. Container sub-workflow copies snapshot
	// ProjectDir at this state instead of using the live working tree, so a
	// host step that runs `git checkout` against the shared ProjectDir mid-run
	// (e.g. to prepare a design/test-plan/layer branch) can't cause a later
	// container sub-workflow to miss files that were present when the run
	// started. Leave zero for non-git projects or callers that don't need
	// the protection (e.g. most tests) — containerProjectDir then falls back
	// to the live ProjectDir, matching the previous behavior.
	ContainerSeed RepoSeed
	// ContainerSeedChildren lists nested [[repositories]] checkouts to
	// materialize into the clean snapshot (see childRepoSeeds). Ignored when
	// ContainerSeed is zero.
	ContainerSeedChildren []ChildRepoSeed
	// ResumeMode, when true, sets resume=true on all ExecuteStep messages so
	// that the in-container agent continues its previous LLM conversation.
	ResumeMode bool
	// OnContainerStart is called after a container starts with (containerID).
	OnContainerStart func(containerID string)
	// ParkedContainerID/ParkedImage configure this executor to resume a
	// parked run: the container workflow whose ContainerID() matches
	// ParkedContainerID starts from ParkedImage instead of a fresh container.
	// Leave both empty for normal (non-resume) execution.
	ParkedContainerID string
	ParkedImage       string
	// ParkedImageName is the image name the parked container ran (the
	// third part of its pool key); see DaemonExecutor.parkedImageName.
	ParkedImageName string
	// WorkspaceSyncer copies /workspace between image containers of one
	// container id. Nil uses NewWorkspaceSyncer(Pool).
	WorkspaceSyncer WorkspaceSyncer
	// ExtractResults extracts a container sub-workflow's workspace into its
	// worktree branch. Nil uses docker.ExtractResults; tests without Docker
	// substitute their own.
	ExtractResults func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error)
	// ImageKV overrides the KV a templated container { image } resolves
	// `{{ $key }}` against. Nil reads this run's KV (Store, TaskID,
	// AttemptID and the host run). A resume sets it to the resumed run's
	// KV, since its new attempt has none of its own.
	ImageKV ports.KVReader
	// KeepContainer is the run's --keep-container flag. Containers, and the
	// services of workflows that declare them, outlive a successful run.
	KeepContainer bool
}

// NewDaemonExecutor creates a DaemonExecutor from the given config.
func NewDaemonExecutor(cfg DaemonExecutorConfig) *DaemonExecutor {
	syncer := cfg.WorkspaceSyncer
	if syncer == nil {
		syncer = NewWorkspaceSyncer(cfg.Pool)
	}
	extract := cfg.ExtractResults
	if extract == nil {
		extract = func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			return extractResultsFn(ctx, opts)
		}
	}
	return &DaemonExecutor{
		hostExec:              cfg.HostExec,
		pool:                  cfg.Pool,
		store:                 cfg.Store,
		logStore:              cfg.LogStore,
		captures:              cfg.Captures,
		logBroadcast:          cfg.LogBroadcast,
		projectDir:            cfg.ProjectDir,
		taskID:                cfg.TaskID,
		attemptID:             cfg.AttemptID,
		image:                 cfg.Image,
		allWFs:                cfg.AllWFs,
		modules:               cfg.Modules,
		containerSeed:         cfg.ContainerSeed,
		containerSeedChildren: cfg.ContainerSeedChildren,
		containerSeedDirs:     make(map[string]string),
		containerSeedCleanups: make(map[string]func()),
		containerSeedTried:    make(map[string]bool),
		resumeMode:            cfg.ResumeMode,
		onContainerStart:      cfg.OnContainerStart,
		worktrees:             make(map[string][]repoWorktree),
		parkedContainerID:     cfg.ParkedContainerID,
		parkedImage:           cfg.ParkedImage,
		parkedImageName:       cfg.ParkedImageName,
		workspaceSyncer:       syncer,
		workspaceOwners:       make(map[string]string),
		extractResults:        extract,
		imageKV:               cfg.ImageKV,
		keepContainer:         cfg.KeepContainer,
	}
}

// containerProjectDir returns the directory that should seed the container
// copy for wf. When containerSeed is set, it lazily materializes (and
// memoizes) a clean git snapshot at that state and returns it instead of the
// live projectDir — see the ContainerSeed doc comment for why. The snapshot
// includes only the nested [[repositories]] checkouts the attempt selected;
// snapshots are memoized per repo-set.
// Falls back to the live projectDir when no seed was configured, or when
// snapshot creation fails (logged, not fatal — mirrors the same fallback
// used for top-level container runs in launchAndTrack).
func (d *DaemonExecutor) containerProjectDir(ctx context.Context, wf *domain.Workflow) string {
	if d.containerSeed.SHA == "" || listsRootRepo(d.containerSeedChildren) {
		return d.projectDir
	}
	var names []string
	if sel, err := d.attemptRepoSelection(ctx); err == nil {
		names = sel.CopyNames()
	}
	key := "*" // nil names → all repos
	if names != nil {
		key = strings.Join(names, ",")
	}
	// History is part of the memo key: a full-history workflow must not
	// reuse a shallow snapshot (or the reverse).
	history := domain.GitHistoryShallow
	if wf != nil {
		history = wf.ResolveGitHistory()
	}
	key += "|" + history
	if d.containerSeedTried == nil { // executors built without NewDaemonExecutor (tests)
		d.containerSeedDirs = make(map[string]string)
		d.containerSeedCleanups = make(map[string]func())
		d.containerSeedTried = make(map[string]bool)
	}
	if !d.containerSeedTried[key] {
		d.containerSeedTried[key] = true
		children := filterChildSeeds(d.containerSeedChildren, names)
		domain.StartTimerFrom(ctx).Begin(domain.PhaseSnapshot) // closed by the pool's SessionFor
		dir, cleanup, err := materializeCleanSnapshot(ctx, d.projectDir, d.containerSeed, children, history)
		if err != nil {
			log.Printf("daemon executor: clean snapshot of %s at %s (repos=%s) failed, falling back to live tree: %v", d.projectDir, d.containerSeed.SHA, key, err)
		} else {
			d.containerSeedDirs[key] = dir
			d.containerSeedCleanups[key] = cleanup
		}
	}
	if dir := d.containerSeedDirs[key]; dir != "" {
		return dir
	}
	return d.projectDir
}

// Ensure DaemonExecutor satisfies engine.StepExecutor and
// engine.WorkflowStepTimeoutResolver.
var _ engine.StepExecutor = (*DaemonExecutor)(nil)
var _ engine.WorkflowStepTimeoutResolver = (*DaemonExecutor)(nil)

// Package-level hooks so tests can stub out the docker extract functions
// without standing up real containers or git operations.
var (
	prepareExtractWorktreeFn = docker.PrepareExtractWorktree
	extractResultsFn         = docker.ExtractResults
)

// Close cleans up all container pool entries used by this executor. Successful
// containers are stopped and removed; failed containers are stopped but kept
// for debugging. Pre-created extraction worktrees follow the same policy:
// removed on success, kept on failure. Must be called after the host workflow
// finishes.
func (d *DaemonExecutor) Close(succeeded bool) {
	if d.closed {
		return
	}
	d.closed = true
	for _, cleanup := range d.containerSeedCleanups {
		if cleanup != nil {
			cleanup()
		}
	}
	if d.pool == nil {
		return
	}
	for key := range d.poolKeys {
		d.cleanupPoolKey(d.cleanupCtx(), key, succeeded)
	}
	ctx := context.Background()
	if d.keptContainer {
		d.updateHostRun(ctx, func(run *domain.Run) bool {
			if run.ContainerKept {
				return false
			}
			run.ContainerKept = true
			return true
		})
	}
	if succeeded {
		for key, repos := range d.worktrees {
			for _, p := range repos {
				removeExtractWorktree(ctx, p.Repo.Path, p.Worktree, false)
			}
			delete(d.worktrees, key)
		}
	}
}

// cleanupPoolKey releases the pool session for key. The pool removes the
// container on success and stops-but-keeps it otherwise (for debugging), so
// a non-succeeded cleanup of a key that still holds a live session leaves a
// kept container behind — remembered in keptContainer for Close to record
// on the host run. A key whose session was already torn down (parked, or
// cleaned up earlier on a sub-workflow failure) is a no-op in the pool and
// keeps nothing new.
func (d *DaemonExecutor) cleanupPoolKey(ctx context.Context, key string, succeeded bool) {
	_, live := d.sessionContainers[key]
	if err := d.pool.CleanupAttempt(ctx, key, d.keepContainer, succeeded); err != nil {
		log.Printf("daemon executor: cleanup pool key %s: %v", key, err)
	}
	if live && (!succeeded || d.keepContainer) {
		d.keptContainer = true
	}
	delete(d.sessionContainers, key)
}

// imageKVReader returns the KV a templated container { image } resolves
// against: d.imageKV when set, else this run's KV through host.NewKVReader
// (the reader host prompt templates use), scoped to the task, attempt and
// host run — where a host step's `cloche set` writes. Nil (every key unset)
// when the executor has no store or task.
func (d *DaemonExecutor) imageKVReader() ports.KVReader {
	if d.imageKV != nil {
		return d.imageKV
	}
	if d.store == nil || d.taskID == "" {
		return nil
	}
	return host.NewKVReader(d.store, d.taskID, d.attemptID, d.kvRunID())
}

// imageSpecFor resolves the image step runs in: the step's container
// { image } when set, else its workflow's (see stepImageRef), with any
// `{{ $key }}` substituted from the run's KV (imageKVReader), against
// d.image (the project's default image) as a declared image or a raw
// reference. An unset KV key is an error (resolveImageTemplate).
func (d *DaemonExecutor) imageSpecFor(ctx context.Context, wf *domain.Workflow, step *domain.Step) (ports.ImageSpec, error) {
	ref, err := resolveImageTemplate(ctx, stepImageRef(wf, step, d.allWFs), d.imageKVReader())
	if err != nil {
		return ports.ImageSpec{}, err
	}
	return images.ResolveProject(d.projectDir, d.image, ref), nil
}

// workflowPoolKey is the pool key of wf's workflow-level image. When that
// image is templated on an unset KV key, the key names the unresolved value
// instead: no container is ever started under it, because every step that
// would run in that image fails first in executeContainerStep.
func (d *DaemonExecutor) workflowPoolKey(ctx context.Context, wf *domain.Workflow) string {
	spec, err := d.imageSpecFor(ctx, wf, nil)
	if err != nil {
		return containerPoolKey(d.attemptID, wf.ContainerID(), stepImageRef(wf, nil, d.allWFs))
	}
	return containerPoolKey(d.attemptID, wf.ContainerID(), poolImageName(spec))
}

// workspaceSlot names containerID's workspace within this attempt:
// "<attempt>:<container id>". It keys workspaceOwners and worktrees.
func (d *DaemonExecutor) workspaceSlot(containerID string) string {
	return d.attemptID + ":" + containerID
}

// extractionKey is the pool key extraction reads for wf's container id: the
// workspace owner (the container that ran its latest step), or the
// workflow-level key before any step ran.
func (d *DaemonExecutor) extractionKey(ctx context.Context, wf *domain.Workflow) string {
	if key, ok := d.workspaceOwners[d.workspaceSlot(wf.ContainerID())]; ok {
		return key
	}
	return d.workflowPoolKey(ctx, wf)
}

// WorkspaceOwner returns the pool key of the container that holds
// containerID's current workspace in this attempt, or "" before any of its
// steps ran.
func (d *DaemonExecutor) WorkspaceOwner(containerID string) string {
	return d.workspaceOwners[d.workspaceSlot(containerID)]
}

// trackPoolKey remembers key so Close cleans it up.
func (d *DaemonExecutor) trackPoolKey(key string) {
	if d.poolKeys == nil {
		d.poolKeys = make(map[string]bool)
	}
	d.poolKeys[key] = true
}

// containerPoolKeys returns every tracked pool key (one per image) of
// containerID in this attempt.
func (d *DaemonExecutor) containerPoolKeys(containerID string) []string {
	var keys []string
	for key := range d.poolKeys {
		if att, cid, _ := splitPoolKey(key); att == d.attemptID && cid == containerID {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// recordSessionContainer notes the container backing a pool key and
// persists it on the host run so run readers (the console's run detail and
// containers dashboard, cloche status/stop) can see which container a host
// run is driving. Pool sessions are reused across sub-workflows sharing a
// container.id, so the row is only rewritten when the ID actually changes.
func (d *DaemonExecutor) recordSessionContainer(ctx context.Context, poolKey, containerID string) {
	if d.sessionContainers == nil {
		d.sessionContainers = make(map[string]string)
	}
	d.sessionContainers[poolKey] = containerID
	d.updateHostRun(ctx, func(run *domain.Run) bool {
		if run.ContainerID == containerID {
			return false
		}
		run.ContainerID = containerID
		return true
	})
}

// updateHostRun applies mutate to a fresh copy of the host run row and
// writes it back when mutate reports a change. Read-modify-write on the
// live row rather than a cached struct, since the host runner and the
// AgentSession handler update the same row concurrently.
func (d *DaemonExecutor) updateHostRun(ctx context.Context, mutate func(*domain.Run) bool) {
	if d.store == nil || d.hostExec == nil || d.hostExec.HostRunID == "" {
		return
	}
	run, err := d.store.GetRun(ctx, d.hostExec.HostRunID)
	if err != nil || run == nil {
		return
	}
	if !mutate(run) {
		return
	}
	if err := d.store.UpdateRun(ctx, run); err != nil {
		log.Printf("daemon executor: updating host run %s: %v", run.ID, err)
	}
}

// repoWorktree pairs a resolved repo with the extract worktree+branch the
// daemon prepared in that repo's git dir. BaseSHA is the commit the worktree
// was branched from; extraction must reuse it rather than re-resolving, since
// the repo's HEAD can move while the container runs (e.g. an intent scan
// committing scan state) and the container's copy only has history up to the
// SHA it started from.
type repoWorktree struct {
	Repo     resolvedRepo
	Worktree docker.ExtractWorktree
	BaseSHA  string
}

// removeExtractWorktree removes a pre-created extraction worktree. The
// extraction branch holds the run's committed results and is what downstream
// steps (merge-to-base, finalize, cleanup-run.sh) consume, so it is only
// deleted when deleteBranch is set — i.e. when the branch never carried
// results (rollback of a failed prepare). Deleting it on a successful run
// raced with those consumers and orphaned the extraction commit. The git
// commands run with cwd = repoDir, which must be the repo
// whose git tracks the branch/worktree (the wrapper-project root for legacy
// single-tree mode, or a per-repo path for multi-repo). Best-effort: errors
// are logged but not returned.
func removeExtractWorktree(ctx context.Context, repoDir string, wt docker.ExtractWorktree, deleteBranch bool) {
	rmCmd := exec.CommandContext(ctx, "git", "worktree", "remove", "--force", wt.Dir)
	rmCmd.Dir = repoDir
	if out, err := rmCmd.CombinedOutput(); err != nil {
		log.Printf("daemon executor: git worktree remove %s: %s: %v", wt.Dir, out, err)
	}
	if deleteBranch && wt.Branch != "" {
		brCmd := exec.CommandContext(ctx, "git", "branch", "-D", wt.Branch)
		brCmd.Dir = repoDir
		if out, err := brCmd.CombinedOutput(); err != nil {
			log.Printf("daemon executor: git branch -D %s: %s: %v", wt.Branch, out, err)
		}
	}
}

// WorkflowStepTimeout implements engine.WorkflowStepTimeoutResolver. It
// derives a default timeout for a workflow_name dispatch step with no
// explicit `timeout` config by summing the target workflow's own step
// timeouts (domain.Workflow.SumStepTimeouts, a worst-case-sequential upper
// bound) plus a fixed dispatch overhead, instead of the single leaf-step
// default the engine would otherwise apply to the whole sub-workflow run.
func (d *DaemonExecutor) WorkflowStepTimeout(step *domain.Step) (time.Duration, bool) {
	targetWF, ok := d.allWFs[step.Config["workflow_name"]]
	if !ok {
		return 0, false
	}
	return targetWF.SumStepTimeouts(engine.DefaultStepTimeout) + domain.WorkflowStepTimeoutOverhead, true
}

func (d *DaemonExecutor) resolver() *module.Resolver {
	return &module.Resolver{Registry: d.modules, Project: d.allWFs, Builtin: builtin.Lookup}
}

// SetHostExecutor replaces the host executor with a fully-configured one.
// Implements engine.HostExecutorConfigurer.
func (d *DaemonExecutor) SetHostExecutor(exec engine.StepExecutor) {
	if he, ok := exec.(*host.Executor); ok {
		d.hostExec = he
	}
}

// Execute routes the step to the appropriate executor based on workflow location.
func (d *DaemonExecutor) Execute(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	// workflow_name steps are handled at the daemon level regardless of which
	// workflow they appear in.
	if step.Type == domain.StepTypeWorkflow {
		return d.executeWorkflowStep(ctx, step)
	}

	wf, ok := engine.WorkflowFromContext(ctx)
	if !ok {
		return domain.StepResult{}, fmt.Errorf("daemon executor: no workflow in context for step %q", step.Name)
	}

	ctx, step = d.prepareModuleStep(ctx, step, wf)

	if wf.Location == domain.LocationHost {
		return d.hostExec.Execute(ctx, step)
	}

	return d.executeContainerStep(ctx, step, wf)
}

// prepareModuleStep applies module path semantics to a leaf step: file()
// references in a module workflow resolve against the module root, and
// CLOCHE_MODULE_DIR is set to the module's host path (host workflows) or
// /workspace path (container workflows). On the host the env travels in ctx;
// in a container it is handed to the agent as "env.NAME" step config. The
// step is cloned, never mutated. Env from a caller's `with` block is
// forwarded to container steps the same way.
func (d *DaemonExecutor) prepareModuleStep(ctx context.Context, step *domain.Step, wf *domain.Workflow) (context.Context, *domain.Step) {
	callEnv := module.EnvFromContext(ctx)
	mod := d.modules.ModuleFor(wf)
	container := wf.Location != domain.LocationHost
	if mod == nil && (!container || len(callEnv) == 0) {
		return ctx, step
	}

	clone := *step
	clone.Config = make(map[string]string, len(step.Config)+len(callEnv)+1)
	for k, v := range step.Config {
		if mod != nil {
			v = mod.ResolveFileRef(v, d.projectDir, container)
		}
		clone.Config[k] = v
	}
	if container {
		for k, v := range callEnv {
			clone.Config[module.StepEnvPrefix+k] = v
		}
		if mod != nil {
			clone.Config[module.StepEnvPrefix+module.ModuleDirEnv] = mod.ContainerDir(d.projectDir)
		}
	} else {
		ctx = module.WithEnv(ctx, map[string]string{module.ModuleDirEnv: mod.Dir})
	}
	return ctx, &clone
}

func (d *DaemonExecutor) kvRunID() string {
	if d.hostExec != nil {
		return d.hostExec.HostRunID
	}
	return ""
}

func (d *DaemonExecutor) kvGet(ctx context.Context, key string) (string, bool) {
	if d.store == nil || d.taskID == "" {
		return "", false
	}
	v, ok, err := d.store.GetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), key)
	if err != nil {
		return "", false
	}
	return v, ok
}

// envIsSet reports whether env var name is visible to a child run: set on the
// call (`with env.X`), inherited from an enclosing call, or present in the
// daemon's or the host executor's environment.
func (d *DaemonExecutor) envIsSet(ctx context.Context, callEnv map[string]string, name string) bool {
	if _, ok := callEnv[name]; ok {
		return true
	}
	if _, ok := module.EnvFromContext(ctx)[name]; ok {
		return true
	}
	if _, ok := os.LookupEnv(name); ok {
		return true
	}
	if d.hostExec != nil {
		prefix := name + "="
		for _, ev := range d.hostExec.ExtraEnv {
			if strings.HasPrefix(ev, prefix) {
				return true
			}
		}
	}
	return false
}

// startCall seeds the child's KV and env from the step's `with` block, then
// checks the callee's contract inputs. A non-nil error is a contract error
// and the child must not start. The returned env is the env to hand to the
// child run: the resolved bind's settings overlaid by the `with` env.
func (d *DaemonExecutor) startCall(ctx context.Context, step *domain.Step, slot string, callee *domain.Workflow, bindEnv map[string]string) (map[string]string, error) {
	kv, withEnv := module.SeedWith(step.With, func(key string) (string, bool) { return d.kvGet(ctx, key) })
	// Bind settings sit under the step's own `with` env.
	env := module.MergeEnv(bindEnv, withEnv)
	if d.store != nil && d.taskID != "" {
		for k, v := range kv {
			if err := d.store.SetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), k, v); err != nil {
				return env, fmt.Errorf("with: setting kv:%s: %w", k, err)
			}
		}
	}
	err := module.CheckInputs(slot, callee.Contract,
		func(k string) bool { _, ok := d.kvGet(ctx, k); return ok },
		func(n string) bool { return d.envIsSet(ctx, env, n) },
	)
	return env, err
}

// finishCall runs after a child ends in done: it verifies the callee's out:
// keys and copies `from out.<key>` entries into the caller's names.
func (d *DaemonExecutor) finishCall(ctx context.Context, step *domain.Step, slot string, callee *domain.Workflow) error {
	if d.store == nil || d.taskID == "" {
		return nil
	}
	has := func(k string) bool { _, ok := d.kvGet(ctx, k); return ok }
	if err := module.CheckOutputs(slot, callee.Contract, has); err != nil {
		return err
	}
	for _, e := range step.With {
		if e.Source != domain.WithOut || e.Env {
			continue
		}
		v, ok := d.kvGet(ctx, e.Value)
		if !ok {
			return fmt.Errorf("contract: %s with %s from out.%s: child did not write %s", slot, e.Key, e.Value, e.Value)
		}
		if err := d.store.SetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), e.Key, v); err != nil {
			return fmt.Errorf("with: setting kv:%s: %w", e.Key, err)
		}
	}
	return nil
}

// contractFailed reports a contract error against the calling step: it is
// logged, recorded under the contract_error KV key, and the step fails.
func (d *DaemonExecutor) contractFailed(ctx context.Context, step *domain.Step, err error) domain.StepResult {
	log.Printf("daemon executor: step %q: %v", step.Name, err)
	if d.store != nil && d.taskID != "" {
		_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), "contract_error", err.Error())
	}
	return domain.StepResult{Result: "fail"}
}

// executeWorkflowStep looks up the target workflow by name, then runs it as a
// sub-workflow using this same executor, mapping the final state to a step result.
// For container sub-workflows, it pre-creates a shared extraction worktree and
// branch on first encounter of a pool key (so multiple sub-workflows that reuse
// the same container.id share one worktree), extracts the container workspace
// into it after the sub-workflow completes, and sets child_run_id / child_branch
// in the KV store so downstream merge steps can find the result.
func (d *DaemonExecutor) executeWorkflowStep(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	targetName := step.Config["workflow_name"]
	if targetName == "" {
		return domain.StepResult{}, fmt.Errorf("workflow step %q missing workflow_name config", step.Name)
	}
	if d.haltDispatch != nil {
		if err := d.haltDispatch.Err(); err != nil {
			return domain.StepResult{}, fmt.Errorf("workflow step %q: run stopped: %w", step.Name, err)
		}
	}

	// Resolve the slot through the bind scopes of the call stack carried by
	// ctx, then push this call's frame so the child run (host or container)
	// and everything it calls resolve beneath it.
	parentWF, _ := engine.WorkflowFromContext(ctx)
	var frame module.Frame
	if parentWF != nil {
		frame = d.modules.FrameFor(parentWF, step)
	} else {
		frame = module.Frame{Step: step.Name}
	}
	stack := module.StackFromContext(ctx).Push(frame)
	resolved, err := d.resolver().ResolveSlot(stack, targetName)
	if err != nil {
		return domain.StepResult{}, fmt.Errorf("workflow step %q: %w", step.Name, err)
	}
	targetWF := resolved.Workflow
	ctx = module.WithStack(ctx, stack)

	// Seed the child's KV/env from `with` and enforce contract inputs before
	// anything starts.
	callEnv, contractErr := d.startCall(ctx, step, targetName, targetWF, resolved.Env)
	if contractErr != nil {
		return d.contractFailed(ctx, step, contractErr), nil
	}
	ctx = module.WithEnv(ctx, callEnv)

	// Generate a run ID for the child workflow.
	childRunID := domain.GenerateRunID(targetName, d.attemptID)

	log.Printf("daemon executor: running sub-workflow %q for step %q (childRunID=%s)", targetName, step.Name, childRunID)

	// For container sub-workflows, register a deferred cleanup on failure so
	// the container is stopped if eng.Run returns an error (e.g. context
	// cancellation, daemon restart). On success the container stays in the pool
	// so subsequent sub-workflows sharing the same container.id can reuse it.
	// Final cleanup of successful containers happens in Close().
	succeeded := false
	var slot string
	if targetWF.Location == domain.LocationContainer && d.pool != nil {
		// Extraction worktrees belong to the container id, not to one of its
		// per-image containers: every image's steps edit the same
		// workspace, and extraction reads whichever container owns it last
		// (see extractionKey and executeContainerStep).
		slot = d.workspaceSlot(targetWF.ContainerID())
		d.trackPoolKey(d.workflowPoolKey(ctx, targetWF))
		for _, key := range d.containerPoolKeys(targetWF.ContainerID()) {
			delete(d.sessionErrs, key)
		}
		defer func() {
			if !succeeded {
				// Not ctx: the original ctx may already be cancelled.
				for _, key := range d.containerPoolKeys(targetWF.ContainerID()) {
					d.cleanupPoolKey(d.cleanupCtx(), key, false)
				}
			}
		}()

		// A bad repo list fails the step before anything starts, through the
		// workflow's own fail wiring, so the user can correct the task.
		if _, err := d.attemptRepoSelection(ctx); err != nil {
			log.Printf("daemon executor: step %q: %v", step.Name, err)
			if d.store != nil && d.taskID != "" {
				_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), domain.RepoErrorKey, err.Error())
			}
			return domain.StepResult{Result: "fail"}, nil
		}

		// Pre-create the extraction worktree+branch for this container id on
		// the first sub-workflow that uses it. Subsequent sub-workflows reusing
		// the same container share these same worktrees — each extraction adds
		// a commit to the shared branch (one per repo).
		// A DRA never changes code, so a DRA container has nothing to extract.
		if _, exists := d.worktrees[slot]; !exists && targetWF.Config["container.profile"] != "dra" {
			if err := d.prepareExtractWorktrees(ctx, slot, targetWF); err != nil {
				log.Printf("daemon executor: prepare extract worktrees: %v", err)
			}
		}
	}

	eng := engine.New(d)
	// For host sub-workflows attach a lightweight status handler so the inner
	// steps' events (start, output, completion) are broadcast live to the
	// parent run's log stream, can be read back from full.log, and — same as
	// top-level host steps — have their token usage persisted against the
	// host run (see innerHostStatusHandler.OnStepComplete; without this,
	// steps inside a nested host sub-workflow never show up in
	// GetStatus/GetUsage at all, undercounting per-task/per-agent totals).
	if targetWF.Location == domain.LocationHost && d.hostExec != nil && d.hostExec.HostRunID != "" {
		eng.SetStatusHandler(&innerHostStatusHandler{
			logBroadcast: d.logBroadcast,
			captures:     d.captures,
			hostRunID:    d.hostExec.HostRunID,
			outputDir:    filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID),
		})
	}

	// Resuming a parked run: this sub-workflow is the one whose container was
	// parked. Preload results for its inner steps that completed before the
	// parked one (recorded on the host run — the AgentSession handler records
	// every inner step against the host run ID regardless of nesting level),
	// so the engine fast-forwards to the parked step and re-dispatches only
	// that one (resume=true is set executor-wide, see resumeMode).
	if d.parkedImage != "" && d.parkedContainerID == targetWF.ContainerID() && d.store != nil && d.hostExec != nil && d.hostExec.HostRunID != "" {
		if hostRun, err := d.store.GetRun(ctx, d.hostExec.HostRunID); err == nil {
			innerStep, _, _ := d.store.GetContextKey(ctx, d.taskID, d.attemptID, d.hostExec.HostRunID, "_help.park_inner_step")
			if innerStep != "" {
				eng.SetPreloadedResults(host.BuildPreloadedResults(hostRun, targetWF, innerStep))
			}
		}
	}

	run, err := eng.Run(ctx, targetWF)
	if err != nil {
		// eng.Run wraps any ctx.Done() cause (deadline or explicit
		// cancellation) uniformly as "workflow cancelled", so the returned
		// err can't distinguish them — check the context we passed in
		// instead. A DeadlineExceeded ctx.Err() here means this dispatch
		// step's own timeout fired (see engine.go's "killed by timeout" log
		// for the effective duration), as opposed to an unrelated
		// cancellation or execution failure inside the child workflow. Report
		// it via the "timeout" wire (declared on every step by the DSL
		// parser, see internal/dsl/parser.go) rather than lumping it into
		// "fail", so it isn't misread as a hung agent or unrelated crash
		// (cloche manager run zdye-tune).
		result := "fail"
		if ctx.Err() == context.DeadlineExceeded {
			result = "timeout"
		}
		log.Printf("daemon executor: sub-workflow %q failed: %v", targetName, err)
		// Even on error (e.g. context timeout), try to extract container logs so
		// they are accessible for post-mortem investigation. The original ctx may
		// already be cancelled, so use a background context. Only attempt
		// extraction if a session actually exists (i.e. the container started
		// before the failure).
		if targetWF.Location == domain.LocationContainer && d.pool != nil {
			if session := d.pool.GetSession(d.extractionKey(d.cleanupCtx(), targetWF)); session != nil {
				bgCtx := context.Background()
				d.extractContainerLogs(bgCtx, session.ContainerID, step.Name)
				// A stopped or timed-out run's container did not exit on its
				// own; asking would wait out exitRecordWait and delay the stop.
				if ctx.Err() == nil {
					d.appendContainerExitLog(bgCtx, session, step.Name)
				}
				if d.logStore != nil && d.hostExec != nil && d.hostExec.HostRunID != "" {
					subDir := filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID, step.Name)
					d.indexSubworkflowLogs(bgCtx, d.hostExec.HostRunID, subDir)
				}
			} else {
				d.writeSessionErrLog(d.extractionKey(d.cleanupCtx(), targetWF), step.Name)
			}
		}
		return domain.StepResult{Result: result}, nil
	}

	if run.State == domain.RunStateParked {
		// Propagate the suspension up to whatever engine is driving this
		// step (the top-level engine for a host workflow, or another nested
		// one). The container was already committed/stopped/cleaned up by
		// executeContainerStep's handling of the parked StepResult, so
		// succeeded stays false and the deferred cleanup above is a no-op
		// (CleanupAttempt already removed the pool bookkeeping for poolKey).
		return domain.StepResult{Result: domain.StepParked}, nil
	}

	succeeded = run.State == domain.RunStateSucceeded
	resultLabel := "failed"
	if succeeded {
		resultLabel = "succeeded"
	}

	// For host sub-workflows, aggregate inner step logs into <step.Name>.log so
	// the outer hostStatusHandler.OnStepComplete can read them and append them
	// to the parent run's full.log.
	if targetWF.Location == domain.LocationHost {
		d.aggregateHostSubWorkflowLogs(step.Name, run)
	}

	// For container sub-workflows, extract the workspace into the pre-created
	// worktree and copy logs to the host log directory.
	if targetWF.Location == domain.LocationContainer {
		// Extract from the workspace owner: the container that ran this
		// container id's latest step, whichever image it uses.
		// GetSession, not SessionFor: when the container never gave an agent
		// session there is nothing to extract, and SessionFor would start a
		// new container from an empty config.
		ownerKey := d.extractionKey(ctx, targetWF)
		var session *docker.ContainerSession
		if d.pool != nil {
			session = d.pool.GetSession(ownerKey)
		}
		if session == nil {
			log.Printf("daemon executor: no container session for %s to extract from", ownerKey)
			d.writeSessionErrLog(ownerKey, step.Name)
		}

		prepared, hasWorktrees := d.worktrees[slot]
		if hasWorktrees && session != nil {
			authorName, authorEmail := resolveGitIdentity(d.projectDir)
			var touchedRepos []string
			for _, p := range prepared {
				log.Printf("daemon executor: extracting results for repo %q to branch %s", p.Repo.Name, p.Worktree.Branch)
				if _, err := d.extractResults(ctx, docker.ExtractOptions{
					ContainerID:      session.ContainerID,
					WorktreeDir:      p.Worktree.Dir,
					Branch:           p.Worktree.Branch,
					BaseSHA:          p.BaseSHA,
					RunID:            childRunID,
					WorkflowName:     targetName,
					Result:           resultLabel,
					ContainerSubPath: p.Repo.SubPath,
					AuthorName:       authorName,
					AuthorEmail:      authorEmail,
					ProjectDir:       d.projectDir,
				}); err != nil {
					log.Printf("daemon executor: failed to extract results for repo %q: %v", p.Repo.Name, err)
				} else {
					log.Printf("daemon executor: branch %s in %s updated", p.Worktree.Branch, p.Repo.Path)
					if p.Repo.Name != "" {
						touchedRepos = append(touchedRepos, p.Repo.Name)
					}
				}
			}
			// Rule (c) of domain.ResolveRunRepositories: a successfully
			// extracted repo is proof the enclosing host run touched it,
			// even when the sub-workflow declares no repos of its own.
			if len(touchedRepos) > 0 && d.hostExec != nil && d.hostExec.HostRunID != "" {
				d.recordTouchedRepositories(ctx, d.hostExec.HostRunID, touchedRepos)
			}
		}

		// Extract container output logs to the host log directory so that
		// the host status handler can read them (it looks for <step>.log)
		// and they survive container cleanup.
		if session != nil {
			d.extractContainerLogs(ctx, session.ContainerID, step.Name)
			if !succeeded {
				d.appendContainerExitLog(ctx, session, step.Name)
			}
			if d.logStore != nil && d.hostExec != nil && d.hostExec.HostRunID != "" {
				subDir := filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID, step.Name)
				d.indexSubworkflowLogs(ctx, d.hostExec.HostRunID, subDir)
			}
		}

		// Set child_run_id (latest child) so existing host steps still have
		// a run handle to work with.
		if d.store != nil && d.taskID != "" {
			var kvRunID string
			if d.hostExec != nil {
				kvRunID = d.hostExec.HostRunID
			}
			_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, kvRunID, "child_run_id", childRunID)
		}

		// Note: CleanupAttempt is called by the deferred function above.
	}

	if succeeded {
		if err := d.finishCall(ctx, step, targetName, targetWF); err != nil {
			return d.contractFailed(ctx, step, err), nil
		}
		return domain.StepResult{Result: "success"}, nil
	}
	return domain.StepResult{Result: "fail"}, nil
}

// resolveRepoBaseSHA picks the git SHA the extract worktree for a particular
// repo should be branched from. Sub-workflows often pick their own base at
// runtime (e.g. vertical's per-layer base = the previously-merged layer's
// branch), so the host's HEAD is the wrong default — we use it only as a last
// resort.
//
// Lookup order:
//  1. current_base_branch KV at the host run's scope (set by host steps that
//     pick a branch — e.g. vertical-pick-layer.sh), resolved against repoDir.
//  2. repoDir's HEAD.
//
// Branch names are resolved against either the local branch or its origin
// remote-tracking ref (since freshly pushed branches may not have a local
// tracking branch on the host).
func (d *DaemonExecutor) resolveRepoBaseSHA(ctx context.Context, repoDir string) string {
	if d.store != nil && d.taskID != "" {
		var hostRunID string
		if d.hostExec != nil {
			hostRunID = d.hostExec.HostRunID
		}
		val, found, _ := d.store.GetContextKey(ctx, d.taskID, d.attemptID, hostRunID, "current_base_branch")
		if found && val != "" {
			if sha := gitResolveRef(repoDir, val); sha != "" {
				return sha
			}
			log.Printf("daemon executor: current_base_branch=%q could not be resolved in %s; falling back to HEAD", val, repoDir)
		}
	}
	return gitHEAD(repoDir)
}

// recordTouchedRepositories appends repoNames to hostRunID's persisted
// Repositories set (rule c of domain.ResolveRunRepositories), deduping
// against whatever's already recorded. A no-op if the run can't be loaded
// (e.g. SkipRunRecord) or nothing new was touched.
func (d *DaemonExecutor) recordTouchedRepositories(ctx context.Context, hostRunID string, repoNames []string) {
	if d.store == nil {
		return
	}
	run, err := d.store.GetRun(ctx, hostRunID)
	if err != nil {
		return
	}
	resolved := domain.ResolveRunRepositories(run.Repository, "", append(run.Repositories, repoNames...), nil)
	if len(resolved) == len(run.Repositories) {
		return // already recorded
	}
	run.Repositories = resolved
	if err := d.store.UpdateRun(ctx, run); err != nil {
		log.Printf("daemon executor: recording touched repositories %v for run %s: %v", repoNames, hostRunID, err)
	}
}

// prepareExtractWorktrees pre-creates one extraction worktree+branch per repo
// the workflow extracts into, recording them on the executor under key (the
// container id's workspaceSlot). Called once per container id, on the first
// sub-workflow that uses it. Writes
// child_branch:<repo> and child_repo_path:<repo> to the KV store so host-
// workflow scripts can iterate the branches. Also writes a comma-separated
// child_repos list and, for compatibility with single-repo / legacy scripts,
// the bare child_branch key when exactly one worktree was prepared.
func (d *DaemonExecutor) prepareExtractWorktrees(ctx context.Context, key string, wf *domain.Workflow) error {
	sel, err := d.attemptRepoSelection(ctx)
	if err != nil {
		return err
	}
	repos := sel.Extract

	branchSuffix := d.attemptID + "-" + wf.ContainerID()
	branchName := "cloche/" + branchSuffix

	var prepared []repoWorktree
	for _, r := range repos {
		baseSHA := d.resolveRepoBaseSHA(ctx, r.Path)
		if baseSHA == "" {
			rollbackWorktrees(ctx, prepared)
			return fmt.Errorf("could not resolve base SHA for repo %q at %s", r.Name, r.Path)
		}
		wt, prepErr := prepareExtractWorktreeFn(ctx, docker.PrepareOptions{
			ProjectDir: r.Path,
			BaseSHA:    baseSHA,
			TargetDir:  filepath.Join(r.Path, ".gitworktrees", "cloche", branchSuffix),
			Branch:     branchName,
		})
		if prepErr != nil {
			rollbackWorktrees(ctx, prepared)
			return fmt.Errorf("preparing worktree for repo %q: %w", r.Name, prepErr)
		}
		log.Printf("daemon executor: prepared extract worktree at %s on branch %s (repo=%q)", wt.Dir, wt.Branch, r.Name)
		prepared = append(prepared, repoWorktree{Repo: r, Worktree: wt, BaseSHA: baseSHA})
	}
	d.worktrees[key] = prepared
	d.writeRepoBranchKV(ctx, prepared)
	return nil
}

// rollbackWorktrees removes any worktrees that were prepared as part of a
// multi-repo prepare batch that subsequently failed. Best-effort.
// Calls removeExtractWorktree for each entry; errors are logged, not returned.
func rollbackWorktrees(ctx context.Context, prepared []repoWorktree) {
	for _, p := range prepared {
		removeExtractWorktree(ctx, p.Repo.Path, p.Worktree, true)
	}
}

// writeRepoBranchKV records the prepared extract branches in the KV store so
// host-workflow scripts can locate them. For each named repo, writes both
// child_branch:<name> (the branch) and child_repo_path:<name> (the absolute
// repo path). Writes child_repos as a comma-separated list of names for
// enumeration. When exactly one worktree was prepared (single-repo or legacy),
// also writes the bare child_branch key so scripts that haven't been migrated
// to per-repo keys continue to work.
func (d *DaemonExecutor) writeRepoBranchKV(ctx context.Context, prepared []repoWorktree) {
	if d.store == nil || d.taskID == "" {
		return
	}
	var kvRunID string
	if d.hostExec != nil {
		kvRunID = d.hostExec.HostRunID
	}
	var names []string
	for _, p := range prepared {
		if p.Repo.Name != "" {
			names = append(names, p.Repo.Name)
			_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, kvRunID, "child_branch:"+p.Repo.Name, p.Worktree.Branch)
			_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, kvRunID, "child_repo_path:"+p.Repo.Name, p.Repo.Path)
		}
	}
	if len(names) > 0 {
		_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, kvRunID, "child_repos", strings.Join(names, ","))
	}
	if len(prepared) == 1 {
		_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, kvRunID, "child_branch", prepared[0].Worktree.Branch)
	}
}

// seedIntentKV computes step's injected requirements block (see
// intent.Resolve) and writes it into run KV as "intent" before the step is
// dispatched, so the in-container prompt resolver's {{ $intent }}
// resolution and auto-prepend (internal/adapters/agents/prompt, shared with
// the host tier) find it through the existing grpcKVReader round-trip with
// no container/proto changes — this is what sidesteps the container's
// clean-git-snapshot seeding, since the daemon reads .cloche/intent/ from
// the host project dir. Opted out by workflow/step `intent_tracking =
// false` or config.toml's `intent.inject = "off"`; a project with no
// .cloche/intent/ directory gets no KV writes at all (intent.Resolve
// reports active=false). Best-effort: errors are logged, not returned, so a
// broken embedder or config never blocks a run.
func (d *DaemonExecutor) seedIntentKV(ctx context.Context, step *domain.Step, wf *domain.Workflow, hostRunID string) {
	if d.store == nil || d.taskID == "" {
		return
	}
	if wf.Config["intent_tracking"] == "false" || step.Config["intent_tracking"] == "false" {
		return
	}
	daemonCfg, err := config.Load(d.projectDir)
	if err != nil {
		log.Printf("daemon executor: loading config for intent injection: %v", err)
		return
	}
	if daemonCfg.Intent.Inject == "off" {
		return
	}

	// The retrieval query needs the task's text. Pipelines pass prompts as a
	// file path in KV (task_prompt_path — KV values are capped at 1 KB, so
	// the text itself never travels through KV); `cloche run --prompt`
	// writes .cloche/runs/<task-id>/prompt.txt instead. Without either, the
	// query is just "<step> <workflow>" and selection is the same for every
	// task (cloche-hbcv).
	taskDescription := taskTextForIntent(ctx, d.store, d.projectDir, d.taskID, d.attemptID, hostRunID)
	selectedRepos := attemptRepos(ctx, d.store, d.attemptID)
	query := intent.Query{
		TaskDescription: taskDescription,
		StepPromptName:  step.Name,
		WorkflowName:    wf.Name,
		Repos:           selectedRepos,
		RepoNames:       selectedRepos,
	}
	opts := intent.Options{TokenBudget: daemonCfg.Intent.TokenBudget}

	injection, active, err := intent.Resolve(ctx, d.projectDir, query, opts, daemonCfg.Intent.Embedder)
	if err != nil {
		log.Printf("ERROR intent: injection unavailable for project %s task %s step %q — the run continues without requirements: %v", d.projectDir, d.taskID, step.Name, err)
		return
	}
	if !active {
		return
	}
	if setErr := d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, "intent", injection.Block); setErr != nil {
		log.Printf("ERROR intent: seeding intent KV for project %s task %s step %q: %v", d.projectDir, d.taskID, step.Name, setErr)
	}
	key := fmt.Sprintf("%s:%s:intent", wf.Name, step.Name)
	if setErr := d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, key, strings.Join(injection.IDs, ",")); setErr != nil {
		log.Printf("ERROR intent: recording injected intent IDs for project %s task %s step %q: %v", d.projectDir, d.taskID, step.Name, setErr)
	}
	// IDs only — the block itself is KV content and is not logged.
	log.Printf("intent: injected %d requirement(s) into project %s task %s step %q: %s (task text: %d bytes)",
		len(injection.IDs), d.projectDir, d.taskID, step.Name, strings.Join(injection.IDs, ","), len(taskDescription))
}

// taskTextForIntent returns the task's prompt text for retrieval: the file
// named by the task_prompt_path KV key (project-relative or absolute) when
// a pipeline set one, else the prompt.txt `cloche run --prompt` writes, else
// empty.
func taskTextForIntent(ctx context.Context, store ports.RunStore, projectDir, taskID, attemptID, hostRunID string) string {
	if store != nil {
		if p, ok, _ := store.GetContextKey(ctx, taskID, attemptID, hostRunID, "task_prompt_path"); ok && p != "" {
			if !filepath.IsAbs(p) {
				p = filepath.Join(projectDir, p)
			}
			if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
				return string(data)
			}
		}
	}
	if data, err := os.ReadFile(runcontext.PromptPath(projectDir, taskID)); err == nil {
		return string(data)
	}
	return ""
}

// recordPromptRevisionKV is the container-tier counterpart of
// host.Executor.recordPromptRevisionKV: it records which prompt file (if
// any) this step's `prompt` config resolves to, and the git commit that
// last touched it in the host project dir as of dispatch time, so the
// ledger view can join container-step attempts to the prompt revision they
// ran with. Best-effort: failures are silently skipped.
func (d *DaemonExecutor) recordPromptRevisionKV(ctx context.Context, step *domain.Step, workflowName, hostRunID string) {
	if d.store == nil || d.taskID == "" {
		return
	}
	relPath, ok := promptrev.ResolveFile(step.Config["prompt"])
	if !ok {
		return
	}
	rev := promptrev.GitRevision(d.projectDir, relPath)
	if rev == "" {
		return
	}
	prefix := fmt.Sprintf("%s:%s", workflowName, step.Name)
	if setErr := d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, prefix+":prompt_file", relPath); setErr != nil {
		log.Printf("daemon executor: recording prompt file for step %q: %v", step.Name, setErr)
	}
	if setErr := d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, prefix+":prompt_rev", rev); setErr != nil {
		log.Printf("daemon executor: recording prompt revision for step %q: %v", step.Name, setErr)
	}
}

// executeContainerStep obtains a container session for the attempt (starting a
// new container if needed) and dispatches the step to the in-container agent.
func (d *DaemonExecutor) executeContainerStep(ctx context.Context, step *domain.Step, wf *domain.Workflow) (domain.StepResult, error) {
	if d.pool == nil {
		return domain.StepResult{}, fmt.Errorf("daemon executor: no container pool configured")
	}
	if d.attemptID == "" {
		return domain.StepResult{}, fmt.Errorf("daemon executor: attemptID not set for container step %q", step.Name)
	}

	// d.image is the project's default image; the step's container
	// { image } (else the workflow's) resolves against it to a declared
	// image (built by the pool when stale) or a raw reference (pulled when
	// missing, never built).
	spec, err := d.imageSpecFor(ctx, wf, step)
	if err != nil {
		// A templated image whose KV key is unset: fail the step before
		// any container is created.
		return domain.StepResult{}, fmt.Errorf("container step %q: %w", step.Name, err)
	}
	imageName := poolImageName(spec)

	// The pool key holds the workflow's container ID and the image, so
	// workflows sharing a container ID and image reuse one session within
	// an attempt, and each image of a container ID gets its own container.
	poolKey := containerPoolKey(d.attemptID, wf.ContainerID(), imageName)
	d.trackPoolKey(poolKey)

	var hostRunID string
	if d.hostExec != nil {
		hostRunID = d.hostExec.HostRunID
	}

	// One record per container start; the snapshot step (when it runs)
	// begins it, the pool and runtime add the later phases.
	ctx = domain.WithStartTimer(ctx, domain.NewStartTimer(nil))

	cfg := ports.ContainerConfig{
		Image:          spec.Tag,
		ImageSpec:      &spec,
		WorkflowName:   wf.Name,
		ProjectDir:     d.containerProjectDir(ctx, wf),
		HostProjectDir: d.projectDir,
		RunID:          hostRunID,
		TaskID:         d.taskID,
		AttemptID:      d.attemptID,
		NetworkAllow:   []string{"*"},
		GitHistory:     wf.ResolveGitHistory(),
		// Start agent in session mode (no workflow file argument) so it
		// connects to the daemon via gRPC and waits for ExecuteStep commands.
		Cmd: []string{"cloche-agent"},
	}
	if err := docker.ApplyProfile(&cfg, wf.Name, wf.Config); err != nil {
		return domain.StepResult{}, fmt.Errorf("container step %q: %w", step.Name, err)
	}
	// The workflow's service blocks start once per attempt (in the pool) on
	// the attempt's own network; their run-log lines go to the attempt log.
	if len(wf.Services) > 0 {
		cfg.Services = wf.Services
		cfg.Network = "cloche-" + d.attemptID
		cfg.KeepContainer = d.keepContainer
		cfg.ServiceImages = make(map[string]ports.ImageSpec, len(wf.Services))
		for _, svc := range wf.Services {
			cfg.ServiceImages[svc.Name] = images.ResolveProject(d.projectDir, d.image, svc.Image)
		}
		if d.taskID != "" {
			cfg.RunLogDir = filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID)
		}
	}
	// A DRA wake-up workflow names its DRA via `container { dra = "<name>" }`;
	// the runtime then mints the per-run DRA credential for the container.
	cfg.DRA = wf.Config["container.dra"]
	if cfg.DRA != "" {
		// The DRA's Claude Code session files outlive the run, so a later
		// wake-up can resume the named session.
		cfg.Volumes = append(cfg.Volumes, dra.VolumeName(d.projectDir, cfg.DRA)+":"+dra.SessionHome)
	}
	sel, selErr := d.attemptRepoSelection(ctx)
	if selErr != nil {
		return domain.StepResult{}, fmt.Errorf("container step %q: %w", step.Name, selErr)
	}
	cfg.ExcludePaths = sel.ExcludePaths()
	cfg.CopyOnly = sel.CopyOnly()
	cfg.RepoPaths = sel.NestedRepoPaths()
	if names := sel.CopyNames(); names != nil {
		cfg.Env = append(cfg.Env, domain.ReposEnvVar+"="+strings.Join(names, ","))
	}
	// Local-path modules outside the project are not in the copied project
	// root; copy them in where ContainerDir expects them.
	for _, m := range d.modules.ExternalModules(d.projectDir) {
		cfg.ExtraDirs = append(cfg.ExtraDirs, ports.ExtraDir{Src: m.Dir, Dst: m.ContainerRel(d.projectDir)})
	}
	// Hand the bind scope frames to the container run so anything resolved
	// beneath it sees the same binds as the host call stack.
	if stack := module.StackFromContext(ctx); len(stack) > 0 {
		if enc, err := module.EncodeStack(stack); err == nil {
			cfg.Env = append(cfg.Env, module.StackEnv+"="+enc)
		}
	}

	// Inject workflow-level `container { agent_command = ... }` and
	// `container { agent_args = ... }` into the step config so the in-container
	// cloche-agent's prompt adapter picks them up. Without this the adapter
	// falls back to its built-in default of ["claude"] regardless of what the
	// .cloche file declares. Step-level overrides win.
	if step.Config == nil {
		step.Config = map[string]string{}
	}
	if _, has := step.Config["agent_command"]; !has {
		if cmd := wf.Config["container.agent_command"]; cmd != "" {
			step.Config["agent_command"] = cmd
		}
	}
	if _, has := step.Config["agent_args"]; !has {
		if args := wf.Config["container.agent_args"]; args != "" {
			step.Config["agent_args"] = args
		}
	}

	var session *docker.ContainerSession
	if d.parkedImage != "" && d.parkedContainerID == wf.ContainerID() && (d.parkedImageName == "" || d.parkedImageName == imageName) {
		session, err = d.pool.StartFromImage(ctx, poolKey, d.parkedImage, cfg)
		if err != nil {
			return domain.StepResult{}, fmt.Errorf("daemon executor: starting parked container for step %q: %w", step.Name, err)
		}
	} else {
		session, err = d.pool.SessionFor(ctx, poolKey, cfg)
		if err != nil {
			if d.sessionErrs == nil {
				d.sessionErrs = make(map[string]error)
			}
			d.sessionErrs[poolKey] = err
			return domain.StepResult{}, fmt.Errorf("daemon executor: getting container session for step %q: %w", step.Name, err)
		}
	}

	if d.onContainerStart != nil {
		d.onContainerStart(session.ContainerID)
	}
	d.recordSessionContainer(ctx, poolKey, session.ContainerID)

	// Hand the workspace over when this step runs in a different container
	// of the same container ID than the previous step (an image switch).
	switched, err := d.syncWorkspace(ctx, wf.ContainerID(), poolKey, session.ContainerID)
	if err != nil {
		return domain.StepResult{}, fmt.Errorf("daemon executor: workspace sync before step %q: %w", step.Name, err)
	}

	if step.Type == domain.StepTypeAgent {
		d.seedIntentKV(ctx, step, wf, hostRunID)
		d.recordPromptRevisionKV(ctx, step, wf.Name, hostRunID)
	}

	// An agent session does not follow a step into another container: a
	// step that just switched containers starts a fresh session even when
	// this executor resumes a previous conversation.
	result, err := session.ExecuteStep(ctx, step, d.resumeMode && !switched)
	if err != nil {
		return result, err
	}
	if result.Result == domain.StepParked {
		d.handleStepParked(ctx, session.ContainerID, poolKey, step.Name)
	}
	return result, nil
}

// syncWorkspace makes the container behind poolKey the workspace owner of
// containerID, first syncing /workspace into it from the previous owner when
// that is a different container (switched=true). On a sync error the
// previous owner stays the owner.
func (d *DaemonExecutor) syncWorkspace(ctx context.Context, containerID, poolKey, targetContainer string) (switched bool, err error) {
	ownerSlot := d.workspaceSlot(containerID)
	owner, hasOwner := d.workspaceOwners[ownerSlot]
	if !hasOwner || owner == poolKey {
		d.workspaceOwners[ownerSlot] = poolKey
		return false, nil
	}
	if ownerContainer, ok := d.sessionContainers[owner]; ok {
		if err := d.workspaceSyncer.Sync(ctx, ownerContainer, targetContainer); err != nil {
			return true, err
		}
	} else {
		log.Printf("daemon executor: workspace owner %s of %s has no live container; %s keeps its own workspace", owner, ownerSlot, poolKey)
	}
	d.workspaceOwners[ownerSlot] = poolKey
	return true, nil
}

// handleStepParked commits the parked container to an image tagged
// cloche-park-<run-id>, stops and removes the (now-committed) container, and
// records enough KV bookkeeping for a later resume to restart the exact
// container workflow the parked step belongs to. Best-effort: errors are
// logged, not returned — the step result is already "parked" and propagates
// to the engine regardless of whether teardown succeeds.
func (d *DaemonExecutor) handleStepParked(ctx context.Context, containerID, poolKey, stepName string) {
	var hostRunID string
	if d.hostExec != nil {
		hostRunID = d.hostExec.HostRunID
	}
	if hostRunID == "" {
		log.Printf("daemon executor: parked container %s has no host run id; cannot record resume bookkeeping", containerID)
		return
	}

	tag := "cloche-park-" + hostRunID
	if _, err := d.pool.CommitContainerAs(ctx, containerID, tag); err != nil {
		log.Printf("daemon executor: failed to commit parked container %s: %v", containerID, err)
	} else {
		log.Printf("daemon executor: committed parked container %s to image %s", containerID, tag)
	}

	// Stop + remove the container now that its filesystem state is preserved
	// in the image. succeeded=true here means "safe to remove", not "workflow
	// succeeded" — CleanupAttempt also drops the pool's bookkeeping for
	// poolKey so a later resume starts a fresh session from the image.
	if err := d.pool.CleanupAttempt(ctx, poolKey, false, true); err != nil {
		log.Printf("daemon executor: failed to clean up parked container %s: %v", containerID, err)
	}
	delete(d.sessionContainers, poolKey)

	if d.store != nil && d.taskID != "" {
		_, containerWFID, imageName := splitPoolKey(poolKey)
		_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, kvParkImage, tag)
		_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, kvParkContainerID, containerWFID)
		_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, kvParkImageName, imageName)
		_ = d.store.SetContextKey(ctx, d.taskID, d.attemptID, hostRunID, "_help.park_inner_step", stepName)
	}
}

// extractContainerLogs copies output log files from the container to the host
// log directory. The container's full.log is written as <stepName>.log so the
// host status handler (which reads <outputDir>/<step>.log on step completion)
// can pick it up and append it to the host workflow's full.log. Individual
// container step logs are placed in a <stepName>/ subdirectory.
func (d *DaemonExecutor) extractContainerLogs(ctx context.Context, containerID, stepName string) {
	if d.pool == nil || d.taskID == "" || d.attemptID == "" {
		return
	}

	hostLogDir := filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID)

	// Extract container output to a step-specific subdirectory so individual
	// container step logs (implement.log, test.log, etc.) are preserved
	// without colliding with the host workflow's own log files.
	subDir := filepath.Join(hostLogDir, stepName)
	if err := os.MkdirAll(subDir, 0755); err != nil {
		log.Printf("daemon executor: failed to create log subdir %s: %v", subDir, err)
		return
	}

	if err := d.pool.CopyFrom(ctx, containerID, "/workspace/.cloche/output/.", subDir); err != nil {
		log.Printf("daemon executor: failed to extract container logs: %v", err)
		return
	}

	// Copy the container's full.log as <stepName>.log in the host log dir.
	// The host status handler reads this file on step completion and appends
	// its content to the host workflow's full.log.
	containerFullLog := filepath.Join(subDir, "full.log")
	data, err := os.ReadFile(containerFullLog)
	if err != nil {
		log.Printf("daemon executor: no full.log in container output: %v", err)
		return
	}
	stepLog := filepath.Join(hostLogDir, stepName+".log")
	if err := os.WriteFile(stepLog, data, 0644); err != nil {
		log.Printf("daemon executor: failed to write %s: %v", stepLog, err)
	}
}

// appendContainerExitLog appends to <stepName>.log in the host log directory
// why the session's container exited on its own mid-step, with its last
// output, if it did. extractContainerLogs has just written the agent's own
// full.log there; an agent that crashed may not have logged the reason.
func (d *DaemonExecutor) appendContainerExitLog(ctx context.Context, session *docker.ContainerSession, stepName string) {
	if d.taskID == "" || d.attemptID == "" {
		return
	}
	exitErr := d.pool.ExitErr(ctx, session)
	if exitErr == nil {
		return
	}
	hostLogDir := filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID)
	if err := os.MkdirAll(hostLogDir, 0755); err != nil {
		log.Printf("daemon executor: failed to create log dir %s: %v", hostLogDir, err)
		return
	}
	f, err := os.OpenFile(filepath.Join(hostLogDir, stepName+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		log.Printf("daemon executor: failed to open %s.log: %v", stepName, err)
		return
	}
	_, err = fmt.Fprintf(f, "\n%s\n", exitErr)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		log.Printf("daemon executor: failed to write %s.log: %v", stepName, err)
	}
}

// writeSessionErrLog writes why a container sub-workflow got no agent session
// (see sessionErrs) to <stepName>.log in the host log directory, which the
// host runner appends to the run log on step completion. Without it the
// container's last output only reached the daemon's own log.
func (d *DaemonExecutor) writeSessionErrLog(poolKey, stepName string) {
	sessErr := d.sessionErrs[poolKey]
	if sessErr == nil || d.taskID == "" || d.attemptID == "" {
		return
	}
	hostLogDir := filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID)
	if err := os.MkdirAll(hostLogDir, 0755); err != nil {
		log.Printf("daemon executor: failed to create log dir %s: %v", hostLogDir, err)
		return
	}
	msg := "container did not start an agent: " + sessErr.Error() + "\n"
	if err := os.WriteFile(filepath.Join(hostLogDir, stepName+".log"), []byte(msg), 0644); err != nil {
		log.Printf("daemon executor: failed to write %s.log: %v", stepName, err)
	}
}

// indexSubworkflowLogs scans the sub-workflow log directory (e.g. develop/) and
// registers each .log file in the log_files table under hostRunID so the web UI
// can serve individual container step logs (implement, compile, test, etc.).
func (d *DaemonExecutor) indexSubworkflowLogs(ctx context.Context, hostRunID, subDir string) {
	entries, err := os.ReadDir(subDir)
	if err != nil {
		log.Printf("daemon executor: failed to read subdir %s for log indexing: %v", subDir, err)
		return
	}

	now := time.Now()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") {
			continue
		}

		var fileType, stepName string
		base := strings.TrimSuffix(name, ".log")

		switch {
		case name == "full.log":
			fileType = "full"
		case name == "container.log":
			continue
		case strings.HasPrefix(name, "llm-"):
			fileType = "llm"
			stepName = strings.TrimPrefix(base, "llm-")
		default:
			fileType = "script"
			stepName = base
		}

		info, _ := entry.Info()
		var fileSize int64
		if info != nil {
			fileSize = info.Size()
		}

		logEntry := &ports.LogFileEntry{
			RunID:     hostRunID,
			StepName:  stepName,
			FileType:  fileType,
			FilePath:  filepath.Join(subDir, name),
			FileSize:  fileSize,
			CreatedAt: now,
		}
		if err := d.logStore.SaveLogFile(ctx, logEntry); err != nil {
			log.Printf("daemon executor: failed to index log file %s for run %s: %v", name, hostRunID, err)
		}
	}
}

// aggregateHostSubWorkflowLogs concatenates the log files written by a host
// sub-workflow's individual steps into a single file named <workflowStepName>.log
// in the shared output directory. This file is then picked up by the outer
// hostStatusHandler.OnStepComplete so the sub-workflow's content is included
// in the parent run's full.log.
func (d *DaemonExecutor) aggregateHostSubWorkflowLogs(workflowStepName string, run *domain.Run) {
	if d.taskID == "" || d.attemptID == "" || run == nil {
		return
	}
	outputDir := filepath.Join(d.projectDir, ".cloche", "logs", d.taskID, d.attemptID)
	var sb strings.Builder
	for _, exec := range run.StepExecutions {
		logPath := filepath.Join(outputDir, exec.StepName+".log")
		data, err := os.ReadFile(logPath)
		if err != nil || len(data) == 0 {
			continue
		}
		sb.Write(data)
	}
	if sb.Len() == 0 {
		return
	}
	aggregatedPath := filepath.Join(outputDir, workflowStepName+".log")
	if err := os.WriteFile(aggregatedPath, []byte(sb.String()), 0644); err != nil {
		log.Printf("daemon executor: failed to write aggregated log for %s: %v", workflowStepName, err)
	}
}

// innerHostStatusHandler is a lightweight engine.StatusHandler attached to the
// engine running a host sub-workflow. It broadcasts inner step events (start,
// output, completion) to the parent run's log broadcaster so that live-stream
// clients see the nested workflow activity in real time, and persists each
// step's capture (including token usage) against the host run ID — mirroring
// host.hostStatusHandler — so nested steps appear in GetStatus/GetUsage the
// same as top-level host steps do.
type innerHostStatusHandler struct {
	logBroadcast *logstream.Broadcaster
	captures     ports.CaptureStore
	hostRunID    string
	outputDir    string
}

func (h *innerHostStatusHandler) OnStepStart(_ *domain.Run, step *domain.Step) {
	if h.captures != nil {
		_ = h.captures.SaveCapture(context.Background(), h.hostRunID, &domain.StepExecution{
			StepName:  step.Name,
			StartedAt: time.Now(),
		})
	}
	if h.logBroadcast == nil {
		return
	}
	h.logBroadcast.Publish(h.hostRunID, logstream.LogLine{
		Timestamp: time.Now().Format(time.RFC3339),
		Type:      "status",
		Content:   "step_started: " + step.Name,
		StepName:  step.Name,
		RunID:     h.hostRunID,
	})
}

func (h *innerHostStatusHandler) OnStepComplete(_ *domain.Run, step *domain.Step, result string, usage *domain.TokenUsage) {
	now := time.Now()
	if h.captures != nil {
		_ = h.captures.SaveCapture(context.Background(), h.hostRunID, &domain.StepExecution{
			StepName:    step.Name,
			Result:      result,
			CompletedAt: now,
			Usage:       usage,
		})
	}
	if h.logBroadcast == nil {
		return
	}
	logPath := filepath.Join(h.outputDir, step.Name+".log")
	if data, err := os.ReadFile(logPath); err == nil && len(data) > 0 {
		h.logBroadcast.Publish(h.hostRunID, logstream.LogLine{
			Timestamp: now.Format(time.RFC3339),
			Type:      "script",
			Content:   string(data),
			StepName:  step.Name,
			RunID:     h.hostRunID,
		})
	}
	h.logBroadcast.Publish(h.hostRunID, logstream.LogLine{
		Timestamp: now.Format(time.RFC3339),
		Type:      "status",
		Content:   "step_completed: " + step.Name + " -> " + result,
		StepName:  step.Name,
		RunID:     h.hostRunID,
	})
}

func (h *innerHostStatusHandler) OnStepSkipped(_ *domain.Run, step *domain.Step, wire string) {
	if h.logBroadcast == nil {
		return
	}
	h.logBroadcast.Publish(h.hostRunID, logstream.LogLine{
		Timestamp: time.Now().Format(time.RFC3339),
		Type:      "status",
		Content:   "step_skipped: " + step.Name + " -> " + wire,
		StepName:  step.Name,
		RunID:     h.hostRunID,
	})
}

func (h *innerHostStatusHandler) OnRunComplete(_ *domain.Run) {}

// resolveGitIdentity loads the merged (global+project) git identity for
// extraction commits. Returns empty strings when no identity is configured,
// which lets ExtractResults fall back to its built-in "cloche <cloche@local>"
// default. Load errors are logged and treated as unset.
func resolveGitIdentity(projectDir string) (name, email string) {
	cfg, err := config.LoadMerged(projectDir)
	if err != nil {
		log.Printf("daemon executor: loading git identity from config: %v", err)
		return "", ""
	}
	return cfg.Git.Name, cfg.Git.Email
}
