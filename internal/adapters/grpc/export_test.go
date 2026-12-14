package grpc

import (
	"context"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/logstream"
	rpcgrpc "google.golang.org/grpc"
)

// SplitIntoChunks exposes splitIntoChunks for testing.
func SplitIntoChunks(content string, maxSize int) []string {
	return splitIntoChunks(content, maxSize)
}

// SendContentChunked exposes sendContentChunked for testing.
func SendContentChunked(stream rpcgrpc.ServerStreamingServer[pb.LogEntry], entryType, stepName, result, timestamp, content string) error {
	return sendContentChunked(stream, entryType, stepName, result, timestamp, content)
}

// MaxLogChunkSize exposes maxLogChunkSize for testing.
const MaxLogChunkSize = maxLogChunkSize

// AddActiveRun registers a fake active container run for testing.
func (s *ClocheServer) AddActiveRun(runID, containerID string) {
	s.mu.Lock()
	s.runIDs[runID] = containerID
	s.mu.Unlock()
}

// RegisterAttemptCancel registers a cancel func for a loop-dispatched
// attempt, as createPhaseLoop's mainFn does.
func (s *ClocheServer) RegisterAttemptCancel(attemptID string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.attemptCancels[attemptID] = cancel
	s.mu.Unlock()
}

// RegisterContainerRun registers a container-to-run mapping for testing.
// This simulates what launchAndTrack does after starting a container.
func (s *ClocheServer) RegisterContainerRun(containerID, runID string) {
	s.mu.Lock()
	s.containerRun[containerID] = runID
	s.mu.Unlock()
}

// AddActiveHostRun registers a fake active host run cancel function for testing.
func (s *ClocheServer) AddActiveHostRun(runID string, cancelFn context.CancelFunc) {
	s.mu.Lock()
	s.hostCancels[runID] = cancelFn
	s.mu.Unlock()
}

// HasActiveHostRun reports whether a host run's goroutine is still registered.
func (s *ClocheServer) HasActiveHostRun(runID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.hostCancels[runID]
	return ok
}

// ResolveRunIDFromID exposes resolveRunIDFromID for testing.
func (s *ClocheServer) ResolveRunIDFromID(ctx context.Context, id string) (string, string, error) {
	return s.resolveRunIDFromID(ctx, id)
}

// ResolveResumeTarget exposes resolveResumeTarget for testing.
func (s *ClocheServer) ResolveResumeTarget(ctx context.Context, id string) (string, error) {
	return s.resolveResumeTarget(ctx, id)
}

// PickFailedRun exposes pickFailedRun for testing.
func PickFailedRun(runs []*domain.Run) (string, error) {
	return pickFailedRun(runs)
}

// RegisterLoop registers a host.Loop for the given project directory so that
// haltProjectLoop can find it during tests.
func (s *ClocheServer) RegisterLoop(projectDir string, loop *host.Loop) {
	s.mu.Lock()
	s.loops[projectDir] = loop
	s.mu.Unlock()
}

// ScanAndResolveStuckWorkflows exposes scanAndResolveStuckWorkflows for testing.
func (s *ClocheServer) ScanAndResolveStuckWorkflows(ctx context.Context) {
	s.scanAndResolveStuckWorkflows(ctx)
}

// TrackRun exposes trackRun for testing.
func (s *ClocheServer) TrackRun(runID, containerID, projectDir, workflowName string, keepContainer bool) {
	s.trackRun(runID, containerID, projectDir, workflowName, keepContainer)
}

// AgentNameForStep exposes agentNameForStep for testing.
func AgentNameForStep(projectDir, workflowName, stepName string) string {
	return agentNameForStep(projectDir, workflowName, stepName)
}

// SaveBroadcasterHistory exposes saveBroadcasterHistory for testing.
func (s *ClocheServer) SaveBroadcasterHistory(runID string, history []logstream.LogLine, outputDst, workflowName string) {
	s.saveBroadcasterHistory(runID, history, outputDst, workflowName)
}

// SetExtractResultsFn overrides the extraction function for testing.
func (s *ClocheServer) SetExtractResultsFn(fn func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error)) {
	s.extractResultsFn = fn
}

// SetExtractWorktree records a run's result branch, as launchAndTrack does.
func (s *ClocheServer) SetExtractWorktree(runID, branch string) {
	s.mu.Lock()
	s.extractWorktrees[runID] = docker.ExtractWorktree{Branch: branch}
	s.mu.Unlock()
}

// SetPrepareWorktreeFn overrides the worktree-preparation function for testing.
func (s *ClocheServer) SetPrepareWorktreeFn(fn func(ctx context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error)) {
	s.prepareBranchFn = fn
}

// LoopIsSubpath exposes loopIsSubpath for testing.
func LoopIsSubpath(parent, child string) bool {
	return loopIsSubpath(parent, child)
}

// ActiveLoopDirs returns the set of project directories that currently have
// active loops registered. Used in tests to verify deduplication behaviour.
func (s *ClocheServer) ActiveLoopDirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	dirs := make([]string, 0, len(s.loops))
	for d := range s.loops {
		dirs = append(dirs, d)
	}
	return dirs
}
