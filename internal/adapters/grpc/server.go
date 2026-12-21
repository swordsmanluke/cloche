package grpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/activitylog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/budget"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/domains"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/project"
	"github.com/swordsmanluke/cloche/internal/protocol"
	"github.com/swordsmanluke/cloche/internal/runcontext"
	"github.com/swordsmanluke/cloche/internal/signal"
	"github.com/swordsmanluke/cloche/internal/version"
	rpcgrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type ClocheServer struct {
	pb.UnimplementedClocheServiceServer
	// signals receives the daemon's own signals (repeated task failures).
	// Set via SetSignalSubmitter; nil disables self-signalling.
	signals SignalSubmitter
	// taskCloser closes a task in the tracker when its run is aborted, and
	// statusLookup reports a task's tracker status. nil = CloseTask and the
	// update-task phase; tests substitute fakes (SetTaskCloser,
	// SetTaskStatusLookup).
	taskCloser    func(ctx context.Context, projectDir, taskID string) error
	statusLookup  host.TaskStatusLookup
	store         ports.RunStore
	captures      ports.CaptureStore
	logStore      ports.LogStore
	taskStore     ports.TaskStore // optional; creates Task records
	mail          ports.MailStore // optional; backs the mail RPCs
	mailAttachDir string          // daemon-owned store for mail attachments
	// mailWorkflow and mailProjectBox find a step's mail block and its
	// project's mailbox; nil = read the project's files (SetMailAccessSources).
	mailKey        mailid.Key
	mailWorkflow   func(projectDir, workflow string) (domain.MailConfig, error)
	mailProjectBox func(projectDir string) string
	activityStore  ports.ActivityStore // optional; backs per-project activity loggers
	domainStore    domains.Store       // optional; the domains-requested record
	container      ports.ContainerRuntime
	deepener       ports.Deepener        // nil = docker.Deepener; tests substitute
	pool           *docker.ContainerPool // optional; manages agent sessions for DaemonExecutor
	defaultImage   string
	logBroadcast   *logstream.Broadcaster
	shutdownFn     func()
	pollCoord      *host.PollCoordinator // drives poll step polling for all projects

	// attentionCache holds the background-refreshed "Needs you" set per
	// project (see internal/attention.Cache). nil until StartAttentionCache
	// is called (e.g. in tests that don't need it); AttentionSnapshot
	// degrades to a zero Snapshot in that case rather than panicking.
	attentionCache *attention.Cache

	slotWaitsMu sync.Mutex
	slotWaits   map[string]slotWaits // project_dir -> waits since the last history sample

	budget       *budget.Monitor // optional; daemon-wide daily usage cap
	budgetParked map[string]bool // attempt_id -> parked by the budget cap (guarded by mu)

	webStatusMu sync.RWMutex
	webStatus   WebStatus // reported by GetVersion so `cloche status`/`cloche health` surface a down web dashboard

	mu              sync.Mutex
	runIDs          map[string]string              // run_id -> container_id
	containerRun    map[string]string              // container_id -> run_id
	hostCancels     map[string]context.CancelFunc  // run_id -> cancel fn (for host runs)
	attemptCancels  map[string]context.CancelFunc  // attempt_id -> cancel fn (loop-dispatched main runs)
	daemonStop      daemonStop                     // daemon-wide shutdown signal for host runs (shutdown.go)
	loops           map[string]*host.Loop          // project_dir -> orchestration loop
	activityLoggers map[string]*activitylog.Logger // project_dir -> activity logger
	projects        map[string]*domain.Project     // project_dir -> cached project (refreshed on run)

	// extractResultsFn is the function used to extract run results. Defaults to
	// docker.ExtractResults; may be overridden in tests.
	extractResultsFn func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error)

	// extractWorktrees tracks the pre-created result branches of standalone
	// runs, keyed by run ID. Populated by launchAndTrack after BaseSHA is
	// recorded; consumed by the agent-reporting path on run completion.
	extractWorktrees map[string]docker.ExtractWorktree
	// nestedWorktrees holds the result branches in the nested repositories of
	// standalone --base runs, keyed by run ID.
	nestedWorktrees map[string][]repoWorktree

	// prepareBranchFn creates a run's result branch as a ref only (no worktree).
	// Defaults to docker.PrepareExtractBranch; may be overridden in tests.
	prepareBranchFn func(ctx context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error)
}

func NewClocheServer(store ports.RunStore, container ports.ContainerRuntime) *ClocheServer {
	return &ClocheServer{
		store:            store,
		container:        container,
		pollCoord:        host.NewPollCoordinator(),
		runIDs:           make(map[string]string),
		containerRun:     make(map[string]string),
		hostCancels:      make(map[string]context.CancelFunc),
		attemptCancels:   make(map[string]context.CancelFunc),
		budgetParked:     make(map[string]bool),
		loops:            make(map[string]*host.Loop),
		activityLoggers:  make(map[string]*activitylog.Logger),
		projects:         make(map[string]*domain.Project),
		extractResultsFn: docker.ExtractResults,
		extractWorktrees: make(map[string]docker.ExtractWorktree),
		nestedWorktrees:  make(map[string][]repoWorktree),
		prepareBranchFn:  docker.PrepareExtractBranch,
	}
}

func NewClocheServerWithCaptures(store ports.RunStore, captures ports.CaptureStore, container ports.ContainerRuntime, defaultImage string) *ClocheServer {
	return &ClocheServer{
		store:            store,
		captures:         captures,
		container:        container,
		defaultImage:     defaultImage,
		pollCoord:        host.NewPollCoordinator(),
		runIDs:           make(map[string]string),
		containerRun:     make(map[string]string),
		hostCancels:      make(map[string]context.CancelFunc),
		attemptCancels:   make(map[string]context.CancelFunc),
		budgetParked:     make(map[string]bool),
		loops:            make(map[string]*host.Loop),
		activityLoggers:  make(map[string]*activitylog.Logger),
		projects:         make(map[string]*domain.Project),
		extractResultsFn: docker.ExtractResults,
		extractWorktrees: make(map[string]docker.ExtractWorktree),
		nestedWorktrees:  make(map[string][]repoWorktree),
		prepareBranchFn:  docker.PrepareExtractBranch,
	}
}

// loadProject returns the cached domain.Project for projectDir, loading it with
// project.Load if the cache is empty. Errors are non-fatal: the caller receives
// a project with no repositories rather than an RPC failure.
func (s *ClocheServer) loadProject(dir string) *domain.Project {
	s.mu.Lock()
	p, ok := s.projects[dir]
	s.mu.Unlock()
	if ok {
		return p
	}
	return s.refreshProject(dir)
}

// refreshProject re-loads the project from disk and updates the cache.
func (s *ClocheServer) refreshProject(dir string) *domain.Project {
	p, err := project.Load(dir)
	if err != nil {
		log.Printf("project.Load %s: %v", dir, err)
		p = &domain.Project{Dir: dir}
	}
	s.mu.Lock()
	s.projects[dir] = p
	s.mu.Unlock()
	return p
}

// foldSubRepoProjectDir resolves dir to its parent project's directory when
// dir is itself a [[repositories]] path declared by some other known
// project — the "cloche run" invoked from inside a sub-repo case (e.g.
// wrapped_cloche's repos/cloche), which otherwise registers the sub-repo as
// its own disconnected project (see docs bug report on repo sub-tabs).
// Returns the parent project's dir and the matched repository name; when dir
// isn't a sub-repo of any known project, returns dir unchanged and "".
func (s *ClocheServer) foldSubRepoProjectDir(ctx context.Context, dir string) (string, string) {
	if dir == "" {
		return dir, ""
	}
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return dir, ""
	}
	for _, projectDir := range projects {
		if projectDir == dir {
			continue
		}
		cfg, err := config.Load(projectDir)
		if err != nil || len(cfg.Repositories) == 0 {
			continue
		}
		for _, r := range cfg.ResolveRepositories(projectDir) {
			if r.Name != "" && r.Path == dir {
				log.Printf("folding sub-repo project_dir %s into parent project %s (repo %q)", dir, projectDir, r.Name)
				return projectDir, r.Name
			}
		}
	}
	return dir, ""
}

// registerProject records dir in the store's project registry so it is listed
// before its first run. Only `cloche init` registers a project, via
// GetProjectInfoRequest.Register: dir is
// normalized to the main worktree, a declared sub-repo folds into its parent,
// and nothing is registered unless the result has a .cloche/ directory.
// Failures are logged, never returned.
func (s *ClocheServer) registerProject(ctx context.Context, dir string) {
	reg, ok := s.store.(ports.ProjectRegistrar)
	if !ok || dir == "" {
		return
	}
	dir = normalizeProjectDir(dir)
	dir, _ = s.foldSubRepoProjectDir(ctx, dir)
	if fi, err := os.Stat(filepath.Join(dir, ".cloche")); err != nil || !fi.IsDir() {
		return
	}
	if err := reg.RegisterProject(ctx, dir); err != nil {
		log.Printf("registering project %s: %v", dir, err)
	}
}

// normalizeProjectDir resolves linked git worktrees back to the main worktree
// of the repository. RPC handlers that take a project_dir from the caller
// should run it through this helper so that running cloche from inside
// .gitworktrees/<name>/ doesn't get the worktree registered as a separate
// project (see bug cloche-oh5k).
//
// Falls back to the original path if it isn't a git repo, is already the main
// worktree, or git is unavailable.
func normalizeProjectDir(dir string) string {
	if dir == "" {
		return dir
	}
	main := host.MainWorktreeDir(dir)
	if main != dir {
		log.Printf("normalizing project_dir from linked worktree %s to main worktree %s", dir, main)
	}
	return main
}

// activityLoggerFor returns a cached activity logger for the given project directory,
// creating one on first access. Returns nil if projectDir is empty.
func (s *ClocheServer) activityLoggerFor(projectDir string) *activitylog.Logger {
	if projectDir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activityLoggerLocked(projectDir)
}

// stopProjectLoop stops the orchestration loop for the given project directory,
// if one is active. Used when container failures are detected to prevent
// the loop from spinning in a failure cycle.
func (s *ClocheServer) stopProjectLoop(projectDir, reason string) {
	if projectDir == "" {
		return
	}
	s.mu.Lock()
	loop, ok := s.loops[projectDir]
	s.mu.Unlock()
	if ok && loop != nil {
		loop.Stop()
		log.Printf("orchestration loop stopped for %s: %s", projectDir, reason)
	}
}

// activityLoggerLocked is like activityLoggerFor but assumes s.mu is already held.
func (s *ClocheServer) activityLoggerLocked(projectDir string) *activitylog.Logger {
	if projectDir == "" || s.activityStore == nil {
		return nil
	}
	if l, ok := s.activityLoggers[projectDir]; ok {
		return l
	}
	l := activitylog.NewLogger(projectDir, s.activityStore)
	s.activityLoggers[projectDir] = l
	return l
}

// SetTaskCloser overrides how StopRun closes the aborted task in the tracker
// (default: CloseTask).
func (s *ClocheServer) SetTaskCloser(fn func(ctx context.Context, projectDir, taskID string) error) {
	s.taskCloser = fn
}

// SetTaskStatusLookup overrides how a task's tracker status is read (default:
// the project's update-task phase, action=get).
func (s *ClocheServer) SetTaskStatusLookup(l host.TaskStatusLookup) { s.statusLookup = l }

// TaskStatus implements host.TaskStatusLookup.
func (s *ClocheServer) TaskStatus(ctx context.Context, projectDir, taskID string) (host.TrackerStatus, error) {
	if s.statusLookup != nil {
		return s.statusLookup.TaskStatus(ctx, projectDir, taskID)
	}
	return host.RunTaskStatus(ctx, s.RunTrackerPhase, projectDir, taskID)
}

// SetActivityStore attaches an activity store so the server records step and
// attempt lifecycle events to the daemon's SQLite database.
func (s *ClocheServer) SetActivityStore(as ports.ActivityStore) {
	s.activityStore = as
}

// SetDomainStore attaches the store of the domains-requested record. Without
// one nothing is recorded and the RPCs report an empty list.
func (s *ClocheServer) SetDomainStore(ds domains.Store) { s.domainStore = ds }

// domainRecorder is the recorder containers' hosts go to: the store, written
// only for projects whose switch is on at the moment of the write, so turning
// it off stops recording at once.
func (s *ClocheServer) domainRecorder() domains.Recorder {
	if s.domainStore == nil {
		return nil
	}
	return &domains.StoreRecorder{Store: s.domainStore, Enabled: config.RecordsDomains, Logf: log.Printf}
}

// ListRequestedDomains returns a project's recorded domains.
func (s *ClocheServer) ListRequestedDomains(ctx context.Context, req *pb.ListRequestedDomainsRequest) (*pb.ListRequestedDomainsResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)
	if projectDir == "" {
		return nil, fmt.Errorf("project_dir is required")
	}
	resp := &pb.ListRequestedDomainsResponse{Recording: config.RecordsDomains(projectDir)}
	if s.domainStore == nil {
		return resp, nil
	}
	rows, err := s.domainStore.ListDomains(projectDir)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		resp.Domains = append(resp.Domains, &pb.RequestedDomain{
			Workflow: r.Workflow, Host: r.Host, Decision: string(r.Decision), Count: int64(r.Count),
			FirstSeen: r.FirstSeen.Format(time.RFC3339), LastSeen: r.LastSeen.Format(time.RFC3339)})
	}
	return resp, nil
}

// ClearRequestedDomains deletes a project's recorded domains.
func (s *ClocheServer) ClearRequestedDomains(ctx context.Context, req *pb.ClearRequestedDomainsRequest) (*pb.ClearRequestedDomainsResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)
	if projectDir == "" {
		return nil, fmt.Errorf("project_dir is required")
	}
	if s.domainStore != nil {
		if err := s.domainStore.ClearDomains(projectDir); err != nil {
			return nil, err
		}
	}
	return &pb.ClearRequestedDomainsResponse{}, nil
}

// SetLogStore attaches a log store to the server for indexing extracted log files.
func (s *ClocheServer) SetLogStore(ls ports.LogStore) {
	s.logStore = ls
}

// SetTaskStore attaches a task store so RunWorkflow can create Task records.
func (s *ClocheServer) SetTaskStore(ts ports.TaskStore) {
	s.taskStore = ts
}

// SetLogBroadcaster attaches a log broadcaster for live-streaming LLM output.
func (s *ClocheServer) SetLogBroadcaster(b *logstream.Broadcaster) {
	s.logBroadcast = b
}

// SetShutdownFunc sets the callback invoked when the Shutdown RPC is called.
func (s *ClocheServer) SetShutdownFunc(fn func()) {
	s.shutdownFn = fn
}

// SetContainerPool attaches a ContainerPool so the AgentSession handler can
// register agent streams for step dispatch by the DaemonExecutor.
func (s *ClocheServer) SetContainerPool(pool *docker.ContainerPool) {
	s.pool = pool
	if pool == nil {
		return
	}
	// An agent container can exit while its stream stays open (the egress
	// sidecar holds the connection), so its run's in-flight steps are failed
	// when the pool sees the container exit, not only when the stream closes.
	pool.OnContainerExit(func(containerID string) {
		if rid := s.runForContainer(containerID); rid != "" {
			s.failInFlightSteps(context.Background(), rid)
		}
	})
}

// runForContainer returns the run a container was started for, or "".
// containerID may be the short 12-char hostname an agent reports, while
// containerRun is keyed by the full 64-char Docker ID.
func (s *ClocheServer) runForContainer(containerID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rid := s.containerRun[containerID]; rid != "" {
		return rid
	}
	if len(containerID) >= 12 {
		for fullID, rid := range s.containerRun {
			if strings.HasPrefix(fullID, containerID) {
				return rid
			}
		}
	}
	return ""
}

// WebStatus reports the daemon's web dashboard HTTP listener state, so a
// daemon running without its configured web server (e.g. stuck retrying a
// bind failure) can be told apart from a healthy one via GetVersion.
type WebStatus struct {
	Addr  string // configured web dashboard address (e.g. "0.0.0.0:8080"); empty if disabled
	Up    bool
	Error string // last bind/serve error; only meaningful when Addr is non-empty and Up is false
}

// SetWebStatus records the current state of the web dashboard HTTP listener.
// Called by cmd/cloched as the listener binds, fails, and retries.
func (s *ClocheServer) SetWebStatus(ws WebStatus) {
	s.webStatusMu.Lock()
	s.webStatus = ws
	s.webStatusMu.Unlock()
}

// GetWebStatus returns the last-reported web dashboard listener state.
func (s *ClocheServer) GetWebStatus() WebStatus {
	s.webStatusMu.RLock()
	defer s.webStatusMu.RUnlock()
	return s.webStatus
}

// AgentSession handles the bidirectional gRPC stream between the daemon and an
// in-container agent. The agent sends AgentReady first, then receives
// ExecuteStep commands and sends back StepResult/StepLog/StepStarted messages.
// This handler updates run state in the store and broadcasts log lines so that
// callers watching live output see step events in real time.
func (s *ClocheServer) AgentSession(stream pb.ClocheService_AgentSessionServer) error {
	ctx := context.Background()

	// First message must be AgentReady.
	msg, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("receiving AgentReady: %w", err)
	}
	ready := msg.GetReady()
	if ready == nil {
		return fmt.Errorf("first AgentSession message must be AgentReady")
	}

	containerID := ready.RunId // RunId carries the container/run identifier
	log.Printf("agent session: agent ready (containerID=%s attemptID=%s)", containerID, ready.AttemptId)

	if s.pool == nil {
		return fmt.Errorf("no container pool configured on server")
	}

	// Protect concurrent sends over the stream.
	var sendMu sync.Mutex
	sendFn := func(dmsg *pb.DaemonMessage) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(dmsg)
	}

	// Register the send function with the pool and unblock SessionFor.
	s.pool.NotifyReadyWithStream(containerID, sendFn)

	// Lazily resolve the run ID for this container. The containerRun mapping
	// may not exist yet at AgentReady time (it's registered by the
	// DaemonExecutor's onContainerStart callback after SessionFor returns),
	// so we re-check on each message until found.
	var runID string
	resolveRunID := func() string {
		if runID == "" {
			runID = s.runForContainer(containerID)
		}
		return runID
	}

	// pendingStepNames tracks which step name is associated with each request ID.
	// Populated on StepStarted, consumed on StepResult.
	pendingStepNames := make(map[string]string) // reqID → stepName

	// Loop receiving messages from the agent.
	for {
		msg, err := stream.Recv()
		if err != nil {
			log.Printf("agent session: stream closed (containerID=%s): %v", containerID, err)
			// Fail all pending step requests to unblock waiting executors.
			s.pool.FailPendingRequests(containerID)
			// Mark any steps that were started but not yet completed as failed.
			if rid := resolveRunID(); rid != "" {
				s.failInFlightSteps(ctx, rid)
			}
			return nil
		}

		switch payload := msg.Payload.(type) {
		case *pb.AgentMessage_StepStarted:
			started := payload.StepStarted
			log.Printf("agent session: step started (containerID=%s stepName=%s requestID=%s)",
				containerID, started.StepName, started.RequestId)
			// The agent knows a step by its own name; records use its call
			// path (see domain.CallPathSep).
			stepID := s.pool.StepID(containerID, started.StepName)
			if started.RequestId != "" && stepID != "" {
				pendingStepNames[started.RequestId] = stepID
			}
			if rid := resolveRunID(); rid != "" && stepID != "" {
				s.recordStepStart(ctx, rid, stepID)
			}

		case *pb.AgentMessage_StepLog:
			if payload.StepLog != nil {
				sl := payload.StepLog
				stepID := s.pool.StepID(containerID, sl.StepName)
				if sl.Usage != nil {
					if rid := resolveRunID(); rid != "" {
						s.recordStepUsage(ctx, rid, stepID, sl.Usage)
					}
				}
				if s.logBroadcast != nil && sl.Line != "" {
					if rid := resolveRunID(); rid != "" {
						ts := time.Now().Format(time.RFC3339)
						if sl.Timestamp != 0 {
							ts = time.Unix(0, sl.Timestamp).Format(time.RFC3339)
						}
						s.logBroadcast.Publish(rid, logstream.LogLine{
							Timestamp: ts,
							Type:      "llm",
							Content:   sl.Line,
							StepName:  stepID,
							RunID:     rid,
						})
					}
				}
			}

		case *pb.AgentMessage_StepResult:
			result := payload.StepResult
			log.Printf("agent session: step result (containerID=%s requestID=%s result=%s)",
				containerID, result.RequestId, result.Result)
			stepName := pendingStepNames[result.RequestId]
			delete(pendingStepNames, result.RequestId)
			if rid := resolveRunID(); rid != "" && stepName != "" {
				s.recordStepComplete(ctx, rid, stepName, result)
			}
			s.pool.DeliverResult(containerID, result)

			// Snapshot the container's /workspace/ after each successful step so a
			// later resume can re-apply it onto a freshly-built container. Only for
			// container runs; skipped/failed steps are not snapshotted. Best-effort:
			// run in a goroutine so the receive loop never blocks.
			if rid := resolveRunID(); rid != "" && stepName != "" {
				if run, err := s.store.GetRun(ctx, rid); err == nil && shouldCaptureSnapshot(result, run) {
					cid := containerID
					sn := domain.LeafStepName(stepName)
					projectDir := run.ProjectDir
					taskID := run.TaskID
					attemptID := run.AttemptID
					go func() {
						if err := s.captureWorkspaceSnapshot(context.Background(), cid, projectDir, taskID, attemptID, sn); err != nil {
							log.Printf("agent session: workspace snapshot failed (containerID=%s step=%s): %v", cid, sn, err)
						}
					}()
				}
			}

		case *pb.AgentMessage_StepInput:
			in := payload.StepInput
			if domain.StepInputKind(in.Kind) == domain.StepInputPoll {
				s.pool.NotifyPolling(containerID, in.StepName)
			}
			if rid := resolveRunID(); rid != "" && in.StepName != "" {
				s.recordStepInput(ctx, rid, s.pool.StepID(containerID, in.StepName), domain.StepInputKind(in.Kind), in.Content)
			}

		case *pb.AgentMessage_HostRequest:
			req := payload.HostRequest
			log.Printf("agent session: host workflow request (containerID=%s workflow=%s requestID=%s)",
				containerID, req.WorkflowName, req.RequestId)
			go s.handleHostWorkflowRequest(ctx, runID, req, sendFn)

		case *pb.AgentMessage_Ready:
			// Duplicate AgentReady: ignore.
			log.Printf("agent session: unexpected duplicate AgentReady (containerID=%s)", containerID)

		default:
			// Unknown message type: ignore for forward compatibility.
		}
	}
}

// recordStepStart records that a step has started: updates the run in the store,
// saves a capture entry, and broadcasts a log line to live-stream subscribers.
func (s *ClocheServer) recordStepStart(ctx context.Context, runID, stepName string) {
	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return
	}
	now := time.Now()
	run.RecordStepStart(stepName)
	_ = s.store.UpdateRun(ctx, run)
	if s.captures != nil {
		_ = s.captures.SaveCapture(ctx, runID, &domain.StepExecution{
			StepName:  stepName,
			StartedAt: now,
		})
	}
	if s.logBroadcast != nil {
		s.logBroadcast.Publish(runID, logstream.LogLine{
			Timestamp: now.Format(time.RFC3339),
			Type:      "status",
			Content:   "step_started: " + stepName,
			StepName:  stepName,
			RunID:     runID,
		})
	}
}

// recordStepUsage records a running (not-yet-final) token usage update for a
// step that is still executing, streamed from the agent as it works, so
// burn-rate queries can include work in progress instead of reading zero
// until the step completes. No-op if the captures store doesn't support
// streaming usage (see ports.StreamingUsageTracker) or the run can't be
// resolved.
func (s *ClocheServer) recordStepUsage(ctx context.Context, runID, stepName string, usage *pb.TokenUsage) {
	tracker, ok := s.captures.(ports.StreamingUsageTracker)
	if !ok || usage == nil {
		return
	}
	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return
	}
	// Resolve the step's actual start time from its still-open capture row,
	// so QueryUsage can window this in-flight usage the same way it windows
	// completed usage (by started_at). Falls back to now if not found.
	startedAt := time.Now()
	if caps, err := s.captures.GetCaptures(ctx, runID); err == nil {
		for _, c := range caps {
			if c.StepName == stepName && c.CompletedAt.IsZero() && !c.StartedAt.IsZero() {
				startedAt = c.StartedAt
			}
		}
	}
	_ = tracker.UpdateStreamingUsage(ctx, runID, stepName, run.ProjectDir, &domain.TokenUsage{
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		AgentName:    usage.AgentName,
	}, startedAt)
}

// recordStepComplete records that a step has completed: updates the run in the
// store, saves a capture entry with optional token usage, and broadcasts a log
// line to live-stream subscribers. When result.Skipped is true, the step is
// recorded as skipped rather than completed.
func (s *ClocheServer) recordStepComplete(ctx context.Context, runID, stepName string, result *pb.StepResult) {
	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return
	}
	now := time.Now()
	if result.Skipped {
		run.RecordStepSkipped(stepName, result.Result)
	} else {
		run.RecordStepComplete(stepName, result.Result)
	}
	_ = s.store.UpdateRun(ctx, run)
	if s.captures != nil {
		exec := &domain.StepExecution{
			StepName:    stepName,
			Result:      result.Result,
			Skipped:     result.Skipped,
			CompletedAt: now,
		}
		if result.TokenUsage != nil {
			agentName := result.TokenUsage.AgentName
			if agentName == "" {
				// Backward compatibility with older cloche-agent builds that
				// didn't report their own agent name over the wire.
				agentName = agentNameForStep(run.ProjectDir, run.WorkflowName, domain.LeafStepName(stepName))
			}
			if agentName == "" {
				agentName = domain.UnattributedAgent
			}
			exec.Usage = &domain.TokenUsage{
				InputTokens:  result.TokenUsage.InputTokens,
				OutputTokens: result.TokenUsage.OutputTokens,
				AgentName:    agentName,
			}
		}
		_ = s.captures.SaveCapture(ctx, runID, exec)
	}
	// The step's final usage (if any) has just been persisted above:
	// clear its streaming entry so it isn't double-counted by QueryUsage.
	if tracker, ok := s.captures.(ports.StreamingUsageTracker); ok {
		_ = tracker.ClearStreamingUsage(ctx, runID, stepName)
	}
	statusMsg := "step_completed: " + stepName + " -> " + result.Result
	if result.Skipped {
		statusMsg = "step_skipped: " + stepName + " -> " + result.Result
	}
	if s.logBroadcast != nil {
		s.logBroadcast.Publish(runID, logstream.LogLine{
			Timestamp: now.Format(time.RFC3339),
			Type:      "status",
			Content:   statusMsg,
			StepName:  stepName,
			RunID:     runID,
		})
	}
}

// agentNameForStep returns the agent command configured for the given step in
// the workflow file (either an explicit agent_command or one resolved from an
// `agent = <alias>` reference). Returns an empty string if the workflow
// cannot be loaded or the step has no agent command configured.
func agentNameForStep(projectDir, workflowName, stepName string) string {
	if projectDir == "" || workflowName == "" || stepName == "" {
		return ""
	}
	wfPath, ok := config.WorkflowPath(projectDir, config.UserDir(projectDir), workflowName)
	if !ok {
		return ""
	}
	data, err := os.ReadFile(wfPath)
	if err != nil {
		return ""
	}
	return dsl.AgentCommandForStep(data, stepName)
}

// failInFlightSteps marks every active step in the run as failed. This is
// called when an agent session disconnects while steps are still in progress.
func (s *ClocheServer) failInFlightSteps(ctx context.Context, runID string) {
	run, err := s.store.GetRun(ctx, runID)
	if err != nil || len(run.ActiveSteps) == 0 {
		return
	}
	now := time.Now()
	tracker, hasTracker := s.captures.(ports.StreamingUsageTracker)
	for _, stepName := range run.ActiveSteps {
		run.RecordStepComplete(stepName, "fail")
		if s.captures != nil {
			_ = s.captures.SaveCapture(ctx, runID, &domain.StepExecution{
				StepName:    stepName,
				Result:      "fail",
				CompletedAt: now,
			})
		}
		if hasTracker {
			_ = tracker.ClearStreamingUsage(ctx, runID, stepName)
		}
	}
	_ = s.store.UpdateRun(ctx, run)
}

