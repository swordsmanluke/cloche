package web

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/swordsmanluke/cloche/internal/host"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/builtin"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/domains"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/durationfmt"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/project"
	"github.com/swordsmanluke/cloche/internal/promptrev"
	"github.com/swordsmanluke/cloche/internal/signal"
	"github.com/swordsmanluke/cloche/internal/sweeper"
	"github.com/swordsmanluke/cloche/internal/version"
)

// HandlerOption configures optional Handler dependencies.
type HandlerOption func(*Handler)

// WithContainerLogger sets the container runtime for fetching live logs.
func WithContainerLogger(c ContainerLogger) HandlerOption {
	return func(h *Handler) { h.container = c }
}

// WithContainerManager sets a full container manager (logs, inspect, remove).
func WithContainerManager(c ContainerManager) HandlerOption {
	return func(h *Handler) { h.container = c }
}

// WithFileRevision overrides how the Run page looks up the current revision of
// a prompt or workflow file (default: the last git commit touching it).
func WithFileRevision(f func(dir, relPath string) string) HandlerOption {
	return func(h *Handler) { h.fileRevision = f }
}

// WithLogBroadcaster sets the log broadcaster for SSE streaming.
func WithLogBroadcaster(b *logstream.Broadcaster) HandlerOption {
	return func(h *Handler) { h.logBroadcast = b }
}

// WithLogStore sets the log store for indexed log file lookups.
func WithLogStore(ls ports.LogStore) HandlerOption {
	return func(h *Handler) { h.logStore = ls }
}

// WithTaskProvider sets the task provider for querying orchestration loop task state.
func WithTaskProvider(tp TaskProvider) HandlerOption {
	return func(h *Handler) { h.taskProvider = tp }
}

// WithTaskStore sets the task store used to resolve Task/Attempt records
// (title, source, attempt ordinal) for the task-stack API. Optional; when
// unset, the task-stack endpoint falls back to per-run data only.
func WithTaskStore(ts ports.TaskStore) HandlerOption {
	return func(h *Handler) { h.taskStore = ts }
}

// WithAttentionProvider sets the provider used to compute the "Needs you"
// attention set (see internal/attention).
func WithAttentionProvider(ap AttentionProvider) HandlerOption {
	return func(h *Handler) { h.attentionProvider = ap }
}

// WithAttentionMuter sets the provider used to mute a "Needs you" item.
func WithAttentionMuter(am AttentionMuter) HandlerOption {
	return func(h *Handler) { h.attentionMuter = am }
}

// WithOccupancyProvider sets the provider for querying orchestration loop
// concurrency-slot occupancy (slots/queued/polls and the all-projects summary).
func WithOccupancyProvider(op OccupancyProvider) HandlerOption {
	return func(h *Handler) { h.occupancyProvider = op }
}

// WithOrchestrateFunc sets the function used to trigger the orchestration loop for a project.
func WithOrchestrateFunc(fn func(ctx context.Context, projectDir string) (int, error)) HandlerOption {
	return func(h *Handler) { h.orchestrateFn = fn }
}

// WithLoopStatusFunc sets the function used to check whether the orchestration loop is running.
func WithLoopStatusFunc(fn func(projectDir string) bool) HandlerOption {
	return func(h *Handler) { h.loopStatusFn = fn }
}

// WithConcurrencyFunc sets the function that changes a running loop's
// concurrency (the project page's +/- controls). The change is runtime-only.
func WithConcurrencyFunc(fn func(ctx context.Context, projectDir string, n int) error) HandlerOption {
	return func(h *Handler) { h.setConcurrencyFn = fn }
}

// WithStopLoopFunc sets the function used to stop the orchestration loop for a project.
func WithStopLoopFunc(fn func(ctx context.Context, projectDir string) error) HandlerOption {
	return func(h *Handler) { h.stopLoopFn = fn }
}

// WithPurgeProjectFunc sets the function used to delete every daemon record
// for a project (the console's "Remove project" action). Returns the number
// of runs deleted.
func WithPurgeProjectFunc(fn func(ctx context.Context, projectDir string) (int64, error)) HandlerOption {
	return func(h *Handler) { h.purgeProjectFn = fn }
}

// WithStopRunFunc sets the function used to stop all active runs for a task.
func WithStopRunFunc(fn func(ctx context.Context, taskID string) error) HandlerOption {
	return func(h *Handler) { h.stopRunFn = fn }
}

// WithSignalIntake enables POST /api/projects/{name}/signals. tokens holds the
// per-project bearer tokens the endpoint requires; d stores each signal and
// runs the handle-notification workflow for it. Without it the endpoint
// answers 404.
func WithSignalIntake(tokens *signal.TokenStore, d *signal.Dispatcher) HandlerOption {
	return func(h *Handler) { h.signalTokens, h.signalDispatcher = tokens, d }
}

//go:embed templates/*.html static/*
var content embed.FS

// Handler serves the web dashboard.
// ContainerLogger can retrieve logs from a container by ID.
type ContainerLogger interface {
	Logs(ctx context.Context, containerID string) (string, error)
}

// ContainerManager extends ContainerLogger with container lifecycle operations.
type ContainerManager interface {
	ContainerLogger
	Stop(ctx context.Context, containerID string) error
	Remove(ctx context.Context, containerID string) error
	Inspect(ctx context.Context, containerID string) (*ports.ContainerStatus, error)
}

