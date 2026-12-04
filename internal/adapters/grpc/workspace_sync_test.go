package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// The pool key format is shared by DaemonExecutor and the resume pre-start in
// server.go; a change here must keep both in step (they both call it).
func TestContainerPoolKey_Format(t *testing.T) {
	assert.Equal(t, "att1:dev-env:web", containerPoolKey("att1", "dev-env", "web"))

	att, cid, img := splitPoolKey(containerPoolKey("att1", "_default", "alpine:3.20"))
	assert.Equal(t, []string{"att1", "_default", "alpine:3.20"}, []string{att, cid, img},
		"a raw reference's own ':' stays in the image part")
}

func TestPoolImageName(t *testing.T) {
	assert.Equal(t, "web", poolImageName(ports.ImageSpec{Tag: "proj-web:latest", Name: "web"}))
	assert.Equal(t, "default", poolImageName(ports.ImageSpec{Tag: "proj:latest", Name: "default"}))
	assert.Equal(t, "alpine:3.20", poolImageName(ports.ImageSpec{Tag: "alpine:3.20"}), "raw reference")
}

func TestStepImageRef(t *testing.T) {
	wf := &domain.Workflow{Name: "dev", Location: domain.LocationContainer, Config: map[string]string{"container.image": "web"}}
	step := &domain.Step{Name: "s", Config: map[string]string{"container.image": "cli"}}
	all := map[string]*domain.Workflow{"dev": wf}

	assert.Equal(t, "cli", stepImageRef(wf, step, all), "step-level image overrides the workflow's")
	assert.Equal(t, "web", stepImageRef(wf, &domain.Step{Name: "t"}, all))
	assert.Equal(t, "web", stepImageRef(wf, nil, all))
}

// A workflow declaring only its container id keeps sharing the container of
// the workflows that declare the image (validation case (b)), unless they
// disagree.
func TestWorkflowImageRef_InheritsSiblingImage(t *testing.T) {
	cont := func(name string, cfg map[string]string) *domain.Workflow {
		return &domain.Workflow{Name: name, Location: domain.LocationContainer, Config: cfg}
	}
	idOnly := cont("review", map[string]string{"container.id": "env"})
	full := cont("develop", map[string]string{"container.id": "env", "container.image": "web"})
	other := cont("other", map[string]string{"container.id": "elsewhere", "container.image": "cli"})

	assert.Equal(t, "web", workflowImageRef(idOnly, map[string]*domain.Workflow{"review": idOnly, "develop": full, "other": other}))

	clash := cont("lint", map[string]string{"container.id": "env", "container.image": "cli"})
	assert.Equal(t, "", workflowImageRef(idOnly, map[string]*domain.Workflow{"review": idOnly, "develop": full, "lint": clash}),
		"siblings with different images leave the id-only workflow on the default image")
}

type failingWorkspaceSyncer struct{ calls int }

func (f *failingWorkspaceSyncer) Sync(context.Context, string, string) error {
	f.calls++
	return errors.New("copy failed")
}

// A failed sync fails the step and leaves the previous container the owner,
// so a later step back in that container needs no sync.
func TestDaemonExecutor_SyncFailureKeepsOwner(t *testing.T) {
	rt := newFakeAgentRuntime()
	rt.script("success", "success")
	syncer := &failingWorkspaceSyncer{}

	step := func(name, image string) *domain.Step {
		return &domain.Step{Name: name, Type: domain.StepTypeScript, Results: []string{"success"},
			Config: map[string]string{"run": "true", "container.image": image}}
	}
	wf := &domain.Workflow{
		Name: "develop", Location: domain.LocationContainer, Config: map[string]string{},
		Steps: map[string]*domain.Step{"a": step("a", "web:1"), "b": step("b", "cli:1"), "c": step("c", "web:1")},
	}
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool:            rt.pool,
		ProjectDir:      t.TempDir(),
		AttemptID:       "att-sync",
		Image:           "proj:latest",
		AllWFs:          map[string]*domain.Workflow{"develop": wf},
		WorkspaceSyncer: syncer,
	})
	defer de.Close(true)
	ctx := engine.WithWorkflow(context.Background(), wf)
	webKey := containerPoolKey("att-sync", "_default", "web:1")

	_, err := de.Execute(ctx, wf.Steps["a"])
	require.NoError(t, err)

	_, err = de.Execute(ctx, wf.Steps["b"])
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workspace sync")
	assert.Equal(t, 1, syncer.calls)
	assert.Equal(t, webKey, de.workspaceOwners["att-sync:_default"], "the owner is unchanged after a failed sync")

	_, err = de.Execute(ctx, wf.Steps["c"])
	require.NoError(t, err)
	assert.Equal(t, 1, syncer.calls, "a step in the owner's container needs no sync")
}