// handleHostWorkflowRequest dispatches a host workflow on behalf of an
// in-container agent and sends the result back over the stream. It is always
// invoked in a separate goroutine so that the AgentSession receive loop is not
// blocked while the host workflow executes.
func (s *ClocheServer) handleHostWorkflowRequest(ctx context.Context, containerRunID string, req *pb.HostWorkflowRequest, sendFn func(*pb.DaemonMessage) error) {
	sendResult := func(result, runID string) {
		_ = sendFn(&pb.DaemonMessage{
			Payload: &pb.DaemonMessage_HostResult{
				HostResult: &pb.HostWorkflowResult{
					RequestId: req.RequestId,
					Result:    result,
					RunId:     runID,
				},
			},
		})
	}

	// Resolve the parent run to get projectDir, taskID, attemptID.
	var projectDir, taskID, attemptID string
	if containerRunID != "" {
		if run, err := s.store.GetRun(ctx, containerRunID); err == nil {
			projectDir = run.ProjectDir
			taskID = run.TaskID
			attemptID = run.AttemptID
		}
	}
	if projectDir == "" {
		log.Printf("agent session: host workflow request %s: run %q not found or missing projectDir",
			req.RequestId, containerRunID)
		sendResult("fail", "")
		return
	}

	childRunID := domain.GenerateRunID(req.WorkflowName, attemptID)

	runner := &host.Runner{
		Store:        s.store,
		Captures:     s.captures,
		LogBroadcast: s.logBroadcast,
		ActivityLog:  s.activityLoggerFor(projectDir),
		Executor:     s.daemonExecutorFor(projectDir, taskID, attemptID),
		TaskID:       taskID,
		AttemptID:    attemptID,
		ExtraEnv:     envMapToSlice(req.Env),
	}

	result, err := runner.RunNamedWithID(ctx, projectDir, req.WorkflowName, childRunID)
	if err != nil {
		log.Printf("agent session: host workflow %q failed: %v", req.WorkflowName, err)
		sendResult("fail", childRunID)
		return
	}

	outcome := "fail"
	if result != nil && result.State == domain.RunStateSucceeded {
		outcome = "success"
	}
	sendResult(outcome, childRunID)
}

// RunWorkflow starts (or resumes) a run on request. A run started by hand is
// never blocked by the daily budget cap; the response carries a warning when
// the cap is exceeded.
func (s *ClocheServer) RunWorkflow(ctx context.Context, req *pb.RunWorkflowRequest) (*pb.RunWorkflowResponse, error) {
	resp, err := s.runWorkflow(ctx, req)
	if err == nil && resp != nil {
		if w := s.budgetWarning(); w != "" {
			resp.BudgetWarning = w
		}
	}
	return resp, err
}

func (s *ClocheServer) runWorkflow(ctx context.Context, req *pb.RunWorkflowRequest) (*pb.RunWorkflowResponse, error) {
	req.ProjectDir = normalizeProjectDir(req.ProjectDir)
	subRepoName := ""
	if parentDir, repoName := s.foldSubRepoProjectDir(ctx, req.ProjectDir); repoName != "" {
		req.ProjectDir = parentDir
		subRepoName = repoName
	}

	// Refresh the project cache on every run so manual edits to config.toml
	// between runs are picked up without restarting the daemon.
	s.refreshProject(req.ProjectDir)

	// Ensure per-project log migration has run for this project.
	if migrator, ok := s.store.(ports.ProjectMigrator); ok {
		_ = migrator.MigrateProjectLogs(req.ProjectDir)
	}

	// Check for resume mode via gRPC metadata.
	// Two paths: composite ID (colon-separated, resolved via resolveRunIDFromID),
	// or bare task/run ID that needs resolution via resolveResumeTarget.
	rebuildMode := resumeRebuildModeFromContext(ctx)
	if resumeRunID := resumeRunIDFromContext(ctx); resumeRunID != "" {
		resolvedRunID, stepFromID, err := s.resolveRunIDFromID(ctx, resumeRunID)
		if err != nil {
			return nil, fmt.Errorf("resolving resume ID %q: %w", resumeRunID, err)
		}
		// Explicit step from metadata overrides step embedded in composite ID.
		step := resumeStepFromContext(ctx)
		if step == "" {
			step = stepFromID
		}
		return s.resumeRun(ctx, resolvedRunID, step, rebuildMode)
	}
	if taskOrRunID := resumeTaskOrRunFromContext(ctx); taskOrRunID != "" {
		runID, err := s.resolveResumeTarget(ctx, taskOrRunID)
		if err != nil {
			return nil, err
		}
		return s.resumeRun(ctx, runID, "", rebuildMode)
	}

	// A bad repo list fails the request outright, before any run exists, so the
	// user can correct it.
	if len(req.Repos) > 0 {
		cfg, err := config.Load(req.ProjectDir)
		if err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "loading config: %v", err)
		}
		if _, err := cfg.SelectRepositories(req.ProjectDir, req.Repos); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}

	// Likewise a bad --base: nothing is created for it.
	if req.BaseBranch != "" {
		if err := host.ValidateBaseBranchName(req.BaseBranch); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "--base: %v", err)
		}
		if err := host.CheckBaseBranch(req.ProjectDir, req.BaseBranch, req.Repos); err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
	} else if req.IssueId != "" && attemptIDFromContext(ctx) == "" {
		// A run for an existing task uses the base branch stored on it. An
		// inherited attempt already has its base fixed.
		stored, err := s.storedBaseBranch(ctx, req.IssueId, req.ProjectDir, req.Repos)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		req.BaseBranch = stored
	}

	// Parse optional step from workflow_name ("workflow:step" format).
	workflowName, startStep, _ := strings.Cut(req.WorkflowName, ":")

	// Resolve the workflow (project-defined, or a built-in if not overridden)
	// once: used both for host-workflow routing and to tag the run below.
	allWFs, wfLookupErr := host.FindAllWorkflows(req.ProjectDir)

	// Check if this is a host workflow (has host {} block).
	if wfLookupErr == nil {
		if wf, ok := allWFs[workflowName]; ok && wf.Location == domain.LocationHost {
			// RunWorkflow is only ever reached via a direct external request
			// (CLI `cloche run` or a dashboard button) — never a propagated/loop-dispatched attempt — so
			// this dispatch is always user-initiated.
			return s.runHostWorkflow(ctx, req, true, subRepoName)
		}
	}

	if s.container == nil {
		return nil, fmt.Errorf("no container runtime configured")
	}

	// Reuse a propagated attempt ID from a parent host executor, or create
	// a new Task/Attempt record for standalone container runs.
	attemptID := attemptIDFromContext(ctx)
	if attemptID == "" {
		var err error
		attemptID, err = s.ensureTaskAndAttempt(ctx, req.IssueId, req.Title, req.ProjectDir, req.BaseBranch, req.Repos)
		if err != nil {
			return nil, err
		}
	}

	runID := domain.GenerateRunID(workflowName, attemptID)

	run := domain.NewRun(runID, workflowName)
	run.ProjectDir = req.ProjectDir
	run.Title = req.Title
	run.TaskID = req.IssueId
	run.AttemptID = attemptID
	run.UserInitiated = true
	if wfLookupErr == nil {
		if wf, ok := allWFs[workflowName]; ok {
			run.IsBuiltin = wf.Builtin
		}
	}
	selectedRepos := config.RepositoryNamesFor(req.ProjectDir, attemptRepos(ctx, s.store, attemptID))
	run.Repository = domain.SingleRepo(selectedRepos)
	run.Repositories = domain.ResolveRunRepositories(run.Repository, subRepoName, nil, selectedRepos)
	if run.TaskID == "" {
		// User-initiated run: task ID was synthesized during ensureTaskAndAttempt.
		// Derive it from the attempt prefix for backward compat with log paths.
		run.TaskID = "user-" + attemptID
	}

	// Write prompt to .cloche/runs/<task-id>/prompt.txt
	if req.Prompt != "" {
		promptPath := filepath.Join(req.ProjectDir, ".cloche", "runs", run.TaskID, "prompt.txt")
		if err := os.MkdirAll(filepath.Dir(promptPath), 0755); err != nil {
			return nil, fmt.Errorf("creating runs dir: %w", err)
		}
		if err := os.WriteFile(promptPath, []byte(req.Prompt), 0644); err != nil {
			return nil, fmt.Errorf("writing prompt: %w", err)
		}
	}
	if err := s.store.CreateRun(ctx, run); err != nil {
		return nil, fmt.Errorf("creating run: %w", err)
	}

	// Set temp_file_dir built-in KV key and create the directory.
	tempFileDir := filepath.Join(".cloche", "runs", runID)
	if err := os.MkdirAll(filepath.Join(req.ProjectDir, tempFileDir), 0755); err != nil {
		log.Printf("run %s: creating temp_file_dir: %v", runID, err)
	} else if err := s.store.SetContextKey(ctx, run.TaskID, run.AttemptID, runID, "temp_file_dir", tempFileDir); err != nil {
		log.Printf("run %s: seeding temp_file_dir: %v", runID, err)
	}

	// Resolve image: request-level override, per-project config, then server default.
	image := req.Image
	if image == "" {
		if projCfg, err := config.Load(req.ProjectDir); err == nil && projCfg.Daemon.Image != "" {
			image = projCfg.Daemon.Image
		} else {
			image = s.defaultImage
		}
	}

	// Run in the background so the RPC returns immediately. The daemon drives
	// the workflow's steps over the container pool; without a pool (or a
	// workflow it cannot read) there is only the container start to do.
	if wf := allWFs[workflowName]; s.pool != nil && wfLookupErr == nil && wf != nil {
		s.startDirectRun(run, wf, image, startStep, attemptIDFromContext(ctx) != "", req)
	} else {
		go s.launchAndTrack(runID, image, req.KeepContainer, startStep, req)
	}

	return &pb.RunWorkflowResponse{RunId: runID, TaskId: run.TaskID, AttemptId: run.AttemptID}, nil
}

// envMapToSlice converts a proto map<string,string> env field into
// "KEY=VALUE" entries suitable for host.Runner.ExtraEnv. Nil-safe.
func envMapToSlice(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// runHostWorkflow dispatches a host workflow via the host runner, returning
// immediately while the workflow runs in a background goroutine. userInitiated
// is passed explicitly by the caller rather than inferred from ctx: every
// caller of this function starts a fresh top-level dispatch (there is no
// propagated attempt to check), so callers
// cannot be told apart from ctx alone. subRepoName is the
// repository matched by RunWorkflow's foldSubRepoProjectDir, or "" when
// req.ProjectDir wasn't resolved from a sub-repo path.
func (s *ClocheServer) runHostWorkflow(ctx context.Context, req *pb.RunWorkflowRequest, userInitiated bool, subRepoName string) (*pb.RunWorkflowResponse, error) {
	// Check for a propagated attempt ID from a parent host executor.
	attemptID := attemptIDFromContext(ctx)

	// If no parent attempt, create Task and Attempt records for this host run.
	if attemptID == "" {
		var err error
		attemptID, err = s.ensureTaskAndAttempt(ctx, req.IssueId, req.Title, req.ProjectDir, req.BaseBranch, req.Repos)
		if err != nil {
			return nil, err
		}
	}

	taskID := req.IssueId
	if taskID == "" && attemptID != "" {
		taskID = "user-" + attemptID
	}

	hostWorkflowName, _, _ := strings.Cut(req.WorkflowName, ":")
	runID := domain.GenerateRunID(hostWorkflowName, attemptID)

	executor := s.daemonExecutorFor(req.ProjectDir, taskID, attemptID)
	if de, ok := executor.(*DaemonExecutor); ok {
		de.keepContainer = req.KeepContainer
	}
	runner := &host.Runner{
		Store:         s.store,
		Captures:      s.captures,
		LogBroadcast:  s.logBroadcast,
		ActivityLog:   s.activityLoggerFor(req.ProjectDir),
		Executor:      executor,
		ExtraEnv:      envMapToSlice(req.Env),
		TaskID:        taskID,
		AttemptID:     attemptID,
		UserInitiated: userInitiated,
		SubRepo:       subRepoName,
		// A run nested in another host step (propagated attempt) shares the
		// parent's task dir and KV: its success must not clean them up.
		KeepContext: attemptIDFromContext(ctx) != "",
	}

	// Store --prompt where the host agent steps (including those of
	// sub-workflows, which share this task ID) read the user request.
	// An empty prompt clears a stale request only for a fresh top-level run; a
	// run nested in another host step (propagated attempt) shares the parent's
	// request.txt and must not wipe it.
	if req.Prompt != "" || attemptIDFromContext(ctx) == "" {
		if err := runcontext.WriteRequest(req.ProjectDir, taskID, req.Prompt); err != nil {
			return nil, fmt.Errorf("writing request: %w", err)
		}
	}

	runCtx, cancel := s.hostRunContext()
	s.mu.Lock()
	s.hostCancels[runID] = cancel
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.hostCancels, runID)
			s.mu.Unlock()
			cancel()
		}()
		result, _ := runner.RunNamedWithID(runCtx, req.ProjectDir, hostWorkflowName, runID)

		// Complete the attempt record so it doesn't stay stuck at "running".
		// The orchestration loop handles this via completeAttempt in its own
		// goroutine, but direct host workflow runs (cloche run) need to do it
		// here since they bypass the loop.
		if attemptID != "" {
			state := domain.RunStateFailed
			if result != nil {
				state = result.State
			}
			s.completeAttemptRecord(attemptID, state)
		}
		s.TriggerAttentionRefresh(req.ProjectDir)
	}()

	return &pb.RunWorkflowResponse{RunId: runID}, nil
}

// resumeRunIDFromContext extracts the resume run ID from gRPC metadata.
func resumeRunIDFromContext(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	vals := md.Get("x-cloche-resume-run-id")
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// resumeStepFromContext extracts the resume step name from gRPC metadata.
func resumeStepFromContext(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	vals := md.Get("x-cloche-resume-step")
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// resumeRebuildMode selects how a resumed container run reconstructs its
// workspace and container.
type resumeRebuildMode int

const (
	// resumeRebuild (default): rebuild the container fresh from the project
	// config image (picking up Dockerfile fixes) and re-apply the latest
	// workspace snapshot from the failed attempt.
	resumeRebuild resumeRebuildMode = iota
	// resumeReuse: reuse the committed container image from the failed attempt
	// and re-apply the latest workspace snapshot (legacy behavior).
	resumeReuse
	// resumeClean: rebuild the container fresh but start from a clean workspace
	// (no snapshot re-application).
	resumeClean
)

// modeUsesCommit reports whether the mode reuses the failed attempt's committed
// container image (resumeReuse) versus rebuilding fresh (resumeRebuild/clean).
func modeUsesCommit(mode resumeRebuildMode) bool {
	return mode == resumeReuse
}

// modeUsesSnapshot reports whether the mode re-applies the latest workspace
// snapshot. True for rebuild and reuse; false for clean.
func modeUsesSnapshot(mode resumeRebuildMode) bool {
	return mode != resumeClean
}

// resumeRebuildModeFromContext reads the x-cloche-resume-rebuild metadata value
// and maps it to a resumeRebuildMode. Defaults to resumeRebuild when absent or
// unrecognized.
func resumeRebuildModeFromContext(ctx context.Context) resumeRebuildMode {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return resumeRebuild
	}
	vals := md.Get("x-cloche-resume-rebuild")
	if len(vals) == 0 {
		return resumeRebuild
	}
	switch vals[0] {
	case "reuse":
		return resumeReuse
	case "clean":
		return resumeClean
	default:
		return resumeRebuild
	}
}

// resumeTaskOrRunFromContext extracts a task-or-run ID from gRPC metadata.
// This is used when the CLI passes a bare ID (no colons) that could be either
// a task ID or a run ID — the server resolves it.
func resumeTaskOrRunFromContext(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	vals := md.Get("x-cloche-resume-task-or-run")
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// attemptIDFromContext extracts a propagated attempt ID from gRPC metadata.
// This is set by the host executor when dispatching a child container workflow
// so the container run is linked to the parent host run's attempt.
func attemptIDFromContext(ctx context.Context) string {
	// Check incoming metadata (set by gRPC transport for remote calls).
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if vals := md.Get(host.AttemptIDMetadataKey); len(vals) > 0 {
			return vals[0]
		}
	}
	// Check outgoing metadata (set by host executor for in-process calls
	// where the gRPC transport layer doesn't convert outgoing→incoming).
	if md, ok := metadata.FromOutgoingContext(ctx); ok {
		if vals := md.Get(host.AttemptIDMetadataKey); len(vals) > 0 {
			return vals[0]
		}
	}
	return ""
}

// storedBaseBranch returns the base branch recorded on task taskID, or "" when
// the task is unknown or has none. A branch that cannot be resolved is an
// error: falling back to the default would land the work somewhere else.
func (s *ClocheServer) storedBaseBranch(ctx context.Context, taskID, projectDir string, repos []string) (string, error) {
	if s.taskStore == nil {
		return "", nil
	}
	task, err := s.taskStore.GetTask(ctx, taskID)
	if errors.Is(err, ports.ErrTaskNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading the base branch of task %s: %w", taskID, err)
	}
	if task.BaseBranch == "" {
		return "", nil
	}
	err = host.ValidateBaseBranchName(task.BaseBranch)
	if err == nil {
		err = host.CheckBaseBranch(projectDir, task.BaseBranch, repos)
	}
	if err != nil {
		return "", fmt.Errorf("stored base branch of task %s: %w (--base replaces it)", taskID, err)
	}
	return task.BaseBranch, nil
}

// ensureTaskAndAttempt creates (or looks up) a Task record and creates a new
// running Attempt for it. Returns the attempt ID, or a generated fallback ID
// if the stores are not configured.
//
// When issueID is non-empty, the task has external source. When empty, a
// user-initiated task is created with a generated ID.
//
// A non-empty baseBranch is saved on the task, replacing any stored one, and on
// the Attempt, which seeding reads. The only error is failing to save it.
func (s *ClocheServer) ensureTaskAndAttempt(ctx context.Context, issueID, title, projectDir, baseBranch string, repos []string) (string, error) {
	attemptID := ports.AllocateAttemptID(ctx, s.store)

	if s.taskStore == nil {
		if baseBranch != "" {
			return "", fmt.Errorf("cannot record base branch %q: no task store configured", baseBranch)
		}
		return attemptID, nil
	}

	taskID := issueID
	taskSource := domain.TaskSourceExternal
	if taskID == "" {
		// User-initiated: synthesize a stable task ID from the attempt ID.
		taskID = "user-" + attemptID
		taskSource = domain.TaskSourceUserInitiated
	}

	// Ensure the task record exists.
	if task, err := s.taskStore.GetTask(ctx, taskID); err != nil {
		task = &domain.Task{
			ID:         taskID,
			BaseBranch: baseBranch,
			Title:      title,
			Source:     taskSource,
			ProjectDir: projectDir,
			CreatedAt:  time.Now(),
		}
		if saveErr := s.taskStore.SaveTask(ctx, task); saveErr != nil {
			if baseBranch != "" {
				return "", fmt.Errorf("recording base branch %q on task %s: %w", baseBranch, taskID, saveErr)
			}
			log.Printf("server: failed to save task %s: %v", taskID, saveErr)
			return attemptID, nil
		}
	} else if baseBranch != "" && task.BaseBranch != baseBranch {
		task.BaseBranch = baseBranch
		if err := s.taskStore.SaveTask(ctx, task); err != nil {
			return "", fmt.Errorf("recording base branch %q on task %s: %w", baseBranch, taskID, err)
		}
	}

	// Create a new Attempt for this run.
	attempt := &domain.Attempt{
		ID:        attemptID,
		TaskID:    taskID,
		StartedAt: time.Now(),
		Result:    domain.AttemptResultRunning,
		Repos:     repos,
		PathSet:   config.PathSetFor(projectDir, repos),

		BaseBranch: baseBranch,
	}
	if err := s.store.SaveAttempt(ctx, attempt); err != nil {
		// Unrecorded, the base branch would not reach seeding.
		if baseBranch != "" {
			return "", fmt.Errorf("recording base branch %q on attempt %s: %w", baseBranch, attemptID, err)
		}
		log.Printf("server: failed to save attempt %s for task %s: %v", attemptID, taskID, err)
	}
	if issueID != "" {
		ports.SupersedeBudgetParkedRuns(ctx, s.store, taskID, attemptID)
	}

	return attemptID, nil
}

// completeAttemptRecord marks an attempt as finished with the result derived
// from the run state. Used by runHostWorkflow to finalize attempts for direct
// (non-loop) host workflow runs.
func (s *ClocheServer) completeAttemptRecord(attemptID string, state domain.RunState) {
	ctx := context.Background()
	attempt, err := s.store.GetAttempt(ctx, attemptID)
	if err != nil {
		log.Printf("server: failed to get attempt %s for completion: %v", attemptID, err)
		return
	}
	ar := domain.AttemptResultFromRunState(state)
	attempt.Complete(ar)
	if err := s.store.SaveAttempt(ctx, attempt); err != nil {
		log.Printf("server: failed to complete attempt %s: %v", attemptID, err)
	}
}

// resolveResumeTarget takes a bare ID (no colons) and resolves it to a
// failed run ID. It first tries as a task ID (finds the latest attempt's
// failed run), then falls back to treating it as a direct run ID.
func (s *ClocheServer) resolveResumeTarget(ctx context.Context, id string) (string, error) {
	// Try as a task ID first via the task store (uses attempt tracking for
	// precise latest-attempt resolution).
	if s.taskStore != nil {
		if task, err := s.taskStore.GetTask(ctx, id); err == nil {
			if runID, err := s.findFailedRunForTask(ctx, task); err == nil {
				return runID, nil
			}
		}
	}

	// Also scan runs with this task_id directly. This handles v2 task IDs
	// even when the attempt store is not configured, since v2 runs carry the
	// task_id on the run record itself. Runs are ordered by started_at DESC so
	// the most recent run's AttemptID indicates the latest attempt.
	if runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: id}); err == nil && len(runs) > 0 {
		if runID, err := pickFailedRun(runs); err == nil {
			return runID, nil
		}
	}

	// Fall back to treating it as a run ID.
	if _, err := s.store.GetRun(ctx, id); err == nil {
		return id, nil
	}

	return "", fmt.Errorf("no task or run found for %q", id)
}

// findFailedRunForTask finds the best failed run in the task's latest attempt.
// Host runs are preferred over child container runs so that resume restarts
// from the correct host-level step.
func (s *ClocheServer) findFailedRunForTask(ctx context.Context, task *domain.Task) (string, error) {
	attempts, err := s.store.ListAttempts(ctx, task.ID)
	if err != nil || len(attempts) == 0 {
		return "", fmt.Errorf("no attempts found for task %q", task.ID)
	}

	// Find the latest attempt (last in the list).
	latest := attempts[len(attempts)-1]

	// Find all runs for this attempt and pick the best failed one.
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{
		AttemptID: latest.ID,
	})
	if err != nil {
		return "", fmt.Errorf("listing runs for attempt %s: %w", latest.ID, err)
	}

	runID, err := pickFailedRun(runs)
	if err != nil {
		return "", fmt.Errorf("no failed runs found for task %q (latest attempt %s)", task.ID, latest.ID)
	}
	return runID, nil
}

// pickFailedRun selects the best run ID to resume from a slice of runs.
// Host runs are preferred over container runs: the host run orchestrates the
// overall workflow, so resuming it re-dispatches from the correct host-level
// step. Steps with a 'fail' wired result are recorded on the host run, not
// on the child container run. Returns an error if no failed run is found.
func pickFailedRun(runs []*domain.Run) (string, error) {
	var hostRunID, containerRunID string
	for _, run := range runs {
		if run.State != domain.RunStateFailed {
			continue
		}
		if run.IsHost && hostRunID == "" {
			hostRunID = run.ID
		} else if !run.IsHost && containerRunID == "" {
			containerRunID = run.ID
		}
	}
	if hostRunID != "" {
		return hostRunID, nil
	}
	if containerRunID != "" {
		return containerRunID, nil
	}
	return "", fmt.Errorf("no failed runs found")
}

// resumeRun resumes a failed workflow run from a specific step. The rebuild
// mode controls container/workspace reconstruction for container runs; it is
// ignored for host runs.
func (s *ClocheServer) resumeRun(ctx context.Context, runID, stepName string, mode resumeRebuildMode) (*pb.RunWorkflowResponse, error) {
	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("run %q not found: %w", runID, err)
	}

	budgetParked := isBudgetParked(run)
	if run.State != domain.RunStateFailed && !budgetParked {
		return nil, fmt.Errorf("run %q is in state %q, only failed or budget-parked runs can be resumed", runID, run.State)
	}

	// A task closed in the tracker has nothing left to resume. Only an explicit
	// "closed" refuses: a failed lookup must not block a resume.
	if run.TaskID != "" {
		status, lErr := s.TaskStatus(ctx, run.ProjectDir, run.TaskID)
		switch {
		case lErr != nil:
			if !errors.Is(lErr, host.ErrNoStatusContract) {
				log.Printf("server: resume run %s: looking up task %s status: %v; resuming anyway", runID, run.TaskID, lErr)
			}
		case status == host.TrackerClosed:
			return nil, fmt.Errorf("cannot resume run %q: task %s is closed in the tracker: %w", runID, run.TaskID, host.ErrTaskClosed)
		}
	}

	// Load step executions — GetRun only loads the run record, not its steps.
	if caps, err := s.captures.GetCaptures(ctx, runID); err == nil {
		run.StepExecutions = caps
	}

	// Determine the resume step: use provided step name, or find first failed step
	if stepName == "" && budgetParked {
		stepName = domain.TopStepName(s.budgetResumeStep(ctx, run))
	}
	if stepName == "" {
		stepName = run.FindFirstFailedStep()
		if stepName == "" {
			return nil, fmt.Errorf("run %q has no failed step to resume from", runID)
		}
		// A step inside a called workflow resumes at the run's own step
		// that made the call.
		stepName = domain.TopStepName(stepName)
	}

	var resp *pb.RunWorkflowResponse
	if run.IsHost {
		resp, err = s.resumeHostRun(ctx, run, stepName)
	} else {
		resp, err = s.resumeContainerRun(ctx, run, stepName, mode)
	}
	if err == nil && budgetParked {
		// The resumed run supersedes the parked one; stop it counting as resumable.
		run.Complete(domain.RunStateCancelled)
		_ = s.store.UpdateRun(ctx, run)
	}
	return resp, err
}

// createResumeAttempt creates a new Attempt that records lineage back to the
// previous attempt. If the attempt store is not configured, the attempt object
// is returned without being persisted (non-fatal), unless the previous attempt
// had a --base branch: losing that would seed the resumed run from HEAD. A
// failed read of the previous attempt is an error, so its repos, path set and
// base branch are never dropped.
func (s *ClocheServer) createResumeAttempt(ctx context.Context, oldRun *domain.Run) (*domain.Attempt, error) {
	prev, err := readAttempt(ctx, s.store, oldRun.AttemptID)
	if err != nil {
		return nil, err
	}
	baseBranch := prev.BaseBranch
	newAttemptID := ports.AllocateAttemptID(ctx, s.store)
	attempt := &domain.Attempt{
		ID:                newAttemptID,
		TaskID:            oldRun.TaskID,
		PreviousAttemptID: oldRun.AttemptID,
		StartedAt:         time.Now(),
		Result:            domain.AttemptResultRunning,
		Repos:             prev.Repos,
		PathSet:           prev.PathSet,
		BaseBranch:        baseBranch,
	}
	if oldRun.TaskID != "" {
		if err := s.store.SaveAttempt(ctx, attempt); err != nil {
			if baseBranch != "" {
				return nil, fmt.Errorf("recording base branch %q on resume attempt %s: %w", baseBranch, newAttemptID, err)
			}
			log.Printf("server: failed to save resume attempt for task %s: %v", oldRun.TaskID, err)
		}
	}
	return attempt, nil
}

// resumeHostRun creates a new attempt and run for resuming a failed host workflow.
// The old run is left in its failed state for lineage tracing.
func (s *ClocheServer) resumeHostRun(ctx context.Context, run *domain.Run, stepName string) (*pb.RunWorkflowResponse, error) {
	newAttempt, err := s.createResumeAttempt(ctx, run)
	if err != nil {
		return nil, err
	}
	newRunID := domain.GenerateRunID(run.WorkflowName, newAttempt.ID)
	if seeds, ok := s.store.(ports.StepSeedStore); ok {
		if err := seeds.CopyStepSeeds(ctx, run.ID, newRunID); err != nil {
			return nil, fmt.Errorf("carrying the step seeds of run %s: %w", run.ID, err)
		}
	}

	runner := &host.Runner{
		Store:        s.store,
		Captures:     s.captures,
		LogBroadcast: s.logBroadcast,
		ActivityLog:  s.activityLoggerFor(run.ProjectDir),
		Executor:     s.daemonExecutorFor(run.ProjectDir, run.TaskID, newAttempt.ID),
		TaskID:       run.TaskID,
		AttemptID:    newAttempt.ID,
	}

	resumeCtx, cancel := s.hostRunContext()
	s.mu.Lock()
	s.hostCancels[newRunID] = cancel
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.hostCancels, newRunID)
			s.mu.Unlock()
			cancel()
		}()
		result, runErr := runner.ResumeRunAsNewAttempt(resumeCtx, run, stepName, newRunID)
		s.completeAttemptFromResult(newAttempt.ID, newAttempt.TaskID, result, runErr)
		s.TriggerAttentionRefresh(run.ProjectDir)
	}()

	return &pb.RunWorkflowResponse{RunId: newRunID, AttemptId: newAttempt.ID}, nil
}

