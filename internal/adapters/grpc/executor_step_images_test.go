package grpc

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// imageLog is the ordered record of container starts, step dispatches and
// workspace syncs a step-image scenario shares between its fakes.
type imageLog struct {
	mu     sync.Mutex
	images map[string]string // container id -> image it started from
	order  []string          // container ids in start order
	steps  []imageStepEvent  // dispatches and syncs, in order
}

type imageStepEvent struct {
	step      string // "" for a sync
	container string
	resume    bool
	sync      string // "ownerImage>targetImage" for a sync
}

func (l *imageLog) add(e imageStepEvent) { l.mu.Lock(); l.steps = append(l.steps, e); l.mu.Unlock() }

// containerOf is the container that ran step.
func (l *imageLog) containerOf(step string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.steps {
		if e.step == step {
			return e.container
		}
	}
	return ""
}

// syncsBefore maps each step that a sync directly preceded to its direction.
func (l *imageLog) syncsBefore() map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]string{}
	pending := ""
	for _, e := range l.steps {
		if e.step == "" {
			pending = e.sync
		} else if pending != "" {
			out[e.step], pending = pending, ""
		}
	}
	return out
}

// imageRuntime is a fake agent that records which image each container started
// from and answers every step with success.
type imageRuntime struct {
	*fakeAgentRuntime
	log *imageLog
}

func newImageRuntime() *imageRuntime {
	rt := &imageRuntime{fakeAgentRuntime: newFakeAgentRuntime(), log: &imageLog{images: map[string]string{}}}
	rt.pool = docker.NewContainerPool(rt)
	return rt
}

func (r *imageRuntime) Start(_ context.Context, cfg ports.ContainerConfig) (string, error) {
	r.log.mu.Lock()
	id := fmt.Sprintf("img-container-%d", len(r.log.order)+1)
	r.log.images[id] = cfg.Image
	r.log.order = append(r.log.order, id)
	r.log.mu.Unlock()
	r.fakeAgentRuntime.mu.Lock()
	r.stops[id] = make(chan struct{})
	r.fakeAgentRuntime.mu.Unlock()
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		r.log.add(imageStepEvent{step: es.StepName, container: id, resume: es.Resume})
		go r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: "success"})
		return nil
	})
	return id, nil
}

// spySyncer records each sync, given container ids, as "ownerImage>targetImage"
// and copies nothing.
type spySyncer struct{ log *imageLog }

func (s spySyncer) Sync(_ context.Context, owner, target string) error {
	s.log.mu.Lock()
	dir := s.log.images[owner] + ">" + s.log.images[target]
	s.log.mu.Unlock()
	s.log.add(imageStepEvent{sync: dir})
	return nil
}

// imageWorkflow is a container workflow whose steps run in order; each step is
// "name@image" (the image is the step's container { image }).
func imageWorkflow(name, containerID, image string, prompt bool, steps ...string) *domain.Workflow {
	cfg := map[string]string{"container.image": image}
	if containerID != "" {
		cfg["container.id"] = containerID
	}
	wf := &domain.Workflow{Name: name, Location: domain.LocationContainer, Config: cfg, Steps: map[string]*domain.Step{}}
	for i, spec := range steps {
		stepName, stepImage, _ := strings.Cut(spec, "@")
		step := &domain.Step{Name: stepName, Type: domain.StepTypeScript, Results: []string{"success"},
			Config: map[string]string{"run": "true"}}
		if prompt {
			step.Type, step.Config = domain.StepTypeAgent, map[string]string{"prompt": "do " + stepName}
		}
		if stepImage != "" {
			step.Config["container.image"] = stepImage
		}
		wf.Steps[stepName] = step
		next := domain.StepDone
		if i+1 < len(steps) {
			next, _, _ = strings.Cut(steps[i+1], "@")
		}
		wf.Wiring = append(wf.Wiring, domain.Wire{From: stepName, Result: "success", To: next})
	}
	wf.EntryStep, _, _ = strings.Cut(steps[0], "@")
	return wf
}

func newImageExecutor(t *testing.T, rt *imageRuntime, resume bool, wfs ...*domain.Workflow) *DaemonExecutor {
	t.Helper()
	all := map[string]*domain.Workflow{}
	for _, wf := range wfs {
		all[wf.Name] = wf
	}
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool: rt.pool, ProjectDir: t.TempDir(), AttemptID: "att-img", Image: "proj:latest",
		AllWFs: all, ResumeMode: resume, WorkspaceSyncer: spySyncer{rt.log},
	})
	t.Cleanup(func() { de.Close(true) })
	return de
}

// A step's container { image } gets one container per image and attempt; the
// workspace is copied only when consecutive steps switch images.
func TestDaemonExecutor_StepImagesGetOneContainerEachAndSyncOnSwitch(t *testing.T) {
	cases := []struct {
		name           string
		steps          []string
		wantContainers int
		wantSyncs      map[string]string // step -> "owner>target" image sync before it
	}{
		{"alternating images", []string{"a@web:1", "b@cli:1", "c@web:1", "d@cli:1"}, 2,
			map[string]string{"b": "web:1>cli:1", "c": "cli:1>web:1", "d": "web:1>cli:1"}},
		{"consecutive steps on one image", []string{"a@web:1", "b@web:1", "c@cli:1", "d@cli:1", "e@web:1"}, 2,
			map[string]string{"c": "web:1>cli:1", "e": "cli:1>web:1"}},
		{"a step without an image uses the workflow's", []string{"a", "b@cli:1", "c"}, 2,
			map[string]string{"b": "web:1>cli:1", "c": "cli:1>web:1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := newImageRuntime()
			wf := imageWorkflow("develop", "", "web:1", false, tc.steps...)
			de := newImageExecutor(t, rt, false, wf)

			run, err := engine.New(de).Run(context.Background(), wf)
			require.NoError(t, err)
			require.Equal(t, domain.RunStateSucceeded, run.State)

			assert.Len(t, rt.log.order, tc.wantContainers)
			for _, spec := range tc.steps {
				step, image, _ := strings.Cut(spec, "@")
				if image == "" {
					image = "web:1"
				}
				container := rt.log.containerOf(step)
				assert.Equal(t, image, rt.log.images[container], "step %s runs in a container of its image", step)
			}
			assert.Equal(t, tc.wantSyncs, rt.log.syncsBefore())
			// The sync targets the container the step then runs in.
			for step, dir := range tc.wantSyncs {
				_, to, _ := strings.Cut(dir, ">")
				assert.Equal(t, to, rt.log.images[rt.log.containerOf(step)], step)
			}
		})
	}
}