// TaskEntry represents a task with its assignment state for external consumers.
type TaskEntry struct {
	ID          string            `json:"id"`
	Status      string            `json:"status"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	Assigned    bool              `json:"assigned"`
	AssignedAt  string            `json:"assigned_at,omitempty"`
	RunID       string            `json:"run_id,omitempty"`
	Stale       bool              `json:"stale,omitempty"`
}

// TaskProvider retrieves task pipeline state for a project's orchestration loop.
type TaskProvider interface {
	GetLoopTasks(projectDir string) []TaskEntry
	ReleaseTask(ctx context.Context, projectDir string, taskID string) error
	// CloseTask runs the project's close/cancel task contract for taskID —
	// see host.ResolveCloseTaskWorkflow. Returns an error satisfying
	// errors.Is(err, host.ErrNoCloseContract) when the project defines
	// neither workflow, which the handler surfaces as "not available" rather
	// than a failure.
	CloseTask(ctx context.Context, projectDir string, taskID string) error
	// RunOnce dispatches a single attempt of workflowName for taskID outside
	// the orchestration loop, returning the new run's ID.
	RunOnce(ctx context.Context, projectDir, taskID, workflowName, prompt string) (string, error)
}

// TrackerPhaseRunner runs the on-demand create-task / update-task tracker
// phases. A TaskProvider that also implements it enables the
// POST .../tasks/create and .../tasks/update endpoints.
type TrackerPhaseRunner interface {
	RunTrackerPhase(ctx context.Context, projectDir, slot string, inputs map[string]string) (map[string]string, error)
}

// AttentionProvider reads the cached "Needs you" attention set for a
// project (see internal/attention.Cache) — always returns instantly; a
// project never refreshed reports a zero Snapshot rather than blocking to
// compute one. Never invokes the project's tracker on the request path.
type AttentionProvider interface {
	AttentionSnapshot(projectDir string) attention.Snapshot
}

// AttentionMuter suppresses a "Needs you" item (identified by
// attention.Item.Key) from future attention computations.
type AttentionMuter interface {
	MuteAttentionItem(ctx context.Context, projectDir, key string) error
}

// OccupancySlot describes a single busy concurrency slot: an in-flight host
// run currently occupying it.
type OccupancySlot struct {
	Index       int    `json:"index"`
	RunID       string `json:"run_id"`
	TaskID      string `json:"task_id,omitempty"`
	CurrentStep string `json:"current_step,omitempty"`
}

// QueuedItem describes a task or run waiting for a concurrency slot. Reason
// is "capacity" (an open task discovered but no free slot yet) or "resuming"
// (a run that finished a poll step and is waiting to reacquire its slot).
type QueuedItem struct {
	TaskID string `json:"task_id,omitempty"`
	RunID  string `json:"run_id,omitempty"`
	Reason string `json:"reason"`
	Since  string `json:"since"`
}

// LoopOccupancy summarizes a project's orchestration loop concurrency-slot
// usage.
type LoopOccupancy struct {
	MaxConcurrency int             `json:"max_concurrency"`
	Slots          []OccupancySlot `json:"slots"`
	Queued         []QueuedItem    `json:"queued"`
}

// ProjectOccupancy identifies a project known to the daemon.
type ProjectOccupancy struct {
	ProjectDir string `json:"project_dir"`
}

// OccupancyProvider retrieves loop occupancy data across projects, backed by
// the daemon's in-memory orchestration loops. Named distinctly from the
// GetLoopOccupancy/ListLoopOccupancy gRPC RPCs (same underlying data, but a
// gRPC server implementation can't share method names with this interface).
type OccupancyProvider interface {
	// LoopOccupancySnapshot returns the occupancy detail for a single
	// project's orchestration loop. ok is false when no loop is active.
	LoopOccupancySnapshot(projectDir string) (occupancy LoopOccupancy, ok bool)
	// AllLoopOccupancy returns every project, with or without an active loop.
	AllLoopOccupancy() []ProjectOccupancy
}

type Handler struct {
	daemonInfo          DaemonInfo // System page header; see WithDaemonInfo
	store               ports.RunStore
	captures            ports.CaptureStore
	logStore            ports.LogStore
	container           ContainerLogger
	logBroadcast        *logstream.Broadcaster
	fileRevision        func(dir, relPath string) string // nil = promptrev.GitRevision
	workflowBuilds      workflowCache                    // Workflows tab builds; see workflow_cache.go
	workflowBuildHook   func(dir string) error
	taskProvider        TaskProvider
	startTimings        StartTimingsSource // optional; see WithStartTimingsSource
	taskStore           ports.TaskStore
	historySource       taskHistorySource // nil means the persisted task event log
	attentionProvider   AttentionProvider
	attentionMuter      AttentionMuter
	occupancyProvider   OccupancyProvider
	orchestrateFn       func(ctx context.Context, projectDir string) (int, error)
	loopStatusFn        func(projectDir string) bool
	projectCounts       ProjectCounts // Projects page counts; nil means the run store
	tasksBudget         time.Duration // how long a Tasks tab waits for live data; see WithTasksLoadBudget
	stopLoopFn          func(ctx context.Context, projectDir string) error
	setConcurrencyFn    func(ctx context.Context, projectDir string, n int) error
	purgeProjectFn      func(ctx context.Context, projectDir string) (int64, error)
	stopRunFn           func(ctx context.Context, taskID string) error
	signalTokens        *signal.TokenStore      // per-project bearer tokens for POST .../signals; see WithSignalIntake
	signalDispatcher    *signal.Dispatcher      // stores signals and runs handle-notification
	history             *promptrev.HistoryCache // per-file git history cache for the Trends page
	samples             ports.HistoryStore      // engine and host samples for Trends; nil = none
	thresholds          TrendsThresholds        // see WithTrendsThresholds
	statusRuns          StatusRunsProvider      // optional override of the Status page data (tests)
	trends              TrendsProvider          // Trends page data; nil means sampleTrends
	clock               func() time.Time        // Trends detail pages; nil means time.Now
	engineStatus        EngineStatusSource
	engineCfg           EngineStatusConfig
	hostProbe           HostProbe
	cleanup             sweeper.SettingsStore   // System page cleanup settings; see WithCleanupSettings
	retained            RetainedContainerSource // System page; see WithRetainedContainerSource
	retainedScanTimeout time.Duration           // 0 = retainedScanTimeout default
	scanner             *retainedScanner        // background scan of retained; see retained_scanner.go
	hostResources       HostResourcesSource     // System page Host panel
	mail                MailSource              // Mail page and header count; nil = none
	mailboxes           MailboxCreator          // New mailbox page; nil = creating refused
	mailSender          MailSender              // New mail page; nil = sending unavailable
	mailTasks           MailTaskResolver        // New mail page: address a task by alias or id; nil = unavailable
	mailReaders         MailReaders             // New mail picker labels; nil = none
	mailAttachDir       string                  // the daemon's attachment store; "" = no downloads
	mailWrite           MailAnswerer            // mailbox page writes; nil = read-only
	mailFiles           MailFileOpener          // stored mail attachments; nil = none
	domainsStore        domains.Store           // the domains-requested record; nil = none
	network             NetworkSource           // network sidecar records; nil = read the run records
	pages               map[string]*template.Template
	protos              map[string]*pageTemplate // pooled clones of never-executed templates; see pageTemplate
	mux                 *http.ServeMux
	patterns            []string // every registered mux pattern, for tests
}

// NewHandler creates a web dashboard handler.
func NewHandler(store ports.RunStore, captures ports.CaptureStore, opts ...HandlerOption) (*Handler, error) {
	var h *Handler
	funcMap := template.FuncMap{
		"clocheVersion": version.Version,
		// mailUnread is the header's Mail count, read where the header is
		// drawn so that no page can forget it. Handler.page rebinds it to
		// the request's context; this one only keeps parsing valid.
		"mailUnread": func() int { return 0 },
	}

	base, err := template.New("").Funcs(funcMap).ParseFS(content, "templates/layout.html", "templates/header.html", "templates/mail_media.html", "templates/engine_strip.html", "templates/project_head.html", "templates/network.html", "templates/task_sections.html", "templates/changes.html")
	if err != nil {
		return nil, fmt.Errorf("parse layout: %w", err)
	}

	pages := map[string]*template.Template{}
	protoSets := map[string]*template.Template{}
	protos := map[string]*pageTemplate{}
	for _, page := range []string{"project_tasks", "project_workflows", "project_modules", "status", "system", "projects", "mail", "mail_qa", "mail_new_mailbox", "mail_new", "mail_delete_mailbox", "mailbox", "task", "trends", "trends_detail", "trends_detail_samples", "run"} {
		clone, err := base.Clone()
		if err != nil {
			return nil, fmt.Errorf("clone layout for %s: %w", page, err)
		}
		_, err = clone.ParseFS(content, "templates/"+page+".html")
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", page, err)
		}
		pages[page] = clone
		protoSets[page], err = clone.Clone()
		if err != nil {
			return nil, fmt.Errorf("clone %s: %w", page, err)
		}
	}

	h = &Handler{
		store:    store,
		captures: captures,
		history:  promptrev.NewHistoryCache(),
		pages:    pages,
		protos:   protos,
		mux:      http.NewServeMux(),
	}
	for _, opt := range opts {
		opt(h)
	}
	for page, set := range protoSets {
		protos[page] = h.newPageTemplate(set)
	}
	if h.daemonInfo.StartedAt.IsZero() {
		h.daemonInfo.StartedAt = time.Now()
	}
	if h.hostProbe == nil {
		h.hostProbe = &procHostProbe{}
	}
	if h.retained == nil {
		h.retained = storeRetainedContainers{h: h}
	}
	h.scanner = startRetainedScanner(h.retained, retainedScanInterval, h.retainedScanTimeout)
	if h.hostResources == nil {
		h.hostResources = NewLiveHostResources(h.hostProbe, h.engineCfg.DataDir, projectLogDirs(h.store.ListProjects))
	}
	if h.engineStatus == nil {
		h.engineStatus = liveEngineStatus{h: h}
	}

	staticFS, err := fs.Sub(content, "static")
	if err != nil {
		return nil, fmt.Errorf("static sub-fs: %w", err)
	}

	h.route("GET /{$}", h.handleStatus)
	h.route("GET /trends", h.handleTrends)
	h.route("GET /trends/{measure}", h.handleTrendsDetail)
	h.route("GET /projects", h.handleProjects)
	h.route("GET /projects/rows", h.handleProjectsRows)
	h.route("GET /mail", h.handleMail)
	h.route("GET /mail-live/cards", h.handleMailCards)
	h.route("GET /mail-live/nav", h.handleMailNavCount)
	h.route("GET /mail-live/events", h.handleMailEvents)
	h.route("GET /mail-live/{name}/list", h.byMailboxType(h.handleMailboxList, h.handleQAList))
	h.route("GET /mail-live/{name}/thread/{id}", h.handleMailThread)
	h.route("GET /mail-live/{name}/state/{id}", h.handleQAState)
	h.route("GET /mail/new-mailbox", h.handleNewMailboxPage)
	h.route("POST /mail/new-mailbox", h.handleNewMailboxCreate)
	h.route("GET /mail/new", h.handleMailNew)
	h.route("POST /mail/new", h.handleMailNewSend)
	h.route("GET /mail/{name}", h.byMailboxType(h.handleMailbox, h.handleQAMailbox))
	h.route("GET /mail/{name}/{id}", h.byMailboxType(h.handleMailOpen, h.handleQABatch))
	h.route("POST /mail/{name}/{id}/unread", h.byMailboxType(h.handleMailMarkUnread, h.handleQAUnread))
	h.route("POST /mail/{name}/{id}/answer", h.handleQAAnswer)
	h.route("GET /mail-files/{id}/{name}", h.handleMailFile)
	h.route("POST /mail/{name}/{id}/delete", h.handleMailDelete)
	h.route("GET /mail/{name}/delete", h.handleDeleteMailboxPage)
	h.route("POST /mail/{name}/delete", h.handleDeleteMailbox)
	h.route("POST /mail/{name}/{id}/reply", h.handleMailReply)
	h.route("GET /mail/{name}/{id}/attachments/{n}", h.handleMailAttachment)
	h.route("GET /system", h.handleSystem)
	h.route("GET /system/retained", h.handleSystemRetained)
	h.route("POST /system/retained/refresh", h.handleSystemRetainedRefresh)
	h.route("POST /system/cleanup", h.handleSystemCleanup)
	h.route("POST /system/projects/{slug}/loop", h.handleSystemLoop)
	h.route("POST /system/projects/{slug}/concurrency", h.handleProjectConcurrency)
	h.route("POST /system/projects/{slug}/domains/clear", h.handleClearDomains)
	h.route("DELETE /system/containers/{container}", h.handleSystemDeleteContainer)
	h.route("DELETE /system/projects/{slug}/containers", h.handleSystemDeleteProjectContainers)
	h.route("GET /projects/{name}/runs", h.handleLegacyProjectRedirect)
	h.route("GET /runs", h.handleLegacyRunsRedirect)
	h.route("GET /runs/{id}", h.handleLegacyRunRedirect)
	h.route("GET /projects/{name}", h.handleLegacyProjectRedirect)
	h.route("GET /{name}", h.handleProjectTasks)
	h.route("GET /{name}/{taskID...}", h.handleProjectSubpath)
	h.route("GET /api/projects", h.handleAPIProjects)
	h.route("GET /api/runs/{id}", h.handleAPIRunDetail)
	h.route("GET /api/runs/{id}/steps/{step}/output", h.handleAPIStepOutput)
	h.route("GET /api/runs/{id}/steps/{step}/input", h.handleAPIStepInput)
	h.route("POST /api/runs/{id}/stop", h.handleAPIStopRun)
	h.route("DELETE /api/runs/{id}/container", h.handleAPIDeleteContainer)
	h.route("GET /api/projects/{name}/workflows", h.handleAPIWorkflows)
	h.route("GET /api/projects/{name}/workflows/status", h.handleWorkflowBuildStatus)
	h.route("GET /api/projects/{name}/workflows/{workflow}/steps/{step}/content", h.handleAPIStepContent)
	h.route("GET /api/projects/{name}/tasks", h.handleAPITasks)
	h.route("GET /api/recent-runs", h.handleAPIRecentRuns)
	h.route("POST /api/projects/{name}/tasks/create", h.handleAPITrackerPhase("create-task"))
	h.route("POST /api/projects/{name}/tasks/update", h.handleAPITrackerPhase("update-task"))
	h.route("POST /api/projects/{name}/tasks/{taskId}/release", h.handleAPIReleaseTask)
	h.route("POST /api/projects/{name}/tasks/{taskId}/close", h.handleAPICloseTask)
	h.route("POST /api/projects/{name}/tasks/{taskId}/run-once", h.handleAPIRunOnce)
	h.route("GET /api/projects/{name}/attention", h.handleAPIProjectAttention)
	h.route("POST /api/projects/{name}/attention/mute", h.handleAPIMuteAttention)
	h.route("POST /api/projects/{name}/signals", h.handleAPISignals)
	h.route("POST /api/projects/{name}/trigger", h.handleAPITriggerOrchestrator)
	h.route("DELETE /api/projects/{name}", h.handleAPIPurgeProject)
	h.route("GET /api/runs/{id}/logs", h.handleAPILogs)
	h.route("GET /api/runs/{id}/stream", h.handleAPIStream)
	h.route("GET /api/attempts/{id}/stream", h.handleAPIAttemptStream)
	h.route("GET /api/attempts/{id}/logs", h.handleAPIAttemptLogs)
	h.route("GET /tasks/{taskID}", h.handleLegacyTaskRedirect)
	h.route("GET /failed-tasks", h.handleLegacyFailedTasksRedirect)
	h.routeHandler("GET /static/", http.StripPrefix("/static/", revalidating(staticFS)))

	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The GET console catch-all makes the mux answer 405 for a method with no
	// route under /api/ (a removed endpoint, say); an unrouted API path is a 404.
	if _, pattern := h.mux.Handler(r); pattern == "" && strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSONStatus(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	h.mux.ServeHTTP(w, r)
}

// route registers a handler on the mux and records the pattern so tests can
// see every registered route.
func (h *Handler) route(pattern string, fn http.HandlerFunc) {
	h.routeHandler(pattern, fn)
}

func (h *Handler) routeHandler(pattern string, hd http.Handler) {
	h.patterns = append(h.patterns, pattern)
	h.mux.Handle(pattern, hd)
}

// --- HTML handlers ---

const healthWindowSize = 10

// stepEntry is a merged view of a step execution for the template.
type stepEntry struct {
	Index        int
	StepName     string
	Result       string
	StartedAt    time.Time
	CompletedAt  time.Time
	Duration     string
	AgentName    string
	InputTokens  int64
	OutputTokens int64
	HasUsage     bool
	// Tree fields
	RunID       string // run that owns this step (may differ from page run for sub-steps)
	Depth       int    // 0 = top-level, 1 = child run step, etc.
	IsWorkflow  bool   // true if a child run was spawned by this step
	ParentIndex int    // flat-list index of the parent workflow step (-1 for top-level)
}

// flattenRun builds a flat list of step entries for the run detail view. It
// inserts child-run steps immediately after the workflow step that spawned them,
// indented at depth+1. Steps from the top-level run are at depth 0.
func flattenRun(run *domain.Run, topCaps []*domain.StepExecution, childRuns []*domain.Run, childCaps map[string][]*domain.StepExecution) []stepEntry {
	topSteps := mergeCaptures(topCaps)

	// Build a mapping: parent step name → child run.
	// Prefer the new ParentStepName field; fall back to matching the child
	// run's workflow name against the step name (legacy runs).
	stepToChild := map[string]*domain.Run{}
	for _, c := range childRuns {
		if c.ParentStepName != "" {
			stepToChild[c.ParentStepName] = c
		}
	}
	// Fallback: for child runs that still have no entry, match by workflow name.
	for _, c := range childRuns {
		if c.ParentStepName == "" {
			if _, exists := stepToChild[c.WorkflowName]; !exists {
				stepToChild[c.WorkflowName] = c
			}
		}
	}

	var result []stepEntry
	for _, s := range topSteps {
		child := stepToChild[s.StepName]
		s.RunID = run.ID
		s.Depth = 0
		s.ParentIndex = -1
		s.IsWorkflow = child != nil
		s.Index = len(result)
		result = append(result, s)

		if child != nil {
			parentIdx := len(result) - 1
			childSteps := mergeCaptures(childCaps[child.ID])
			for _, cs := range childSteps {
				cs.RunID = child.ID
				cs.Depth = 1
				cs.ParentIndex = parentIdx
				cs.Index = len(result)
				result = append(result, cs)
			}
		}
	}
	return result
}

// matchChildRun finds the child run spawned by parentStep, marking it consumed
// so repeated workflow steps don't all match the same child.
//
// Primary match: child.ParentStepName == parentStep.StepName.
// Fallback (legacy runs where ParentStepName is empty): child.WorkflowName ==
// parentStep.StepName AND child.StartedAt falls within
// [parentStep.StartedAt, parentStep.CompletedAt].  The earliest unmatched
// child is chosen.
func matchChildRun(parentStep stepEntry, children []*domain.Run, consumed map[string]bool) *domain.Run {
	// Primary: explicit parent step name linkage.
	for _, c := range children {
		if consumed[c.ID] {
			continue
		}
		if c.ParentStepName != "" && c.ParentStepName == parentStep.StepName {
			consumed[c.ID] = true
			return c
		}
	}

	// Fallback: legacy runs without ParentStepName.
	var best *domain.Run
	for _, c := range children {
		if consumed[c.ID] || c.ParentStepName != "" {
			continue
		}
		if c.WorkflowName != parentStep.StepName {
			continue
		}
		// Check time range if both bounds are known.
		if !parentStep.StartedAt.IsZero() && !c.StartedAt.IsZero() {
			if c.StartedAt.Before(parentStep.StartedAt) {
				continue
			}
			if !parentStep.CompletedAt.IsZero() && c.StartedAt.After(parentStep.CompletedAt) {
				continue
			}
		}
		if best == nil || c.StartedAt.Before(best.StartedAt) {
			best = c
		}
	}
	if best != nil {
		consumed[best.ID] = true
	}
	return best
}

// flattenRun (method) is the recursive variant of the package-level flattenRun.
// It fetches its own captures and child runs from the stores, then builds a
// flat []apiStep list where child-run steps are inlined immediately after
// the workflow step that spawned them, at depth+1.
func (h *Handler) flattenRun(ctx context.Context, runID string, depth, parentIdx int) ([]apiStep, error) {
	return h.flattenRunFrom(ctx, runID, depth, parentIdx, 0)
}

// flattenRunFrom is the inner recursive helper for flattenRun. baseIdx is the
// global starting index for steps produced by this invocation; it ensures that
// Index values are globally unique across all levels of recursion.
func (h *Handler) flattenRunFrom(ctx context.Context, runID string, depth, parentIdx, baseIdx int) ([]apiStep, error) {
	caps, _ := h.captures.GetCaptures(ctx, runID)
	childRuns, _ := h.store.ListChildRuns(ctx, runID)

	steps := mergeCaptures(caps)
	// Steps still running have no completed capture yet, so mergeCaptures
	// leaves them without usage; fill it in from the streaming tracker so
	// the facts row's "tokens" total reflects work in progress instead of
	// reading zero until the step completes.
	if tracker, ok := h.captures.(ports.StreamingUsageTracker); ok {
		if streaming, err := tracker.GetStreamingUsage(ctx, runID); err == nil {
			for i := range steps {
				if steps[i].HasUsage {
					continue
				}
				if u, ok := streaming[steps[i].StepName]; ok {
					steps[i].AgentName = u.AgentName
					steps[i].InputTokens = u.InputTokens
					steps[i].OutputTokens = u.OutputTokens
					steps[i].HasUsage = true
				}
			}
		}
	}
	consumed := make(map[string]bool)

	var result []apiStep
	for _, s := range steps {
		child := matchChildRun(s, childRuns, consumed)
		idx := baseIdx + len(result)
		as := apiStep{
			StepName:     s.StepName,
			Result:       s.Result,
			StartedAt:    formatTime(s.StartedAt),
			CompletedAt:  formatTime(s.CompletedAt),
			Duration:     s.Duration,
			AgentName:    s.AgentName,
			InputTokens:  s.InputTokens,
			OutputTokens: s.OutputTokens,
			HasUsage:     s.HasUsage,
			Index:        idx,
			RunID:        runID,
			Depth:        depth,
			ParentIndex:  parentIdx,
			IsWorkflow:   child != nil,
		}
		if child != nil {
			as.ChildRunID = child.ID
			as.ChildState = string(child.State)
		}
		if pollStore, ok := h.store.(ports.PollStore); ok {
			if rec, err := pollStore.GetPoll(ctx, runID, s.StepName); err == nil && rec != nil {
				as.LastPollAt = formatTime(rec.LastPollAt)
				as.PollCount = rec.PollCount
			}
		}
		result = append(result, as)

		if child != nil {
			newBase := baseIdx + len(result)
			subSteps, _ := h.flattenRunFrom(ctx, child.ID, depth+1, idx, newBase)
			result = append(result, subSteps...)
		}
	}
	return result, nil
}

// mergeCaptures collapses started/completed capture pairs into single entries.
func mergeCaptures(caps []*domain.StepExecution) []stepEntry {
	var entries []stepEntry
	// Track pending started rows by step name (LIFO for retries)
	pending := map[string]*domain.StepExecution{}

	for _, c := range caps {
		if c.Result == "" {
			// step_started row
			pending[c.StepName] = c
			continue
		}
		// step_completed row — merge with pending started if available
		startedAt := c.StartedAt
		if started := pending[c.StepName]; started != nil {
			startedAt = started.StartedAt
			delete(pending, c.StepName)
		}
		e := stepEntry{
			Index:       len(entries),
			StepName:    c.StepName,
			Result:      c.Result,
			StartedAt:   startedAt,
			CompletedAt: c.CompletedAt,
			Duration:    formatDuration(startedAt, c.CompletedAt),
		}
		if c.Usage != nil {
			e.AgentName = c.Usage.AgentName
			e.InputTokens = c.Usage.InputTokens
			e.OutputTokens = c.Usage.OutputTokens
			e.HasUsage = true
		}
		entries = append(entries, e)
	}

	// Append any started-but-not-completed steps (still running)
	for _, c := range caps {
		if c.Result == "" {
			if _, used := pending[c.StepName]; !used {
				continue
			}
			entries = append(entries, stepEntry{
				Index:     len(entries),
				StepName:  c.StepName,
				StartedAt: c.StartedAt,
			})
			delete(pending, c.StepName)
		}
	}

	return entries
}

// containerState inspects the container for a run and returns one of:
//   - "running"   – container exists and is running
//   - "stopped"   – container exists, not running, not kept
//   - "available" – container exists, not running, kept (can be deleted)
//   - "removed"   – no container ID, no manager, or inspect failed
func (h *Handler) containerState(ctx context.Context, run *domain.Run) string {
	if run.ContainerID == "" {
		return "removed"
	}
	mgr, ok := h.container.(ContainerManager)
	if !ok {
		return "removed"
	}
	status, err := mgr.Inspect(ctx, run.ContainerID)
	if err != nil {
		return "removed"
	}
	if status.Running {
		return "running"
	}
	if run.ContainerKept {
		return "available"
	}
	return "stopped"
}

// --- JSON API handlers ---

type apiRun struct {
	ID           string `json:"id"`
	WorkflowName string `json:"workflow_name"`
	ProjectDir   string `json:"project_dir"`
	ProjectLabel string `json:"project_label"`
	State        string `json:"state"`
	CurrentStep  string `json:"current_step,omitempty"`
	StartedAt    string `json:"started_at"`
	CompletedAt  string `json:"completed_at"`
	Timing       string `json:"timing"`
	ContainerID  string `json:"container_id"`
	ErrorMessage string `json:"error_message"`
	Title        string `json:"title"`
	IsHost       bool   `json:"is_host"`
	ParentRunID  string `json:"parent_run_id,omitempty"`
	TaskID       string `json:"task_id,omitempty"`
}

type apiStep struct {
	StepName     string `json:"step_name"`
	Result       string `json:"result"`
	StartedAt    string `json:"started_at"`
	CompletedAt  string `json:"completed_at"`
	Duration     string `json:"duration"`
	AgentName    string `json:"agent_name,omitempty"`
	InputTokens  int64  `json:"input_tokens,omitempty"`
	OutputTokens int64  `json:"output_tokens,omitempty"`
	HasUsage     bool   `json:"has_usage,omitempty"`
	// Tree fields
	Index       int    `json:"index"`
	RunID       string `json:"run_id"`
	Depth       int    `json:"depth"`
	IsWorkflow  bool   `json:"is_workflow,omitempty"`
	ParentIndex int    `json:"parent_index"`
	ChildRunID  string `json:"child_run_id,omitempty"`
	ChildState  string `json:"child_state,omitempty"`
	// Poll fields, set only while the step is an active poll step (see
	// ports.PollStore) — for the step strip's "last poll time and count".
	LastPollAt string `json:"last_poll_at,omitempty"`
	PollCount  int    `json:"poll_count,omitempty"`
}

// apiAgentTokens is one agent's token totals, aggregated across a run's
// (and its inlined child runs') steps for the facts row's "tokens" fact.
type apiAgentTokens struct {
	AgentName    string `json:"agent_name"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

// aggregateTokenUsage sums input/output tokens per agent across steps
// (including inlined child-run steps), preserving first-seen agent order.
func aggregateTokenUsage(steps []apiStep) []apiAgentTokens {
	var order []string
	totals := map[string]*apiAgentTokens{}
	for _, s := range steps {
		if !s.HasUsage || s.AgentName == "" {
			continue
		}
		t, ok := totals[s.AgentName]
		if !ok {
			t = &apiAgentTokens{AgentName: s.AgentName}
			totals[s.AgentName] = t
			order = append(order, s.AgentName)
		}
		t.InputTokens += s.InputTokens
		t.OutputTokens += s.OutputTokens
	}
	result := make([]apiAgentTokens, 0, len(order))
	for _, name := range order {
		result = append(result, *totals[name])
	}
	return result
}

// shortSHA truncates a git SHA to its short (7-char) form for display.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

type apiRunDetail struct {
	apiRun
	ContainerState string           `json:"container_state"`
	Steps          []apiStep        `json:"steps"`
	ChildRuns      []apiRun         `json:"child_runs,omitempty"`
	TokenUsage     []apiAgentTokens `json:"token_usage,omitempty"`
	// ContainerStarts is the "container start-up" metrics section: one entry
	// per container start. Omitted when no timings were recorded.
	ContainerStarts []apiContainerStart `json:"container_starts,omitempty"`
	PromptFile      string              `json:"prompt_file,omitempty"`
	GitRevision     string              `json:"git_revision,omitempty"`
	// ParkedTitle and ParkedSeconds are set when State == "parked" (a run
	// awaiting a help-thread reply): the question's title and how long ago
	// the parked step completed. Backs the parked-run pane's header.
	ParkedTitle   string `json:"parked_title,omitempty"`
	ParkedSeconds int64  `json:"parked_seconds,omitempty"`
}

func toAPIRun(r *domain.Run, labels map[string]string) apiRun {
	var currentStep string
	if r.State == domain.RunStateRunning && len(r.ActiveSteps) > 0 {
		currentStep = strings.Join(r.ActiveSteps, ", ")
	}
	return apiRun{
		ID:           r.ID,
		WorkflowName: r.WorkflowName,
		ProjectDir:   r.ProjectDir,
		ProjectLabel: labels[r.ProjectDir],
		State:        string(r.State),
		CurrentStep:  currentStep,
		StartedAt:    formatTime(r.StartedAt),
		CompletedAt:  formatTime(r.CompletedAt),
		Timing:       formatRunTiming(r.State, r.StartedAt, r.CompletedAt),
		ContainerID:  r.ContainerID,
		ErrorMessage: r.ErrorMessage,
		Title:        r.Title,
		IsHost:       r.IsHost,
		ParentRunID:  r.ParentRunID,
		TaskID:       r.TaskID,
	}
}

// taskAggregateStatus computes the aggregate status for the runs within a
// single attempt. Active statuses (running, pending) outweigh terminal ones;
// among terminal runs the worst outcome wins (failed > cancelled > succeeded).
func taskAggregateStatus(runs []*domain.Run) string {
	return string(domain.AttemptAggregateStatus(runs))
}

// taskTitlesFromRuns builds a task-ID→title map. It first queries the active
// task provider snapshot, then falls back to titles persisted on runs for
// tasks that are no longer in the active loop.
func (h *Handler) taskTitlesFromRuns(runs []*domain.Run) map[string]string {
	titles := map[string]string{}
	if h.taskProvider != nil {
		seen := map[string]bool{}
		for _, r := range runs {
			if r.ProjectDir == "" || seen[r.ProjectDir] {
				continue
			}
			seen[r.ProjectDir] = true
			for _, te := range h.taskProvider.GetLoopTasks(r.ProjectDir) {
				if te.Title != "" {
					titles[te.ID] = te.Title
				}
			}
		}
	}
	// Fall back to titles persisted on run records.
	for _, r := range runs {
		if r.TaskID != "" && titles[r.TaskID] == "" && r.TaskTitle != "" {
			titles[r.TaskID] = r.TaskTitle
		}
	}
	return titles
}

func (h *Handler) handleAPIProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := h.store.ListProjects(r.Context())
	if err != nil {
		http.Error(w, "failed to list projects", http.StatusInternalServerError)
		return
	}
	labels := projectLabels(projects)
	slugs := projectSlugs(projects)

	// Optional ?project=<dir> filters the result to a single project, letting
	// callers (e.g. `cloche health`) send the directory they already know
	// instead of computing a slug/label client-side.
	if projectFilter := r.URL.Query().Get("project"); projectFilter != "" {
		var filtered []string
		for _, dir := range projects {
			if dir == projectFilter {
				filtered = append(filtered, dir)
				break
			}
		}
		projects = filtered
	}

	type apiHealth struct {
		Status string `json:"status"`
		Passed int    `json:"passed"`
		Failed int    `json:"failed"`
		Total  int    `json:"total"`
	}
	// apiRepository is one [[repositories]] entry declared in a project's
	// .cloche/config.toml, as surfaced to the Tasks tab so it can
	// decide whether to render the repo sub-tab row (see docs/design/
	// console-repo-grouping-mock.html, option 1) — only projects declaring
	// more than one repository get one.
	type apiRepository struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	type apiProject struct {
		Dir                 string    `json:"dir"`
		Label               string    `json:"label"`
		Slug                string    `json:"slug"`
		Health              apiHealth `json:"health"`
		ActiveCount         int       `json:"active_count"`
		AttentionCount      int       `json:"attention_count"`
		AttentionComputedAt string    `json:"attention_computed_at"`
		// LoopRunning and LatestRunAt are cheap: they come from data already
		// fetched for health and active_count.
		LoopRunning bool   `json:"loop_running"`
		LatestRunAt string `json:"latest_run_at"`
		// Repositories lists every [[repositories]] entry declared for this
		// project (empty for legacy single-tree projects). The console only
		// renders the repo sub-tab row when there is more than one.
		Repositories []apiRepository `json:"repositories,omitempty"`
	}
	buildProject := func(dir, label, slug string, loopCapable bool) apiProject {
		runs, _ := h.store.ListRecentRunsByProject(r.Context(), dir, healthWindowSize)
		runValues := make([]domain.Run, len(runs))
		for j, rr := range runs {
			runValues[j] = *rr
		}
		health := domain.CalculateHealth(runValues, healthWindowSize)
		activeCount := h.countVisibleActiveRuns(r.Context(), dir)
		var latestRunAt time.Time
		if len(runs) > 0 {
			// runs is ordered most-recent-first, so the head is the latest.
			latestRunAt = runs[0].StartedAt
		}
		var attentionSnap attention.Snapshot
		if h.attentionProvider != nil {
			attentionSnap = h.attentionProvider.AttentionSnapshot(dir)
		}
		var repos []apiRepository
		if dir != "" {
			if proj, err := project.Load(dir); err == nil {
				for _, r := range proj.Repositories {
					repos = append(repos, apiRepository{Name: r.Name, Path: r.Path})
				}
			}
		}
		return apiProject{
			Dir:   dir,
			Label: label,
			Slug:  slug,
			Health: apiHealth{
				Status: string(health.Status),
				Passed: health.Passed,
				Failed: health.Failed,
				Total:  health.Total,
			},
			ActiveCount:         activeCount,
			AttentionCount:      len(attentionSnap.Items),
			AttentionComputedAt: apiTimeString(attentionSnap.ComputedAt),
			LoopRunning:         loopCapable && h.loopStatusFn != nil && h.loopStatusFn(dir),
			LatestRunAt:         apiTimeString(latestRunAt),
			Repositories:        repos,
		}
	}

	result := make([]apiProject, len(projects))
	for i, dir := range projects {
		result[i] = buildProject(dir, labels[dir], slugs[dir], true)
	}

	// The synthetic "system" project groups tasks/runs with no owning
	// project (ProjectDir "") — see SystemProjectSlug. It only appears once
	// such a row actually exists (checked via a single bounded read, not
	// unconditionally) and is skipped when the caller asked for a specific
	// registered project via ?project=.
	if r.URL.Query().Get("project") == "" {
		if systemRuns, _ := h.store.ListRecentRunsByProject(r.Context(), "", 1); len(systemRuns) > 0 {
			result = append(result, buildProject("", SystemProjectLabel, SystemProjectSlug, false))
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

// countVisibleActiveRuns counts runs in dir whose state is one of
// domain.ActiveRunStates (pending/running/waiting), for the project tab
// bar's active_count. Deliberately not sqlite.Store.CountActiveRunsByProject
// — that method counts pending/running only, mirroring the concurrency-slot
// occupancy concept (a waiting run holds no slot), which is a narrower idea
// than "should this project's tab show as active".
func (h *Handler) countVisibleActiveRuns(ctx context.Context, dir string) int {
	count := 0
	for _, state := range domain.ActiveRunStates {
		runs, _ := h.store.ListRunsFiltered(ctx, domain.RunListFilter{ProjectDir: dir, State: state})
		count += len(runs)
	}
	return count
}

func (h *Handler) handleAPIRunDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}

	projects, _ := h.store.ListProjects(r.Context())
	labels := projectLabels(projects)

	steps, _ := h.flattenRun(r.Context(), id, 0, -1)

	// Fetch child runs for the ChildRuns field — existing flat table links
	// still use this during migration to the full tree display.
	childRuns, _ := h.store.ListChildRuns(r.Context(), id)
	var apiChildren []apiRun
	for _, c := range childRuns {
		apiChildren = append(apiChildren, toAPIRun(c, labels))
	}

	detail := apiRunDetail{
		apiRun:         toAPIRun(run, labels),
		ContainerState: h.containerState(r.Context(), run),
		Steps:          steps,
		ChildRuns:      apiChildren,
		TokenUsage:     aggregateTokenUsage(steps),
		PromptFile:     resolvePromptFile(run.ProjectDir, run.WorkflowName),
		GitRevision:    shortSHA(run.BaseSHA),
	}

	if h.startTimings != nil {
		starts, err := h.startTimings.StartTimings(r.Context(), id)
		if err != nil {
			// Observational section: omit it rather than fail the run detail.
			log.Printf("web: loading container start timings for run %s: %v", id, err)
		} else {
			detail.ContainerStarts = toAPIContainerStarts(starts)
		}
	}

	// While running, the facts row's timing must agree with the task
	// stack's Running row: elapsed since the current unit of work (the
	// active run's own start, or its most recently (re)dispatched active
	// child, or the currently executing step on either — see
	// currentUnitStart), not the top-level run's own StartedAt, which stays
	// fixed across a retry. task is nil here (unlike the task-stack's use of
	// currentUnitStart) because run.StartedAt is already set for any run in
	// RunStateRunning, so runStartTime's pending-attempt fallback never
	// triggers.
	if run.State == domain.RunStateRunning {
		start := h.currentUnitStart(r.Context(), run, nil)
		detail.Timing = formatRunTimingAt(run.State, start, run.CompletedAt, time.Now())
	}

	if run.State == domain.RunStateParked {
		detail.ParkedTitle = run.ParkedTitle
		detail.ParkedSeconds = h.parkedSeconds(r.Context(), id)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(detail)
}

// parkedSeconds returns how many seconds have elapsed since runID's parked
// step (the reserved "parked" result — see domain.StepParked) completed, or
// 0 if no such step is recorded. Reads raw captures directly rather than
// domain.Run.StepExecutions, which GetRun never populates (see resumeRun's
// comment on the same subtlety).
func (h *Handler) parkedSeconds(ctx context.Context, runID string) int64 {
	caps, err := h.captures.GetCaptures(ctx, runID)
	if err != nil {
		return 0
	}
	for _, s := range mergeCaptures(caps) {
		if s.Result == domain.StepParked && !s.CompletedAt.IsZero() {
			return int64(time.Since(s.CompletedAt).Seconds())
		}
	}
	return 0
}

// apiStepInput is one recorded input of a step (see domain.StepInput).
type apiStepInput struct {
	Attempt   int    `json:"attempt"`
	Kind      string `json:"kind"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
}

// handleAPIStepInput serves the inputs a step ran with — the rendered prompt
// of an agent step, or a script/poll step's command and environment summary
// — one entry per execution attempt, oldest first. Kept apart from the
// step's log output on purpose: the console shows it in its own panel, and
// a prompt must never be interleaved with log lines that an agent may later
// read.
func (h *Handler) handleAPIStepInput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	step := r.PathValue("step")
	if _, err := h.store.GetRun(r.Context(), id); err != nil {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}
	sis, ok := h.store.(ports.StepInputStore)
	if !ok {
		http.Error(w, "step inputs are not stored", http.StatusNotImplemented)
		return
	}
	inputs, err := sis.ListStepInputs(r.Context(), id, step)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	out := make([]apiStepInput, 0, len(inputs))
	for _, in := range inputs {
		out = append(out, apiStepInput{
			Attempt:   in.Attempt,
			Kind:      string(in.Kind),
			Content:   in.Content,
			CreatedAt: in.CreatedAt.Format(time.RFC3339),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"run_id": id, "step_name": step, "inputs": out})
}

func (h *Handler) handleAPIStepOutput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	step := r.PathValue("step")
	logType := r.URL.Query().Get("type")  // optional: "script", "llm"
	format := r.URL.Query().Get("format") // optional: "raw" to skip parsing

	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}

	data, ok := h.readStepOutput(r.Context(), run, step, logType, 0, 0)
	if !ok {
		http.Error(w, "step output not found", http.StatusNotFound)
		return
	}
	if format != "raw" {
		data = logstream.ParseClaudeStream(data)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(data)
}

// readStepOutput returns the raw log of step in run: the log index first,
// then the v2 and legacy file conventions. It never falls back to container
// logs, which mix every step's output.
func (h *Handler) readStepOutput(ctx context.Context, run *domain.Run, step, logType string, try, of int) ([]byte, bool) {
	id := run.ID
	if h.logStore != nil {
		logFiles, err := h.logStore.GetLogFilesByStep(ctx, id, step)
		if err == nil {
			for _, lf := range logFiles {
				if logType != "" && lf.FileType != logType {
					continue
				}
				data, readErr := os.ReadFile(lf.FilePath)
				if readErr == nil && len(data) > 0 {
					return data, true
				}
			}
		}
	}

	// v2 path (.cloche/logs/<taskID>/<attemptID>/<workflow>-<step>.log), then
	// v2 without prefix (host workflows write <step>.log), then legacy
	// (.cloche/<runID>/output/<step>.log).
	legacyOutputDir := filepath.Join(run.ProjectDir, ".cloche", id, "output")
	var searchDirs []struct{ dir, prefix string }
	if run.AttemptID != "" && run.TaskID != "" {
		v2Dir := filepath.Join(run.ProjectDir, ".cloche", "logs", run.TaskID, run.AttemptID)
		searchDirs = append(searchDirs, struct{ dir, prefix string }{v2Dir, run.WorkflowName + "-"})
		searchDirs = append(searchDirs, struct{ dir, prefix string }{v2Dir, ""})
	}
	searchDirs = append(searchDirs, struct{ dir, prefix string }{legacyOutputDir, ""})

	// A step of a called workflow ("consult:wait-for-answer") keeps its log
	// one directory per calling step down.
	name := step
	for i := range searchDirs {
		dir, leaf, ok := domain.StepLogDir(searchDirs[i].dir, step)
		if !ok {
			return nil, false
		}
		searchDirs[i].dir, name = dir, leaf
		if leaf != step {
			searchDirs[i].prefix = ""
		}
	}

	for _, sd := range searchDirs {
		if logType == "llm" {
			llmPath := filepath.Join(sd.dir, sd.prefix+"llm-"+name+".log")
			if data, err := os.ReadFile(llmPath); err == nil && len(data) > 0 {
				return data, true
			}
		}
		outputPath := filepath.Join(sd.dir, sd.prefix+name+".log")
		if data, err := os.ReadFile(outputPath); err == nil && len(data) > 0 {
			return data, true
		}
	}
	if logType == "" {
		return h.liveStepOutput(ctx, run, step, try, of)
	}
	return nil, false
}

// liveSnapshot is the broadcaster history read once for a page build: the
// run chain (parent first) per run and the history per run id.
type liveSnapshot struct {
	chains  map[string][]string
	history map[string][]logstream.LogLine
}

type liveSnapshotKey struct{}

// withLiveSnapshot makes readStepOutput calls under ctx share one snapshot of
// the broadcaster history instead of copying it for every step.
func withLiveSnapshot(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveSnapshotKey{}, &liveSnapshot{
		chains: map[string][]string{}, history: map[string][]logstream.LogLine{}})
}

// chain is run's id preceded by the ids of the host runs above it, parent first.
func (sn *liveSnapshot) chain(ctx context.Context, h *Handler, run *domain.Run) []string {
	if c, ok := sn.chains[run.ID]; ok {
		return c
	}
	rev := []string{}
	seen := map[string]bool{}
	for r := run; r != nil && !seen[r.ID]; {
		seen[r.ID] = true
		rev = append(rev, r.ID)
		if r.ParentRunID == "" {
			break
		}
		parent, err := h.store.GetRun(ctx, r.ParentRunID)
		if err != nil {
			break
		}
		r = parent
	}
	ids := make([]string, len(rev))
	for i, id := range rev {
		ids[len(rev)-1-i] = id
	}
	sn.chains[run.ID] = ids
	return ids
}

func (sn *liveSnapshot) lines(h *Handler, id string) []logstream.LogLine {
	l, ok := sn.history[id]
	if !ok {
		l = h.logBroadcast.GetHistory(id)
		sn.history[id] = l
	}
	return l
}

// liveStepOutput is the output of step so far, from the log broadcaster's
// history. A container step's log file is copied out of the container only
// when the run ends, so until then the lines the agent streamed (and the
// output host steps published) exist only there. Lines published under the
// host runs above the run come first, then the run's own, because a called
// workflow's steps may be published to the run that called it. When the step
// ran of (>1) times, only the lines of the given try (1-based) are kept: the
// history is split at the step's "step_started:" status lines.
func (h *Handler) liveStepOutput(ctx context.Context, run *domain.Run, step string, try, of int) ([]byte, bool) {
	if h.logBroadcast == nil || runFinished(run) {
		return nil, false
	}
	sn, _ := ctx.Value(liveSnapshotKey{}).(*liveSnapshot)
	if sn == nil {
		sn, _ = withLiveSnapshot(ctx).Value(liveSnapshotKey{}).(*liveSnapshot)
	}
	ids := sn.chain(ctx, h, run)
	inChain := map[string]bool{}
	for _, id := range ids {
		inChain[id] = true
	}
	// The broadcaster evicts its oldest lines, so the earliest tries'
	// step_started lines may be gone. Then the surviving starts are the last
	// ones: offset the try number by the evicted count, and give a try whose
	// start was evicted no output rather than a later try's.
	offset := 0
	if of > 1 {
		total := 0
		for _, id := range ids {
			for _, l := range sn.lines(h, id) {
				if name, ok := strings.CutPrefix(l.Content, "step_started: "); ok && l.Type == "status" && name == step {
					total++
				}
			}
		}
		offset = max(of-total, 0)
	}
	var lines []string
	for _, id := range ids {
		started := 0
		for _, l := range sn.lines(h, id) {
			if l.Type == "status" {
				if name, ok := strings.CutPrefix(l.Content, "step_started: "); ok && name == step {
					started++
				}
				continue
			}
			if l.StepName != step || l.Content == "" {
				continue
			}
			if l.RunID != "" && !inChain[l.RunID] {
				continue
			}
			if of > 1 {
				if started == 0 && offset > 0 {
					continue // belongs to a try whose start was evicted
				}
				if max(started, 1)+offset != try {
					continue
				}
			}
			lines = append(lines, strings.TrimRight(l.Content, "\n"))
		}
	}
	if len(lines) == 0 {
		return nil, false
	}
	return []byte(strings.Join(lines, "\n") + "\n"), true
}

func (h *Handler) handleAPIStopRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "run not found"})
		return
	}

	// Only allow stopping active runs. RunStateWaiting (a poll step) and RunStateParked are included so a run
	// stuck awaiting a help-thread reply can be cancelled from the parked
	// pane instead of only being resumable.
	if run.State != domain.RunStatePending && run.State != domain.RunStateRunning && run.State != domain.RunStateWaiting && run.State != domain.RunStateParked {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "run is not active"})
		return
	}

	// Prefer the daemon-level stop path (handles both host and container runs).
	if h.stopRunFn != nil && run.TaskID != "" {
		if err := h.stopRunFn(r.Context(), run.TaskID); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("failed to stop run: %v", err)})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		return
	}

	// Fallback: stop container directly (runs launched outside the loop).
	mgr, ok := h.container.(ContainerManager)
	if !ok || run.ContainerID == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "container management not available"})
		return
	}

	if err := mgr.Stop(r.Context(), run.ContainerID); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("failed to stop run: %v", err)})
		return
	}

	run.Complete(domain.RunStateCancelled)
	if err := h.store.UpdateRun(r.Context(), run); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("failed to update run: %v", err)})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (h *Handler) handleAPIDeleteContainer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "run not found"})
		return
	}

	mgr, ok := h.container.(ContainerManager)
	if !ok || run.ContainerID == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "container management not available"})
		return
	}

	if err := mgr.Remove(r.Context(), run.ContainerID); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("failed to remove container: %v", err)})
		return
	}

	run.ContainerKept = false
	if err := h.store.UpdateRun(r.Context(), run); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("failed to update run: %v", err)})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// containerFailure is one retained container that could not be removed.
type containerFailure struct {
	Run    string
	Reason string
}

// removeContainers stops and removes retained containers for the given runs,
// updating the ContainerKept flag in the store. It returns the number of
// containers successfully removed and the runs that failed, with why.
func (h *Handler) removeContainers(ctx context.Context, mgr ContainerManager, runs []*domain.Run) (int, []containerFailure) {
	var deleted int
	var failures []containerFailure
	fail := func(run *domain.Run, format string, args ...any) {
		failures = append(failures, containerFailure{Run: run.ID, Reason: fmt.Sprintf(format, args...)})
	}
	for _, run := range runs {
		if !run.ContainerKept || run.ContainerID == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			// Out of time, or shutting down: count what is left as failed.
			fail(run, "delete stopped: %v", err)
			continue
		}
		// Check container is not running
		status, err := mgr.Inspect(ctx, run.ContainerID)
		if err != nil && !errors.Is(err, ports.ErrContainerNotFound) {
			// Docker did not answer: the container may well still exist.
			fail(run, "inspect failed: %v", err)
			continue
		}
		if err != nil {
			// Container already gone — just clear the flag
			run.ContainerKept = false
			if err := h.clearKept(ctx, run); err != nil {
				fail(run, "update failed: %v", err)
				continue
			}
			deleted++
			continue
		}
		if status.Running {
			// Stop first, then remove
			if err := mgr.Stop(ctx, run.ContainerID); err != nil {
				fail(run, "stop failed: %v", err)
				continue
			}
		}
		if err := mgr.Remove(ctx, run.ContainerID); err != nil {
			fail(run, "%v", err)
			continue
		}
		run.ContainerKept = false
		if err := h.clearKept(ctx, run); err != nil {
			fail(run, "update failed: %v", err)
			continue
		}
		deleted++
	}
	return deleted, failures
}

// clearKept persists run (with ContainerKept already cleared) on a short
// context detached from ctx's cancellation: the container is already gone, so
// the store must learn it even if the delete deadline has just passed.
func (h *Handler) clearKept(ctx context.Context, run *domain.Run) error {
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return h.store.UpdateRun(uctx, run)
}

// maxFailureReasons is how many distinct reasons a delete's error spells out.
const maxFailureReasons = 3

// summarizeFailures is the error for a delete that left containers behind:
// how many could not be removed and why, each distinct reason once with its
// count, never one entry per container.
func summarizeFailures(removed int, failures []containerFailure) string {
	var order []string
	count := map[string]int{}
	for _, f := range failures {
		if count[f.Reason] == 0 {
			order = append(order, f.Reason)
		}
		count[f.Reason]++
	}
	sort.SliceStable(order, func(i, j int) bool { return count[order[i]] > count[order[j]] })
	var parts []string
	for i, reason := range order {
		if i == maxFailureReasons {
			parts = append(parts, fmt.Sprintf("and %d other reasons", len(order)-i))
			break
		}
		if count[reason] > 1 {
			reason = fmt.Sprintf("%s (%d containers)", reason, count[reason])
		}
		parts = append(parts, reason)
	}
	return fmt.Sprintf("%d of %d could not be removed: %s", len(failures), removed+len(failures), strings.Join(parts, "; "))
}

// defaultLogTail is the maximum number of log lines sent on initial page load.
const defaultLogTail = 1000

// fullLogPath returns the path to the full.log for a run.
// For v2 runs (with AttemptID and TaskID set), uses the v2 .cloche/logs/ path.
// For legacy runs, uses .cloche/<runID>/output/full.log.
func fullLogPath(run *domain.Run) string {
	if run.AttemptID != "" && run.TaskID != "" {
		return filepath.Join(run.ProjectDir, ".cloche", "logs", run.TaskID, run.AttemptID, "full.log")
	}
	return filepath.Join(run.ProjectDir, ".cloche", run.ID, "output", "full.log")
}

// handleAPIStream serves an SSE stream of log lines for a run.
// For active runs, it subscribes to the live broadcaster.
// For completed runs, it serves the archived full.log then closes.
// The initial load is capped to the last defaultLogTail lines; a "meta"
// SSE event is sent first when earlier lines were skipped.
func (h *Handler) handleAPIStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	isComplete := run.State == domain.RunStateSucceeded ||
		run.State == domain.RunStateFailed ||
		run.State == domain.RunStateCancelled

	if isComplete {
		// Serve archived full.log (capped to last defaultLogTail lines)
		h.streamFullLog(w, flusher, run, defaultLogTail)
		// Send done event
		fmt.Fprintf(w, "event: done\ndata: %s\n\n", string(run.State))
		flusher.Flush()
		return
	}

	// Active run: subscribe to live broadcaster if it has an active entry.
	// Without IsActive check, SubscribeWithHistory creates an empty
	// subscription that never receives messages, causing the browser to
	// hang with no output.
	if h.logBroadcast != nil && h.logBroadcast.IsActive(id) {
		streamBroadcastLog(w, flusher, r, h.logBroadcast, id)
		return
	}

	// Broadcaster not active for this run — fall back to full.log.
	h.streamFullLog(w, flusher, run, defaultLogTail)
	fmt.Fprintf(w, "event: done\ndata: %s\n\n", string(run.State))
	flusher.Flush()
}

// lastEventSeq parses the browser-supplied Last-Event-ID header (sent
// automatically by EventSource on reconnect, echoing the highest "id:"
// value it has received) into the sequence number the client has already
// consumed. Returns -1 (meaning "nothing yet, send from the start") when
// the header is absent or unparseable — the same value a fresh connection
// implicitly requests.
func lastEventSeq(r *http.Request) int {
	v := r.Header.Get("Last-Event-ID")
	if v == "" {
		return -1
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -1
	}
	return n
}

// streamBroadcastLog subscribes to the broadcaster's live stream for runID
// and writes it to w as SSE, honoring Last-Event-ID for reconnect resume
// (see logstream.Broadcaster.SubscribeFromSeq). Each log-line event carries
// an "id:" field (its position in the run's history) so the browser sends
// Last-Event-ID automatically on its next reconnect, letting the server
// resume from there instead of replaying everything already delivered. If
// the requested offset has fallen out of the broadcaster's retained
// history window (see logstream.DefaultHistoryCap), a "reset" event is
// sent first so the client knows to discard what it has and rebuild from
// this fresh window rather than silently showing a gapped log.
func streamBroadcastLog(w http.ResponseWriter, flusher http.Flusher, r *http.Request, b *logstream.Broadcaster, runID string) {
	sub, lines, baseSeq, gapFree := b.SubscribeFromSeq(runID, lastEventSeq(r))
	defer b.Unsubscribe(runID, sub)

	if !gapFree {
		fmt.Fprintf(w, "event: reset\ndata: {}\n\n")
	}

	seq := baseSeq
	for _, line := range lines {
		parsed := parseLLMLogLine(line)
		if parsed.Type != "" {
			data, _ := json.Marshal(parsed)
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", seq, data)
		}
		seq++
	}
	// The replay is complete. The client compares how many lines it covered
	// with the logs API's count: this stream covers the host run only, so it
	// can fall short without any reset.
	fmt.Fprintf(w, "event: live\ndata: replayed\n\n")
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-sub.C:
			if !ok {
				// Stream finished (run completed)
				fmt.Fprintf(w, "event: done\ndata: completed\n\n")
				flusher.Flush()
				return
			}
			parsed := parseLLMLogLine(line)
			if parsed.Type != "" {
				data, _ := json.Marshal(parsed)
				fmt.Fprintf(w, "id: %d\ndata: %s\n\n", seq, data)
				flusher.Flush()
			}
			seq++
		}
	}
}

// handleAPILogs serves paginated log lines as JSON for loading earlier output.
// Query params:
//   - end:   exclusive upper bound (visible line index); defaults to total lines
//   - limit: max lines to return; defaults to defaultLogTail
//
// Response: {"lines": [...], "total": N, "start": S, "end": E}
func (h *Handler) handleAPILogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}

	logPath := fullLogPath(run)
	lines, err := readVisibleLogLines(logPath)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"lines": []logstream.LogLine{}, "total": 0, "start": 0, "end": 0})
		return
	}

	total := len(lines)

	end := total
	if v := r.URL.Query().Get("end"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= total {
			end = n
		}
	}

	limit := defaultLogTail
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}

	start := end - limit
	if start < 0 {
		start = 0
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"lines": lines[start:end],
		"total": total,
		"start": start,
		"end":   end,
	})
}

// handleAPIAttemptStream serves an SSE stream of log lines for an attempt.
// For active attempts, it subscribes to the live broadcaster using the host run ID.
// For completed attempts, it serves the archived full.log then closes.
func (h *Handler) handleAPIAttemptStream(w http.ResponseWriter, r *http.Request) {
	attemptID := r.PathValue("id")

	runs, err := h.store.ListRunsFiltered(r.Context(), domain.RunListFilter{AttemptID: attemptID})
	if err != nil || len(runs) == 0 {
		http.Error(w, "attempt not found", http.StatusNotFound)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Find host run (no parent) — that's the primary orchestration run for the attempt.
	var hostRun *domain.Run
	for _, rr := range runs {
		if rr.ParentRunID == "" {
			hostRun = rr
			break
		}
	}
	if hostRun == nil {
		hostRun = runs[0]
	}

	isComplete := func(rr *domain.Run) bool {
		return rr.State == domain.RunStateSucceeded ||
			rr.State == domain.RunStateFailed ||
			rr.State == domain.RunStateCancelled
	}

	// Check if any run in the attempt is still active.
	var activeRun *domain.Run
	for _, rr := range runs {
		if !isComplete(rr) {
			activeRun = rr
			break
		}
	}

	if activeRun == nil {
		// All runs complete — serve archived full.log using host run for path resolution.
		h.streamFullLog(w, flusher, hostRun, defaultLogTail)
		fmt.Fprintf(w, "event: done\ndata: %s\n\n", string(hostRun.State))
		flusher.Flush()
		return
	}

	// Active attempt — subscribe to broadcaster using the active host run's ID.
	streamRunID := activeRun.ID
	if hostRun != nil && (activeRun.ParentRunID == "" || hostRun.ID == activeRun.ID) {
		streamRunID = hostRun.ID
	}

	if h.logBroadcast != nil && h.logBroadcast.IsActive(streamRunID) {
		streamBroadcastLog(w, flusher, r, h.logBroadcast, streamRunID)
		return
	}

	// Broadcaster not active — fall back to full.log.
	h.streamFullLog(w, flusher, hostRun, defaultLogTail)
	fmt.Fprintf(w, "event: done\ndata: %s\n\n", string(hostRun.State))
	flusher.Flush()
}

// handleAPIAttemptLogs serves paginated log lines for an attempt as JSON.
func (h *Handler) handleAPIAttemptLogs(w http.ResponseWriter, r *http.Request) {
	attemptID := r.PathValue("id")

	runs, err := h.store.ListRunsFiltered(r.Context(), domain.RunListFilter{AttemptID: attemptID})
	if err != nil || len(runs) == 0 {
		http.Error(w, "attempt not found", http.StatusNotFound)
		return
	}

	// Use host run for log path resolution.
	var hostRun *domain.Run
	for _, rr := range runs {
		if rr.ParentRunID == "" {
			hostRun = rr
			break
		}
	}
	if hostRun == nil {
		hostRun = runs[0]
	}

	// A running attempt may have no full.log yet, or one that lacks the
	// output of steps still running; the broadcaster holds those lines.
	lines, err := readVisibleLogLines(fullLogPath(hostRun))
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("reading attempt log %s: %v", fullLogPath(hostRun), err)
			http.Error(w, "failed to read attempt log", http.StatusInternalServerError)
			return
		}
		lines = nil
	}
	lines = h.mergeAttemptLive(lines, hostRun, runs)
	if lines == nil {
		lines = []logstream.LogLine{}
	}

	total := len(lines)

	end := total
	if v := r.URL.Query().Get("end"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= total {
			end = n
		}
	}

	limit := defaultLogTail
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}

	start := end - limit
	if start < 0 {
		start = 0
	}
	// from: refetch only lines at or after an index the client has seen up to.
	if v := r.URL.Query().Get("from"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			start = n
			if start > end {
				start = end
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"lines":       lines[start:end],
		"total":       total,
		"start":       start,
		"end":         end,
		"step_starts": stepStarts(lines),
	})
}

// logLineRegex parses "[timestamp] [type] content" format from full.log.
var logLineRegex = regexp.MustCompile(`^\[([^\]]+)\] \[([^\]]+)\] (.*)$`)

// readVisibleLogLines reads a full.log file and returns all visible (non-empty-type)
// log lines after parsing and LLM filtering. Each line's StepName is inferred by
// tracking step_started / step_completed status messages in sequence.
func readVisibleLogLines(logPath string) ([]logstream.LogLine, error) {
	f, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []logstream.LogLine
	var currentStep string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 256*1024), 1024*1024) // 1MB max to handle large Claude JSON lines
	for scanner.Scan() {
		line := parseFullLogLine(scanner.Text())
		line = inferStepName(line, &currentStep)
		line = parseLLMLogLine(line)
		if line.Type == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines, scanner.Err()
}

// inferStepName sets line.StepName from the sequential step_started /
// step_completed status messages tracked in *current, so that lines carry
// the step they belong to and the frontend can route each to its panel.
func inferStepName(line logstream.LogLine, current *string) logstream.LogLine {
	if line.Type != "status" {
		line.StepName = *current
		return line
	}
	if after, ok := strings.CutPrefix(line.Content, "step_started: "); ok {
		*current = after
		line.StepName = after
	} else if after, ok := strings.CutPrefix(line.Content, "step_completed: "); ok {
		// Content is "step_completed: <step> -> <result>"
		if idx := strings.Index(after, " -> "); idx >= 0 {
			line.StepName = after[:idx]
		} else {
			line.StepName = after
		}
		*current = ""
	} else {
		line.StepName = *current
	}
	return line
}

// stepStart marks where a step's first line sits in the attempt's log.
type stepStart struct {
	Name  string `json:"name"`
	Index int    `json:"index"`
}

// stepStarts lists every step_started line in lines, in order, with its index.
func stepStarts(lines []logstream.LogLine) []stepStart {
	out := []stepStart{}
	for i, l := range lines {
		if l.Type != "status" {
			continue
		}
		if name, ok := strings.CutPrefix(l.Content, "step_started: "); ok {
			out = append(out, stepStart{Name: name, Index: i})
		}
	}
	return out
}

// mergeLiveLines appends to the archived lines the live (broadcast) lines
// that the archive does not hold yet. Live lines are matched to archive lines
// in order, by type and content, never by step name or count: the archive is
// the full log while the live window may be trimmed from the front by the
// broadcaster's history cap, may carry lines with no step (or an inferred
// step differing from the archive's), and may hold a step's earlier
// execution next to its re-run. A live line is already archived when an equal
// archived line sits at or after the position of the last matched one.
func mergeLiveLines(archived, live []logstream.LogLine) []logstream.LogLine {
	return append(archived, unarchivedLiveLines(archived, live)...)
}

// unarchivedLiveLines returns the live lines the archive does not hold yet
// (see mergeLiveLines for the matching rules), leaving archived untouched.
func unarchivedLiveLines(archived, live []logstream.LogLine) []logstream.LogLine {
	return unarchivedUnclaimed(archived, live, map[int]bool{})
}

// unarchivedUnclaimed is unarchivedLiveLines restricted to archive positions
// not in claimed; the archive positions it matches are added to claimed. The
// archive carries no run attribution, so runs matched earlier claim their
// archived lines and later runs cannot mistake them for their own.
func unarchivedUnclaimed(archived, live []logstream.LogLine, claimed map[int]bool) []logstream.LogLine {
	type key struct{ typ, content string }
	pos := make(map[key][]int, len(archived))
	for i, l := range archived {
		if claimed[i] {
			continue
		}
		k := key{l.Type, l.Content}
		pos[k] = append(pos[k], i)
	}
	next := 0 // archived[:next] are matched or behind a matched line
	var fresh []logstream.LogLine
	for _, l := range live {
		idx := pos[key{l.Type, l.Content}]
		j := sort.SearchInts(idx, next)
		if j < len(idx) {
			next = idx[j] + 1
			claimed[idx[j]] = true
			continue
		}
		fresh = append(fresh, l)
	}
	return fresh
}

// liveRunLines returns the visible lines still held by the broadcaster for
// one active run, with step names inferred.
func (h *Handler) liveRunLines(runID string) []logstream.LogLine {
	if h.logBroadcast == nil || !h.logBroadcast.IsActive(runID) {
		return nil
	}
	var out []logstream.LogLine
	current := ""
	for _, l := range h.logBroadcast.GetHistory(runID) {
		if l.StepName == "" {
			l = inferStepName(l, &current)
		} else if l.Type == "status" {
			current = l.StepName
			if strings.HasPrefix(l.Content, "step_completed: ") {
				current = ""
			}
		}
		l = parseLLMLogLine(l)
		if l.Type != "" {
			out = append(out, l)
		}
	}
	return out
}

// mergeAttemptLive adds the live lines of an attempt's runs to the archived
// log. All runs of an attempt share one full.log, so any run's live lines may
// already be in the archive: each run's live lines are deduplicated against
// the archive as read (not against each other's additions), host first, each run
// claiming the archived lines it matched so later runs skip them, then appended
// host first, then the other runs in run-ID order so the order is stable
// across fetches and from=<index> stays valid as lines move into the archive.
func (h *Handler) mergeAttemptLive(archived []logstream.LogLine, hostRun *domain.Run, runs []*domain.Run) []logstream.LogLine {
	var others []*domain.Run
	for _, rr := range runs {
		if rr.ID != hostRun.ID {
			others = append(others, rr)
		}
	}
	sort.Slice(others, func(i, j int) bool { return others[i].ID < others[j].ID })
	// The host is matched first and claims the archived lines it holds, so a
	// child's new line equal to an archived host line is not dropped.
	claimed := map[int]bool{}
	merged := append(archived, unarchivedUnclaimed(archived, h.liveRunLines(hostRun.ID), claimed)...)
	for _, rr := range others {
		merged = append(merged, unarchivedUnclaimed(archived, h.liveRunLines(rr.ID), claimed)...)
	}
	return merged
}

// streamFullLog reads the archived full.log file and sends its entries as SSE events.
// LLM-type lines are parsed from raw Claude JSON into human-readable text.
// If tail > 0 and the log has more lines, only the last tail lines are sent and a
// "meta" SSE event is emitted first with total_lines and skipped counts.
func (h *Handler) streamFullLog(w http.ResponseWriter, flusher http.Flusher, run *domain.Run, tail int) {
	logPath := fullLogPath(run)
	lines, err := readVisibleLogLines(logPath)
	if err != nil {
		return
	}

	total := len(lines)
	start := 0
	if tail > 0 && total > tail {
		start = total - tail
	}

	// Send metadata event when earlier lines were skipped
	if start > 0 {
		meta, _ := json.Marshal(map[string]int{"total_lines": total, "skipped": start})
		fmt.Fprintf(w, "event: meta\ndata: %s\n\n", meta)
		flusher.Flush()
	}

	for _, line := range lines[start:] {
		data, _ := json.Marshal(line)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}
}

// parseLLMLogLine parses a LogLine whose type is "llm". If the content is
// Claude stream JSON, it extracts the human-readable text. Protocol-only
// events return a LogLine with an empty Type (caller should skip it).
// Non-llm lines are returned unchanged.
func parseLLMLogLine(line logstream.LogLine) logstream.LogLine {
	if line.Type != "llm" {
		return line
	}
	text, ok := logstream.ParseClaudeLine([]byte(line.Content))
	if !ok {
		return logstream.LogLine{} // signal to skip
	}
	line.Content = text
	return line
}

// parseFullLogLine parses a "[timestamp] [type] content" line into a LogLine.
func parseFullLogLine(text string) logstream.LogLine {
	m := logLineRegex.FindStringSubmatch(text)
	if m == nil {
		return logstream.LogLine{
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Type:      "script",
			Content:   text,
		}
	}
	return logstream.LogLine{
		Timestamp: m[1],
		Type:      m[2],
		Content:   m[3],
	}
}

// --- Project detail handlers ---

// SystemProjectSlug is the synthetic project tab that groups tasks and runs
// with no owning project (ProjectDir "") — e.g. a `cloche run` invoked
// outside a registered project, or historical rows that predate recording
// the invoking directory. See resolveProjectDir and handleAPIProjects.
//
// The slug is "_system" because /trends and /system are redesign pages;
// projectSlugs never hands "_system" (or those page names) to a project.
const SystemProjectSlug = "_system"

// SystemProjectLabel is the display label for SystemProjectSlug.
const SystemProjectLabel = "System"

// resolveProjectDir resolves the {name} URL segment to a project directory.
// It accepts, in order: the current URL-safe slug (see projectSlugs), the
// literal project directory (so callers that already know the absolute path
// — e.g. the CLI — can skip slug computation entirely and let the daemon map
// it), the pre-slug "parent/base" label format for one release (so old
// bookmarks keep working), and the synthetic SystemProjectSlug, which always
// resolves to ProjectDir "" regardless of whether any project-less rows
// currently exist (so a direct link never 404s out from under a client that
// raced the project list). Returns (dir, slug, ok), where
// slug is always the current canonical slug for dir, suitable for building
// further links. Writes a JSON error response if not found.
func (h *Handler) resolveProjectDir(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	if dir, slug, ok := h.findProjectDir(r.Context(), r.PathValue("name")); ok {
		return dir, slug, true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	json.NewEncoder(w).Encode(map[string]string{"error": "project not found"})
	return "", "", false
}

// findProjectDir maps a project slug (or directory, or legacy label) to its
// directory and canonical slug, without writing a response.
func (h *Handler) findProjectDir(ctx context.Context, name string) (string, string, bool) {
	projects, _ := h.store.ListProjects(ctx)
	slugs := projectSlugs(projects)
	for dir, slug := range slugs {
		if slug == name || dir == name {
			return dir, slug, true
		}
	}
	for dir, label := range legacyProjectLabels(projects) {
		// A reserved label is a project whose slug was suffixed; its old
		// bare URL belongs to a page or the System console now.
		if label == name && !reservedProjectSlugs[label] {
			return dir, slugs[dir], true
		}
	}
	if name == SystemProjectSlug {
		return "", SystemProjectSlug, true
	}
	return "", "", false
}

// handleProjectTasks renders the project page's Tasks tab for GET /{slug}.
func (h *Handler) handleProjectTasks(w http.ResponseWriter, r *http.Request) {
	dir, slug, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	if slug == SystemProjectSlug {
		http.Redirect(w, r, "/system", http.StatusFound) // the pseudo-project has no Tasks tab
		return
	}
	h.renderProjectPage(w, r, http.StatusOK, dir, slug, projectTabTasks, "", "")
}

// handleProjectRepo serves GET /{slug}/{repo}: the Tasks tab narrowed to one
// repository of a multi-repository project. Any other second segment is a task
// id, which lives at /{slug}/tasks/{id}.
func (h *Handler) handleProjectRepo(w http.ResponseWriter, r *http.Request) {
	dir, slug, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	seg := r.PathValue("taskID")
	if slug == SystemProjectSlug {
		http.Redirect(w, r, "/system", http.StatusFound)
		return
	}
	if slices.Contains(projectRepoNames(dir), seg) {
		h.renderProjectPage(w, r, http.StatusOK, dir, slug, projectTabTasks, seg, "")
		return
	}
	if seg == "" || strings.Contains(seg, "/") {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/"+url.PathEscape(slug)+"/tasks/"+url.PathEscape(seg), http.StatusFound)
}

// --- Legacy URL redirects ---
//
// The pre-console dashboard used /, /projects/{name}[/runs], /runs[/{id}],
// /tasks/{id}, and /failed-tasks. Apart from "/", now the Status page, these
// routes redirect to "/" or into the console's /{project-slug}[/{task-id}]
// scheme for one release before being removed entirely.

// handleLegacyProjectRedirect redirects GET /projects/{name} and
// GET /projects/{name}/runs to GET /{slug}.
func (h *Handler) handleLegacyProjectRedirect(w http.ResponseWriter, r *http.Request) {
	_, slug, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	http.Redirect(w, r, "/"+url.PathEscape(slug), http.StatusFound)
}

// handleLegacyRunsRedirect redirects GET /runs to GET /.
func (h *Handler) handleLegacyRunsRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/", http.StatusFound)
}

// handleLegacyRunRedirect redirects GET /runs/{id} to the console shell for
// the run's project and task, e.g. GET /{slug}/{task-id}. A run with no task
// redirects to its own page, GET /{slug}/runs/{run-id}.
func (h *Handler) handleLegacyRunRedirect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	run, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}
	projects, _ := h.store.ListProjects(r.Context())
	slugs := projectSlugs(projects)
	slug := slugs[run.ProjectDir]
	if slug == "" {
		slug = filepath.Base(run.ProjectDir)
	}
	dest := "/" + url.PathEscape(slug)
	if run.TaskID != "" {
		dest += "/" + url.PathEscape(run.TaskID)
	} else {
		// No task page exists for it: land on the run's own page.
		dest += "/runs/" + url.PathEscape(run.ID)
	}
	http.Redirect(w, r, dest, http.StatusFound)
}

// handleLegacyTaskRedirect redirects GET /tasks/{taskID} to
// GET /{slug}/{taskID}.
func (h *Handler) handleLegacyTaskRedirect(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("taskID")
	runs, err := h.store.ListRunsFiltered(r.Context(), domain.RunListFilter{TaskID: taskID})
	if err != nil || len(runs) == 0 {
		http.Error(w, "task not found", http.StatusNotFound)
		return
	}
	projects, _ := h.store.ListProjects(r.Context())
	slugs := projectSlugs(projects)
	slug := slugs[runs[0].ProjectDir]
	if slug == "" {
		slug = filepath.Base(runs[0].ProjectDir)
	}
	http.Redirect(w, r, "/"+url.PathEscape(slug)+"/"+url.PathEscape(taskID), http.StatusFound)
}

// handleLegacyFailedTasksRedirect redirects GET /failed-tasks to GET /.
func (h *Handler) handleLegacyFailedTasksRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/", http.StatusFound)
}

func (h *Handler) handleAPIWorkflows(w http.ResponseWriter, r *http.Request) {
	dir, _, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}

	clocheDir := filepath.Join(dir, ".cloche")
	entries, err := os.ReadDir(clocheDir)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{})
		return
	}

	type apiWire struct {
		From     string `json:"from"`
		Result   string `json:"result"`
		To       string `json:"to"`
		Implicit bool   `json:"implicit,omitempty"`
	}
	type apiStepDef struct {
		Name    string            `json:"name"`
		Type    string            `json:"type"`
		Results []string          `json:"results"`
		Config  map[string]string `json:"config"`
	}
	type apiWorkflow struct {
		Name      string       `json:"name"`
		File      string       `json:"file"`
		Location  string       `json:"location"`
		Steps     []apiStepDef `json:"steps"`
		Wires     []apiWire    `json:"wires"`
		EntryStep string       `json:"entry_step"`
		Builtin   bool         `json:"builtin,omitempty"`
	}

	toAPIWorkflow := func(wf *domain.Workflow, file string) apiWorkflow {
		var steps []apiStepDef
		for _, s := range wf.Steps {
			steps = append(steps, apiStepDef{
				Name:    s.Name,
				Type:    string(s.Type),
				Results: s.Results,
				Config:  s.Config,
			})
		}
		sort.Slice(steps, func(i, j int) bool { return steps[i].Name < steps[j].Name })

		var wires []apiWire
		for _, wire := range wf.Wiring {
			wires = append(wires, apiWire{From: wire.From, Result: wire.Result, To: wire.To, Implicit: wire.Implicit})
		}

		location := "container"
		if wf.Location == domain.LocationHost {
			location = "host"
		}

		return apiWorkflow{
			Name:      wf.Name,
			File:      file,
			Location:  location,
			Steps:     steps,
			Wires:     wires,
			EntryStep: wf.EntryStep,
			Builtin:   wf.Builtin,
		}
	}

	var workflows []apiWorkflow
	seen := make(map[string]bool)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".cloche") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(clocheDir, e.Name()))
		if err != nil {
			continue
		}
		wfs, err := dsl.ParseAll(string(data))
		if err != nil {
			continue
		}
		for _, wf := range wfs {
			seen[wf.Name] = true
			workflows = append(workflows, toAPIWorkflow(wf, filepath.Join(".cloche", e.Name())))
		}
	}

	for name, wf := range builtin.All() {
		if seen[name] {
			continue
		}
		workflows = append(workflows, toAPIWorkflow(wf, ""))
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(workflows)
}

// lookupWorkflow finds a workflow by name, scanning a project's .cloche
// files first and falling back to built-ins. Returns nil if not found.
func lookupWorkflow(dir, workflowName string) *domain.Workflow {
	clocheDir := filepath.Join(dir, ".cloche")
	entries, _ := os.ReadDir(clocheDir)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".cloche") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(clocheDir, e.Name()))
		if err != nil {
			continue
		}
		wfs, err := dsl.ParseAll(string(data))
		if err != nil {
			continue
		}
		if found, ok := wfs[workflowName]; ok {
			return found
		}
	}
	if found, ok := builtin.Lookup(workflowName); ok {
		return found
	}
	return nil
}

// promptFileRefRegex matches the DSL's file("...") config-value syntax,
// e.g. `prompt = file(".cloche/prompts/implement.md")`.
var promptFileRefRegex = regexp.MustCompile(`^file\("(.+)"\)$`)

// resolvePromptFile returns the prompt template path configured on the
// first step (in file order) of the named workflow that references one via
// file("..."), or "" if the workflow can't be found or has no such step
// (e.g. its prompt is an inline string rather than a file reference).
func resolvePromptFile(dir, workflowName string) string {
	// The synthetic system project (dir "" — see SystemProjectSlug) has no
	// .cloche/ of its own; lookupWorkflow resolves relative to dir, and
	// joining onto "" would resolve relative to the daemon's own working
	// directory instead of correctly finding nothing.
	if dir == "" {
		return ""
	}
	wf := lookupWorkflow(dir, workflowName)
	if wf == nil {
		return ""
	}
	for _, s := range wf.Steps {
		p, ok := s.Config["prompt"]
		if !ok {
			continue
		}
		if m := promptFileRefRegex.FindStringSubmatch(p); m != nil {
			return m[1]
		}
	}
	return ""
}

func (h *Handler) handleAPIStepContent(w http.ResponseWriter, r *http.Request) {
	dir, _, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	workflowName := r.PathValue("workflow")
	stepName := r.PathValue("step")

	wf := lookupWorkflow(dir, workflowName)
	if wf == nil {
		http.Error(w, "workflow not found", http.StatusNotFound)
		return
	}

	step, ok := wf.Steps[stepName]
	if !ok {
		http.Error(w, "step not found", http.StatusNotFound)
		return
	}

	// Try to read the referenced file from step config
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")

	// Built-in steps carry literal content (prompt text, shell script) directly
	// in their config, with no project-relative files to resolve.
	if wf.Builtin {
		if prompt := step.Config["prompt"]; prompt != "" {
			w.Write([]byte(prompt))
			return
		}
		if run := step.Config["run"]; run != "" {
			w.Write([]byte(run))
			return
		}
		http.Error(w, "no content available", http.StatusNotFound)
		return
	}

	if prompt := step.Config["prompt"]; prompt != "" {
		content, err := resolveFileRef(prompt, dir)
		if err == nil {
			w.Write([]byte(content))
			return
		}
	}
	// A command or poll file that is missing or refused is served as empty; the
	// Workflows tab says why.
	if cmd := step.Config["command"]; cmd != "" {
		content, _ := resolveFileRef(cmd, dir)
		w.Write([]byte(content))
		return
	}
	if script := step.Config["poll"]; script != "" {
		content, _ := resolveFileRef(script, dir)
		w.Write([]byte(content))
		return
	}
	if run := step.Config["run"]; run != "" {
		// For file() references, only serve content from .cloche/scripts/ text files
		if strings.HasPrefix(run, `file("`) && strings.HasSuffix(run, `")`) {
			refPath := run[6 : len(run)-2]
			cleanRef := filepath.Clean(refPath)
			scriptsPrefix := filepath.Join(".cloche", "scripts") + string(filepath.Separator)
			if strings.HasPrefix(cleanRef, scriptsPrefix) {
				content, err := resolveFileRef(run, dir)
				if err == nil {
					w.Write([]byte(content))
					return
				}
			}
			return
		}
		// Bare command: only serve script content from .cloche/scripts/
		if scriptContent := readScriptFromCommand(run, dir); scriptContent != "" {
			w.Write([]byte(scriptContent))
			return
		}
		return
	}
	if wfName := step.Config["workflow_name"]; wfName != "" {
		w.Write([]byte("Dispatches workflow: " + wfName))
		return
	}

	http.Error(w, "no content available", http.StatusNotFound)
}

// handleAPITasks returns the task pipeline state for a project's orchestration loop.
func (h *Handler) handleAPITasks(w http.ResponseWriter, r *http.Request) {
	dir, _, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}

	if h.taskProvider == nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{})
		return
	}

	tasks := h.taskProvider.GetLoopTasks(dir)
	if tasks == nil {
		tasks = []TaskEntry{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(tasks)
}

// handleAPIReleaseTask releases a stale claimed task back to open status.
func (h *Handler) handleAPIReleaseTask(w http.ResponseWriter, r *http.Request) {
	dir, _, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	taskID := r.PathValue("taskId")
	if taskID == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "task ID is required"})
		return
	}

	if h.taskProvider == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "task provider not configured"})
		return
	}

	if err := h.taskProvider.ReleaseTask(r.Context(), dir, taskID); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("failed to release task: %v", err)})
		return
	}
	h.recordTaskEvent(dir, taskID, host.TaskEventReleased)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// handleAPITriggerOrchestrator triggers the orchestration loop for a project.
func (h *Handler) handleAPITriggerOrchestrator(w http.ResponseWriter, r *http.Request) {
	dir, label, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	if h.orchestrateFn == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		json.NewEncoder(w).Encode(map[string]string{"error": "orchestrator not configured"})
		return
	}
	n, err := h.orchestrateFn(r.Context(), dir)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "ok", "project": label, "dispatched": n})
}

// handleAPIPurgeProject deletes every daemon record for a project so it
// drops off the dashboard. The daemon side refuses while the loop or a
// run is active; the project page asks for confirmation before calling this.
func (h *Handler) handleAPIPurgeProject(w http.ResponseWriter, r *http.Request) {
	dir, label, ok := h.resolveProjectDir(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if dir == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "the system project cannot be removed"})
		return
	}
	if h.purgeProjectFn == nil {
		w.WriteHeader(http.StatusNotImplemented)
		json.NewEncoder(w).Encode(map[string]string{"error": "project removal not configured"})
		return
	}
	deleted, err := h.purgeProjectFn(r.Context(), dir)
	if err != nil {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"status": "ok", "project": label, "runs_deleted": deleted})
}

// writeJSONError replies with status and a JSON {"error": msg} body.
func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// apiTimeString formats t as RFC3339 UTC, or "" for the zero value.
func apiTimeString(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// --- Template helpers ---

// resolveFileRef resolves file("path") DSL syntax to actual file contents.
// If the value uses file() syntax, the referenced file is read from disk.
// Otherwise the value is returned as-is.
func resolveFileRef(value, baseDir string) (string, error) {
	if strings.HasPrefix(value, `file("`) && strings.HasSuffix(value, `")`) {
		path := value[6 : len(value)-2]
		data, _, _, err := readWithin(baseDir, path)
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	return value, nil
}

// readScriptFromCommand returns the contents of the script under
// .cloche/scripts/ that a command such as "bash .cloche/scripts/setup.sh arg1"
// runs, or "" when it names none that can be shown.
func readScriptFromCommand(command, baseDir string) string {
	root, path := scriptOf(command, baseDir, nil)
	if path == "" {
		return ""
	}
	data, _, _, err := readWithin(root, path)
	if err != nil {
		return "" // missing or refused; the Workflows tab says why
	}
	return string(data)
}

// isTextContent checks if data appears to be text (no null bytes in first 8KB).
func isTextContent(data []byte) bool {
	limit := 8192
	if len(data) < limit {
		limit = len(data)
	}
	for i := 0; i < limit; i++ {
		if data[i] == 0 {
			return false
		}
	}
	return true
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04:05")
}

func formatDuration(start, end time.Time) string {
	if start.IsZero() || end.IsZero() {
		return ""
	}
	d := end.Sub(start)
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return durationfmt.Format(d, durationfmt.Style{ShowSeconds: true})
}

// formatSmartDuration formats a duration into a human-friendly short string,
// rolling hours into days for long-running tasks. Examples: "3s", "2m",
// "1h20m", "1d0h", "12d".
func formatSmartDuration(d time.Duration) string {
	return durationfmt.Format(d, durationfmt.Style{})
}

// roundRelativeTime rounds a duration to neat display units:
// <1m -> "<1m ago", then 1m,5m,10m,15m,30m,45m,1h,2h,3h,...24h,
// then days.
func roundRelativeTime(d time.Duration) string {
	if d < time.Minute {
		return "<1m ago"
	}
	mins := int(d.Minutes())
	hours := int(d.Hours())
	days := hours / 24

	if days > 0 {
		if days == 1 {
			return "1 day ago"
		}
		return fmt.Sprintf("%d days ago", days)
	}
	if hours >= 1 {
		if hours == 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", hours)
	}
	// Round minutes to neat breakpoints
	switch {
	case mins < 3:
		return "1m ago"
	case mins < 8:
		return "5m ago"
	case mins < 13:
		return "10m ago"
	case mins < 20:
		return "15m ago"
	case mins < 38:
		return "30m ago"
	case mins < 53:
		return "45m ago"
	default:
		return "1 hour ago"
	}
}

// formatRunTiming returns a smart timing string for display on the Runs page.
// Running: "5m" (just duration so far)
// Completed: "20m, 1 hour ago"
// Pending: ""
func formatRunTiming(state domain.RunState, startedAt, completedAt time.Time) string {
	return formatRunTimingAt(state, startedAt, completedAt, time.Now())
}

// formatRunTimingAt is the testable version of formatRunTiming with an explicit "now".
func formatRunTimingAt(state domain.RunState, startedAt, completedAt, now time.Time) string {
	if startedAt.IsZero() {
		return ""
	}
	switch state {
	case domain.RunStateRunning:
		d := now.Sub(startedAt)
		return formatSmartDuration(d)
	default:
		if completedAt.IsZero() {
			return ""
		}
		d := completedAt.Sub(startedAt)
		ago := now.Sub(completedAt)
		return formatSmartDuration(d) + ", " + roundRelativeTime(ago)
	}
}

// filterRunsByProjectDir narrows runs to those whose ProjectDir is actually
// dir. Several ports.RunStore queries (e.g. ListRunsFiltered) treat an empty
// ProjectDir filter as "no filter" rather than a literal match — a
// convention that predates the synthetic "system" project (dir == "", see
// SystemProjectSlug) and can't change without breaking those queries'
// existing callers. This re-narrows the result for the one dir value where
// that convention now disagrees with what the caller actually wants: a
// literal match on ProjectDir == "". A no-op for any other dir, since the
// underlying query already scoped to it.
func filterRunsByProjectDir(runs []*domain.Run, dir string) []*domain.Run {
	if dir != "" {
		return runs
	}
	filtered := make([]*domain.Run, 0, len(runs))
	for _, r := range runs {
		if r.ProjectDir == "" {
			filtered = append(filtered, r)
		}
	}
	return filtered
}

// filterTasksByProjectDir is filterRunsByProjectDir's counterpart for
// ports.TaskStore.ListTasks, which has the same "empty ProjectDir means
// every project" convention.
func filterTasksByProjectDir(tasks []*domain.Task, dir string) []*domain.Task {
	if dir != "" {
		return tasks
	}
	filtered := make([]*domain.Task, 0, len(tasks))
	for _, t := range tasks {
		if t.ProjectDir == "" {
			filtered = append(filtered, t)
		}
	}
	return filtered
}

// projectLabels builds a mapping from full project directory paths to
// display names. The display name is always the final directory component
// (e.g. "myproject" from "/home/user/workspace/myproject"), even when two
// projects share it — the directory path itself disambiguates them in the
// UI. See projectSlugs for the unique, URL-safe identifier used in links.
func projectLabels(dirs []string) map[string]string {
	labels := make(map[string]string, len(dirs))
	for _, d := range dirs {
		labels[d] = filepath.Base(d)
	}
	return labels
}

// legacyProjectLabels reproduces the pre-slug label format ("parent/base"
// for colliding basenames, otherwise just "base"), kept only so
// resolveProjectDir can still match bookmarked URLs from before slugs
// existed. New links must use projectSlugs instead, since this format
// contains "/" and breaks when interpolated directly into an href.
func legacyProjectLabels(dirs []string) map[string]string {
	labels := make(map[string]string, len(dirs))
	byBase := map[string][]string{}
	for _, d := range dirs {
		base := filepath.Base(d)
		byBase[base] = append(byBase[base], d)
	}
	for base, paths := range byBase {
		if len(paths) == 1 {
			labels[paths[0]] = base
		} else {
			for _, p := range paths {
				parent := filepath.Base(filepath.Dir(p))
				labels[p] = parent + "/" + base
			}
		}
	}
	return labels
}

// reservedProjectSlugs are the top-level paths a project slug must never take:
// the redesign's Trends and System pages and the System pseudo-project.
var reservedProjectSlugs = map[string]bool{"trends": true, "system": true, "projects": true, SystemProjectSlug: true}

// projectSlugs builds a mapping from full project directory paths to
// unique, URL-safe slugs that never contain "/". Each slug is the final
// directory component; when two projects share a basename, the parent
// directory name is prepended, joined by "--" (e.g. "workspace--cloche" vs
// "repos--cloche"). Any further collision (e.g. two parents that already
// contain "--") is broken with a numeric suffix.
//
// A basename that is a reserved slug (see reservedProjectSlugs) is treated
// like a collision and gets the parent--base form, so /trends, /system and
// /_system always belong to the redesign pages and the System console.
func projectSlugs(dirs []string) map[string]string {
	slugs := make(map[string]string, len(dirs))
	byBase := map[string][]string{}
	for _, d := range dirs {
		base := filepath.Base(d)
		byBase[base] = append(byBase[base], d)
	}
	for base, paths := range byBase {
		if len(paths) == 1 && !reservedProjectSlugs[base] {
			slugs[paths[0]] = base
			continue
		}
		sort.Strings(paths)
		used := make(map[string]bool, len(paths))
		for _, p := range paths {
			parent := filepath.Base(filepath.Dir(p))
			slug := parent + "--" + base
			for n := 2; used[slug]; n++ {
				slug = fmt.Sprintf("%s--%s-%d", parent, base, n)
			}
			used[slug] = true
			slugs[p] = slug
		}
	}
	return slugs
}