// completeAttemptFromResult marks an attempt as complete based on the outcome
// of a host run. No-op when IDs are empty.
func (s *ClocheServer) completeAttemptFromResult(attemptID, taskID string, result *host.RunResult, runErr error) {
	if attemptID == "" || taskID == "" {
		return
	}
	ctx := context.Background()
	attempt, err := s.store.GetAttempt(ctx, attemptID)
	if err != nil {
		log.Printf("server: failed to get attempt %s for completion: %v", attemptID, err)
		return
	}
	var ar domain.AttemptResult
	switch {
	case runErr == nil && result != nil && result.State == domain.RunStateSucceeded:
		ar = domain.AttemptResultSucceeded
	case runErr == nil && result != nil && result.State == domain.RunStateCancelled:
		ar = domain.AttemptResultCancelled
	default:
		ar = domain.AttemptResultFailed
	}
	attempt.Complete(ar)
	if err := s.store.SaveAttempt(ctx, attempt); err != nil {
		log.Printf("server: failed to complete attempt %s: %v", attemptID, err)
	}
}

// resumeContainerRun creates a new attempt and run for resuming a failed
// container workflow. When a ContainerPool is configured, the daemon-side engine
// is used: failed containers are committed to images, new containers are started
// from those images, completed steps are pre-loaded, and the engine re-walks the
// graph dispatching remaining steps via the pool. Otherwise, falls back to the
// legacy approach of starting a container with --resume-from.
func (s *ClocheServer) resumeContainerRun(ctx context.Context, run *domain.Run, stepName string, mode resumeRebuildMode) (*pb.RunWorkflowResponse, error) {
	if s.container == nil {
		return nil, fmt.Errorf("no container runtime configured")
	}

	// Pool-based approach: daemon runs the engine and dispatches steps via pool.
	if s.pool != nil {
		return s.resumeContainerRunWithPool(ctx, run, stepName, mode)
	}

	// Legacy fallback: commit container and start new one with --resume-from.
	return s.resumeContainerRunLegacy(ctx, run, stepName)
}

// resumeContainerRunWithPool implements cross-attempt resume using the
// daemon-side engine + ContainerPool. It:
//  1. Loads the workflow and builds preloaded results for completed steps.
//  2. Creates a new attempt with lineage back to the failed one.
//  3. Commits the failed attempt's containers to Docker images.
//  4. Starts new containers from committed images via the pool (no project copy).
//  5. Runs the engine with ResumeMode=true so all ExecuteStep messages carry
//     resume=true for LLM conversation continuity.
//  6. Cleans up committed images on successful completion.
func (s *ClocheServer) resumeContainerRunWithPool(ctx context.Context, run *domain.Run, stepName string, mode resumeRebuildMode) (*pb.RunWorkflowResponse, error) {
	// Create a new attempt first so lineage is recorded even if later steps fail.
	newAttempt, err := s.createResumeAttempt(ctx, run)
	if err != nil {
		return nil, err
	}
	newRunID := domain.GenerateRunID(run.WorkflowName, newAttempt.ID)

	// Load all workflows to run the engine and build preloaded results.
	allWFs, err := host.FindAllWorkflows(run.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("loading workflows for resume: %w", err)
	}
	wf, ok := allWFs[run.WorkflowName]
	if !ok {
		return nil, fmt.Errorf("workflow %q not found in project %s", run.WorkflowName, run.ProjectDir)
	}

	// Build preloaded results from steps completed before the resume point.
	preloaded := host.BuildPreloadedResults(run, wf, stepName)

	// Create a new run record; the old run stays failed for lineage tracing.
	newRun := domain.NewRun(newRunID, run.WorkflowName)
	newRun.ProjectDir = run.ProjectDir
	newRun.TaskID = run.TaskID
	newRun.TaskTitle = run.TaskTitle
	newRun.AttemptID = newAttempt.ID
	newRun.ParentRunID = run.ParentRunID
	newRun.IsBuiltin = wf.Builtin
	newRun.UserInitiated = run.UserInitiated
	newRun.Repository = run.Repository
	newRun.Repositories = run.Repositories
	if err := s.store.CreateRun(ctx, newRun); err != nil {
		return nil, fmt.Errorf("creating resume run record: %w", err)
	}

	var committedImages map[string]string
	var snapshotPath string

	// Resolve the base image from project config (then server default). This is
	// the image rebuild/clean modes use so Dockerfile fixes are picked up.
	// The resume step's container { image } (else the workflow's) resolves
	// against it (a declared image builds, a raw reference is pulled). A
	// templated image whose KV key is unset fails the resume before any
	// container is pre-started. The new attempt has no KV of its own, so
	// both this and the resumed executor read the resumed run's KV: the
	// resolved name is in the pre-started container's pool key, which the
	// executor rebuilds for the resume step.
	imageKV := s.resumedRunImageKV(run)
	ref, err := resolveImageTemplate(ctx, stepImageRef(wf, wf.Steps[stepName], allWFs), imageKV)
	if err != nil {
		// err goes back to the caller; only the status write is logged here.
		newRun.Fail(err.Error())
		if uerr := s.store.UpdateRun(ctx, newRun); uerr != nil {
			log.Printf("run %s: recording resume failure: %v", newRunID, uerr)
		}
		return nil, err
	}
	spec := images.ResolveProject(run.ProjectDir, s.projectImage(run.ProjectDir), ref)
	image := spec.Tag

	if modeUsesCommit(mode) {
		// Legacy behavior: commit the failed attempt's containers to images and
		// reuse them.
		var commitErr error
		committedImages, commitErr = s.pool.CommitForResume(ctx, run.AttemptID)
		if commitErr != nil {
			log.Printf("run %s: failed to commit containers for resume (continuing): %v", run.ID, commitErr)
			committedImages = nil
		}
		if len(committedImages) > 0 {
			// All containers in an attempt share the same base image; take the first.
			for _, tag := range committedImages {
				image = tag
				break
			}
		}
	} else {
		// Rebuild the container fresh from the config image; skip the commit so
		// Dockerfile changes take effect.
		if s.logBroadcast != nil {
			s.logBroadcast.Start(newRunID)
		}
		if err := s.ensureResumeImage(ctx, newRunID, newRun, run.ProjectDir, spec); err != nil {
			newRun.Fail(err.Error())
			_ = s.store.UpdateRun(ctx, newRun)
			if s.logBroadcast != nil {
				s.logBroadcast.Finish(newRunID)
			}
			log.Printf("run %s: failed to ensure image for resume: %v", newRunID, err)
			return nil, err
		}
		committedImages = nil
	}

	if modeUsesSnapshot(mode) {
		snapshotPath = latestSnapshotPath(run.ProjectDir, run.TaskID, run.AttemptID)
	}

	go s.runResumedContainerWorkflow(newRun, wf, allWFs, preloaded, poolImageName(spec), image, committedImages, snapshotPath, imageKV)

	return &pb.RunWorkflowResponse{RunId: newRunID, AttemptId: newAttempt.ID}, nil
}

// resumedRunImageKV is the KV a resume of run resolves templated images
// against: run's own scope, then — for a sub-workflow run, whose executor
// read its host run's KV — its parent run's. host.NewKVReader is the reader
// host prompt templates use; the store falls back from each run scope to
// its attempt's and task's.
func (s *ClocheServer) resumedRunImageKV(run *domain.Run) ports.KVReader {
	kv := firstFoundKV{host.NewKVReader(s.store, run.TaskID, run.AttemptID, run.ID)}
	if run.ParentRunID != "" {
		kv = append(kv, host.NewKVReader(s.store, run.TaskID, run.AttemptID, run.ParentRunID))
	}
	return kv
}

// firstFoundKV reads a key from each reader in turn and returns the first
// value found.
type firstFoundKV []ports.KVReader

func (kv firstFoundKV) Get(ctx context.Context, key string) (string, bool, error) {
	for _, r := range kv {
		v, ok, err := r.Get(ctx, key)
		if err != nil || ok {
			return v, ok, err
		}
	}
	return "", false, nil
}

// ensureResumeImage rebuilds the project image if the runtime supports it and
// the Dockerfile has changed since the last build, giving the resumed run's
// build the same live-streamed/persisted output and detailed failure message
// as a fresh dispatch (see ensureImageForRun). No-op if the runtime doesn't
// support ImageEnsurer.
func (s *ClocheServer) ensureResumeImage(ctx context.Context, runID string, run *domain.Run, projectDir string, spec ports.ImageSpec) error {
	ensurer, ok := s.container.(ports.ImageEnsurer)
	if !ok {
		return nil
	}
	return s.ensureImageForRun(ctx, runID, run, ensurer, projectDir, spec)
}

// projectImage returns the tag of projectDir's default image (built from
// .cloche/Dockerfile): the project config's [daemon] image, else the
// server default.
func (s *ClocheServer) projectImage(projectDir string) string {
	if projCfg, err := config.Load(projectDir); err == nil && projCfg.Daemon.Image != "" {
		return projCfg.Daemon.Image
	}
	return s.defaultImage
}

// ensureImageForRun runs EnsureImage on spec (built from its Dockerfile when
// it is a declared or default image, pulled when it is a raw reference) for
// a dispatched or resumed run,
// publishing docker build output live to the run's log broadcast as an
// "image-build" pseudo-step (so the console log pane and step-scoped view
// show the build before the agent container ever starts), persisting the
// captured output as .cloche/logs/<task>/<attempt>/image-build.log, and
// indexing it via SaveLogFile so it remains visible after the run finishes.
//
// On failure, the returned error's message contains the last ~20 lines of
// build output plus the underlying exit status, so run.ErrorMessage explains
// what actually broke instead of a bare "exit status 1". Callers are
// responsible for calling run.Fail with this error and Finish-ing the
// broadcast; ensureImageForRun does not mutate run state itself.
func (s *ClocheServer) ensureImageForRun(ctx context.Context, runID string, run *domain.Run, ensurer ports.ImageEnsurer, projectDir string, spec ports.ImageSpec) error {
	image := spec.Tag
	var lines []string
	publish := func(typ, content string) {
		if s.logBroadcast == nil {
			return
		}
		s.logBroadcast.Publish(runID, logstream.LogLine{
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Type:      typ,
			Content:   content,
			StepName:  "image-build",
			RunID:     runID,
		})
	}
	onLine := func(line string) {
		lines = append(lines, line)
		publish("script", line)
	}

	var built bool
	var buildErr error
	if eo, ok := ensurer.(ports.ImageEnsurerWithOutput); ok {
		built, buildErr = eo.EnsureImageWithOutput(ctx, projectDir, spec, onLine)
	} else {
		buildErr = ensurer.EnsureImage(ctx, projectDir, spec)
	}

	// Persist whatever output was captured, even on success, so the
	// step-scoped log view has something to show for the build phase.
	if len(lines) > 0 && run != nil {
		s.saveImageBuildLog(ctx, run, lines)
	}

	if buildErr != nil {
		publish("status", fmt.Sprintf("image build failed: %v", buildErr))
		if len(lines) == 0 {
			return fmt.Errorf("failed to ensure image: %v", buildErr)
		}
		return fmt.Errorf("failed to ensure image: %v\n%s", buildErr, strings.Join(lastLines(lines, 20), "\n"))
	}

	if built {
		publish("status", fmt.Sprintf("image %s ready", image))
	} else {
		publish("status", fmt.Sprintf("image %s up to date", image))
	}
	return nil
}

// saveImageBuildLog persists captured docker build output as the run's
// "image-build" pseudo-step log under .cloche/logs/<task>/<attempt>/ and
// indexes it via SaveLogFile so GET /api/runs/{id}/steps/image-build/output
// and the failed-attempt compare view can show it after the fact. Best
// effort: logs and returns on any failure.
func (s *ClocheServer) saveImageBuildLog(ctx context.Context, run *domain.Run, lines []string) {
	if run.TaskID == "" || run.AttemptID == "" {
		return
	}
	dir := filepath.Join(run.ProjectDir, ".cloche", "logs", run.TaskID, run.AttemptID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Printf("run %s: failed to create image-build log dir: %v", run.ID, err)
		return
	}
	path := filepath.Join(dir, "image-build.log")
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		log.Printf("run %s: failed to write image-build log: %v", run.ID, err)
		return
	}
	if s.logStore == nil {
		return
	}
	logEntry := &ports.LogFileEntry{
		RunID:     run.ID,
		StepName:  "image-build",
		FileType:  "script",
		FilePath:  path,
		FileSize:  int64(len(content)),
		CreatedAt: time.Now(),
	}
	if err := s.logStore.SaveLogFile(ctx, logEntry); err != nil {
		log.Printf("run %s: failed to index image-build log: %v", run.ID, err)
	}
}

// lastLines returns the last n elements of lines, or all of them if there
// are fewer than n.
func lastLines(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	return lines[len(lines)-n:]
}

// runResumedContainerWorkflow runs the daemon-side engine for a resumed
// container workflow. It pre-starts a container from the committed image via
// the pool so that AgentSession can register the container-run mapping for log
// forwarding, then runs the engine. On success, committed images are removed.
// imageName is the resume step's image (poolImageName); it goes in the pool
// key so the engine's first step finds the pre-started session.
func (s *ClocheServer) runResumedContainerWorkflow(
	run *domain.Run,
	wf *domain.Workflow,
	allWFs map[string]*domain.Workflow,
	preloaded map[string]string,
	imageName string,
	image string,
	committedImages map[string]string,
	snapshotPath string,
	imageKV ports.KVReader,
) {
	ctx := context.Background()

	// Pre-start the container so we know its ID before the engine launches.
	// containerPoolKey is the key DaemonExecutor.executeContainerStep builds
	// for the resume step, so the engine reuses this session without
	// starting a second container.
	poolKey := containerPoolKey(run.AttemptID, wf.ContainerID(), imageName)
	cfg := ports.ContainerConfig{
		Image:        image,
		WorkflowName: wf.Name,
		AttemptID:    run.AttemptID,
		TaskID:       run.TaskID,
		NetworkAllow: []string{"*"},
		// ProjectDir intentionally empty: committed image has the workspace state.
	}

	session, err := s.pool.StartFromImage(ctx, poolKey, image, cfg)
	if err != nil {
		run.Fail(fmt.Sprintf("failed to start resume container: %v", err))
		_ = s.store.UpdateRun(ctx, run)
		log.Printf("run %s: failed to start resume container from image %s: %v", run.ID, image, err)
		s.completeAttemptResult(ctx, run.AttemptID, run.TaskID, domain.AttemptResultFailed)
		s.TriggerAttentionRefresh(run.ProjectDir)
		return
	}

	// Register container-run mapping so AgentSession can forward log lines
	// and record step events for this run.
	s.mu.Lock()
	s.runIDs[run.ID] = session.ContainerID
	s.containerRun[session.ContainerID] = run.ID
	s.mu.Unlock()

	run.ContainerID = session.ContainerID
	run.Start()
	_ = s.store.UpdateRun(ctx, run)

	if s.logBroadcast != nil {
		s.logBroadcast.Start(run.ID)
	}

	// Re-apply the latest workspace snapshot from the failed attempt onto the
	// freshly-built container before any step runs. Best-effort: log on error.
	if snapshotPath != "" {
		if err := s.injectWorkspaceSnapshot(ctx, session.ContainerID, snapshotPath); err != nil {
			log.Printf("run %s: failed to inject workspace snapshot %s (continuing): %v", run.ID, snapshotPath, err)
		} else {
			log.Printf("run %s: injected workspace snapshot %s", run.ID, snapshotPath)
		}
	}

	// Run the engine with the DaemonExecutor in resume mode. Its Image is
	// the project image other steps' images resolve against; image is the
	// resume step's tag, so it is right only for a committed image, which
	// every new container of a reuse-mode resume starts from.
	execImage := image
	if len(committedImages) == 0 {
		execImage = s.projectImage(run.ProjectDir)
	}
	exec := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:           s.pool,
		DomainRecorder: s.domainRecorder(),
		Store:          s.store,
		ProjectDir:     run.ProjectDir,
		TaskID:         run.TaskID,
		AttemptID:      run.AttemptID,
		Image:          execImage,
		AllWFs:         allWFs,
		Modules:        loadModules(run.ProjectDir),
		ResumeMode:     true,
		ImageKV:        imageKV,
	})
	exec.SetHostExecutor(s.calledHostExecutor(ctx, run, wf, runLogDir(run, run.ProjectDir, run.ID)))
	eng := engine.New(exec)
	eng.SetPreloadedResults(preloaded)

	finalRun, runErr := eng.Run(ctx, wf)

	// Persist final run state.
	storedRun, _ := s.store.GetRun(ctx, run.ID)
	if storedRun != nil && storedRun.State == domain.RunStateRunning {
		if runErr == nil && finalRun != nil && finalRun.State == domain.RunStateSucceeded {
			storedRun.Complete(domain.RunStateSucceeded)
		} else {
			errMsg := ""
			if runErr != nil {
				errMsg = runErr.Error()
			}
			storedRun.Fail(errMsg)
		}
		_ = s.store.UpdateRun(ctx, storedRun)
	}

	if s.logBroadcast != nil {
		s.logBroadcast.Finish(run.ID)
	}

	// Clean up committed images on success (best-effort).
	if runErr == nil && finalRun != nil && finalRun.State == domain.RunStateSucceeded && len(committedImages) > 0 {
		s.pool.RemoveImages(ctx, committedImages)
	}

	// Determine final attempt result.
	ar := domain.AttemptResultFailed
	if runErr == nil && finalRun != nil && finalRun.State == domain.RunStateSucceeded {
		ar = domain.AttemptResultSucceeded
	} else if runErr == nil && finalRun != nil && finalRun.State == domain.RunStateCancelled {
		ar = domain.AttemptResultCancelled
	}
	s.completeAttemptResult(ctx, run.AttemptID, run.TaskID, ar)
	s.TriggerAttentionRefresh(run.ProjectDir)

	// Cleanup container-run mapping.
	s.mu.Lock()
	delete(s.runIDs, run.ID)
	delete(s.containerRun, session.ContainerID)
	s.mu.Unlock()
}

// completeAttemptResult marks an attempt terminal. No-op when IDs are empty.
func (s *ClocheServer) completeAttemptResult(ctx context.Context, attemptID, taskID string, ar domain.AttemptResult) {
	if attemptID == "" || taskID == "" {
		return
	}
	attempt, err := s.store.GetAttempt(ctx, attemptID)
	if err != nil {
		log.Printf("server: failed to get attempt %s for completion: %v", attemptID, err)
		return
	}
	attempt.Complete(ar)
	if err := s.store.SaveAttempt(ctx, attempt); err != nil {
		log.Printf("server: failed to save completed attempt %s: %v", attemptID, err)
	}
}

// resumeContainerRunLegacy is the legacy approach for resuming a container run
// when no ContainerPool is configured. It commits the failed container to an
// image and starts a new container with --resume-from so the in-container
// agent handles the workflow engine locally.
func (s *ClocheServer) resumeContainerRunLegacy(ctx context.Context, run *domain.Run, stepName string) (*pb.RunWorkflowResponse, error) {
	// Verify container still exists
	cs, err := s.container.Inspect(ctx, run.ContainerID)
	if err != nil {
		return nil, fmt.Errorf("container %s not found (may have been cleaned up): %w", run.ContainerID, err)
	}
	if cs.Running {
		return nil, fmt.Errorf("container %s is still running", run.ContainerID)
	}

	// Commit the container to preserve its filesystem state
	committer, ok := s.container.(ports.ContainerCommitter)
	if !ok {
		return nil, fmt.Errorf("container runtime does not support resume (no commit capability)")
	}

	imageID, err := committer.Commit(ctx, run.ContainerID)
	if err != nil {
		return nil, fmt.Errorf("committing container state: %w", err)
	}

	resumeCmd := []string{
		"cloche-agent", ".cloche/" + run.WorkflowName + ".cloche",
		"--resume-from", stepName,
	}

	// Create a new attempt with lineage back to the previous one.
	newAttempt, err := s.createResumeAttempt(ctx, run)
	if err != nil {
		return nil, err
	}
	newRunID := domain.GenerateRunID(run.WorkflowName, newAttempt.ID)

	// Create a new run record for the new attempt; the old run stays failed.
	newRun := domain.NewRun(newRunID, run.WorkflowName)
	newRun.ProjectDir = run.ProjectDir
	newRun.TaskID = run.TaskID
	newRun.TaskTitle = run.TaskTitle
	newRun.AttemptID = newAttempt.ID
	newRun.ParentRunID = run.ParentRunID
	newRun.IsBuiltin = run.IsBuiltin
	newRun.UserInitiated = run.UserInitiated
	newRun.Repository = run.Repository
	newRun.Repositories = run.Repositories
	if err := s.store.CreateRun(ctx, newRun); err != nil {
		return nil, fmt.Errorf("creating resume run record: %w", err)
	}

	// Start new container from committed image with resume command
	go s.launchResumeContainer(newRun, imageID, resumeCmd)

	return &pb.RunWorkflowResponse{RunId: newRunID, AttemptId: newAttempt.ID}, nil
}

// launchResumeContainer starts a new container from a committed image with
// the resume command, then tracks it to completion.
func (s *ClocheServer) launchResumeContainer(run *domain.Run, image string, cmd []string) {
	ctx := context.Background()

	containerID, err := s.container.Start(ctx, ports.ContainerConfig{
		Image:        image,
		WorkflowName: run.WorkflowName,
		// No ProjectDir: the committed image already holds the workspace.
		// HostProjectDir only names where the run directory mount comes from.
		HostProjectDir: run.ProjectDir,
		RunID:          run.ID,
		TaskID:         run.TaskID,
		AttemptID:      run.AttemptID,
		NetworkAllow:   []string{"*"},
		Cmd:            cmd,
	})
	if err != nil {
		run.Fail(fmt.Sprintf("failed to start resume container: %v", err))
		_ = s.store.UpdateRun(ctx, run)
		log.Printf("run %s: failed to start resume container: %v", run.ID, err)
		return
	}

	s.mu.Lock()
	s.runIDs[run.ID] = containerID
	s.containerRun[containerID] = run.ID
	s.mu.Unlock()

	run.ContainerID = containerID
	_ = s.store.UpdateRun(ctx, run)

	s.trackRun(run.ID, containerID, run.ProjectDir, run.WorkflowName, true)
}

// launchAndTrack starts the container and then tracks it to completion.
// It runs in a background goroutine with its own context, independent of the
// RPC context which may be cancelled after RunWorkflow returns.
// startStep, when non-empty, causes the agent to begin execution at that step.
func (s *ClocheServer) launchAndTrack(runID, image string, keepContainer bool, startStep string, req *pb.RunWorkflowRequest) {
	ctx := context.Background()

	// Parse the workflow name (strip any ":step" suffix that was already extracted).
	workflowName, _, _ := strings.Cut(req.WorkflowName, ":")

	// Register the run in the broadcaster before EnsureImage so the build's
	// output can be published live even though the container hasn't started.
	if s.logBroadcast != nil {
		s.logBroadcast.Start(runID)
	}

	// Resolve the image: the project image or `default` is built from
	// .cloche/Dockerfile, a declared image name from its image block (both
	// rebuilt when stale), and anything else is a raw reference to pull.
	// A templated image whose KV key is unset fails the run before any
	// build or container start. Keys are read from the run's KV (falling
	// back to its attempt's and task's).
	var imageKV ports.KVReader
	kvRun, runErr := s.store.GetRun(ctx, runID)
	if kvRun != nil {
		imageKV = host.NewKVReader(s.store, kvRun.TaskID, kvRun.AttemptID, kvRun.ID)
	}
	resolved, err := resolveImageTemplate(ctx, image, imageKV)
	if err != nil {
		if runErr != nil {
			// Without the run its KV could not be read: say so rather
			// than leave only "not set".
			err = fmt.Errorf("%w (loading run KV: %v)", err, runErr)
		}
		if kvRun != nil {
			kvRun.Fail(err.Error())
			if uerr := s.store.UpdateRun(ctx, kvRun); uerr != nil {
				log.Printf("run %s: recording failure: %v", runID, uerr)
			}
		}
		if s.logBroadcast != nil {
			s.logBroadcast.Finish(runID)
		}
		log.Printf("run %s: %v", runID, err)
		return
	}
	image = resolved
	spec := images.ResolveProject(req.ProjectDir, s.projectImage(req.ProjectDir), image)
	image = spec.Tag
	if ensurer, ok := s.container.(ports.ImageEnsurer); ok {
		run, _ := s.store.GetRun(ctx, runID)
		if err := s.ensureImageForRun(ctx, runID, run, ensurer, req.ProjectDir, spec); err != nil {
			if run != nil {
				run.Fail(err.Error())
				_ = s.store.UpdateRun(ctx, run)
			}
			if s.logBroadcast != nil {
				s.logBroadcast.Finish(runID)
			}
			log.Printf("run %s: failed to ensure image: %v", runID, err)
			s.stopProjectLoop(req.ProjectDir, fmt.Sprintf("image build failed for run %s: %v", runID, err))
			return
		}
	}

	baseSHA := gitHEAD(req.ProjectDir)

	// Look up the task/attempt IDs from the run record for container env and naming.
	var taskID, attemptID string
	if r, err := s.store.GetRun(ctx, runID); err == nil && r != nil {
		taskID = r.TaskID
		attemptID = r.AttemptID
	}

	// Build container command, adding --start-step if a specific step was requested.
	var cmd []string
	if startStep != "" {
		cmd = []string{
			"cloche-agent", ".cloche/" + workflowName + ".cloche",
			"--start-step", startStep,
		}
	}

	// Seed the container by pushing the project's tracked tree as committed at
	// baseSHA, never the live working tree: host workflow steps mutate it (git
	// checkout, etc.), and a stale or dirty state in the container would be
	// committed and finalized back over main. Uncommitted and untracked host
	// files reach the container only when .clocheinclude names them.
	//
	// run.ProjectDir stays req.ProjectDir. Without a base commit the runtime
	// fails the start (CLOCHE-A236).
	children, childErr := childRepoSeeds(req.ProjectDir)
	if childErr != nil {
		log.Printf("run %s: %v; the container start will fail without a seed", runID, childErr)
		baseSHA = ""
	}
	// Narrow the copy to the repos the attempt selected. The request's list was
	// validated up front; an attempt inherited from a parent run may still fail
	// here if the config changed underneath it.
	var repoCfg *config.Config
	if loaded, cfgErr := config.Load(req.ProjectDir); cfgErr == nil {
		repoCfg = loaded
	}
	attempt, attemptErr := readAttempt(ctx, s.store, attemptID)
	if attemptErr != nil {
		s.completeAttemptRecord(attemptID, domain.RunStateFailed)
		s.failUnstartedRun(ctx, runID, attemptErr)
		return
	}
	repos := attempt.Repos
	sel, selErr := repoCfg.SelectRepositories(req.ProjectDir, repos)
	if selErr != nil {
		s.failUnstartedRun(ctx, runID, selErr)
		return
	}
	sel.WithPathSet(attempt.PathSet)
	children = filterChildSeeds(children, sel.CopyNames())
	var containerEnv []string
	if names := sel.EnvNames(); names != nil {
		containerEnv = append(containerEnv, domain.ReposEnvVar+"="+strings.Join(names, ","))
	}
	if paths := sel.SubsetPaths(); len(paths) > 0 {
		containerEnv = append(containerEnv, domain.SubsetPathsEnvVar+"="+strings.Join(paths, ","))
	}
	root := RepoSeed{SHA: baseSHA, Branch: gitBranch(req.ProjectDir)}
	// A run with a base branch seeds the selected repositories from it instead;
	// an unresolvable one fails the run, with no fallback. Without one they
	// start from local main where there is one.
	baseBranch := attempt.BaseBranch
	var baseErr error
	if baseSHA != "" {
		root, children, baseErr = applyRunBase(req.ProjectDir, baseBranch, repos, root, children)
		baseSHA = root.SHA
		if baseErr == nil {
			baseErr = checkPathSetAtBase(sel, root, children)
		}
	}
	if baseErr != nil {
		s.completeAttemptRecord(attemptID, domain.RunStateFailed)
		s.failUnstartedRun(ctx, runID, baseErr)
		return
	}
	pushSeed := buildPushSeed(req.ProjectDir, root, children)

	if pushSeed != nil {
		pushSeed.Hidden = docker.SeedFilter(ports.ContainerConfig{ProjectDir: req.ProjectDir, ExcludePaths: sel.ExcludePaths(), CopyOnly: sel.CopyOnly(), SubsetScopes: sel.SubsetScopes()})
	}
	containerID, err := s.container.Start(ctx, ports.ContainerConfig{
		Image:          image,
		WorkflowName:   workflowName,
		ProjectDir:     req.ProjectDir,
		HostProjectDir: req.ProjectDir,
		SeedPush:       pushSeed,
		RunID:          runID,
		TaskID:         taskID,
		AttemptID:      attemptID,
		NetworkAllow:   []string{"*"},
		Cmd:            cmd,
		Prompt:         req.Prompt,
		Env:            containerEnv,
		ExcludePaths:   sel.ExcludePaths(),
		CopyOnly:       sel.CopyOnly(),
		SubsetScopes:   sel.SubsetScopes(),
		RepoPaths:      sel.NestedRepoPaths(),
	})
	if err != nil {
		run, _ := s.store.GetRun(ctx, runID)
		if run != nil {
			run.Fail(fmt.Sprintf("failed to start container: %v", err))
			_ = s.store.UpdateRun(ctx, run)
		}
		if s.logBroadcast != nil {
			s.logBroadcast.Finish(runID)
		}
		log.Printf("run %s: failed to start container: %v", runID, err)
		s.stopProjectLoop(req.ProjectDir, fmt.Sprintf("container failed to start for run %s: %v", runID, err))
		return
	}

	// This path hands the whole workflow to the in-container agent, bypassing
	// the executor's deepen gate: deepen right after the seed for git_history = "full".
	if workflowGitHistory(req.ProjectDir, workflowName) == domain.GitHistoryFull {
		deepener := s.deepener
		if deepener == nil {
			deepener = docker.Deepener{}
		}
		if err := deepener.Deepen(ctx, containerID, pushSeed); err != nil {
			if run, _ := s.store.GetRun(ctx, runID); run != nil {
				run.Fail(fmt.Sprintf("deepening workspace history failed: %v", err))
				_ = s.store.UpdateRun(ctx, run)
			}
			if s.logBroadcast != nil {
				s.logBroadcast.Finish(runID)
			}
			log.Printf("run %s: deepening workspace history failed: %v", runID, err)
			return
		}
	}

	s.mu.Lock()
	s.runIDs[runID] = containerID
	s.containerRun[containerID] = runID
	s.mu.Unlock()

	run, _ := s.store.GetRun(ctx, runID)
	if run != nil {
		run.Start()
		run.ContainerID = containerID
		run.BaseSHA = baseSHA
		_ = s.store.UpdateRun(ctx, run)
	}

	s.prepareResultBranches(ctx, runID, req.ProjectDir, baseSHA, baseBranch, sel, pushSeed)

	s.trackRun(runID, containerID, req.ProjectDir, workflowName, keepContainer)
}