// Workflows declaring the same container id and image share one container.
func TestDaemonExecutor_WorkflowsSharingAContainerIDAndImageShareIt(t *testing.T) {
	rt := newImageRuntime()
	first := imageWorkflow("first", "shared", "web:1", false, "one")
	second := imageWorkflow("second", "shared", "web:1", false, "two")
	de := newImageExecutor(t, rt, false, first, second)

	for _, wf := range []*domain.Workflow{first, second} {
		run, err := engine.New(de).Run(context.Background(), wf)
		require.NoError(t, err)
		require.Equal(t, domain.RunStateSucceeded, run.State)
	}

	assert.Len(t, rt.log.order, 1)
	assert.Equal(t, rt.log.containerOf("one"), rt.log.containerOf("two"))
}

// A prompt step in a new container does not continue the previous step's agent
// session, which lives in the other container.
func TestDaemonExecutor_PromptStepInANewContainerStartsAFreshSession(t *testing.T) {
	rt := newImageRuntime()
	wf := imageWorkflow("develop", "", "web:1", true, "plan@web:1", "build@cli:1", "review@cli:1")
	de := newImageExecutor(t, rt, true, wf)

	run, err := engine.New(de).Run(context.Background(), wf)
	require.NoError(t, err)
	require.Equal(t, domain.RunStateSucceeded, run.State)

	resume := map[string]bool{}
	for _, e := range rt.log.steps {
		if e.step != "" {
			resume[e.step] = e.resume
		}
	}
	assert.True(t, resume["plan"], "the scenario needs a session to carry over")
	assert.False(t, resume["build"], "new container, new session")
	assert.True(t, resume["review"], "same container continues its own session")
}

// The results of a run whose last step ran in another image come from that
// container: it is the workspace owner after the sync.
func TestDaemonExecutor_ExtractsFromTheFinalWorkspaceOwner(t *testing.T) {
	rt := newImageRuntime()
	dir := t.TempDir()
	initGitRepo(t, dir)
	gitCmd(t, dir, "branch", "-M", "main")
	develop := imageWorkflow("develop", "", "web:1", false, "a@web:1", "b@cli:1")
	mainWF := &domain.Workflow{
		Name: "main", Location: domain.LocationHost, EntryStep: "develop",
		Steps: map[string]*domain.Step{"develop": {Name: "develop", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
			Config: map[string]string{"workflow_name": "develop"}}},
		Wiring: []domain.Wire{{From: "develop", Result: "success", To: domain.StepDone}, {From: "develop", Result: "fail", To: domain.StepAbort}},
	}
	var extracted []string
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool: rt.pool, ProjectDir: dir, TaskID: "t1", AttemptID: "att-img", Image: "proj:latest",
		AllWFs:          map[string]*domain.Workflow{"main": mainWF, "develop": develop},
		WorkspaceSyncer: spySyncer{rt.log},
		ContainerSeed:   RepoSeed{SHA: gitHEAD(dir), Branch: "main"},
		ExtractResults: func(_ context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			extracted = append(extracted, opts.ContainerID)
			return docker.ExtractResult{}, nil
		},
	})
	defer de.Close(true)

	run, err := engine.New(de).Run(context.Background(), mainWF)
	require.NoError(t, err)
	require.Equal(t, domain.RunStateSucceeded, run.State)

	assert.Equal(t, map[string]string{"b": "web:1>cli:1"}, rt.log.syncsBefore())
	assert.Equal(t, []string{rt.log.containerOf("b")}, extracted, "one extraction, from the container that ran the last step")
}

// A resumed run starts the container of the resume step's image before the
// engine runs, and that step uses it instead of starting a second one.
func TestResumedRun_ReusesThePreStartedContainerOfTheStepsImage(t *testing.T) {
	rt := newImageRuntime()
	wf := imageWorkflow("develop", "", "web:1", false, "a@web:1", "b@cli:1")
	srv := newResumeForkServer(rt, rt.pool)
	run := domain.NewRun("develop-resumed", "develop")
	run.ProjectDir, run.AttemptID = t.TempDir(), "att-resume"
	run.Start()

	srv.runResumedContainerWorkflow(run, wf, map[string]*domain.Workflow{"develop": wf},
		map[string]string{"a": "success"}, "cli:1", "cli:1", nil, "", nil)

	require.Len(t, rt.log.order, 1, "no second container for the step's image")
	assert.Equal(t, "cli:1", rt.log.images[rt.log.order[0]])
	assert.Equal(t, rt.log.order[0], rt.log.containerOf("b"))
	assert.Empty(t, rt.log.containerOf("a"), "the step that already succeeded does not run again")
}
