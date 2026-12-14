package grpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"strings"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// stepScope is what a workflow step with `repos` gives its sub-workflow, and
// everything beneath it, in place of the attempt's selection.
type stepScope struct {
	sel *config.RepoSelection
	// containerSuffix is appended to every container id used in the scope, so
	// its containers (and their extraction branches) are never shared with a
	// different selection or with a step that has no `repos`.
	containerSuffix string
	repos           []string // the step's list
	// Set by seedStepScope for a container dispatch.
	seed      stepSeed
	recordKey string
	record    stepRecord
	// resumed is set when the seed is the one a resumed run recorded.
	resumed bool
	// parent is the container workflow that dispatched the step; nil for a
	// host workflow (step_container.go).
	parent *containerParent
}

// stepSeed is the commits a scope's containers are seeded with.
type stepSeed struct {
	root     RepoSeed
	children []ChildRepoSeed
}

type stepScopeKey struct{}

func withStepScope(ctx context.Context, scope *stepScope) context.Context {
	if scope == nil {
		return ctx
	}
	return context.WithValue(ctx, stepScopeKey{}, scope)
}

func stepScopeFrom(ctx context.Context) *stepScope {
	scope, _ := ctx.Value(stepScopeKey{}).(*stepScope)
	return scope
}

// scopedExecutor runs a sub-workflow's steps inside scope. The scope is set on
// every step rather than only on the context handed to the engine, because the
// engine runs the fail wiring of a cancelled workflow on a fresh context.
type scopedExecutor struct {
	*DaemonExecutor
	scope *stepScope
}

func (e scopedExecutor) Execute(ctx context.Context, step *domain.Step) (domain.StepResult, error) {
	return e.DaemonExecutor.Execute(withStepScope(ctx, e.scope), step)
}

// subWorkflowExecutor is the executor a sub-workflow dispatched under ctx runs on.
func (d *DaemonExecutor) subWorkflowExecutor(ctx context.Context) engine.StepExecutor {
	if scope := stepScopeFrom(ctx); scope != nil {
		return scopedExecutor{d, scope}
	}
	return d
}

// newStepScope resolves a workflow step's `repos` list. The list is exact: it
// is not merged with the run's selection.
func (d *DaemonExecutor) newStepScope(repos []string) (*stepScope, error) {
	sel, err := d.stepSelection(repos)
	if err != nil {
		return nil, err
	}
	return &stepScope{sel: sel, repos: repos, containerSuffix: "-repos-" + selectionDigest(sel)}, nil
}

func (d *DaemonExecutor) stepSelection(repos []string) (*config.RepoSelection, error) {
	cfg, err := config.Load(d.projectDir)
	if err != nil {
		return nil, fmt.Errorf("loading config to resolve the step's repos: %w", err)
	}
	return cfg.SelectRepositories(d.projectDir, repos)
}

// selectionDigest identifies everything a selection puts into a container: the
// tree, the extraction set and the environment that describes them.
func selectionDigest(sel *config.RepoSelection) string {
	var b strings.Builder
	for _, r := range sel.Extract {
		fmt.Fprintf(&b, "extract %q %q\n", r.Name, sel.PathSet[r.Name])
	}
	fmt.Fprintf(&b, "copy %q\nenv %q\n", sel.CopyNames(), sel.EnvNames())
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:6])
}

// seedDigest identifies the commits a container of sel is seeded with, so a
// container is never reused once the work it should start from has moved.
func seedDigest(sel *config.RepoSelection, seed stepSeed) string {
	var b strings.Builder
	fmt.Fprintf(&b, "root %s\n", seed.root.SHA)
	for _, c := range filterChildSeeds(seed.children, sel.CopyNames()) {
		fmt.Fprintf(&b, "%q %s\n", c.Name, c.Seed.SHA)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:4])
}

// repoSelectionFor resolves the repos containers started under ctx hold and
// extract to: the enclosing step's `repos`, else the attempt's selection.
func (d *DaemonExecutor) repoSelectionFor(ctx context.Context) (*config.RepoSelection, error) {
	if scope := stepScopeFrom(ctx); scope != nil {
		return scope.sel, nil
	}
	return d.attemptRepoSelection(ctx)
}

// containerIDFor is the container id wf's steps run under in ctx. It names the
// pool key, workspace and result branch. Empty for a host workflow.
func (d *DaemonExecutor) containerIDFor(ctx context.Context, wf *domain.Workflow) string {
	id := wf.ContainerID()
	if id != "" {
		if lane := laneFrom(ctx); lane > 0 {
			id = fmt.Sprintf("%s-call%d", id, lane+1)
		}
	}
	if scope := stepScopeFrom(ctx); scope != nil && id != "" {
		return id + scope.containerSuffix
	}
	return id
}

// seedFor is pushSeedFor with the enclosing step's seed, when there is one.
func (d *DaemonExecutor) seedFor(ctx context.Context, wf *domain.Workflow, sel *config.RepoSelection) *ports.PushSeed {
	if scope := stepScopeFrom(ctx); scope != nil {
		return buildPushSeed(d.projectDir, scope.seed.root, filterChildSeeds(scope.seed.children, sel.CopyNames()))
	}
	return d.pushSeedFor(wf, sel)
}

// repoFailed fails a workflow step that cannot be given its repos: the reason
// goes to the step log and the repo_error key, and the step takes its own fail
// wiring.
func (d *DaemonExecutor) repoFailed(ctx context.Context, step *domain.Step, err error) domain.StepResult {
	log.Printf("daemon executor: step %q: %v", step.Name, err)
	if d.store != nil && d.taskID != "" {
		if kvErr := d.store.SetContextKey(ctx, d.taskID, d.attemptID, d.kvRunID(), domain.RepoErrorKey, err.Error()); kvErr != nil {
			log.Printf("daemon executor: step %q: recording the failure reason: %v", step.Name, kvErr)
		}
	}
	d.appendStepLog(engine.StepID(ctx, step.Name), err.Error())
	return domain.StepResult{Result: "fail"}
}

type laneKey struct{}

// withLane marks ctx as running in the given parallel-call lane (see
// claimLane).
func withLane(ctx context.Context, lane int) context.Context {
	return context.WithValue(ctx, laneKey{}, lane)
}

func laneFrom(ctx context.Context) int {
	lane, _ := ctx.Value(laneKey{}).(int)
	return lane
}