// prepareResultBranches pre-creates the worktree and branch a run's results are
// extracted into, cut at the commit its containers are seeded with. The nested
// repositories of a --base run get one too. Best-effort: a failure is logged
// and does not fail the run.
func (s *ClocheServer) prepareResultBranches(ctx context.Context, runID, projectDir, baseSHA, baseBranch string, sel *config.RepoSelection, seed *ports.PushSeed) {
	if baseSHA == "" {
		return // no commit to seed: the container start fails (CLOCHE-A236)
	}
	branch := "cloche/" + runID
	wt, err := s.prepareBranchFn(ctx, docker.PrepareOptions{ProjectDir: projectDir, BaseSHA: baseSHA, Branch: branch})
	if err != nil {
		log.Printf("run %s: could not create extract branch: %v", runID, err)
	} else {
		s.mu.Lock()
		s.extractWorktrees[runID] = wt
		s.mu.Unlock()
	}
	if baseBranch == "" {
		return
	}
	var nested []repoWorktree
	for _, repo := range sel.Extract {
		sha := seed.CommitFor(repo.SubPath)
		if repo.SubPath == "" || sha == "" {
			continue
		}
		wt, err := s.prepareBranchFn(ctx, docker.PrepareOptions{ProjectDir: repo.Path, BaseSHA: sha, Branch: branch})
		if err != nil {
			log.Printf("run %s: could not create extract branch in repo %q: %v", runID, repo.Name, err)
			continue
		}
		nested = append(nested, repoWorktree{Repo: repo, Worktree: wt, BaseSHA: sha, LandablePaths: sel.PathSet[repo.Name]})
	}
	s.mu.Lock()
	s.nestedWorktrees[runID] = nested
	s.mu.Unlock()
}

// failUnstartedRun fails a run that cannot reach a container start.
func (s *ClocheServer) failUnstartedRun(ctx context.Context, runID string, cause error) {
	log.Printf("run %s: %v", runID, cause)
	run, err := s.store.GetRun(ctx, runID)
	if err == nil && run != nil {
		run.Fail(cause.Error())
		err = s.store.UpdateRun(ctx, run)
	}
	if err != nil {
		log.Printf("run %s: recording the failure: %v", runID, err)
	}
	if s.logBroadcast != nil {
		s.logBroadcast.Finish(runID)
	}
}

// runLogDir returns the directory where extracted log files for a run are stored.
// For v2 runs (with AttemptID and TaskID), uses .cloche/logs/<taskID>/<attemptID>/.
// Falls back to the legacy .cloche/<runID>/output/ path for older runs.
func runLogDir(run *domain.Run, projectDir, runID string) string {
	if run != nil && run.AttemptID != "" && run.TaskID != "" {
		return filepath.Join(projectDir, ".cloche", "logs", run.TaskID, run.AttemptID)
	}
	return filepath.Join(projectDir, ".cloche", runID, "output")
}

func (s *ClocheServer) trackRun(runID, containerID, projectDir, workflowName string, keepContainer bool) {
	ctx := context.Background()

	// Determine the log extraction directory upfront. v2 runs with AttemptID
	// use .cloche/logs/<taskID>/<attemptID>/; older runs use the legacy path.
	initialRun, _ := s.store.GetRun(ctx, runID)
	outputDst := runLogDir(initialRun, projectDir, runID)

	// Register run in broadcaster so IsActive returns true for live-stream callers.
	if s.logBroadcast != nil {
		s.logBroadcast.Start(runID)
	}

	// Attach to agent output
	reader, err := s.container.AttachOutput(ctx, containerID)
	if err != nil {
		log.Printf("failed to attach to output for run %s: %v", runID, err)
		if run, rerr := s.store.GetRun(ctx, runID); rerr == nil && run != nil && run.State == domain.RunStateRunning {
			run.Fail(fmt.Sprintf("failed to attach to container output: %v", err))
			_ = s.store.UpdateRun(ctx, run)
		}
		if s.logBroadcast != nil {
			s.logBroadcast.Finish(runID)
		}
		s.mu.Lock()
		delete(s.runIDs, runID)
		s.mu.Unlock()
		s.stopProjectLoop(projectDir, fmt.Sprintf("container output attach failed for run %s: %v", runID, err))
		return
	}

	// Drain docker output to a buffer for container.log capture.
	// Step-level status (started/completed) is now tracked via gRPC AgentSession events.
	// We still parse run-level metadata (title, result, error) and live log lines.
	var reportedResult string // captured from MsgRunCompleted, persisted after branch extraction
	var reportedError string  // captured from MsgError, used to set ErrorMessage on failed runs
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 256*1024), 1024*1024) // 1MB max to handle large log messages
	for scanner.Scan() {
		var msg protocol.StatusMessage
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}

		switch msg.Type {
		case protocol.MsgLog:
			// Fast path: live log lines published to broadcast (no store interaction).
			if s.logBroadcast != nil {
				s.logBroadcast.Publish(runID, logstream.LogLine{
					Timestamp: msg.Timestamp.Format(time.RFC3339),
					Type:      "llm",
					Content:   msg.Message,
					StepName:  msg.StepName,
					RunID:     runID,
				})
			}
		case protocol.MsgRunTitle:
			// Run title: update the run record.
			run, err := s.store.GetRun(ctx, runID)
			if err == nil && run.Title == "" {
				run.Title = msg.Message
				_ = s.store.UpdateRun(ctx, run)
			}
		case protocol.MsgError:
			reportedError = msg.Message
		case protocol.MsgRunCompleted:
			reportedResult = msg.Result
			// Do not persist terminal state yet; branch extraction must finish first.
		}
		// MsgStepStarted and MsgStepCompleted are handled via gRPC AgentSession events.
	}
	reader.Close()

	// Wait for process exit
	exitCode, err := s.container.Wait(ctx, containerID)
	if err != nil {
		log.Printf("error waiting for run %s: %v", runID, err)
	}

	s.collectContainerArtifacts(ctx, runID, containerID, workflowName, outputDst)

	// Extract results to git branch BEFORE finalizing state, so that
	// WaitRun callers (e.g. host workflow merge step) see branches exist
	// before the run is marked complete. The worktree was pre-created in
	// launchAndTrack when the run started.
	resultLabel := reportedResult
	if resultLabel == "" {
		if exitCode == 0 {
			resultLabel = "succeeded"
		} else {
			resultLabel = "failed"
		}
	}
	refusals := s.extractRunResults(ctx, runID, containerID, projectDir, workflowName, resultLabel)

	// Now finalize run state
	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return
	}
	if len(refusals) > 0 && run.State != domain.RunStateCancelled {
		run.Fail(strings.Join(refusals, "\n"))
		if err := s.store.UpdateRun(ctx, run); err != nil {
			log.Printf("run %s: failed to record the refused result: %v", runID, err)
		}
		s.TriggerAttentionRefresh(projectDir)
	}
	if run.State == domain.RunStateRunning {
		unexpectedExit := false
		if reportedResult == "succeeded" {
			run.Complete(domain.RunStateSucceeded)
		} else if reportedResult != "" {
			if reportedError != "" {
				run.Fail(reportedError)
			} else {
				run.Complete(domain.RunStateFailed)
			}
		} else if exitCode == 0 {
			run.Complete(domain.RunStateSucceeded)
		} else {
			// Container exited with a non-zero code without reporting a result —
			// this is an unexpected crash or abort, not a normal workflow failure.
			run.Fail(fmt.Sprintf("container exited with code %d", exitCode))
			unexpectedExit = true
		}
		_ = s.store.UpdateRun(ctx, run)
		s.TriggerAttentionRefresh(projectDir)
		if unexpectedExit {
			s.stopProjectLoop(projectDir, fmt.Sprintf("container exited unexpectedly with code %d for run %s", exitCode, runID))
		}
	}

	// Signal live-stream subscribers that this run is done. This must happen
	// AFTER the state update so that subscribers see the final state when
	// their channel closes (prevents a race where the channel closes but
	// the store still says "running", causing StreamLogs to return empty).
	if s.logBroadcast != nil {
		s.logBroadcast.Finish(runID)
	}

	// Merge is handled as a workflow step in host.cloche, not here.

	// Container retention policy:
	// - Failed runs: always keep the container for debugging
	// - Successful runs + --keep-container: keep the container
	// - Successful runs without --keep-container: remove the container
	runFinal, _ := s.store.GetRun(ctx, runID)
	runFailed := runFinal != nil && (runFinal.State == domain.RunStateFailed || runFinal.State == domain.RunStateCancelled)

	if keepContainer || runFailed {
		reason := "--keep-container"
		if runFailed {
			reason = "run failed"
		}
		log.Printf("run %s: keeping container %s (%s)", runID, containerID, reason)
		if runFinal != nil {
			runFinal.ContainerKept = true
			_ = s.store.UpdateRun(ctx, runFinal)
		}
	} else {
		if err := s.container.Remove(ctx, containerID); err != nil {
			log.Printf("run %s: failed to remove container %s: %v", runID, containerID, err)
		} else {
			log.Printf("run %s: removed container %s", runID, containerID)
		}
		s.mu.Lock()
		delete(s.extractWorktrees, runID)
		delete(s.nestedWorktrees, runID)
		s.mu.Unlock()
	}

	// Cleanup mappings
	s.mu.Lock()
	delete(s.runIDs, runID)
	delete(s.containerRun, containerID)
	s.mu.Unlock()
}

// collectContainerArtifacts copies a finished run's step output and container
// log out of the container, before it is removed, and indexes them.
func (s *ClocheServer) collectContainerArtifacts(ctx context.Context, runID, containerID, workflowName, outputDst string) {
	// Extract step output files from container before it's removed
	if err := os.MkdirAll(outputDst, 0755); err == nil {
		if cpErr := s.container.CopyFrom(ctx, containerID, "/workspace/.cloche/output/.", outputDst); cpErr != nil {
			log.Printf("run %s: failed to extract output: %v", runID, cpErr)
		}
		// Before anything is written or indexed here: the container chose
		// what it handed back.
		if err := removeNonRegularFiles(outputDst); err != nil {
			log.Printf("run %s: not writing or indexing logs in unsafe output dir: %v", runID, err)
			return
		}
		if err := logstream.FinishPendingCallLogs(outputDst); err != nil {
			log.Printf("run %s: finishing the logs of a running step: %v", runID, err)
		}
		if err := keepRootStepLogs(outputDst); err != nil {
			log.Printf("run %s: separating the run's own step logs: %v", runID, err)
		}
	}

	// Capture full container stdout/stderr before the container is removed
	if logs, logErr := s.container.Logs(ctx, containerID); logErr == nil && logs != "" {
		containerLogPath := filepath.Join(outputDst, "container.log")
		if writeErr := os.WriteFile(containerLogPath, []byte(logs), 0644); writeErr != nil {
			log.Printf("run %s: failed to write container.log: %v", runID, writeErr)
		}
	}

	// Persist broadcaster history to disk before the broadcaster is finished.
	// This is critical for failed/killed runs where the container's full.log may
	// be empty because the in-flight step never completed and sessionLogStepOutput
	// was never called. Writing the history now means post-run log retrieval works
	// even when the step was killed mid-execution.
	if s.logBroadcast != nil {
		if history := s.logBroadcast.GetHistory(runID); len(history) > 0 {
			s.saveBroadcasterHistory(runID, history, outputDst, workflowName)
		}
	}

	// Index extracted log files in the log store
	if s.logStore != nil {
		s.indexLogFiles(ctx, runID, outputDst, workflowName)
	}
}

// keepRootStepLogs replaces the run's own step logs in a copied-out container
// output with the share the agent kept for them, which holds nothing written by
// same-named steps of called workflows (those are extracted per call), then
// drops the per-call trees. full.log stays: it is the whole run's log.
func keepRootStepLogs(outputDir string) error {
	calls := filepath.Join(outputDir, domain.CallLogsDir)
	root := filepath.Join(calls, domain.RootCallDir)
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() == "full.log" {
			continue
		}
		if err := os.Rename(filepath.Join(root, e.Name()), filepath.Join(outputDir, e.Name())); err != nil {
			return err
		}
	}
	return os.RemoveAll(calls)
}

// removeNonRegularFiles deletes everything under dir that is neither a
// directory nor a regular file. A symlink written by a container could point
// at any host file, which the daemon would then write through or publish.
func removeNonRegularFiles(dir string) error {
	return filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Type().IsRegular() {
			return err
		}
		return os.Remove(path)
	})
}

// extractRunResults extracts a run's container workspace into the result
// branches prepared for it when it started. It returns why any result was
// refused for changing paths outside the run's landable set; the caller fails
// the run with them, which also keeps the container holding that work.
func (s *ClocheServer) extractRunResults(ctx context.Context, runID, containerID, projectDir, workflowName, resultLabel string) []string {
	var refusals []string
	extractRun, _ := s.store.GetRun(ctx, runID)
	s.mu.Lock()
	wt, hasWorktree := s.extractWorktrees[runID]
	nested := s.nestedWorktrees[runID]
	s.mu.Unlock()
	noteRefusal := func(err error) {
		var outside *docker.OutsideLandableError
		if errors.As(err, &outside) {
			refusals = append(refusals, err.Error())
		}
	}
	for _, n := range nested {
		if _, err := s.extractResultsFn(ctx, docker.ExtractOptions{
			ContainerID:      containerID,
			RepoDir:          n.Repo.Path,
			ScopedDir:        scopedRepoDir(projectDir, runID, n.Repo.Name),
			Branch:           n.Worktree.Branch,
			BaseSHA:          n.BaseSHA,
			RunID:            runID,
			WorkflowName:     workflowName,
			Result:           resultLabel,
			ContainerSubPath: n.Repo.SubPath,
			LandablePaths:    n.LandablePaths,
		}); err != nil {
			log.Printf("run %s: failed to extract results for repo %q: %v", runID, n.Repo.Name, err)
			noteRefusal(err)
		} else {
			log.Printf("run %s: branch %s in %s updated", runID, n.Worktree.Branch, n.Repo.Path)
		}
	}
	var rootLandable []string
	var landableErr error
	if extractRun != nil {
		rootLandable, landableErr = s.rootLandablePaths(ctx, extractRun)
	}
	switch {
	case landableErr != nil:
		// Unchecked, the result could change paths outside the set.
		log.Printf("run %s: not publishing the result: %v", runID, landableErr)
		refusals = append(refusals, landableErr.Error())
	case extractRun == nil || extractRun.BaseSHA == "":
		log.Printf("run %s: skipping branch extraction (baseSHA empty or run not found)", runID)
	case !hasWorktree:
		log.Printf("run %s: skipping branch extraction (no pre-created worktree)", runID)
	default:
		log.Printf("run %s: extracting results to branch %s (baseSHA=%s)", runID, wt.Branch, extractRun.BaseSHA)
		if _, err := s.extractResultsFn(ctx, docker.ExtractOptions{
			ContainerID:   containerID,
			RepoDir:       extractRun.ProjectDir,
			ScopedDir:     scopedRepoDir(extractRun.ProjectDir, runID, ""),
			Branch:        wt.Branch,
			BaseSHA:       extractRun.BaseSHA,
			RunID:         runID,
			WorkflowName:  workflowName,
			Result:        resultLabel,
			LandablePaths: rootLandable,
		}); err != nil {
			log.Printf("run %s: failed to extract results to branch: %v", runID, err)
			noteRefusal(err)
		} else {
			log.Printf("run %s: branch %s updated", runID, wt.Branch)
		}
	}
	return refusals
}

func (s *ClocheServer) ListRuns(ctx context.Context, req *pb.ListRunsRequest) (*pb.ListRunsResponse, error) {
	filter := domain.RunListFilter{
		ProjectDir: req.ProjectDir,
		State:      domain.RunState(req.State),
		TaskID:     req.TaskId,
		Limit:      int(req.Limit),
	}

	// Unless --all is set, default to last hour
	if !req.All {
		filter.Since = time.Now().Add(-1 * time.Hour)
	}

	runs, err := s.store.ListRunsFiltered(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}

	// Cast store to PollStore once to look up pending info.
	hps, hasHPS := s.store.(ports.PollStore)

	resp := &pb.ListRunsResponse{}
	for _, run := range runs {
		sum := &pb.RunSummary{
			RunId:         run.ID,
			WorkflowName:  run.WorkflowName,
			State:         string(run.State),
			StartedAt:     run.StartedAt.String(),
			ErrorMessage:  run.ErrorMessage,
			ContainerId:   run.ContainerID,
			Title:         run.Title,
			IsHost:        run.IsHost,
			ProjectDir:    run.ProjectDir,
			TaskId:        run.TaskID,
			IsBuiltin:     run.IsBuiltin,
			UserInitiated: run.UserInitiated,
		}
		// Populate waiting step info for waiting runs.
		if run.State == domain.RunStateWaiting && hasHPS {
			if polls, err := hps.ListPolls(ctx, run.ID); err == nil && len(polls) > 0 {
				sum.WaitingStep = polls[0].StepName
				if !polls[0].LastPollAt.IsZero() {
					sum.LastPollAt = polls[0].LastPollAt.UTC().Format(time.RFC3339)
				}
				sum.PollCount = int32(polls[0].PollCount)
			}
		}
		resp.Runs = append(resp.Runs, sum)
	}
	return resp, nil
}

// taskRunState holds a task's status as upgraded by its associated runs'
// live state (waiting/parked), plus the details needed to display that state.
type taskRunState struct {
	Status      string
	WaitingStep string
	LastPollAt  string
	PollCount   int32
	ParkedTitle string
}

// deriveTaskRunState checks whether a task whose latest attempt is still
// "running" actually has an associated run that is "waiting" or "parked",
// and if so upgrades the reported status and looks up the corresponding
// details. Tasks not in the "running" state are returned unchanged.
func (s *ClocheServer) deriveTaskRunState(ctx context.Context, task *domain.Task) taskRunState {
	state := taskRunState{Status: string(task.Status)}
	if task.Status != domain.TaskStatusRunning {
		return state
	}

	hps, hasHPS := s.store.(ports.PollStore)

	waitingRuns, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{
		TaskID: task.ID,
		State:  domain.RunStateWaiting,
	})
	if err == nil && len(waitingRuns) > 0 {
		state.Status = string(domain.TaskStatusWaiting)
		// Pick the first waiting run and look up its poll record.
		if hasHPS {
			for _, wr := range waitingRuns {
				polls, err := hps.ListPolls(ctx, wr.ID)
				if err == nil && len(polls) > 0 {
					state.WaitingStep = polls[0].StepName
					if !polls[0].LastPollAt.IsZero() {
						state.LastPollAt = polls[0].LastPollAt.UTC().Format(time.RFC3339)
					}
					state.PollCount = int32(polls[0].PollCount)
					break
				}
			}
		}
	}
	parkedRuns, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{
		TaskID: task.ID,
		State:  domain.RunStateParked,
	})
	if err == nil && len(parkedRuns) > 0 {
		state.Status = string(domain.TaskStatusParked)
		pr := parkedRuns[0]
		state.ParkedTitle = pr.ParkedTitle
	}
	return state
}

func (s *ClocheServer) ListTasks(ctx context.Context, req *pb.ListTasksRequest) (*pb.ListTasksResponse, error) {
	req.ProjectDir = normalizeProjectDir(req.ProjectDir)

	// Ensure per-project log migration has run.
	if req.ProjectDir != "" {
		if migrator, ok := s.store.(ports.ProjectMigrator); ok {
			_ = migrator.MigrateProjectLogs(req.ProjectDir)
		}
	}

	if s.taskStore == nil {
		return nil, fmt.Errorf("task store not configured")
	}
	tasks, err := s.taskStore.ListTasks(ctx, req.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("listing tasks: %w", err)
	}

	// Built-in-ness is a property of the run's resolved workflow, not the
	// task record itself — a synthetic task created for an automatic
	// trigger is 1:1 with a single built-in workflow run, so any
	// one associated run tells us whether to mark the whole task. Looked up
	// for every task in one batched query rather than one query per task.
	var isBuiltinByTask map[string]bool
	if bl, ok := s.store.(ports.BuiltinLookup); ok {
		ids := make([]string, len(tasks))
		for i, task := range tasks {
			ids[i] = task.ID
		}
		isBuiltinByTask, _ = bl.IsBuiltinByTaskIDs(ctx, ids)
	}

	resp := &pb.ListTasksResponse{}
	for _, task := range tasks {
		sum := &pb.TaskSummary{
			TaskId:       task.ID,
			Title:        task.Title,
			Status:       string(task.Status),
			ProjectDir:   task.ProjectDir,
			CreatedAt:    task.CreatedAt.String(),
			AttemptCount: int32(len(task.Attempts)),
			IsBuiltin:    isBuiltinByTask[task.ID],
		}
		if la := task.LatestAttempt(); la != nil {
			sum.LatestAttemptId = la.ID
		}
		state := s.deriveTaskRunState(ctx, task)
		sum.Status = state.Status
		sum.WaitingStep = state.WaitingStep
		sum.LastPollAt = state.LastPollAt
		sum.PollCount = state.PollCount
		sum.ParkedTitle = state.ParkedTitle
		resp.Tasks = append(resp.Tasks, sum)
	}

	// Apply state filter after status upgrades above (waiting/parked are only
	// known once each task's runs have been inspected, so filtering earlier
	// against task.Status would miss them).
	if req.State != "" {
		filtered := resp.Tasks[:0]
		for _, t := range resp.Tasks {
			if t.Status == req.State {
				filtered = append(filtered, t)
			}
		}
		resp.Tasks = filtered
	}
	if req.Limit > 0 && int(req.Limit) < len(resp.Tasks) {
		resp.Tasks = resp.Tasks[:req.Limit]
	}
	return resp, nil
}

func (s *ClocheServer) GetTask(ctx context.Context, req *pb.GetTaskRequest) (*pb.GetTaskResponse, error) {
	if s.taskStore == nil {
		return nil, fmt.Errorf("task store not configured")
	}
	task, err := s.taskStore.GetTask(ctx, req.TaskId)
	if err != nil {
		return nil, fmt.Errorf("getting task: %w", err)
	}

	state := s.deriveTaskRunState(ctx, task)
	resp := &pb.GetTaskResponse{
		TaskId:     task.ID,
		Title:      task.Title,
		Status:     state.Status,
		ProjectDir: task.ProjectDir,
		BaseBranch: task.EffectiveBaseBranch(),
	}
	for _, a := range task.Attempts {
		resp.Attempts = append(resp.Attempts, &pb.AttemptSummary{
			AttemptId: a.ID,
			TaskId:    a.TaskID,
			Result:    string(a.Result),
			StartedAt: a.StartedAt.String(),
			EndedAt:   a.EndedAt.String(),
		})
	}
	return resp, nil
}

func (s *ClocheServer) GetAttempt(ctx context.Context, req *pb.GetAttemptRequest) (*pb.GetAttemptResponse, error) {
	attempt, err := s.store.GetAttempt(ctx, req.AttemptId)
	if err != nil {
		return nil, fmt.Errorf("getting attempt: %w", err)
	}

	// Find the run associated with this attempt.
	var runID string
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: attempt.TaskID})
	if err == nil {
		for _, r := range runs {
			if r.AttemptID == req.AttemptId {
				runID = r.ID
				break
			}
		}
	}

	return &pb.GetAttemptResponse{
		AttemptId: attempt.ID,
		TaskId:    attempt.TaskID,
		Result:    string(attempt.Result),
		StartedAt: attempt.StartedAt.String(),
		EndedAt:   attempt.EndedAt.String(),
		RunId:     runID,
	}, nil
}

// allSubcmds is the canonical list of cloche subcommands for shell completion.
var allSubcmds = []string{
	"activity", "complete", "console", "debug", "delete", "doctor", "extract",
	"get", "health", "help", "init", "list", "logs", "loop", "poll",
	"project", "resume", "run", "set", "shutdown", "status", "stop", "tasks",
	"validate", "version", "workflow",
}

// Complete returns shell completion candidates for the given partial command line.
func (s *ClocheServer) Complete(ctx context.Context, req *pb.CompleteRequest) (*pb.CompleteResponse, error) {
	words := req.Words
	idx := int(req.CurIdx)
	projectDir := normalizeProjectDir(req.ProjectDir)

	// Determine current token being completed (may be empty if just past a space).
	cur := ""
	if idx >= 0 && idx < len(words) {
		cur = words[idx]
	}

	// Position 1: completing the subcommand.
	if idx <= 1 {
		return &pb.CompleteResponse{Completions: filterPrefix(allSubcmds, cur)}, nil
	}

	// Position >= 2: completing argument for a subcommand.
	if len(words) < 2 {
		return &pb.CompleteResponse{}, nil
	}
	subcommand := words[1]

	// Previous token (for flag-value pairs).
	prev := ""
	if idx > 1 && idx-1 < len(words) {
		prev = words[idx-1]
	}

	var completions []string

	switch subcommand {
	case "run":
		switch prev {
		case "--prompt", "--title", "--issue":
			// Free-form values: no dynamic candidates.
		default:
			// The workflow name is a positional argument, not a flag value.
			completions = append(s.workflowNames(projectDir), "--prompt", "--title", "--issue", "--keep-container")
		}

	case "status":
		completions = append(completions, s.activeOrRecentTaskAndAttemptIDs(ctx, projectDir)...)
		completions = append(completions, "--all")

	case "logs":
		if prev == "--step" || prev == "-s" {
			// No dynamic step completions without knowing the run; skip.
		} else if prev == "--type" {
			completions = []string{"full", "script", "llm"}
		} else if prev == "--limit" || prev == "-l" {
			// numeric; skip
		} else {
			completions = append(completions, s.taskAndAttemptIDs(ctx, projectDir)...)
			completions = append(completions, "--step", "--type", "--follow", "--limit")
		}

	case "stop":
		completions = s.runningTaskIDs(ctx, projectDir)

	case "delete":
		completions = s.recentRunIDs(ctx, projectDir)

	case "resume":
		completions = s.recentRunIDs(ctx, projectDir)

	case "list":
		if prev == "--state" || prev == "-s" {
			completions = []string{"running", "pending", "waiting", "parked", "succeeded", "failed", "cancelled"}
		} else {
			completions = []string{"--all", "--runs", "--state", "--project", "--limit"}
		}

	case "loop":
		completions = []string{"once", "stop", "status", "--max"}

	case "workflow":
		completions = s.workflowNames(projectDir)

	case "poll":
		completions = s.activeOrRecentTaskAndAttemptIDs(ctx, projectDir)

	default:
		// No dynamic completions for other subcommands.
	}

	return &pb.CompleteResponse{Completions: fuzzyFilterPrefix(completions, cur)}, nil
}

// fuzzyFilterPrefix returns items from list that match prefix either by
// exact string prefix or by prefix-matching any colon-delimited component.
// This allows partial attempt IDs (e.g. "1fka") to match composite IDs
// like "task-id:1fka" without requiring the user to know the task ID.
// If prefix is empty, all items are returned.
func fuzzyFilterPrefix(list []string, prefix string) []string {
	if prefix == "" {
		return list
	}
	var out []string
	for _, s := range list {
		if MatchesFuzzy(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// MatchesFuzzy returns true if prefix matches the beginning of s, or matches
// the beginning of any colon-delimited component of s.
// Exported so it can be exercised directly in tests.
func MatchesFuzzy(s, prefix string) bool {
	if strings.HasPrefix(s, prefix) {
		return true
	}
	for _, part := range strings.Split(s, ":") {
		if strings.HasPrefix(part, prefix) {
			return true
		}
	}
	return false
}

// filterPrefix returns items from list that start with prefix.
// Kept for use in subcommand completion where component matching is not needed.
func filterPrefix(list []string, prefix string) []string {
	if prefix == "" {
		return list
	}
	var out []string
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// workflowNames returns workflow names from .cloche/*.cloche files in projectDir.
func (s *ClocheServer) workflowNames(projectDir string) []string {
	if projectDir == "" {
		return nil
	}
	wfs, err := host.FindAllWorkflows(projectDir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(wfs))
	for name := range wfs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// taskAndAttemptIDs returns recent task IDs and attempt IDs from the store.
func (s *ClocheServer) taskAndAttemptIDs(ctx context.Context, projectDir string) []string {
	var ids []string

	// Task IDs from task store.
	if s.taskStore != nil {
		tasks, err := s.taskStore.ListTasks(ctx, projectDir)
		if err == nil {
			for _, t := range tasks {
				ids = append(ids, t.ID)
				// Also include attempt IDs for colon-delimited drill-down.
				for _, a := range t.Attempts {
					ids = append(ids, t.ID+":"+a.ID)
				}
			}
		}
	}

	// Fallback: recent run IDs.
	if len(ids) == 0 {
		ids = s.recentRunIDs(ctx, projectDir)
	}

	return ids
}

// runningIDs returns IDs of currently running or pending runs.
func (s *ClocheServer) runningIDs(ctx context.Context, projectDir string) []string {
	filter := domain.RunListFilter{ProjectDir: projectDir, State: domain.RunStateRunning}
	runs, err := s.store.ListRunsFiltered(ctx, filter)
	if err != nil {
		return nil
	}
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	return ids
}

// runningTaskIDs returns task IDs of tasks that have running or pending runs.
func (s *ClocheServer) runningTaskIDs(ctx context.Context, projectDir string) []string {
	filter := domain.RunListFilter{ProjectDir: projectDir, State: domain.RunStateRunning}
	runs, err := s.store.ListRunsFiltered(ctx, filter)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var ids []string
	for _, r := range runs {
		if r.TaskID != "" && !seen[r.TaskID] {
			seen[r.TaskID] = true
			ids = append(ids, r.TaskID)
		}
	}
	return ids
}

// recentRunIDs returns IDs of recent runs (last 20).
func (s *ClocheServer) recentRunIDs(ctx context.Context, projectDir string) []string {
	filter := domain.RunListFilter{ProjectDir: projectDir, Limit: 20}
	runs, err := s.store.ListRunsFiltered(ctx, filter)
	if err != nil {
		// Try unfiltered if project-filtered fails.
		runs, err = s.store.ListRunsFiltered(ctx, domain.RunListFilter{Limit: 20})
		if err != nil {
			return nil
		}
	}
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	return ids
}

// activeOrRecentRunIDs returns IDs of currently active (running/pending) runs
// and runs that completed within the last 10 minutes.
func (s *ClocheServer) activeOrRecentRunIDs(ctx context.Context, projectDir string) []string {
	since := time.Now().Add(-10 * time.Minute)
	filter := domain.RunListFilter{ProjectDir: projectDir, Since: since, Limit: 20}
	runs, err := s.store.ListRunsFiltered(ctx, filter)
	if err != nil {
		runs, err = s.store.ListRunsFiltered(ctx, domain.RunListFilter{Since: since, Limit: 20})
		if err != nil {
			return nil
		}
	}
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	return ids
}

// activeOrRecentTaskAndAttemptIDs returns task and attempt IDs for tasks that
// are currently active (running/pending) or were recently completed within the
// last 10 minutes. This provides context-appropriate suggestions for commands
// like "status" and "poll" that operate on in-flight or just-finished work.
func (s *ClocheServer) activeOrRecentTaskAndAttemptIDs(ctx context.Context, projectDir string) []string {
	cutoff := time.Now().Add(-10 * time.Minute)
	var ids []string

	if s.taskStore != nil {
		tasks, err := s.taskStore.ListTasks(ctx, projectDir)
		if err == nil {
			for _, t := range tasks {
				hasActiveOrRecent := false
				for _, a := range t.Attempts {
					if a.Result == domain.AttemptResultRunning || (!a.EndedAt.IsZero() && a.EndedAt.After(cutoff)) {
						hasActiveOrRecent = true
						break
					}
				}
				if hasActiveOrRecent {
					ids = append(ids, t.ID)
					for _, a := range t.Attempts {
						if a.Result == domain.AttemptResultRunning || (!a.EndedAt.IsZero() && a.EndedAt.After(cutoff)) {
							ids = append(ids, t.ID+":"+a.ID)
						}
					}
				}
			}
		}
	}

	// Fallback: active or recently completed run IDs.
	if len(ids) == 0 {
		ids = s.activeOrRecentRunIDs(ctx, projectDir)
	}

	return ids
}

// resolveRunIDFromID resolves a colon-delimited ID to a (runID, stepName) pair.
// The id may be:
//   - a run_id                       → returns (runID, "", nil)
//   - a task_id                      → returns (latestRunID, "", nil)
//   - an attempt_id                  → returns (runID, "", nil) for the run with that attempt
//   - attempt_id:workflow_name       → returns (runID, "", nil) for that workflow run
//   - attempt_id:workflow_name:step  → returns (runID, stepName, nil)
//   - task_id:attempt_id             → returns (runID, "", nil) for that specific attempt
//   - task_id:attempt_id:step_name   → returns (runID, stepName, nil)
func (s *ClocheServer) resolveRunIDFromID(ctx context.Context, id string) (runID, stepName string, err error) {
	parts := strings.SplitN(id, ":", 3)

	switch len(parts) {
	case 1:
		// Try as run_id first
		if _, e := s.store.GetRun(ctx, id); e == nil {
			return id, "", nil
		}
		// Try as task_id (most recent run)
		runs, e := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: id, Limit: 1})
		if e == nil && len(runs) > 0 {
			return runs[0].ID, "", nil
		}
		// Try as attempt_id
		run, e := s.findRunByAttemptID(ctx, id)
		if e == nil {
			return run.ID, "", nil
		}
		return "", "", fmt.Errorf("no run found for id %q", id)

	case 2:
		// Try attempt_id:workflow_name first
		run, e := s.findRunByAttemptAndWorkflow(ctx, parts[0], parts[1])
		if e == nil {
			return run.ID, "", nil
		}
		// Fall back to task_id:attempt_id
		run, e = s.findRunByTaskAndAttempt(ctx, parts[0], parts[1])
		if e != nil {
			return "", "", fmt.Errorf("no run found for %q: not a valid attempt:workflow or task:attempt pair", id)
		}
		return run.ID, "", nil

	case 3:
		// Try attempt_id:workflow_name:step_name first
		run, e := s.findRunByAttemptAndWorkflow(ctx, parts[0], parts[1])
		if e == nil {
			return run.ID, parts[2], nil
		}
		// Fall back to task_id:attempt_id (with parts[2] as workflow name or step name)
		run, e = s.findRunByTaskAndAttempt(ctx, parts[0], parts[1])
		if e != nil {
			return "", "", fmt.Errorf("no run found for task %q attempt %q: %w", parts[0], parts[1], e)
		}
		// If parts[2] matches the run's workflow name, treat as workflow ID (no step).
		// This handles the canonical task:attempt:workflow format (e.g. TASK-123:a41k:develop).
		if parts[2] == run.WorkflowName {
			return run.ID, "", nil
		}
		// Otherwise treat parts[2] as a step name, possibly after the
		// workflow name (task:attempt:workflow:step). A call path
		// ("develop:implement") stays whole.
		return run.ID, strings.TrimPrefix(parts[2], run.WorkflowName+domain.CallPathSep), nil
	}

	return "", "", fmt.Errorf("invalid id %q", id)
}

// findRunByAttemptID searches for a run whose AttemptID matches the given ID.
func (s *ClocheServer) findRunByAttemptID(ctx context.Context, attemptID string) (*domain.Run, error) {
	// Look up the task_id first to narrow the search.
	attempt, err := s.store.GetAttempt(ctx, attemptID)
	if err == nil {
		runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: attempt.TaskID})
		if err == nil {
			for _, r := range runs {
				if r.AttemptID == attemptID {
					return r, nil
				}
			}
		}
	}
	// Fallback: scan all recent runs
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{})
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if r.AttemptID == attemptID {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no run found with attempt ID %q", attemptID)
}

// findRunByAttemptAndWorkflow returns the run whose AttemptID and WorkflowName match.
func (s *ClocheServer) findRunByAttemptAndWorkflow(ctx context.Context, attemptID, workflowName string) (*domain.Run, error) {
	// Narrow by task if the attempt record is found.
	attempt, err := s.store.GetAttempt(ctx, attemptID)
	if err == nil {
		runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: attempt.TaskID})
		if err == nil {
			for _, r := range runs {
				if r.AttemptID == attemptID && r.WorkflowName == workflowName {
					return r, nil
				}
			}
		}
	}
	// Fallback: scan all recent runs.
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{})
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if r.AttemptID == attemptID && r.WorkflowName == workflowName {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no run found with attempt ID %q and workflow %q", attemptID, workflowName)
}

// findRunByTaskAndAttempt returns the run for the given task and attempt.
func (s *ClocheServer) findRunByTaskAndAttempt(ctx context.Context, taskID, attemptID string) (*domain.Run, error) {
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: taskID})
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if r.AttemptID == attemptID {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no run found for task %q with attempt %q", taskID, attemptID)
}

func (s *ClocheServer) GetStatus(ctx context.Context, req *pb.GetStatusRequest) (*pb.GetStatusResponse, error) {
	// Resolve the run to inspect. The Id field (task/attempt/step ID) takes
	// priority over the legacy run_id field for backward compatibility.
	runID := req.RunId
	if req.Id != "" {
		resolved, _, err := s.resolveRunIDFromID(ctx, req.Id)
		if err != nil {
			return nil, fmt.Errorf("resolving id %q: %w", req.Id, err)
		}
		runID = resolved
	}

	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("getting run: %w", err)
	}

	resp := &pb.GetStatusResponse{
		RunId:        run.ID,
		WorkflowName: run.WorkflowName,
		State:        string(run.State),
		CurrentStep:  strings.Join(run.ActiveSteps, ","),
		ErrorMessage: run.ErrorMessage,
		ContainerId:  run.ContainerID,
		Title:        run.Title,
		IsHost:       run.IsHost,
	}

	if run.State == domain.RunStateFailed && run.TaskID != "" {
		resp.FailedStep, resp.FailedRunId = s.failedStepForTask(ctx, run)
	}

	// Check container liveness
	if run.ContainerID != "" && s.container != nil {
		if cs, err := s.container.Inspect(ctx, run.ContainerID); err == nil {
			resp.ContainerAlive = cs.Running
			if !cs.Running && !cs.FinishedAt.IsZero() {
				resp.ContainerDeadSince = cs.FinishedAt.Format(time.RFC3339Nano)
			}
		}
	}

	// Populate waiting step details when the run is at a poll step.
	if run.State == domain.RunStateWaiting {
		if hps, ok := s.store.(ports.PollStore); ok {
			if polls, err := hps.ListPolls(ctx, run.ID); err == nil && len(polls) > 0 {
				resp.WaitingStep = polls[0].StepName
				if !polls[0].LastPollAt.IsZero() {
					resp.LastPollAt = polls[0].LastPollAt.UTC().Format(time.RFC3339)
				}
				resp.PollCount = int32(polls[0].PollCount)
			}
		}
	}

	// Load step executions from captures store if available
	if s.captures != nil {
		captures, err := s.captures.GetCaptures(ctx, run.ID)
		if err == nil {
			// A step still running has only its start-only capture (no
			// Usage); fill it in from the streaming tracker so token totals
			// (e.g. cmd/cloche status) reflect work in progress rather than
			// reading zero until the step completes.
			var streaming map[string]*domain.TokenUsage
			if tracker, ok := s.captures.(ports.StreamingUsageTracker); ok {
				streaming, _ = tracker.GetStreamingUsage(ctx, run.ID)
			}
			for _, exec := range captures {
				se := &pb.StepExecutionStatus{
					StepName:    exec.StepName,
					Result:      exec.Result,
					StartedAt:   exec.StartedAt.String(),
					CompletedAt: exec.CompletedAt.String(),
					Skipped:     exec.Skipped,
				}
				if exec.Usage != nil {
					se.InputTokens = exec.Usage.InputTokens
					se.OutputTokens = exec.Usage.OutputTokens
					se.AgentName = exec.Usage.AgentName
				} else if exec.CompletedAt.IsZero() {
					if u, ok := streaming[exec.StepName]; ok {
						se.InputTokens = u.InputTokens
						se.OutputTokens = u.OutputTokens
						se.AgentName = u.AgentName
					}
				}
				resp.StepExecutions = append(resp.StepExecutions, se)
			}
		}
	} else {
		for _, exec := range run.StepExecutions {
			se := &pb.StepExecutionStatus{
				StepName:    exec.StepName,
				Result:      exec.Result,
				StartedAt:   exec.StartedAt.String(),
				CompletedAt: exec.CompletedAt.String(),
				Skipped:     exec.Skipped,
			}
			if exec.Usage != nil {
				se.InputTokens = exec.Usage.InputTokens
				se.OutputTokens = exec.Usage.OutputTokens
				se.AgentName = exec.Usage.AgentName
			}
			resp.StepExecutions = append(resp.StepExecutions, se)
		}
	}

	return resp, nil
}

func (s *ClocheServer) StreamLogs(req *pb.StreamLogsRequest, stream rpcgrpc.ServerStreamingServer[pb.LogEntry]) error {
	ctx := stream.Context()

	follow := followFromContext(ctx)
	limit := limitFromContext(ctx)

	// Resolve run from the Id field if set (colon-delimited: task_id[:attempt_id[:step_name]]).
	// Takes priority over the legacy run_id + step_name fields.
	if req.Id != "" {
		runID, stepName, err := s.resolveRunIDFromID(ctx, req.Id)
		if err != nil {
			return fmt.Errorf("resolving id %q: %w", req.Id, err)
		}
		// Build a synthetic request with the resolved run_id and step_name.
		resolved := &pb.StreamLogsRequest{
			RunId:    runID,
			StepName: stepName,
			LogType:  req.LogType,
			Follow:   req.Follow,
			Limit:    req.Limit,
		}
		return s.StreamLogs(resolved, stream)
	}

	// Verify run exists
	run, err := s.store.GetRun(ctx, req.RunId)
	if err != nil {
		return fmt.Errorf("run %q not found: %w", req.RunId, err)
	}

	// If step_name or log_type filter is set, serve content directly from the log index
	if req.StepName != "" || req.LogType != "" {
		return s.streamFilteredLogs(ctx, req, run, stream, limit)
	}

	isActive := run.State == domain.RunStateRunning || run.State == domain.RunStatePending

	// Active runs: serve broadcast history (which includes both host status
	// lines and container agent output). With -f, also tail live output.
	if isActive && s.logBroadcast != nil && s.logBroadcast.IsActive(req.RunId) {
		if follow {
			return s.streamFollowLogs(req.RunId, run, stream, limit)
		}
		return s.streamBroadcastSnapshot(req.RunId, run, stream, limit)
	}

	// Check for full.log first — if it exists, serve it as the unified log
	// Try v2 path first, fall back to legacy path.
	fullLogPath := filepath.Join(runLogDir(run, run.ProjectDir, req.RunId), "full.log")
	if _, statErr := os.Stat(fullLogPath); os.IsNotExist(statErr) {
		fullLogPath = filepath.Join(run.ProjectDir, ".cloche", req.RunId, "output", "full.log")
	}
	if data, readErr := os.ReadFile(fullLogPath); readErr == nil && len(data) > 0 {
		msg := applyLimit(string(data), limit)
		if err := sendContentChunked(stream, "full_log", "", "", "", msg); err != nil {
			return err
		}
		return s.sendRunCompleted(ctx, req.RunId, stream)
	}

	if s.captures == nil {
		return fmt.Errorf("captures store not configured")
	}

	// Fall back to capture-based streaming
	captures, err := s.captures.GetCaptures(ctx, req.RunId)
	if err != nil {
		return fmt.Errorf("getting captures: %w", err)
	}

	for _, exec := range captures {
		// Captures are stored as separate rows: one for step_started (no Result)
		// and one for step_completed (has Result).
		if exec.Result == "" {
			entry := &pb.LogEntry{
				Type:      "step_started",
				StepName:  exec.StepName,
				Timestamp: exec.StartedAt.String(),
			}
			if err := stream.Send(entry); err != nil {
				return err
			}
		} else {
			// Read step output from per-step output file.
			// Try v2 path (workflow-prefixed) first, then legacy path.
			var output string
			v2Dir := runLogDir(run, run.ProjectDir, req.RunId)
			if v2Path, ok := runStepLogPath(v2Dir, run.WorkflowName, "", exec.StepName); ok {
				if data, err := os.ReadFile(v2Path); err == nil && len(data) > 0 {
					output = string(data)
				}
			}
			if output == "" {
				outputPath := filepath.Join(run.ProjectDir, ".cloche", req.RunId, "output", exec.StepName+".log")
				if data, err := os.ReadFile(outputPath); err == nil && len(data) > 0 {
					output = string(data)
				}
			}
			if err := sendContentChunked(stream, "step_completed", exec.StepName, exec.Result, exec.CompletedAt.String(), applyLimit(output, limit)); err != nil {
				return err
			}
		}
	}

	// Send run completion entry (re-read state in case it settled during static serving)
	return s.sendRunCompleted(ctx, req.RunId, stream)
}

// followFromContext checks for the follow flag in gRPC metadata.
func followFromContext(ctx context.Context) bool {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return false
	}
	vals := md.Get("x-cloche-follow")
	return len(vals) > 0 && vals[0] == "true"
}

// limitFromContext reads the line limit from gRPC metadata.
// Returns 0 when no limit is set.
func limitFromContext(ctx context.Context) int {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return 0
	}
	vals := md.Get("x-cloche-limit")
	if len(vals) == 0 {
		return 0
	}
	n, err := strconv.Atoi(vals[0])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// maxLogChunkSize is the maximum size of a single LogEntry message sent over
// gRPC. The gRPC default max message size is 4MB; we use 512KB to stay well
// under that limit and allow for protobuf encoding overhead.
const maxLogChunkSize = 512 * 1024

// splitIntoChunks splits content into chunks at line boundaries, each at most
// maxSize bytes. Returns a single-element slice for small content.
func splitIntoChunks(content string, maxSize int) []string {
	if len(content) <= maxSize {
		return []string{content}
	}
	lines := strings.Split(content, "\n")
	// Remove trailing empty string from a terminal newline.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var chunks []string
	var cur strings.Builder
	for _, line := range lines {
		lineStr := line + "\n"
		if cur.Len() > 0 && cur.Len()+len(lineStr) > maxSize {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
		cur.WriteString(lineStr)
	}
	if cur.Len() > 0 {
		chunks = append(chunks, cur.String())
	}
	if len(chunks) == 0 {
		return []string{content}
	}
	return chunks
}

// sendContentChunked sends content as one or more LogEntry messages to avoid
// exceeding the gRPC per-message size limit. The first message uses the
// provided entry type with all metadata fields; any additional chunks are sent
// as "log_chunk" entries so the client can append them without re-printing headers.
func sendContentChunked(stream rpcgrpc.ServerStreamingServer[pb.LogEntry], entryType, stepName, result, timestamp, content string) error {
	chunks := splitIntoChunks(content, maxLogChunkSize)
	for i, chunk := range chunks {
		var entry *pb.LogEntry
		if i == 0 {
			entry = &pb.LogEntry{
				Type:      entryType,
				StepName:  stepName,
				Result:    result,
				Timestamp: timestamp,
				Message:   chunk,
			}
		} else {
			entry = &pb.LogEntry{
				Type:     "log_chunk",
				StepName: stepName,
				Message:  chunk,
			}
		}
		if err := stream.Send(entry); err != nil {
			return err
		}
	}
	return nil
}

// applyLimit returns the last n lines of content. If n <= 0, returns content unchanged.
func applyLimit(content string, n int) string {
	if n <= 0 {
		return content
	}
	lines := strings.Split(content, "\n")
	// Remove trailing empty line from final newline
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= n {
		return content
	}
	return strings.Join(lines[len(lines)-n:], "\n") + "\n"
}

// sendRunCompleted re-reads the run from the store and sends a run_completed entry
// if the run has reached a terminal state. This handles the case where the run
// state was updated between the initial read and now (e.g. during post-run cleanup).
func (s *ClocheServer) sendRunCompleted(ctx context.Context, runID string, stream rpcgrpc.ServerStreamingServer[pb.LogEntry]) error {
	r, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return nil
	}
	if r.State == domain.RunStateRunning || r.State == domain.RunStatePending {
		return nil
	}
	return stream.Send(&pb.LogEntry{
		Type:      "run_completed",
		Result:    string(r.State),
		Timestamp: r.CompletedAt.String(),
		Message:   r.ErrorMessage,
	})
}

// streamFollowLogs sends existing log content then tails live output from the
// broadcaster. It combines snapshot + live streaming (like tail -f).
// streamBroadcastSnapshot sends the broadcast history for an active run and
// returns immediately. This is the non-follow path: same content as the
// beginning of streamFollowLogs, but without the tail loop.
func (s *ClocheServer) streamBroadcastSnapshot(runID string, run *domain.Run, stream rpcgrpc.ServerStreamingServer[pb.LogEntry], limit int) error {
	return s.sendBroadcastHistory(runID, run, stream, limit)
}

// sendBroadcastHistory sends all accumulated broadcast lines for a run.
// Falls back to full.log when the broadcaster has no history (e.g. daemon
// restarted mid-run).
func (s *ClocheServer) sendBroadcastHistory(runID string, run *domain.Run, stream rpcgrpc.ServerStreamingServer[pb.LogEntry], limit int) error {
	sub, history := s.logBroadcast.SubscribeWithHistory(runID)
	s.logBroadcast.Unsubscribe(runID, sub)

	if len(history) > 0 {
		start := 0
		if limit > 0 && len(history) > limit {
			start = len(history) - limit
		}
		for _, line := range history[start:] {
			if err := stream.Send(&pb.LogEntry{
				Type:      "log",
				StepName:  line.StepName,
				Message:   line.Content,
				Timestamp: line.Timestamp,
			}); err != nil {
				return err
			}
		}
		return nil
	}

	// Fallback: broadcaster has no history (e.g. daemon restarted
	// mid-run). Send existing full.log content if available.
	fullLogPath := filepath.Join(runLogDir(run, run.ProjectDir, runID), "full.log")
	if _, err := os.Stat(fullLogPath); os.IsNotExist(err) {
		fullLogPath = filepath.Join(run.ProjectDir, ".cloche", runID, "output", "full.log")
	}
	if data, err := os.ReadFile(fullLogPath); err == nil && len(data) > 0 {
		msg := applyLimit(string(data), limit)
		return sendContentChunked(stream, "full_log", "", "", "", msg)
	}
	return nil
}

func (s *ClocheServer) streamFollowLogs(runID string, run *domain.Run, stream rpcgrpc.ServerStreamingServer[pb.LogEntry], limit int) error {
	// Subscribe first so we don't miss lines written between read and subscribe.
	// SubscribeWithHistory returns all previously published lines, giving
	// callers a gap-free view from the start of the run.
	sub, history := s.logBroadcast.SubscribeWithHistory(runID)
	defer s.logBroadcast.Unsubscribe(runID, sub)

	if len(history) > 0 {
		// Send historical lines so the caller sees output from before this
		// connection, including step_name for per-step routing.
		start := 0
		if limit > 0 && len(history) > limit {
			start = len(history) - limit
		}
		for _, line := range history[start:] {
			if err := stream.Send(&pb.LogEntry{
				Type:      "log",
				StepName:  line.StepName,
				Message:   line.Content,
				Timestamp: line.Timestamp,
			}); err != nil {
				return err
			}
		}
	} else {
		// Fallback: broadcaster has no history (e.g. daemon restarted
		// mid-run). Send existing full.log content if available.
		fullLogPath := filepath.Join(runLogDir(run, run.ProjectDir, runID), "full.log")
		if _, err := os.Stat(fullLogPath); os.IsNotExist(err) {
			fullLogPath = filepath.Join(run.ProjectDir, ".cloche", runID, "output", "full.log")
		}
		if data, err := os.ReadFile(fullLogPath); err == nil && len(data) > 0 {
			msg := applyLimit(string(data), limit)
			if err := sendContentChunked(stream, "full_log", "", "", "", msg); err != nil {
				return err
			}
		}
	}

	// Now tail live output from the broadcaster.
	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case line, ok := <-sub.C:
			if !ok {
				// Run completed — send terminal entry.
				r, err := s.store.GetRun(context.Background(), runID)
				if err == nil {
					if r.State != domain.RunStateRunning && r.State != domain.RunStatePending {
						_ = stream.Send(&pb.LogEntry{
							Type:      "run_completed",
							Result:    string(r.State),
							Timestamp: r.CompletedAt.String(),
							Message:   r.ErrorMessage,
						})
					} else {
						// Safety net: broadcast finished but state not yet settled.
						// Send whatever static content exists so the user isn't left
						// with an empty stream.
						flp919 := filepath.Join(runLogDir(r, r.ProjectDir, runID), "full.log")
						if _, err919 := os.Stat(flp919); os.IsNotExist(err919) {
							flp919 = filepath.Join(r.ProjectDir, ".cloche", runID, "output", "full.log")
						}
						fullLogPath := flp919
						if data, readErr := os.ReadFile(fullLogPath); readErr == nil && len(data) > 0 {
							_ = sendContentChunked(stream, "full_log", "", "", "", applyLimit(string(data), limit))
						}
					}
				}
				return nil
			}
			if err := stream.Send(&pb.LogEntry{
				Type:      "log",
				StepName:  line.StepName,
				Message:   line.Content,
				Timestamp: line.Timestamp,
			}); err != nil {
				return err
			}
		}
	}
}

// streamFilteredLogs serves log content filtered by step name and/or log type.
// It uses the log index when available, falling back to file path conventions.
//
// A step of a called workflow is named by its call path, e.g.
// "develop:implement" or "develop:consult:wait-for-answer", and its log lives
// one directory per calling step down. A bare name that is no step of the run
// itself matches that step in every call.
func (s *ClocheServer) streamFilteredLogs(ctx context.Context, req *pb.StreamLogsRequest, run *domain.Run, stream rpcgrpc.ServerStreamingServer[pb.LogEntry], limit int) error {
	// Legacy output directory (v1 path); new v2 runs use runLogDir.
	outputDir := filepath.Join(run.ProjectDir, ".cloche", req.RunId, "output")

	// Fall back to file path conventions (try v2 path first, then legacy)
	v2LogDir := runLogDir(run, run.ProjectDir, req.RunId)

	// Try log index first. A call path names one log file, so it is read
	// directly below rather than gathering every indexed kind.
	if s.logStore != nil && !strings.Contains(req.StepName, domain.CallPathSep) {
		var logFiles []*ports.LogFileEntry
		var err error

		if req.StepName != "" && req.LogType != "" {
			// Filter by both step and type
			logFiles, err = s.logStore.GetLogFilesByStep(ctx, req.RunId, req.StepName)
			if err == nil {
				filtered := logFiles[:0]
				for _, lf := range logFiles {
					if lf.FileType == req.LogType {
						filtered = append(filtered, lf)
					}
				}
				logFiles = filtered
			}
		} else if req.StepName != "" {
			logFiles, err = s.logStore.GetLogFilesByStep(ctx, req.RunId, req.StepName)
		} else {
			logFiles, err = s.logStore.GetLogFileByType(ctx, req.RunId, req.LogType)
		}

		if err == nil && len(logFiles) > 0 {
			for _, lf := range logFiles {
				data, readErr := os.ReadFile(lf.FilePath)
				if readErr != nil {
					continue
				}
				if err := sendContentChunked(stream, lf.FileType+"_log", lf.StepName, "", "", applyLimit(string(data), limit)); err != nil {
					return err
				}
			}
			return nil
		}
	}

	if req.StepName != "" {
		prefix := ""
		if req.LogType == "llm" {
			prefix = "llm-"
		}
		var candidates []string
		// Try the v2 path, then the legacy one.
		if path, ok := runStepLogPath(v2LogDir, run.WorkflowName, prefix, req.StepName); ok {
			candidates = append(candidates, path)
		}
		if dir, name, ok := domain.StepLogDir(outputDir, req.StepName); ok {
			candidates = append(candidates, filepath.Join(dir, prefix+name+".log"))
		}

		for _, logPath := range candidates {
			data, err := os.ReadFile(logPath)
			if err != nil || len(data) == 0 {
				continue
			}
			return sendContentChunked(stream, "step_log", req.StepName, "", "", applyLimit(string(data), limit))
		}
		if sent, err := s.streamCalledStepLogs(ctx, req, run, stream, limit); sent || err != nil {
			return err
		}
		return fmt.Errorf("log file not found for step %q", req.StepName)
	}

	// Type-only filter (no step name): look for the file directly by type.
	if req.LogType != "" {
		candidates := []string{
			filepath.Join(v2LogDir, req.LogType+".log"),
			filepath.Join(outputDir, req.LogType+".log"),
		}
		for _, logPath := range candidates {
			data, err := os.ReadFile(logPath)
			if err != nil || len(data) == 0 {
				continue
			}
			return sendContentChunked(stream, req.LogType+"_log", "", "", "", applyLimit(string(data), limit))
		}
	}

	return fmt.Errorf("no log files found matching filter")
}

// runStepLogPath returns where a run's log directory keeps the log of the step
// identified by stepID: workflow-prefixed for the run's own steps, one
// directory per calling step down otherwise. prefix is "llm-" for the agent
// log, else "". ok is false when stepID does not name a file inside logDir.
func runStepLogPath(logDir, workflow, prefix, stepID string) (path string, ok bool) {
	dir, name, ok := domain.StepLogDir(logDir, stepID)
	if !ok {
		return "", false
	}
	name = prefix + name
	if !strings.Contains(stepID, domain.CallPathSep) {
		name = workflow + "-" + name
	}
	return filepath.Join(dir, name+".log"), true
}

// streamCalledStepLogs serves, for a bare step name, the log of that step in
// each called workflow that ran it, each labelled with its call path.
func (s *ClocheServer) streamCalledStepLogs(ctx context.Context, req *pb.StreamLogsRequest, run *domain.Run, stream rpcgrpc.ServerStreamingServer[pb.LogEntry], limit int) (bool, error) {
	calls, err := s.calledSteps(ctx, run.ID, req.StepName)
	if err != nil {
		return false, err
	}
	sent := false
	for _, id := range calls {
		prefix := ""
		if req.LogType == "llm" {
			prefix = "llm-"
		}
		path, ok := runStepLogPath(runLogDir(run, run.ProjectDir, run.ID), run.WorkflowName, prefix, id)
		if !ok {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			continue
		}
		if err := sendContentChunked(stream, "step_log", id, "", "", applyLimit(string(data), limit)); err != nil {
			return sent, err
		}
		sent = true
	}
	return sent, nil
}

// calledSteps returns the call paths under which runID ran a step named by the
// bare stepName inside a called workflow, in the order they first ran.
func (s *ClocheServer) calledSteps(ctx context.Context, runID, stepName string) ([]string, error) {
	if s.captures == nil || strings.Contains(stepName, domain.CallPathSep) {
		return nil, nil
	}
	captures, err := s.captures.GetCaptures(ctx, runID)
	if err != nil {
		return nil, err
	}
	var calls []string
	for _, c := range captures {
		if c.StepName != stepName && domain.LeafStepName(c.StepName) == stepName && !slices.Contains(calls, c.StepName) {
			calls = append(calls, c.StepName)
		}
	}
	return calls, nil
}

// streamLiveLogs subscribes to the broadcaster and streams log lines in real
// time for an active run. The stream closes when the run completes or the
// client disconnects.
func (s *ClocheServer) streamLiveLogs(runID string, stream rpcgrpc.ServerStreamingServer[pb.LogEntry]) error {
	sub := s.logBroadcast.Subscribe(runID)
	defer s.logBroadcast.Unsubscribe(runID, sub)

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case line, ok := <-sub.C:
			if !ok {
				// Run completed — send terminal entry.
				run, err := s.store.GetRun(context.Background(), runID)
				if err == nil && run.State != domain.RunStateRunning && run.State != domain.RunStatePending {
					_ = stream.Send(&pb.LogEntry{
						Type:      "run_completed",
						Result:    string(run.State),
						Timestamp: run.CompletedAt.String(),
						Message:   run.ErrorMessage,
					})
				}
				return nil
			}
			if err := stream.Send(&pb.LogEntry{
				Type:      "log",
				StepName:  line.StepName,
				Message:   line.Content,
				Timestamp: line.Timestamp,
			}); err != nil {
				return err
			}
		}
	}
}

func (s *ClocheServer) StopRun(ctx context.Context, req *pb.StopRunRequest) (*pb.StopRunResponse, error) {
	taskID := req.TaskId
	if taskID == "" {
		return nil, fmt.Errorf("task_id is required")
	}

	// Find all active runs for this task.
	activeRuns, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: taskID})
	if err != nil {
		return nil, fmt.Errorf("listing runs for task %q: %w", taskID, err)
	}

	var stopped int
	var errs []error
	type taskKey struct{ projectDir, taskID string }
	var stoppedTasks []taskKey
	for _, run := range activeRuns {
		// Skip terminal states only. RunStateWaiting (poll/poll steps awaiting
		// external input) is non-terminal and must be stoppable — otherwise a
		// workflow parked at a poll step appears as "no active runs" to
		// `cloche stop`, even though it's still consuming resources.
		switch run.State {
		case domain.RunStateSucceeded, domain.RunStateFailed, domain.RunStateCancelled:
			continue
		}

		if err := s.stopOneRun(ctx, taskID, run); err != nil {
			errs = append(errs, err)
			continue
		}
		stopped++
		k := taskKey{run.ProjectDir, taskID}
		if !slices.Contains(stoppedTasks, k) {
			stoppedTasks = append(stoppedTasks, k)
		}
	}

	// An abort also closes the task in the tracker, once its runs are marked
	// cancelled. A task already closed there is left alone.
	for _, k := range stoppedTasks {
		if err := s.closeAbortedTask(ctx, k.projectDir, k.taskID); err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if stopped == 0 {
		return nil, fmt.Errorf("task %q has no active runs", taskID)
	}

	return &pb.StopRunResponse{}, nil
}

// closeAbortedTask closes taskID in the tracker after an abort. A project with
// no close contract, or a task the tracker already reports closed, is not an
// error. Any other close failure is returned; the runs stay cancelled.
func (s *ClocheServer) closeAbortedTask(ctx context.Context, projectDir, taskID string) error {
	if status, err := s.TaskStatus(ctx, projectDir, taskID); err == nil && status == host.TrackerClosed {
		return nil
	}
	closer := s.taskCloser
	if closer == nil {
		closer = s.CloseTask
	}
	err := closer(ctx, projectDir, taskID)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, host.ErrNoCloseContract):
		log.Printf("server: stop task %s: project %s has no close contract; task left as is in the tracker", taskID, projectDir)
		return nil
	default:
		return fmt.Errorf("runs of task %s cancelled but closing it in the tracker failed: %w", taskID, err)
	}
}

// CancelTaskRuns cancels the non-terminal runs of a task whose tracker task is
// already closed (host.TaskRunCanceller). Unlike StopRun it does not touch the
// tracker.
func (s *ClocheServer) CancelTaskRuns(ctx context.Context, projectDir, taskID string) error {
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: taskID, ProjectDir: projectDir})
	if err != nil {
		return fmt.Errorf("listing runs for task %q: %w", taskID, err)
	}
	var errs []error
	for _, run := range runs {
		switch run.State {
		case domain.RunStateSucceeded, domain.RunStateFailed, domain.RunStateCancelled:
			continue
		}
		if err := s.stopOneRun(ctx, taskID, run); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// stopOneRun cancels a single active run. The run and its attempt are marked
// cancelled before anything is stopped, because stopping the container fails
// the workflow step and the failure path (e.g. unclaim) reads the attempt's
// result. If the attempt cannot be marked, the run is rolled back to its
// previous state and nothing is stopped, so a retry still finds it active.
func (s *ClocheServer) stopOneRun(ctx context.Context, taskID string, run *domain.Run) error {
	s.mu.Lock()
	containerID, ok := s.runIDs[run.ID]
	cancelFn, isHostRun := s.hostCancels[run.ID]
	attemptCancel, isLoopRun := s.attemptCancels[run.AttemptID]
	s.mu.Unlock()

	if !ok && !isHostRun && !isLoopRun {
		log.Printf("server: stop task %s: run %s has no container or cancel registered; marking cancelled only", taskID, run.ID)
	}

	prev := *run
	run.Complete(domain.RunStateCancelled)
	if uErr := s.store.UpdateRun(ctx, run); uErr != nil {
		log.Printf("server: stop task %s: marking run %s cancelled (UpdateRun): %v", taskID, run.ID, uErr)
		return fmt.Errorf("marking run %s cancelled: %w", run.ID, uErr)
	}
	s.TriggerAttentionRefresh(run.ProjectDir)

	// rollback restores the run so it stays active and the stop can be retried.
	rollback := func(cause error) error {
		if rErr := s.store.UpdateRun(ctx, &prev); rErr != nil {
			log.Printf("server: stop task %s: restoring run %s after failed stop (UpdateRun): %v", taskID, run.ID, rErr)
			return errors.Join(cause, fmt.Errorf("restoring run %s: %w", run.ID, rErr))
		}
		s.TriggerAttentionRefresh(run.ProjectDir)
		return cause
	}

	// Task status derives from the latest attempt result.
	if run.AttemptID != "" {
		attempt, gErr := s.store.GetAttempt(ctx, run.AttemptID)
		switch {
		case errors.Is(gErr, ports.ErrAttemptNotFound):
			log.Printf("server: stop task %s: attempt %s for run %s not found; nothing to mark cancelled", taskID, run.AttemptID, run.ID)
		case gErr != nil:
			log.Printf("server: stop task %s: loading attempt %s for run %s (GetAttempt): %v", taskID, run.AttemptID, run.ID, gErr)
			return rollback(fmt.Errorf("run %s: loading attempt %s: %w", run.ID, run.AttemptID, gErr))
		default:
			attempt.Complete(domain.AttemptResultCancelled)
			if sErr := s.store.SaveAttempt(ctx, attempt); sErr != nil {
				log.Printf("server: stop task %s: marking attempt %s cancelled (SaveAttempt): %v", taskID, run.AttemptID, sErr)
				return rollback(fmt.Errorf("run %s: marking attempt %s cancelled: %w", run.ID, run.AttemptID, sErr))
			}
		}
	}

	if ok {
		if stopErr := s.container.Stop(ctx, containerID); stopErr != nil {
			log.Printf("server: stop task %s: stopping container for run %s: %v", taskID, run.ID, stopErr)
		}
	}
	if isHostRun {
		cancelFn()
	}
	if isLoopRun {
		attemptCancel()
	}
	return nil
}

func (s *ClocheServer) DeleteContainer(ctx context.Context, req *pb.DeleteContainerRequest) (*pb.DeleteContainerResponse, error) {
	if s.container == nil {
		return nil, fmt.Errorf("no container runtime configured")
	}

	id := req.Id
	if id == "" {
		return nil, fmt.Errorf("id is required")
	}

	// Try to resolve as a run ID first
	containerID := id
	run, err := s.store.GetRun(ctx, id)
	if err == nil {
		// It's a run ID — use the container ID from the run record
		if run.ContainerID == "" {
			return nil, fmt.Errorf("run %q has no associated container", id)
		}
		containerID = run.ContainerID
	}

	// Remove the container
	if err := s.container.Remove(ctx, containerID); err != nil {
		return nil, fmt.Errorf("removing container: %w", err)
	}

	// If we resolved a run, clear the container_kept flag
	if run != nil {
		run.ContainerKept = false
		_ = s.store.UpdateRun(ctx, run)
	}

	return &pb.DeleteContainerResponse{}, nil
}

func (s *ClocheServer) ExtractRun(ctx context.Context, req *pb.ExtractRunRequest) (*pb.ExtractRunResponse, error) {
	if s.container == nil {
		return nil, fmt.Errorf("no container runtime configured")
	}

	id := req.Id
	if id == "" {
		return nil, fmt.Errorf("id is required")
	}

	// Resolve the ID to a run using the same resolver as the status command.
	runID, _, err := s.resolveRunIDFromID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("no run for id %q", id)
	}
	run, err := s.store.GetRun(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("no run for id %q", id)
	}

	// Validate: container ID must be set.
	if run.ContainerID == "" {
		return nil, fmt.Errorf("container for run %s has been removed; re-run the workflow with --keep-container to retain it", run.ID)
	}

	// Validate: container must still exist.
	if _, err := s.container.Inspect(ctx, run.ContainerID); err != nil {
		return nil, fmt.Errorf("container for run %s has been removed; re-run the workflow with --keep-container to retain it", run.ID)
	}

	// Validate: BaseSHA required in git mode.
	if !req.NoGit && run.BaseSHA == "" {
		return nil, fmt.Errorf("run %s has no base SHA recorded; use --no-git to extract files only", run.ID)
	}

	opts := docker.ExtractOptions{
		ContainerID:  run.ContainerID,
		BaseSHA:      run.BaseSHA,
		RunID:        run.ID,
		WorkflowName: run.WorkflowName,
		Result:       string(run.State),
		NoGit:        req.NoGit,
	}
	if req.NoGit {
		opts.TargetDir = req.AtDir
		if opts.TargetDir == "" {
			// NoGit requires --at; validation of that is CLI-side.
			opts.TargetDir = filepath.Join(run.ProjectDir, ".cloche", "extract", run.ID)
		}
		if entries, err := os.ReadDir(opts.TargetDir); err == nil && len(entries) > 0 {
			return nil, fmt.Errorf("target %q is not empty", opts.TargetDir)
		}
	} else {
		// Git mode publishes to a branch; no directory is created.
		if req.AtDir != "" {
			return nil, fmt.Errorf("--at is only supported with --no-git: git mode creates a branch, not a worktree")
		}
		branch := req.Branch
		if branch == "" {
			branch = "cloche/" + run.ID
		}
		wt, err := s.prepareBranchFn(ctx, docker.PrepareOptions{
			ProjectDir: run.ProjectDir,
			BaseSHA:    run.BaseSHA,
			Branch:     branch,
		})
		if err != nil {
			return nil, fmt.Errorf("preparing branch: %w", err)
		}
		if opts.LandablePaths, err = s.rootLandablePaths(ctx, run); err != nil {
			return nil, err
		}
		opts.RepoDir = run.ProjectDir
		opts.ScopedDir = scopedRepoDir(run.ProjectDir, run.ID, "")
		opts.Branch = wt.Branch
	}

	result, err := s.extractResultsFn(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("extracting run: %w", err)
	}

	return &pb.ExtractRunResponse{
		TargetDir: result.TargetDir,
		Branch:    result.Branch,
		CommitSha: result.CommitSHA,
	}, nil
}

func (s *ClocheServer) EnableLoop(ctx context.Context, req *pb.EnableLoopRequest) (*pb.EnableLoopResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)
	if projectDir == "" {
		return nil, fmt.Errorf("project_dir is required")
	}

	// Clear any "loop stopped" flag — the operator is explicitly starting the loop.
	removeLoopStoppedFlag(projectDir)

	// Ensure per-project log migration has run.
	if migrator, ok := s.store.(ports.ProjectMigrator); ok {
		_ = migrator.MigrateProjectLogs(projectDir)
	}

	// Verify at least one host workflow exists in the project.
	hostWorkflows, err := host.FindHostWorkflows(projectDir)
	if err != nil || len(hostWorkflows) == 0 {
		return nil, fmt.Errorf("no host workflows found in %s/.cloche/", projectDir)
	}

	// Load project config for defaults.
	projCfg, _ := config.Load(projectDir)

	maxConc := int(req.MaxConcurrent)
	if maxConc <= 0 {
		maxConc = projCfg.Orchestration.Concurrency
	}
	if maxConc <= 0 {
		maxConc = 1
	}

	stagger := time.Duration(float64(time.Second) * projCfg.Orchestration.StaggerSeconds)

	// Compute dedup timeout from config (default 5 minutes).
	dedupTimeout := time.Duration(float64(time.Second) * projCfg.Orchestration.DedupSeconds)

	loopCfg := host.LoopConfig{
		ProjectDir:             projectDir,
		MaxConcurrent:          maxConc,
		Emergency:              projCfg.Orchestration.Emergency,
		StaggerDelay:           stagger,
		DedupTimeout:           dedupTimeout,
		StopOnError:            projCfg.Orchestration.StopOnError,
		MaxConsecutiveFailures: projCfg.Orchestration.MaxConsecutiveFailures,
		Once:                   req.Once,
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Reject or clean up loops that would contend with this project's loop.
	// A loop for a parent directory already covers all work under it, so a
	// nested project loop would scan the same task queue and cause races.
	for existingDir, existingLoop := range s.loops {
		if loopIsSubpath(existingDir, projectDir) {
			// projectDir is inside an existing loop's scope: refuse it.
			return nil, fmt.Errorf("project %s is nested inside %s which already has an active loop; skipping to prevent duplicate task contention", projectDir, existingDir)
		}
		if loopIsSubpath(projectDir, existingDir) {
			// An existing loop is nested inside the new project: stop it.
			log.Printf("EnableLoop: stopping nested loop for %s (superseded by parent %s)", existingDir, projectDir)
			existingLoop.Stop()
			delete(s.loops, existingDir)
		}
	}

	// Stop existing loop for the same directory if running.
	if existing, ok := s.loops[projectDir]; ok {
		existing.Stop()
	}

	loop := s.createPhaseLoop(loopCfg, projectDir, dedupTimeout)

	s.loops[projectDir] = loop
	loop.Start()

	return &pb.EnableLoopResponse{}, nil
}

// loopIsSubpath reports whether child is strictly inside parent on a
// path-separator boundary. Used to detect nested project loops that would
// contend for the same task queue.
func loopIsSubpath(parent, child string) bool {
	parent = filepath.Clean(parent)
	child = filepath.Clean(child)
	if parent == child {
		return false
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return !strings.HasPrefix(rel, "..")
}

// loadModules loads the project's module registry. A load failure is logged
// and yields nil, so slots then resolve to project workflows and built-ins.
func loadModules(projectDir string) *module.Registry {
	reg, err := module.Load(projectDir)
	if err != nil {
		log.Printf("daemon executor: loading modules for %s: %v; slots resolve to project workflows only", projectDir, err)
		return nil
	}
	return reg
}

// daemonExecutorFor creates a DaemonExecutor for the given project and attempt.
// This routes workflow_name steps to sub-workflows and container steps to the
// container pool, while delegating script/agent steps to the host executor.
func (s *ClocheServer) daemonExecutorFor(projectDir, taskID, attemptID string) engine.StepExecutor {
	allWFs, _ := host.FindAllWorkflows(projectDir)
	modules := loadModules(projectDir)
	image := s.defaultImage
	if projCfg, err := config.Load(projectDir); err == nil && projCfg.Daemon.Image != "" {
		image = projCfg.Daemon.Image
	}
	// Capture the seed state (parent HEAD + nested repo HEADs) before any host
	// step runs. If a declared nested repo can't be seeded, drop the base so a
	// container start fails (CLOCHE-A236) rather than silently omit the repo.
	seed := captureRepoSeed(projectDir)
	seedChildren, seedErr := childRepoSeeds(projectDir)
	if seedErr != nil {
		log.Printf("daemon executor: %v; container starts will fail without a seed", seedErr)
		seed = RepoSeed{}
		seedChildren = nil
	}
	baseBranch, baseErr := attemptBaseBranch(context.Background(), s.store, attemptID)
	var de *DaemonExecutor
	de = NewDaemonExecutor(DaemonExecutorConfig{
		Pool:                  s.pool,
		DomainRecorder:        s.domainRecorder(),
		Store:                 s.store,
		LogStore:              s.logStore,
		Captures:              s.captures,
		LogBroadcast:          s.logBroadcast,
		ProjectDir:            projectDir,
		ContainerSeed:         seed,
		ContainerSeedChildren: seedChildren,
		BaseBranch:            baseBranch,
		BaseBranchErr:         baseErr,
		TaskID:                taskID,
		AttemptID:             attemptID,
		Image:                 image,
		AllWFs:                allWFs,
		Modules:               modules,
		OnContainerStart: func(containerID string) {
			// Register the container → host run mapping so the AgentSession
			// handler can route StepLog messages to the correct run for
			// live streaming via cloche logs and the web dashboard.
			runID := ""
			if de.hostExec != nil {
				runID = de.hostExec.HostRunID
			}
			if runID != "" {
				s.mu.Lock()
				s.containerRun[containerID] = runID
				s.mu.Unlock()
			}
		},
	})
	return de
}

// createPhaseLoop creates a two-phase orchestration loop using host workflows
// from any .cloche file in the project. When a list-tasks workflow exists, tasks
// are discovered through it; otherwise main runs continuously with an untracked
// sentinel task.
func (s *ClocheServer) createPhaseLoop(loopCfg host.LoopConfig, projectDir string, dedupTimeout time.Duration) *host.Loop {
	alog := s.activityLoggerLocked(projectDir)

	// Phase 1: list-tasks function.
	// If no list-tasks workflow is defined, return a single untracked sentinel
	// task (empty ID) so the main workflow runs continuously.
	var listTasksFn host.ListTasksFunc
	// A bind to a module lacking its interface declaration is not "no
	// list-tasks": keep two-phase mode so the loop reports the error instead of
	// running main with no task.
	var undeclared *module.UndeclaredInterfaceError
	if _, err := host.ResolvePhase(projectDir, host.SlotListTasks); err == nil || errors.As(err, &undeclared) {
		listTasksFn = func(ctx context.Context, projDir string) ([]host.Task, error) {
			runner := &host.Runner{
				Store: s.store,
			}
			s.useModuleExecutor(runner, projDir, host.SlotListTasks)
			tasks, _, err := host.RunListTasksWorkflow(s.withShutdownSignal(ctx), runner, projDir)
			return tasks, err
		}
		log.Printf("orchestration loop: two-phase mode enabled for %s (list-tasks + main, dedup=%s)", projectDir, dedupTimeout)
	} else {
		listTasksFn = func(ctx context.Context, projDir string) ([]host.Task, error) {
			return []host.Task{{ID: ""}}, nil
		}
		log.Printf("orchestration loop: continuous mode enabled for %s (main runs unconditionally, dedup=%s)", projectDir, dedupTimeout)
	}

	// Phase 2: main function
	mainFn := func(ctx context.Context, projDir string, taskID string, taskTitle string, attemptID string) (*host.RunResult, error) {
		// Loop-dispatched runs never pass through runHostWorkflow, so they
		// have no hostCancels entry (and, being host runs, no runIDs entry
		// either). Register a per-attempt cancel so StopRun can actually
		// interrupt the engine — which in turn stops the attempt's
		// containers via executeWorkflowStep's deferred CleanupAttempt.
		// Without this, `cloche stop` only flipped the run's state in the
		// store while the agent kept running. The loop passes a background
		// context; the run's context comes from hostRunContext so daemon
		// shutdown stops it too.
		ctx, cancel := s.hostRunContext()
		s.mu.Lock()
		s.attemptCancels[attemptID] = cancel
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.attemptCancels, attemptID)
			s.mu.Unlock()
			cancel()
		}()
		runner := &host.Runner{
			Store:        s.store,
			Captures:     s.captures,
			LogBroadcast: s.logBroadcast,
			ActivityLog:  alog,
			Executor:     s.daemonExecutorFor(projDir, taskID, attemptID),
			PollCoord:    s.pollCoord,
			TaskID:       taskID,
			TaskTitle:    taskTitle,
			AttemptID:    attemptID,
		}
		result, err := runner.RunNamed(ctx, projDir, "main")
		if s.wasBudgetParked(attemptID) {
			// Parked by the daily cap, not failed: report a deliberate stop so
			// the loop's failure counters don't treat it as an error.
			if result == nil {
				result = &host.RunResult{}
			}
			result.State = domain.RunStateCancelled
			return result, nil
		}
		return result, err
	}

	loop := host.NewPhaseLoop(loopCfg, s.store, listTasksFn, mainFn)
	loop.SetOnSlotWait(func(limit int, wait time.Duration) { s.recordSlotWait(projectDir, limit, wait) })
	loop.SetLaunchGate(s.budgetBlocked)
	loop.SetEmergencyOverflow(s.budget != nil && s.budget.Config().EmergencyOverflow)
	// claim-task phase: runs before main for each picked task. Skipped when
	// no claim-task resolves (main then claims for itself).
	if host.PhaseResolves(projectDir, host.SlotClaimTask) {
		loop.SetClaimFunc(func(ctx context.Context, projDir, taskID, attemptID string) (*host.ClaimResult, error) {
			runner := &host.Runner{
				Store:        s.store,
				Captures:     s.captures,
				LogBroadcast: s.logBroadcast,
				ActivityLog:  alog,
				Executor:     s.daemonExecutorFor(projDir, taskID, attemptID),
				TaskID:       taskID,
				AttemptID:    attemptID,
			}
			return host.RunClaimTask(s.withShutdownSignal(ctx), runner, projDir, taskID, attemptID)
		})
	}
	if s.taskStore != nil {
		loop.SetTaskStore(s.taskStore)
	}
	loop.SetActivityLogger(alog)
	loop.SetPollCoordinator(s.pollCoord)
	if hps, ok := s.store.(ports.PollStore); ok {
		loop.SetPollStore(hps)
	}
	if unknown := config.UndecodedKeys(projectDir); len(unknown) > 0 {
		log.Printf("orchestration loop: %s/.cloche/config.toml has unknown key(s) %s — ignored; check the table they are under", projectDir, strings.Join(unknown, ", "))
	}
	loop.SetOnAttemptComplete(s.TriggerAttentionRefresh)
	loop.SetOnAttemptFailed(s.signalRepeatFailure)
	return loop
}

// PurgeProject deletes every daemon-held record for a project so it no longer
// appears in the project list (the registered_projects table plus run
// history). Nothing re-registers it except an explicit `cloche init`. It refuses
// while the project's orchestration loop is running or any of its runs are
// pending/running: the loop and the executors hold project state in memory
// that would otherwise re-create rows behind the purge. The project's own
// .cloche/ directory is never touched.
func (s *ClocheServer) PurgeProject(ctx context.Context, req *pb.PurgeProjectRequest) (*pb.PurgeProjectResponse, error) {
	purger, ok := s.store.(ports.ProjectPurger)
	if !ok {
		return nil, fmt.Errorf("store does not support purging projects")
	}

	projectDir, label, err := s.resolveProject(ctx, req.ProjectDir, req.Name)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	loop, loopExists := s.loops[projectDir]
	s.mu.Unlock()
	if loopExists && loop != nil && loop.Running() {
		return nil, fmt.Errorf("project %q has a running orchestration loop; stop it first (cloche loop stop)", label)
	}
	runs, err := s.store.ListRunsByProject(ctx, projectDir, time.Time{})
	if err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	for _, run := range runs {
		if run.State == domain.RunStatePending || run.State == domain.RunStateRunning {
			return nil, fmt.Errorf("project %q has active run %s; stop it first", label, run.ID)
		}
	}

	deleted, err := purger.PurgeProject(ctx, projectDir)
	if err != nil {
		return nil, fmt.Errorf("purging project %q: %w", label, err)
	}
	s.mu.Lock()
	delete(s.loops, projectDir)
	s.mu.Unlock()
	log.Printf("purged project %s (%d runs)", projectDir, deleted)
	return &pb.PurgeProjectResponse{ProjectDir: projectDir, Name: label, RunsDeleted: deleted}, nil
}

// resolveProject turns a project_dir or label (exactly one required) into
// the canonical project directory plus its label, as GetProjectInfo does.
// A directory is accepted only if the store knows it: purging by a mistyped
// path must not silently succeed with zero rows.
func (s *ClocheServer) resolveProject(ctx context.Context, dir, name string) (string, string, error) {
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return "", "", fmt.Errorf("listing projects: %w", err)
	}
	labels := projectLabels(projects)
	projectDir := normalizeProjectDir(dir)
	if name != "" && projectDir == "" {
		for d, label := range labels {
			if label == name {
				return d, label, nil
			}
		}
		return "", "", fmt.Errorf("project %q not found", name)
	}
	if projectDir == "" {
		return "", "", fmt.Errorf("project_dir or name is required")
	}
	if label, known := labels[projectDir]; known {
		return projectDir, label, nil
	}
	return "", "", fmt.Errorf("project %q not found", projectDir)
}

// LoopRunning returns whether an orchestration loop is active and running for
// the given project directory.
func (s *ClocheServer) LoopRunning(projectDir string) bool {
	s.mu.Lock()
	loop, ok := s.loops[projectDir]
	s.mu.Unlock()
	return ok && loop != nil && loop.Running()
}

// SetLoopConcurrency changes the concurrency of a project's running loop. It
// takes effect at once, never stops active runs and is not persisted to
// .cloche/config.toml (like `cloche loop --max`).
func (s *ClocheServer) SetLoopConcurrency(ctx context.Context, projectDir string, n int) error {
	if n < 1 {
		return fmt.Errorf("concurrency must be at least 1")
	}
	loop, ok := s.loopForProject(normalizeProjectDir(projectDir))
	if !ok {
		return fmt.Errorf("no orchestration loop is running for %s", projectDir)
	}
	loop.SetMaxConcurrent(n)
	return nil
}

// StopLoop stops the orchestration loop for a project. It is a no-op if no
// loop is registered for the project.
func (s *ClocheServer) StopLoop(ctx context.Context, projectDir string) error {
	_, err := s.DisableLoop(ctx, &pb.DisableLoopRequest{ProjectDir: projectDir})
	return err
}

// GetLoopTasks returns the current task pipeline state for a project's
// orchestration loop, formatted as web.TaskEntry values. Returns nil if no
// loop is active for the project.
func (s *ClocheServer) GetLoopTasks(projectDir string) []web.TaskEntry {
	s.mu.Lock()
	loop, ok := s.loops[projectDir]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	snapshot := loop.GetTaskSnapshot()

	// Build a set of task IDs that have active (pending/running) runs.
	activeTaskIDs := make(map[string]bool)
	ctx := context.Background()
	allRuns, _ := s.store.ListRunsByProject(ctx, projectDir, time.Time{})
	for _, r := range allRuns {
		if r.TaskID != "" && (r.State == domain.RunStatePending || r.State == domain.RunStateRunning) {
			activeTaskIDs[r.TaskID] = true
		}
	}

	entries := make([]web.TaskEntry, len(snapshot))
	for i, e := range snapshot {
		entry := web.TaskEntry{
			ID:          e.Task.ID,
			Status:      e.Task.Status,
			Title:       e.Task.Title,
			Description: e.Task.Description,
			Metadata:    e.Task.Metadata,
			Assigned:    e.Assigned,
			RunID:       e.RunID,
		}
		if !e.AssignedAt.IsZero() {
			entry.AssignedAt = e.AssignedAt.Format(time.RFC3339)
		}
		// Stale: task is in_progress but has no active worker.
		if host.TaskStatus(e.Task.Status) == host.TaskStatusInProgress && !activeTaskIDs[e.Task.ID] {
			entry.Stale = true
		}
		entries[i] = entry
	}
	return entries
}

// AttentionItems computes the "Needs you" attention set for a single
// project (see internal/attention). It implements web.AttentionProvider so
// the web dashboard — which runs in-process with the daemon — can call it
// directly rather than over gRPC.
func (s *ClocheServer) AttentionItems(ctx context.Context, projectDir string) ([]attention.Item, error) {
	aCfg := attention.DefaultConfig()

	// The synthetic "system" project (projectDir "" — see
	// web.SystemProjectSlug) groups tasks/runs with no owning project, so it
	// has no .cloche/ of its own: config.Load and host.FindHostWorkflows
	// resolve paths by joining onto projectDir, and joining onto "" would
	// resolve relative to the daemon's own working directory instead of
	// correctly finding nothing — skip both rather than risk picking up
	// whatever project happens to be checked out there.
	if projectDir != "" {
		if cfg, err := config.Load(projectDir); err == nil {
			def := attention.DefaultConfig()
			aCfg = attention.Config{
				RepeatFailureThreshold: cfg.Attention.RepeatFailureThreshold,
				LongPollThreshold:      parseDurationOr(cfg.Attention.LongPollThreshold, def.LongPollThreshold),
				BuiltinFailureWindow:   parseDurationOr(cfg.Attention.BuiltinFailureWindow, def.BuiltinFailureWindow),
			}
		}
	}

	deps := attention.Deps{RunStore: s.store, TaskStore: s.taskStore, Config: aCfg}
	if ps, ok := s.store.(ports.PollStore); ok {
		deps.PollStore = ps
	}

	// The tracker must be queried fresh (never via the loop's cached
	// GetTaskSnapshot) so stale-claim/repeat-failure reflect live state.
	if projectDir != "" {
		if hostWFs, _ := host.FindHostWorkflows(projectDir); hostWFs != nil {
			_, hasListTasks := hostWFs["list-tasks"]
			if hasListTasks || host.PhaseResolves(projectDir, host.SlotListTasks) {
				deps.Tasks = func(ctx context.Context, projDir string) ([]host.Task, error) {
					runner := &host.Runner{Store: s.store}
					s.useModuleExecutor(runner, projDir, host.SlotListTasks)
					tasks, _, err := host.RunListTasksWorkflow(ctx, runner, projDir)
					if loop, ok := s.loopForProject(projDir); ok && err == nil {
						loop.ObserveTasks(tasks)
					}
					return tasks, err
				}
			}
		}
	}

	return attention.Compute(ctx, deps, projectDir)
}

// GetAttention is the gRPC surface for the cached attention set, aggregating
// across all projects when All is set (or ProjectDir is empty). Reads the
// attention cache (see StartAttentionCache) — never runs a project's tracker
// on this request path.
func (s *ClocheServer) GetAttention(ctx context.Context, req *pb.GetAttentionRequest) (*pb.GetAttentionResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)

	var projectDirs []string
	if req.All || projectDir == "" {
		dirs, err := s.store.ListProjects(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing projects: %w", err)
		}
		projectDirs = dirs
	} else {
		projectDirs = []string{projectDir}
	}

	resp := &pb.GetAttentionResponse{}
	if it, ok := s.budgetAttentionItem(ctx); ok {
		item := &pb.AttentionItem{Kind: string(it.Kind), Reason: it.Reason}
		if !it.Since.IsZero() {
			item.Since = it.Since.Format(time.RFC3339)
		}
		resp.Items = append(resp.Items, item)
	}
	for _, it := range s.mailReplyItems(ctx) {
		resp.Items = append(resp.Items, &pb.AttentionItem{
			Kind: string(it.Kind), Reason: it.Reason, Since: it.Since.Format(time.RFC3339),
		})
	}
	for _, dir := range projectDirs {
		for _, it := range s.AttentionSnapshot(dir).Items {
			resp.Items = append(resp.Items, &pb.AttentionItem{
				Kind:       string(it.Kind),
				ProjectDir: it.ProjectDir,
				TaskId:     it.TaskID,
				RunId:      it.RunID,
				Reason:     it.Reason,
				Since:      it.Since.Format(time.RFC3339),
				Actions:    it.Actions,
			})
		}
	}
	return resp, nil
}

// StartAttentionCache builds the per-project attention cache and starts its
// background refresh loop in a new goroutine: every interval (and once
// immediately), it recomputes every registered project's attention set with
// up to parallel refreshes running at a time, so a slow tracker script on
// one project can't delay the rest. The loop runs until ctx is cancelled.
// interval <= 0 uses attention.DefaultRefreshInterval; parallel <= 0 uses
// attention.DefaultMaxParallelRefresh.
//
// Must be called at most once; AttentionSnapshot and TriggerAttentionRefresh
// degrade to no-ops/zero values until this has been called (e.g. in tests
// that don't need the cache).
func (s *ClocheServer) StartAttentionCache(ctx context.Context, interval time.Duration, parallel int) {
	s.attentionCache = attention.NewCache(s.AttentionItems, interval, parallel)
	go s.attentionCache.Run(ctx, s.listProjectsWithSystem)
}

// listProjectsWithSystem lists registered projects plus the synthetic
// "system" project (projectDir "") that groups user-initiated tasks/runs
// with no owning project — see web.SystemProjectSlug. Always appended
// (even with no such rows currently) so the attention cache keeps it warm.
func (s *ClocheServer) listProjectsWithSystem(ctx context.Context) ([]string, error) {
	dirs, err := s.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	return append(dirs, ""), nil
}

// AttentionSnapshot implements web.AttentionProvider: it reads the
// background-refreshed attention cache (see StartAttentionCache) rather
// than computing fresh, so it always returns instantly. A project that
// hasn't been refreshed yet (or a server with no cache started) reports a
// zero Snapshot rather than blocking to compute one.
func (s *ClocheServer) AttentionSnapshot(projectDir string) attention.Snapshot {
	if s.attentionCache == nil {
		return attention.Snapshot{}
	}
	return s.attentionCache.Get(projectDir)
}

// TriggerAttentionRefresh asynchronously recomputes projectDir's attention
// set outside the timer — called after a run in that project reaches a
// terminal state, so the "Needs you" set doesn't
// wait for the next tick. projectDir "" refreshes the synthetic "system"
// project (see web.SystemProjectSlug). No-op if the cache hasn't been
// started.
func (s *ClocheServer) TriggerAttentionRefresh(projectDir string) {
	if s.attentionCache == nil {
		return
	}
	s.attentionCache.Refresh(projectDir)
}

// parseDurationOr parses s as a duration, falling back to def if s is empty
// or invalid.
func parseDurationOr(s string, def time.Duration) time.Duration {
	if s == "" {
		return def
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return def
	}
	return d
}

// useModuleExecutor gives runner a daemon executor when slot resolves to a
// module workflow, so file() references and CLOCHE_MODULE_DIR work. Plain
// project workflows keep the cheap default host executor.
func (s *ClocheServer) useModuleExecutor(runner *host.Runner, projectDir, slot string) {
	if wf, err := host.ResolvePhase(projectDir, slot); err == nil && wf.Module != "" {
		runner.Executor = s.daemonExecutorFor(projectDir, "", "")
	}
}

// ReleaseTask runs the release-task host workflow for a specific task,
// returning it to open status. Used by the Web UI's manual release and by
// cloched's startup release of orphaned loop runs.
func (s *ClocheServer) ReleaseTask(ctx context.Context, projectDir string, taskID string) error {
	runner := &host.Runner{
		Store:        s.store,
		Captures:     s.captures,
		LogBroadcast: s.logBroadcast,
		TaskID:       taskID,
	}
	// A release has no attempt, so RunNamed would record every release as run
	// "release-task" with an empty attempt id; the second release would then
	// violate the runs table's UNIQUE(attempt_id, id). Give each its own id.
	runID := domain.GenerateRunID(host.SlotReleaseTask, domain.GenerateAttemptID())
	result, err := runner.RunNamedWithID(ctx, projectDir, host.SlotReleaseTask, runID)
	if err != nil {
		return fmt.Errorf("release-task workflow failed: %w", err)
	}
	if result.State != domain.RunStateSucceeded {
		return fmt.Errorf("release-task workflow finished with state %s", result.State)
	}
	return nil
}

// RunTrackerPhase runs the create-task or update-task tracker phase with the
// given inputs and returns its outputs (new_task_id, found_task_id, task_found).
func (s *ClocheServer) RunTrackerPhase(ctx context.Context, projectDir, slot string, inputs map[string]string) (map[string]string, error) {
	if slot != host.SlotCreateTask && slot != host.SlotUpdateTask {
		return nil, fmt.Errorf("unsupported tracker phase %q", slot)
	}
	runner := &host.Runner{
		Store:        s.store,
		Captures:     s.captures,
		LogBroadcast: s.logBroadcast,
	}
	s.useModuleExecutor(runner, projectDir, slot)
	return host.RunTrackerPhase(ctx, runner, projectDir, slot, inputs)
}

// HandleSignal runs the handle-notification host workflow for sig. It is the
// signal.HandlerFunc the daemon's dispatcher is built with.
func (s *ClocheServer) HandleSignal(ctx context.Context, projectDir string, sig signal.Signal, run *signal.InFlight) error {
	runner := &host.Runner{
		Store:        s.store,
		Captures:     s.captures,
		LogBroadcast: s.logBroadcast,
	}
	s.useModuleExecutor(runner, projectDir, signal.WorkflowName)
	err := host.RunSignalHandler(ctx, runner, projectDir, sig, run)
	return err
}

// CloseTask runs the project's close/cancel task contract — a standalone
// "close-task" or "cancel-task" host workflow, mirroring release-task — for
// a specific task, so it can be marked done/cancelled in the tracker from
// outside the main pipeline (e.g. giving up on a repeat-failure task).
// Returns host.ErrNoCloseContract if the project defines neither workflow.
func (s *ClocheServer) CloseTask(ctx context.Context, projectDir string, taskID string) error {
	workflowName, ok := host.ResolveCloseTaskWorkflow(projectDir)
	if !ok {
		return host.ErrNoCloseContract
	}
	runner := &host.Runner{
		Store:        s.store,
		Captures:     s.captures,
		LogBroadcast: s.logBroadcast,
		TaskID:       taskID,
	}
	result, err := runner.RunNamed(ctx, projectDir, workflowName)
	if err != nil {
		return fmt.Errorf("%s workflow failed: %w", workflowName, err)
	}
	if result.State != domain.RunStateSucceeded {
		return fmt.Errorf("%s workflow finished with state %s", workflowName, result.State)
	}
	return nil
}

// RunOnce dispatches a single attempt of workflowName for taskID outside the
// orchestration loop — backing the needs-you "run once" action, which lets an
// operator retry a stuck task without waiting for (or re-entering) the
// loop's claim cycle. prompt, when non-empty, is written as the run's prompt
// file, overriding the workflow's own prompt resolution. Returns the new
// run's ID.
func (s *ClocheServer) RunOnce(ctx context.Context, projectDir, taskID, workflowName, prompt string) (string, error) {
	if workflowName == "" {
		return "", fmt.Errorf("workflow name is required")
	}
	resp, err := s.RunWorkflow(ctx, &pb.RunWorkflowRequest{
		ProjectDir:   projectDir,
		WorkflowName: workflowName,
		IssueId:      taskID,
		Prompt:       prompt,
	})
	if err != nil {
		return "", err
	}
	return resp.RunId, nil
}

// MuteAttentionItem suppresses a "Needs you" item (identified by
// attention.Item.Key) from future attention computations for projectDir.
// Currently only meaningful for KindBuiltinFailures items — the one kind the
// dashboard exposes a "mute" action for.
func (s *ClocheServer) MuteAttentionItem(ctx context.Context, projectDir, key string) error {
	if key == "" {
		return fmt.Errorf("key is required")
	}
	return attention.Mute(projectDir, key)
}

func (s *ClocheServer) DisableLoop(ctx context.Context, req *pb.DisableLoopRequest) (*pb.DisableLoopResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)
	if projectDir == "" {
		return nil, fmt.Errorf("project_dir is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if loop, ok := s.loops[projectDir]; ok {
		loop.Stop()
		delete(s.loops, projectDir)
	}

	// Persist the "loop stopped" flag so the daemon knows not to auto-restart the
	// loop on next startup when the operator has explicitly stopped it.
	if err := writeLoopStoppedFlag(projectDir); err != nil {
		return nil, fmt.Errorf("persisting loop-stopped flag: %w", err)
	}

	return &pb.DisableLoopResponse{}, nil
}

// loopStoppedFlagPath returns the path of the flag file that records an explicit loop stop.
func loopStoppedFlagPath(projectDir string) string {
	return filepath.Join(projectDir, ".cloche", ".loop-stopped")
}

func writeLoopStoppedFlag(projectDir string) error {
	return os.WriteFile(loopStoppedFlagPath(projectDir), []byte("stopped\n"), 0o644)
}

func removeLoopStoppedFlag(projectDir string) {
	_ = os.Remove(loopStoppedFlagPath(projectDir))
}

// LoopWasExplicitlyStopped reports whether the operator ran "cloche loop stop"
// since the last "cloche loop [enable]". The flag file persists across daemon restarts.
func LoopWasExplicitlyStopped(projectDir string) bool {
	_, err := os.Stat(loopStoppedFlagPath(projectDir))
	return err == nil
}

// QuiesceRuns parks all resumable (pending/running/waiting) runs for a project so they
// are not failed or auto-resumed on the next daemon restart. Returns the count parked.
func (s *ClocheServer) QuiesceRuns(ctx context.Context, req *pb.QuiesceRunsRequest) (*pb.QuiesceRunsResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)
	if projectDir == "" {
		return nil, fmt.Errorf("project_dir is required")
	}

	type parker interface {
		ParkRunsByProject(ctx context.Context, projectDir string) (int64, error)
	}
	p, ok := s.store.(parker)
	if !ok {
		return nil, fmt.Errorf("store does not support ParkRunsByProject")
	}

	n, err := p.ParkRunsByProject(ctx, projectDir)
	if err != nil {
		return nil, fmt.Errorf("parking runs: %w", err)
	}
	return &pb.QuiesceRunsResponse{ParkedCount: int32(n)}, nil
}

func (s *ClocheServer) GetProjectInfo(ctx context.Context, req *pb.GetProjectInfoRequest) (*pb.GetProjectInfoResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)

	// Resolve by name if provided.
	if req.Name != "" && projectDir == "" {
		projects, err := s.store.ListProjects(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing projects: %w", err)
		}
		labels := projectLabels(projects)
		found := false
		for dir, label := range labels {
			if label == req.Name {
				projectDir = dir
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("project %q not found", req.Name)
		}
	}

	if projectDir == "" {
		return nil, fmt.Errorf("project_dir or name is required")
	}

	// Registration is explicit: only a caller that sets req.Register (`cloche
	// init`) records the project. Read-only callers (status, loop poll,
	// project) must not, or they would undo a purge.
	if req.Register {
		s.registerProject(ctx, projectDir)
	}

	// Derive project label.
	projects, _ := s.store.ListProjects(ctx)
	labels := projectLabels(projects)
	label := labels[projectDir]
	if label == "" {
		label = filepath.Base(projectDir)
	}

	// Load config.
	cfg, _ := config.Load(projectDir)

	// Check loop state.
	s.mu.Lock()
	loop, loopExists := s.loops[projectDir]
	s.mu.Unlock()
	loopRunning := loopExists && loop != nil && loop.Running()

	// Get active runs.
	allRuns, _ := s.store.ListRunsByProject(ctx, projectDir, time.Time{})
	var activeRuns []*pb.RunSummary
	for _, run := range allRuns {
		if run.State == domain.RunStatePending || run.State == domain.RunStateRunning {
			activeRuns = append(activeRuns, &pb.RunSummary{
				RunId:        run.ID,
				WorkflowName: run.WorkflowName,
				State:        string(run.State),
				StartedAt:    run.StartedAt.String(),
				Title:        run.Title,
				IsHost:       run.IsHost,
				ContainerId:  run.ContainerID,
			})
		}
	}

	// Discover workflows from .cloche files (plus built-ins not overridden by the project).
	var containerWorkflows, hostWorkflows []string
	wfs, _ := host.FindAllWorkflows(projectDir)
	for name, wf := range wfs {
		if wf.Location == domain.LocationHost {
			hostWorkflows = append(hostWorkflows, name)
		} else {
			containerWorkflows = append(containerWorkflows, name)
		}
	}

	// Load repositories from config.toml via the project loader (cached; refreshed on run).
	proj := s.loadProject(projectDir)
	var repositories []*pb.Repository
	for _, r := range proj.Repositories {
		repositories = append(repositories, &pb.Repository{
			Name: r.Name,
			Path: r.Path,
			Url:  r.RemoteURL,
		})
	}

	sort.Strings(containerWorkflows)
	sort.Strings(hostWorkflows)

	// Count parked runs for this project.
	var parkedCount int32
	type counter interface {
		CountParkedRunsByProject(ctx context.Context, projectDir string) (int32, error)
	}
	if c, ok := s.store.(counter); ok {
		parkedCount, _ = c.CountParkedRunsByProject(ctx, projectDir) // advisory display; 0 on error is safe
	}

	return &pb.GetProjectInfoResponse{
		ProjectDir:             projectDir,
		Name:                   label,
		Active:                 cfg.Active,
		Concurrency:            int32(cfg.Orchestration.Concurrency),
		StaggerSeconds:         cfg.Orchestration.StaggerSeconds,
		DedupSeconds:           cfg.Orchestration.DedupSeconds,
		LoopRunning:            loopRunning,
		ActiveRuns:             activeRuns,
		ContainerWorkflows:     containerWorkflows,
		HostWorkflows:          hostWorkflows,
		StopOnError:            cfg.Orchestration.StopOnError,
		MaxConsecutiveFailures: int32(cfg.Orchestration.MaxConsecutiveFailures),
		Repositories:           repositories,
		ResumableRunsCount:     parkedCount,
	}, nil
}

// occupancyHealthWindow mirrors web.healthWindowSize; kept as a separate
// constant since that one is package-private to internal/adapters/web.
const occupancyHealthWindow = 10

// loopForProject returns the registered orchestration loop for a project
// directory, if any.
func (s *ClocheServer) loopForProject(projectDir string) (*host.Loop, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	loop, ok := s.loops[projectDir]
	return loop, ok && loop != nil
}

// GetLoopOccupancy reports a project's orchestration loop concurrency-slot
// usage: busy slots, queued work, and asynchronously-driven polls. Returns a
// zero-value response (no error) when no loop is active for the project.
func (s *ClocheServer) GetLoopOccupancy(ctx context.Context, req *pb.GetLoopOccupancyRequest) (*pb.GetLoopOccupancyResponse, error) {
	projectDir := normalizeProjectDir(req.ProjectDir)
	if projectDir == "" {
		return nil, fmt.Errorf("project_dir is required")
	}

	loop, ok := s.loopForProject(projectDir)
	if !ok {
		return &pb.GetLoopOccupancyResponse{}, nil
	}

	return toPBOccupancy(loop.Occupancy(ctx)), nil
}

// toPBOccupancy converts a host.Occupancy snapshot to its gRPC wire form.
func toPBOccupancy(occ host.Occupancy) *pb.GetLoopOccupancyResponse {
	resp := &pb.GetLoopOccupancyResponse{MaxConcurrency: int32(occ.MaxConcurrency)}
	for _, s := range occ.Slots {
		resp.Slots = append(resp.Slots, &pb.OccupancySlot{
			Index:       int32(s.Index),
			RunId:       s.RunID,
			TaskId:      s.TaskID,
			AttemptId:   s.AttemptID,
			CurrentStep: s.CurrentStep,
			StartedAt:   formatOccupancyTime(s.StartedAt),
		})
	}
	for _, q := range occ.Queued {
		resp.Queued = append(resp.Queued, &pb.QueuedItem{
			TaskId: q.TaskID,
			RunId:  q.RunID,
			Reason: q.Reason,
			Since:  formatOccupancyTime(q.Since),
		})
	}
	for _, p := range occ.Polls {
		resp.Polls = append(resp.Polls, &pb.PollItem{
			RunId:      p.RunID,
			Step:       p.Step,
			LastPollAt: formatOccupancyTime(p.LastPollAt),
			PollCount:  int32(p.PollCount),
		})
	}
	return resp
}

// formatOccupancyTime formats a timestamp as RFC3339, or "" for the zero value.
func formatOccupancyTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ListLoopOccupancy returns a cheap per-project summary (running count,
// queued count, health, attention count) across all known projects, for a
// dashboard to poll every few seconds.
func (s *ClocheServer) ListLoopOccupancy(ctx context.Context, req *pb.ListLoopOccupancyRequest) (*pb.ListLoopOccupancyResponse, error) {
	dirs, err := s.store.ListProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	labels := projectLabels(dirs)

	resp := &pb.ListLoopOccupancyResponse{}
	for _, dir := range dirs {
		runs, _ := s.store.ListRecentRunsByProject(ctx, dir, occupancyHealthWindow)
		runValues := make([]domain.Run, len(runs))
		for i, r := range runs {
			runValues[i] = *r
		}
		health := domain.CalculateHealth(runValues, occupancyHealthWindow)

		var running, queued int
		if loop, ok := s.loopForProject(dir); ok {
			occ := loop.Occupancy(ctx)
			running = len(occ.Slots)
			queued = len(occ.Queued)
		} else {
			running, _ = s.store.CountActiveRunsByProject(ctx, dir, true)
		}

		resp.Projects = append(resp.Projects, &pb.ProjectOccupancySummary{
			ProjectDir:     dir,
			Name:           labels[dir],
			Running:        int32(running),
			Queued:         int32(queued),
			Health:         string(health.Status),
			AttentionCount: int32(len(s.AttentionSnapshot(dir).Items)),
		})
	}
	return resp, nil
}

// LoopOccupancySnapshot implements web.OccupancyProvider, returning the
// occupancy detail for a single project's orchestration loop as web DTOs.
func (s *ClocheServer) LoopOccupancySnapshot(projectDir string) (web.LoopOccupancy, bool) {
	loop, ok := s.loopForProject(projectDir)
	if !ok {
		return web.LoopOccupancy{}, false
	}
	occ := loop.Occupancy(context.Background())

	out := web.LoopOccupancy{MaxConcurrency: occ.MaxConcurrency}
	for _, sl := range occ.Slots {
		out.Slots = append(out.Slots, web.OccupancySlot{
			Index:       sl.Index,
			RunID:       sl.RunID,
			TaskID:      sl.TaskID,
			CurrentStep: sl.CurrentStep,
		})
	}
	for _, q := range occ.Queued {
		out.Queued = append(out.Queued, web.QueuedItem{
			TaskID: q.TaskID,
			RunID:  q.RunID,
			Reason: q.Reason,
			Since:  formatOccupancyTime(q.Since),
		})
	}
	return out, true
}

// AllLoopOccupancy implements web.OccupancyProvider, listing every project
// ListLoopOccupancy reports.
func (s *ClocheServer) AllLoopOccupancy() []web.ProjectOccupancy {
	resp, err := s.ListLoopOccupancy(context.Background(), &pb.ListLoopOccupancyRequest{})
	if err != nil {
		return nil
	}
	out := make([]web.ProjectOccupancy, len(resp.Projects))
	for i, p := range resp.Projects {
		out[i] = web.ProjectOccupancy{ProjectDir: p.ProjectDir}
	}
	return out
}

// projectLabels maps each project directory to a short display label.
// Uses basename unless there are conflicts, in which case parent/basename is used.
func projectLabels(dirs []string) map[string]string {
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

func (s *ClocheServer) GetVersion(ctx context.Context, req *pb.GetVersionRequest) (*pb.GetVersionResponse, error) {
	ws := s.GetWebStatus()
	return &pb.GetVersionResponse{
		Version:  version.Version(),
		WebAddr:  ws.Addr,
		WebUp:    ws.Up,
		WebError: ws.Error,
	}, nil
}

func (s *ClocheServer) Shutdown(ctx context.Context, req *pb.ShutdownRequest) (*pb.ShutdownResponse, error) {
	// Host runs (hostCancels) and container runs (runIDs) both count as
	// active work. Snapshot both under one lock.
	s.mu.Lock()
	activeSet := make(map[string]bool, len(s.runIDs)+len(s.hostCancels))
	for id := range s.runIDs {
		activeSet[id] = true
	}
	hostIDs := make([]string, 0, len(s.hostCancels))
	for id := range s.hostCancels {
		activeSet[id] = true
		hostIDs = append(hostIDs, id)
	}
	sort.Strings(hostIDs)
	s.mu.Unlock()

	if !req.Force && len(activeSet) > 0 {
		active := make([]string, 0, len(activeSet))
		for id := range activeSet {
			active = append(active, id)
		}
		sort.Strings(active)
		return nil, fmt.Errorf("cannot shutdown: %d run(s) still active: %s (use --force to override)",
			len(active), strings.Join(active, ", "))
	}

	// Stop all host-side work: every host run is cancelled and starts no
	// further step, and every orchestration loop stops. With --force this
	// cancels the runs named in hostIDs. Loop-dispatched runs (in
	// attemptCancels, not counted above) are cancelled either way. The
	// shutdown func then waits (bounded) for the runs to finish before
	// stopping the gRPC server — see cmd/cloched. Container runs are
	// reported in the refusal above but are not stopped here.
	s.BeginShutdown()

	if s.shutdownFn == nil {
		return nil, fmt.Errorf("shutdown not configured")
	}
	go s.shutdownFn()
	return &pb.ShutdownResponse{CancelledRunIds: hostIDs}, nil
}

// saveBroadcasterHistory writes the broadcaster history to disk so log content
// that was streamed live (but never flushed to disk by the agent, e.g. because
// the step was killed mid-execution) is preserved for post-run retrieval.
//
// It writes two kinds of files, both only when the target is missing or empty:
//   - full.log: all history lines formatted as "[ts] [type] content\n"
//   - <workflow>-<step>.log: raw LLM output lines for each step that has broadcaster
//     content but no existing log file on disk
func (s *ClocheServer) saveBroadcasterHistory(runID string, history []logstream.LogLine, outputDst, workflowName string) {
	if err := os.MkdirAll(outputDst, 0755); err != nil {
		log.Printf("run %s: saveBroadcasterHistory: failed to create dir %s: %v", runID, outputDst, err)
		return
	}

	// Write full.log from broadcaster history if the file is missing or empty.
	fullLogPath := filepath.Join(outputDst, "full.log")
	if existing, _ := os.ReadFile(fullLogPath); len(existing) == 0 {
		var sb strings.Builder
		for _, line := range history {
			fmt.Fprintf(&sb, "[%s] [%s] %s\n", line.Timestamp, line.Type, line.Content)
		}
		if content := sb.String(); content != "" {
			if err := os.WriteFile(fullLogPath, []byte(content), 0644); err != nil {
				log.Printf("run %s: saveBroadcasterHistory: failed to write full.log: %v", runID, err)
			}
		}
	}

	// Build per-step LLM output from broadcaster history. Only lines of type
	// "llm" with a step name carry agent output; status lines are excluded.
	stepLines := make(map[string][]string)
	for _, line := range history {
		if line.StepName != "" && line.Type == "llm" {
			stepLines[line.StepName] = append(stepLines[line.StepName], line.Content)
		}
	}

	// Write a per-step log file for each step that has LLM content in the
	// broadcaster but no existing file on disk.
	for stepName, lines := range stepLines {
		logPath, ok := runStepLogPath(outputDst, workflowName, "", stepName)
		if !ok {
			log.Printf("run %s: saveBroadcasterHistory: step %q does not name a log file", runID, stepName)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
			log.Printf("run %s: saveBroadcasterHistory: failed to create the log dir for %s: %v", runID, stepName, err)
			continue
		}
		if existing, _ := os.ReadFile(logPath); len(existing) > 0 {
			continue // already written by the agent adapter
		}
		content := strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(logPath, []byte(content), 0644); err != nil {
			log.Printf("run %s: saveBroadcasterHistory: failed to write step log for %s: %v", runID, stepName, err)
		}
	}
}

// indexLogFiles scans the extracted output directory and creates log_files index entries.
// workflowName is used to parse v2 filenames (e.g. develop-build.log -> step "build").
// Both v2 (workflow-prefixed) and v1 (bare step name) filename formats are supported.
func (s *ClocheServer) indexLogFiles(ctx context.Context, runID, outputDir, workflowName string) {
	entries, err := os.ReadDir(outputDir)
	if err != nil {
		log.Printf("run %s: failed to read output dir for indexing: %v", runID, err)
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
			// container.log is internal, not indexed as a user-facing log type
			continue
		case name == "image-build.log":
			// image-build.log is already indexed by ensureImageForRun as soon
			// as the build finishes; re-indexing here would create a duplicate
			// log_files row for the same step.
			continue
		case workflowName != "" && strings.HasPrefix(base, workflowName+"-llm-"):
			// v2 workflow-prefixed LLM log: <workflow>-llm-<step>.log
			fileType = "llm"
			stepName = strings.TrimPrefix(base, workflowName+"-llm-")
		case workflowName != "" && strings.HasPrefix(base, workflowName+"-"):
			// v2 workflow-prefixed script log: <workflow>-<step>.log
			fileType = "script"
			stepName = strings.TrimPrefix(base, workflowName+"-")
		case strings.HasPrefix(name, "llm-"):
			// v1 legacy LLM log: llm-<step>.log
			fileType = "llm"
			stepName = strings.TrimPrefix(base, "llm-")
		default:
			// v1 legacy script log: <step>.log
			fileType = "script"
			stepName = base
		}

		info, _ := entry.Info()
		var fileSize int64
		if info != nil {
			fileSize = info.Size()
		}

		logEntry := &ports.LogFileEntry{
			RunID:     runID,
			StepName:  stepName,
			FileType:  fileType,
			FilePath:  filepath.Join(outputDir, name),
			FileSize:  fileSize,
			CreatedAt: now,
		}
		if err := s.logStore.SaveLogFile(ctx, logEntry); err != nil {
			log.Printf("run %s: failed to index log file %s: %v", runID, name, err)
		}
	}
}

func gitHEAD(dir string) string {
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// GetUsage returns aggregated token usage statistics for a project or globally.
func (s *ClocheServer) GetUsage(ctx context.Context, req *pb.GetUsageRequest) (*pb.GetUsageResponse, error) {
	q := ports.UsageQuery{
		ProjectDir: req.ProjectDir,
		AgentName:  req.AgentName,
	}
	if req.WindowSeconds > 0 {
		q.Since = time.Now().Add(-time.Duration(req.WindowSeconds) * time.Second)
		q.Until = time.Now()
	}

	summaries, err := s.store.QueryUsage(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("querying usage: %w", err)
	}

	resp := &pb.GetUsageResponse{}
	for _, s := range summaries {
		resp.Summaries = append(resp.Summaries, &pb.UsageSummary{
			AgentName:    s.AgentName,
			InputTokens:  s.InputTokens,
			OutputTokens: s.OutputTokens,
			TotalTokens:  s.TotalTokens,
			BurnRate:     s.BurnRate,
			InFlight:     s.InFlight,
		})
	}
	return resp, nil
}

// Console handles a bidirectional streaming RPC that starts an interactive
// container session and forwards I/O between the gRPC stream and the container.
func (s *ClocheServer) Console(stream pb.ClocheService_ConsoleServer) error {
	// First message must be ConsoleStart.
	in, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("receiving ConsoleStart: %w", err)
	}
	start := in.GetStart()
	if start == nil {
		return fmt.Errorf("first message must be ConsoleStart")
	}
	if s.container == nil {
		return fmt.Errorf("no container runtime configured")
	}

	projectDir := normalizeProjectDir(start.ProjectDir)
	if projectDir == "" {
		return fmt.Errorf("project_dir is required")
	}

	agentCmd := resolveConsoleAgentCommand(start.AgentCommand, projectDir)

	ctx := context.Background()
	image := s.projectImage(projectDir)

	// Rebuild image if the Dockerfile has changed.
	if ensurer, ok := s.container.(ports.ImageEnsurer); ok {
		if err := ensurer.EnsureImage(ctx, projectDir, images.Default(projectDir, image)); err != nil {
			return fmt.Errorf("ensuring image: %w", err)
		}
	}

	// Use a short random ID for the container name: console-<id>.
	shortID := domain.GenerateAttemptID()
	containerName := "console-" + shortID

	// The console works on the project as committed at HEAD (plus its
	// .clocheinclude files), like a run: the live tree is never copied in.
	consoleChildren, childErr := childRepoSeeds(projectDir)
	if childErr != nil {
		return fmt.Errorf("preparing console workspace: %w", childErr)
	}
	containerID, err := s.container.Start(ctx, ports.ContainerConfig{
		Image:       image,
		ProjectDir:  projectDir,
		SeedPush:    buildPushSeed(projectDir, captureRepoSeed(projectDir), consoleChildren),
		RunID:       containerName,
		Interactive: true,
		Cmd:         []string{agentCmd},
	})
	if err != nil {
		return fmt.Errorf("starting container: %w", err)
	}
	// Container is intentionally kept after the session ends (no Remove call).

	conn, err := s.container.Attach(ctx, containerID)
	if err != nil {
		return fmt.Errorf("attaching to container: %w", err)
	}

	var closeOnce sync.Once
	closeConn := func() { closeOnce.Do(func() { conn.Close() }) }
	defer closeConn()

	// Apply initial terminal size if provided.
	if start.Rows > 0 && start.Cols > 0 {
		if resizer, ok := s.container.(ports.TerminalResizer); ok {
			_ = resizer.ResizeTerminal(ctx, containerID, int(start.Rows), int(start.Cols))
		}
	}

	// Send ConsoleStarted with the container ID.
	if err := stream.Send(&pb.ConsoleOutput{
		Payload: &pb.ConsoleOutput_Started{
			Started: &pb.ConsoleStarted{ContainerId: containerID},
		},
	}); err != nil {
		return fmt.Errorf("sending ConsoleStarted: %w", err)
	}

	// Output pump: container stdout → gRPC stream.
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		buf := make([]byte, 4096)
		for {
			n, readErr := conn.Read(buf)
			if n > 0 {
				data := make([]byte, n)
				copy(data, buf[:n])
				if sendErr := stream.Send(&pb.ConsoleOutput{
					Payload: &pb.ConsoleOutput_Stdout{Stdout: data},
				}); sendErr != nil {
					return
				}
			}
			if readErr != nil {
				return
			}
		}
	}()

	// Input pump: gRPC stream → container stdin; resize events → ResizeTerminal.
	go func() {
		for {
			msg, recvErr := stream.Recv()
			if recvErr != nil {
				return
			}
			switch p := msg.Payload.(type) {
			case *pb.ConsoleInput_Stdin:
				if _, wErr := conn.Write(p.Stdin); wErr != nil {
					return
				}
			case *pb.ConsoleInput_Resize:
				if p.Resize != nil {
					if resizer, ok := s.container.(ports.TerminalResizer); ok {
						_ = resizer.ResizeTerminal(ctx, containerID, int(p.Resize.Rows), int(p.Resize.Cols))
					}
				}
			}
		}
	}()

	// Wait for container exit in a goroutine so we can also detect stream closure.
	waitDone := make(chan int, 1)
	go func() {
		code, waitErr := s.container.Wait(context.Background(), containerID)
		if waitErr != nil {
			code = -1
			log.Printf("console %s: waiting for container: %v", containerID, waitErr)
		}
		waitDone <- code
	}()

	var exitCode int
	select {
	case exitCode = <-waitDone:
		// Container exited — close conn so the output pump drains and exits.
		closeConn()
		<-outDone
	case <-stream.Context().Done():
		// Client disconnected — leave the container running per design.
		return nil
	case <-outDone:
		// Output pump exited (EOF or stream send error) — still wait for container exit.
		select {
		case exitCode = <-waitDone:
		case <-stream.Context().Done():
			return nil
		}
	}

	_ = stream.Send(&pb.ConsoleOutput{
		Payload: &pb.ConsoleOutput_Exited{
			Exited: &pb.ConsoleExited{ExitCode: int32(exitCode)},
		},
	})
	return nil
}

// resolveConsoleAgentCommand resolves the agent command for a console session.
// Resolution order: explicit flag → workflow config (container.agent_command)
// → CLOCHE_AGENT_COMMAND env → default "claude".
func resolveConsoleAgentCommand(flagCmd, projectDir string) string {
	if flagCmd != "" {
		return flagCmd
	}
	// Scan container workflow files for container.agent_command config.
	clochedir := filepath.Join(projectDir, ".cloche")
	scanDirs := []string{clochedir}
	if u := config.UserDir(projectDir); u != "" {
		scanDirs = append([]string{u}, scanDirs...) // user files override
	}
	for _, dir := range scanDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".cloche") || e.Name() == "host.cloche" {
				continue
			}
			data, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
			if readErr != nil {
				continue
			}
			wf, parseErr := dsl.ParseForContainer(string(data))
			if parseErr != nil {
				continue
			}
			if cmd := wf.Config["container.agent_command"]; cmd != "" {
				return cmd
			}
		}
	}
	if cmd, ok := os.LookupEnv("CLOCHE_AGENT_COMMAND"); ok && cmd != "" {
		return cmd
	}
	return "claude"
}

// GetContextKey retrieves a value from the per-attempt KV namespace.
func (s *ClocheServer) GetContextKey(ctx context.Context, req *pb.GetContextKeyRequest) (*pb.GetContextKeyResponse, error) {
	value, found, err := s.store.GetContextKey(ctx, req.TaskId, req.AttemptId, req.RunId, req.Key)
	if err != nil {
		return nil, err
	}
	return &pb.GetContextKeyResponse{Value: value, Found: found}, nil
}

// SetContextKey sets a value in the per-attempt KV namespace.
// Returns INVALID_ARGUMENT if len(value) > 1024. Larger payloads should be
// written to a host file under the run's temp_file_dir (which is bind-mounted
// into container steps) with the path stashed in KV.
func (s *ClocheServer) SetContextKey(ctx context.Context, req *pb.SetContextKeyRequest) (*pb.SetContextKeyResponse, error) {
	if len(req.Value) > 1024 {
		return nil, status.Errorf(codes.InvalidArgument, "value exceeds 1 KB limit (%d bytes); write large payloads to a host file under temp_file_dir and stash the path", len(req.Value))
	}
	if err := s.store.SetContextKey(ctx, req.TaskId, req.AttemptId, req.RunId, req.Key, req.Value); err != nil {
		return nil, err
	}
	return &pb.SetContextKeyResponse{}, nil
}

// ListContextKeys returns all keys in the per-attempt KV namespace.
func (s *ClocheServer) ListContextKeys(ctx context.Context, req *pb.ListContextKeysRequest) (*pb.ListContextKeysResponse, error) {
	keys, err := s.store.ListContextKeys(ctx, req.TaskId, req.AttemptId, req.RunId)
	if err != nil {
		return nil, err
	}
	return &pb.ListContextKeysResponse{Keys: keys}, nil
}

// stepInputStore returns the store's StepInputStore face, or nil when the
// configured store doesn't keep step inputs (e.g. test fakes).
func (s *ClocheServer) stepInputStore() ports.StepInputStore {
	if sis, ok := s.store.(ports.StepInputStore); ok {
		return sis
	}
	return nil
}

// recordStepInput persists the input a step is about to run with (see
// domain.StepInput). Best-effort: a failure is logged, never fatal to the
// step.
func (s *ClocheServer) recordStepInput(ctx context.Context, runID, stepName string, kind domain.StepInputKind, content string) {
	sis := s.stepInputStore()
	if sis == nil {
		return
	}
	err := sis.SaveStepInput(ctx, &domain.StepInput{RunID: runID, StepName: stepName, Kind: kind, Content: content})
	if err != nil {
		log.Printf("run %s: recording %s input for step %s: %v", runID, kind, stepName, err)
	}
}

// GetStepInputs returns the recorded inputs of one step, resolving req.Id
// through the same colon-delimited id grammar as logs and status; the step may
// be a call path (see domain.CallPathSep).
func (s *ClocheServer) GetStepInputs(ctx context.Context, req *pb.GetStepInputsRequest) (*pb.GetStepInputsResponse, error) {
	runID, stepName, err := s.resolveRunIDFromID(ctx, req.Id)
	if err != nil {
		return nil, status.Errorf(codes.NotFound, "%v", err)
	}
	if stepName == "" {
		return nil, status.Errorf(codes.InvalidArgument, "id %q does not name a step; use <attempt>:<workflow>:<step> or <task>:<attempt>:<workflow>:<step>", req.Id)
	}
	sis := s.stepInputStore()
	if sis == nil {
		return nil, status.Error(codes.Unimplemented, "step inputs are not stored by this daemon")
	}
	inputs, err := sis.ListStepInputs(ctx, runID, stepName)
	if err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		// A bare name that only called workflows ran (see domain.CallPathSep).
		calls, err := s.calledSteps(ctx, runID, stepName)
		if err != nil {
			return nil, err
		}
		if len(calls) > 1 {
			return nil, status.Errorf(codes.InvalidArgument, "step %q ran in several calls; name one of: %s", stepName, strings.Join(calls, ", "))
		}
		if len(calls) == 1 {
			stepName = calls[0]
			if inputs, err = sis.ListStepInputs(ctx, runID, stepName); err != nil {
				return nil, err
			}
		}
	}
	resp := &pb.GetStepInputsResponse{RunId: runID, StepName: stepName}
	for _, in := range inputs {
		resp.Inputs = append(resp.Inputs, &pb.StepInputEntry{
			Attempt:   int32(in.Attempt),
			Kind:      string(in.Kind),
			Content:   in.Content,
			CreatedAt: in.CreatedAt.Format(time.RFC3339),
		})
	}
	return resp, nil
}

// stuckContainerThreshold is how long a container must have been dead before
// the stuck workflow scanner declares the associated run stuck.
const stuckContainerThreshold = 90 * time.Second

// StartStuckWorkflowScanner starts a background goroutine that periodically
// detects workflows stuck in "running" state due to undetected container exits
// (e.g. when AttachOutput or Wait fail silently). Call once after the server
// is fully initialised. The goroutine runs until ctx is cancelled.
func (s *ClocheServer) StartStuckWorkflowScanner(ctx context.Context) {
	go s.runStuckWorkflowScanner(ctx)
}

func (s *ClocheServer) runStuckWorkflowScanner(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.scanAndResolveStuckWorkflows(ctx)
		}
	}
}

// scanAndResolveStuckWorkflows inspects every actively-tracked container. If a
// container has been dead longer than stuckContainerThreshold but its run is
// still "running" in the store, the run is marked failed and the project's
// orchestration loop is halted to prevent failure loops.
func (s *ClocheServer) scanAndResolveStuckWorkflows(ctx context.Context) {
	// Snapshot the run→container map under lock so we don't hold the lock
	// during slow Inspect/store calls.
	s.mu.Lock()
	tracked := make(map[string]string, len(s.runIDs))
	for runID, cid := range s.runIDs {
		tracked[runID] = cid
	}
	s.mu.Unlock()

	for runID, containerID := range tracked {
		status, err := s.container.Inspect(ctx, containerID)
		if err != nil {
			// Container no longer exists — check if the run is still stuck.
			run, rerr := s.store.GetRun(ctx, runID)
			if rerr != nil || run == nil || run.State != domain.RunStateRunning {
				continue
			}
			log.Printf("stuck workflow scanner: container %s not found for run %s; marking failed", containerID, runID)
			run.Fail("container not found; may have been removed unexpectedly")
			_ = s.store.UpdateRun(ctx, run)
			s.TriggerAttentionRefresh(run.ProjectDir)
			if s.logBroadcast != nil {
				s.logBroadcast.Finish(runID)
			}
			s.mu.Lock()
			delete(s.runIDs, runID)
			s.mu.Unlock()
			s.stopProjectLoop(run.ProjectDir, fmt.Sprintf("container not found for run %s", runID))
			continue
		}

		if status.Running {
			continue // Container is alive; nothing to do.
		}

		// Container is dead but trackRun hasn't cleaned up yet. Only intervene
		// if it has been dead long enough that normal cleanup should have finished.
		if status.FinishedAt.IsZero() || time.Since(status.FinishedAt) < stuckContainerThreshold {
			continue
		}

		run, rerr := s.store.GetRun(ctx, runID)
		if rerr != nil || run == nil || run.State != domain.RunStateRunning {
			continue
		}

		log.Printf("stuck workflow scanner: run %s stuck — container %s dead since %v (exit %d); marking failed",
			runID, containerID, status.FinishedAt.Format(time.RFC3339), status.ExitCode)
		run.Fail(fmt.Sprintf("container exited with code %d (%s ago) but workflow remained running",
			status.ExitCode, time.Since(status.FinishedAt).Round(time.Second)))
		_ = s.store.UpdateRun(ctx, run)
		s.TriggerAttentionRefresh(run.ProjectDir)
		if s.logBroadcast != nil {
			s.logBroadcast.Finish(runID)
		}
		s.mu.Lock()
		delete(s.runIDs, runID)
		s.mu.Unlock()
		s.stopProjectLoop(run.ProjectDir, fmt.Sprintf(
			"stuck workflow detected for run %s: container exited with code %d", runID, status.ExitCode))
	}
}

// DaemonStateSnapshot is a point-in-time view of the daemon's runtime state,
// returned by DaemonState and served at /debug/state on the debug HTTP server.
type DaemonStateSnapshot struct {
	GoroutineCount    int                      `json:"goroutine_count"`
	Goroutines        string                   `json:"goroutines"`
	ActiveRunIDs      []string                 `json:"active_run_ids"`
	ActiveLoops       []string                 `json:"active_loops"`
	ContainerSessions []docker.SessionSnapshot `json:"container_sessions"`
}

// DaemonState collects a runtime snapshot of the daemon for live introspection.
// It captures goroutine stacks, active run IDs, orchestration loops, and
// container session state without blocking any in-flight work.
func (s *ClocheServer) DaemonState() DaemonStateSnapshot {
	// Goroutine stacks — 64 KB is enough for most daemons; grows on overflow.
	buf := make([]byte, 64<<10)
	n := runtime.Stack(buf, true)

	s.mu.Lock()
	runIDs := make([]string, 0, len(s.runIDs))
	for id := range s.runIDs {
		runIDs = append(runIDs, id)
	}
	loops := make([]string, 0, len(s.loops))
	for dir := range s.loops {
		loops = append(loops, dir)
	}
	s.mu.Unlock()

	var sessions []docker.SessionSnapshot
	if s.pool != nil {
		sessions = s.pool.Snapshot()
	}

	return DaemonStateSnapshot{
		GoroutineCount:    runtime.NumGoroutine(),
		Goroutines:        string(buf[:n]),
		ActiveRunIDs:      runIDs,
		ActiveLoops:       loops,
		ContainerSessions: sessions,
	}
}

// SignalSubmitter accepts a signal for a project (signal.Dispatcher).
type SignalSubmitter interface {
	Submit(ctx context.Context, projectDir string, sig signal.Signal) (signal.Result, error)
}

// SetSignalSubmitter wires the dispatcher the daemon posts its own signals to.
func (s *ClocheServer) SetSignalSubmitter(sub SignalSubmitter) { s.signals = sub }

// signalRepeatFailure posts a signal when taskID's latest failed attempt makes
// it reach the repeat-failure threshold (the point "Needs you" flags it). Only
// the attempt that hits the threshold exactly signals, so later failures don't
// repeat it; a single failed run is never a signal. The key is the task id plus
// the failed step, so the handler files one "find out why" task per pair.
func (s *ClocheServer) signalRepeatFailure(projectDir, taskID string) {
	if s.signals == nil || taskID == "" {
		return
	}
	ctx := context.Background()
	threshold := attention.DefaultConfig().RepeatFailureThreshold
	if cfg, err := config.Load(projectDir); err == nil && cfg.Attention.RepeatFailureThreshold > 0 {
		threshold = cfg.Attention.RepeatFailureThreshold
	}
	runs, err := s.store.ListRunsByProject(ctx, projectDir, time.Time{})
	if err != nil {
		log.Printf("repeat-failure signal: listing runs for %s: %v", projectDir, err)
		return
	}
	streak := attention.TaskFailureStreak(runs, taskID)
	if streak.Count > 0 && streak.FailedStep == "" && s.loadAttemptSteps(ctx, runs, streak.LatestRunID) {
		streak = attention.TaskFailureStreak(runs, taskID)
	}
	sig, ok := repeatFailureSignal(taskID, streak, threshold)
	if !ok {
		return
	}
	if out := failedStepOutput(runs, streak); out != "" {
		sig.Evidence += fmt.Sprintf("\nLast %d lines of step %q output:\n%s", failureOutputLines, streak.FailedStep, out)
	}
	// A failing "find out why" task must not file another one about itself.
	// shortcut: matched by title, so a project handler that retitles tasks loses this; match the signal:cloche: label once runs carry labels.
	for _, r := range runs {
		if r.TaskID == taskID && strings.HasPrefix(r.TaskTitle, repeatFailureTitlePrefix) {
			return
		}
	}
	if _, err := s.signals.Submit(ctx, projectDir, sig); err != nil {
		log.Printf("repeat-failure signal: task %s: %v", taskID, err)
	}
}

// SignalRepeatFailure exposes signalRepeatFailure to out-of-package scenarios
// (features/), standing in for the loop's attempt-failed callback.
func (s *ClocheServer) SignalRepeatFailure(projectDir, taskID string) {
	s.signalRepeatFailure(projectDir, taskID)
}

// loadAttemptSteps fills StepExecutions from the capture store for hostID and
// its descendant runs in runs (run listings never carry steps). Only completed
// step rows count. Reports whether any steps were loaded.
func (s *ClocheServer) loadAttemptSteps(ctx context.Context, runs []*domain.Run, hostID string) bool {
	if s.captures == nil {
		return false
	}
	children := map[string][]*domain.Run{}
	for _, r := range runs {
		if r.ParentRunID != "" {
			children[r.ParentRunID] = append(children[r.ParentRunID], r)
		}
	}
	byID := map[string]*domain.Run{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	loaded := false
	seen := map[string]bool{}
	queue := []string{hostID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, c := range children[id] {
			queue = append(queue, c.ID)
		}
		r := byID[id]
		if r == nil || len(r.StepExecutions) > 0 {
			continue
		}
		caps, err := s.captures.GetCaptures(ctx, id)
		if err != nil {
			log.Printf("repeat-failure signal: loading captures for %s: %v", id, err)
			continue
		}
		for _, c := range caps {
			if c.Result != "" { // skip step_started rows
				r.StepExecutions = append(r.StepExecutions, c)
				loaded = true
			}
		}
	}
	return loaded
}

// failedStepForTask finds where the task's latest failed attempt failed, the
// same way the repeat-failure signal does: the deepest failed child run's
// step, else the host run's own. Empty strings when none was recorded.
func (s *ClocheServer) failedStepForTask(ctx context.Context, run *domain.Run) (step, runID string) {
	runs, err := s.store.ListRunsFiltered(ctx, domain.RunListFilter{TaskID: run.TaskID})
	if err != nil {
		// Best effort: the client falls back to the resolved run's own steps.
		return "", ""
	}
	streak := attention.TaskFailureStreak(runs, run.TaskID)
	if streak.Count > 0 && streak.FailedStep == "" && s.loadAttemptSteps(ctx, runs, streak.LatestRunID) {
		streak = attention.TaskFailureStreak(runs, run.TaskID)
	}
	return streak.FailedStep, streak.FailedRunID
}

// failureOutputLines is how much of a failing step's output is attached to a
// repeat-failure signal.
const failureOutputLines = 20

// failedStepOutput returns the tail of the output the streak's failing step
// left on disk, or "" when none was captured.
func failedStepOutput(runs []*domain.Run, st attention.FailureStreak) string {
	if st.FailedStep == "" {
		return ""
	}
	for _, r := range runs {
		if r.ID != st.FailedRunID {
			continue
		}
		var paths []string
		if p, ok := runStepLogPath(runLogDir(r, r.ProjectDir, r.ID), r.WorkflowName, "", st.FailedStep); ok {
			paths = append(paths, p)
		}
		if dir, name, ok := domain.StepLogDir(filepath.Join(r.ProjectDir, ".cloche", r.ID, "output"), st.FailedStep); ok {
			paths = append(paths, filepath.Join(dir, name+".log"))
		}
		for _, p := range paths {
			if data, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(data))) > 0 {
				return attention.TailLines(string(data), failureOutputLines)
			}
		}
	}
	return ""
}

const repeatFailureTitlePrefix = "Find out why task "

// repeatFailureSignal builds the signal for a streak, or false when the streak
// hasn't just reached threshold.
func repeatFailureSignal(taskID string, st attention.FailureStreak, threshold int) (signal.Signal, bool) {
	if st.Count != threshold {
		return signal.Signal{}, false
	}
	step := st.FailedStep
	if step == "" {
		step = "unknown"
	}
	evidence := fmt.Sprintf("Task %s has failed %d consecutive attempts; the latest failed at step %q (run %s).", taskID, st.Count, step, st.LatestRunID)
	if st.Error != "" {
		evidence += "\nError: " + st.Error
	}
	return signal.Signal{
		Source:   "cloche",
		Key:      taskID + ":" + step,
		Severity: signal.SeverityHigh,
		Title:    fmt.Sprintf(repeatFailureTitlePrefix+"%s keeps failing at step %s", taskID, step),
		Evidence: evidence,
	}, true
}

// workflowGitHistory resolves the clone depth for a container workflow from
// its <name>.cloche file (the user override directory's copy replaces the
// project's): "full" when any step asks for it, otherwise
// "shallow". An unreadable or unparsable file yields "shallow"; the run fails
// on the same error later, so no history is lost.
func workflowGitHistory(projectDir, workflowName string) string {
	path, _ := config.WorkflowPath(projectDir, config.UserDir(projectDir), workflowName)
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.GitHistoryShallow
	}
	wf, err := dsl.ParseForContainer(string(data))
	if err != nil {
		return domain.GitHistoryShallow
	}
	return wf.ResolveGitHistory()
}

// TrackContainerRun registers a running run's container and, optionally, the cancel
// func of its host context, exactly as StopRun later looks them up. It lets
// out-of-package scenarios (features/) stand in for the daemon's dispatch.
func (s *ClocheServer) TrackContainerRun(runID, containerID string, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if containerID != "" {
		s.runIDs[runID] = containerID
	}
	if cancel != nil {
		s.hostCancels[runID] = cancel
	}
}
