package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// fakeImageKV is a map-backed stand-in for the run's KV store, fed to
// resolveImageTemplate and DaemonExecutor.imageKV in unit tests.
type fakeImageKV map[string]string

func (kv fakeImageKV) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := kv[key]
	return v, ok, nil
}

// failingImageKV is a KV whose every read fails.
type failingImageKV struct{}

func (failingImageKV) Get(context.Context, string) (string, bool, error) {
	return "", false, errors.New("database is locked")
}

func TestResolveImageTemplate(t *testing.T) {
	kv := fakeImageKV{"image": "web", "ver": "3.12"}
	cases := []struct {
		name, ref, want, wantErr string
	}{
		{name: "resolved key", ref: "{{ $image }}", want: "web"},
		{name: "no spaces", ref: "{{$image}}", want: "web"},
		{name: "inside a raw reference", ref: "python:{{ $ver }}-slim", want: "python:3.12-slim"},
		{name: "unset key", ref: "{{ $image }}", wantErr: `image "{{ $image }}": KV key "image" is not set`},
		{name: "first unset key named", ref: "{{ $image }}:{{ $tag }}", wantErr: `image "{{ $image }}:{{ $tag }}": KV key "tag" is not set`},
		{name: "plain name unchanged", ref: "web", want: "web"},
		{name: "raw reference unchanged", ref: "alpine:3.20", want: "alpine:3.20"},
		{name: "empty unchanged", ref: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var lookup ports.KVReader = kv
			if tc.name == "unset key" {
				lookup = fakeImageKV{}
			}
			got, err := resolveImageTemplate(context.Background(), tc.ref, lookup)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestResolveImageTemplate_NilKVReportsUnset(t *testing.T) {
	_, err := resolveImageTemplate(context.Background(), "{{ $image }}", nil)
	require.EqualError(t, err, `image "{{ $image }}": KV key "image" is not set`)

	got, err := resolveImageTemplate(context.Background(), "alpine:3.20", nil)
	require.NoError(t, err)
	assert.Equal(t, "alpine:3.20", got)
}

// A KV read failure is reported as such, not as an unset key.
func TestResolveImageTemplate_ReadErrorFails(t *testing.T) {
	_, err := resolveImageTemplate(context.Background(), "{{ $image }}", failingImageKV{})
	require.EqualError(t, err, `image "{{ $image }}": reading KV key "image": database is locked`)
}

func templatedImageWorkflow(stepImage string) *domain.Workflow {
	return &domain.Workflow{
		Name: "develop", Location: domain.LocationContainer,
		Config: map[string]string{"container.image": "{{ $image }}"},
		Steps: map[string]*domain.Step{"build": {
			Name: "build", Type: domain.StepTypeScript, Results: []string{"success"},
			Config: map[string]string{"run": "true", "container.image": stepImage},
		}},
	}
}

// An executor with no KV store fails a templated image closed: the step errors
// with the unset-key message and no container is started.
func TestDaemonExecutor_UnsetTemplatedImageFailsBeforeContainerStart(t *testing.T) {
	for _, tc := range []struct{ name, stepImage, want string }{
		{"workflow level", "", `image "{{ $image }}": KV key "image" is not set`},
		{"step level", "{{ $step_image }}", `image "{{ $step_image }}": KV key "step_image" is not set`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newFakeAgentRuntime()
			wf := templatedImageWorkflow(tc.stepImage)
			de := NewDaemonExecutor(DaemonExecutorConfig{
				Pool: rt.pool, ProjectDir: t.TempDir(), AttemptID: "att-tmpl", Image: "proj:latest",
				AllWFs: map[string]*domain.Workflow{"develop": wf},
			})
			defer de.Close(false)

			_, err := de.Execute(engine.WithWorkflow(context.Background(), wf), wf.Steps["build"])
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Zero(t, rt.n, "no container may start for an unresolved image")
		})
	}
}

// A resolved key selects the image: the step's pool key names the
// substituted reference, not the template.
func TestDaemonExecutor_TemplatedImageUsesResolvedRef(t *testing.T) {
	rt := newFakeAgentRuntime()
	rt.script("success", "success")
	wf := templatedImageWorkflow("")
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool: rt.pool, ProjectDir: t.TempDir(), AttemptID: "att-tmpl", Image: "proj:latest",
		AllWFs: map[string]*domain.Workflow{"develop": wf},
	})
	de.imageKV = fakeImageKV{"image": "alpine:3.20"}
	defer de.Close(true)

	_, err := de.Execute(engine.WithWorkflow(context.Background(), wf), wf.Steps["build"])
	require.NoError(t, err)
	assert.Equal(t, 1, rt.n)
	assert.Equal(t, containerPoolKey("att-tmpl", "_default", "alpine:3.20"), de.WorkspaceOwner("_default"))
}

// Integration: the executor reads templated images from the run's real KV
// store (SQLite), scoped to the task, attempt and host run where a host
// step's `cloche set` writes. A set key selects the image; an unset one
// fails the step before any container starts.
func TestDaemonExecutor_TemplatedImageFromRunKV(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	const taskID, attemptID, hostRunID = "task-kv", "att-kv", "host-run-kv"

	newExec := func(rt *fakeAgentRuntime, wf *domain.Workflow) *DaemonExecutor {
		de := NewDaemonExecutor(DaemonExecutorConfig{
			Pool: rt.pool, Store: store, ProjectDir: t.TempDir(),
			TaskID: taskID, AttemptID: attemptID, Image: "proj:latest",
			AllWFs: map[string]*domain.Workflow{"develop": wf},
		})
		de.SetHostExecutor(&host.Executor{HostRunID: hostRunID})
		return de
	}

	t.Run("unset key", func(t *testing.T) {
		rt := newFakeAgentRuntime()
		wf := templatedImageWorkflow("")
		de := newExec(rt, wf)
		defer de.Close(false)
		_, err := de.Execute(engine.WithWorkflow(ctx, wf), wf.Steps["build"])
		require.Error(t, err)
		assert.Contains(t, err.Error(), `image "{{ $image }}": KV key "image" is not set`)
		assert.Zero(t, rt.n)
	})

	// A step's own templated image selects only that step's container; the
	// workflow's other steps keep the default image.
	t.Run("step-level key", func(t *testing.T) {
		require.NoError(t, store.SetContextKey(ctx, taskID, attemptID, hostRunID, "step_image", "alpine:3.20"))
		wf := &domain.Workflow{
			Name: "develop", Location: domain.LocationContainer,
			Steps: map[string]*domain.Step{
				"prepare": {Name: "prepare", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}},
				"serve": {Name: "serve", Type: domain.StepTypeScript, Results: []string{"success"},
					Config: map[string]string{"run": "true", "container.image": "{{ $step_image }}"}},
			},
		}
		for step, wantImage := range map[string]string{"prepare": "default", "serve": "alpine:3.20"} {
			rt := newFakeAgentRuntime()
			rt.script("success", "success")
			de := newExec(rt, wf)
			_, err := de.Execute(engine.WithWorkflow(ctx, wf), wf.Steps[step])
			require.NoError(t, err, step)
			assert.Equal(t, containerPoolKey(attemptID, "_default", wantImage), de.WorkspaceOwner("_default"), step)
			de.Close(true)
		}
	})

	t.Run("set key", func(t *testing.T) {
		require.NoError(t, store.SetContextKey(ctx, taskID, attemptID, hostRunID, "image", "alpine:3.20"))
		rt := newFakeAgentRuntime()
		rt.script("success", "success")
		wf := templatedImageWorkflow("")
		de := newExec(rt, wf)
		defer de.Close(true)
		_, err := de.Execute(engine.WithWorkflow(ctx, wf), wf.Steps["build"])
		require.NoError(t, err)
		assert.Equal(t, 1, rt.n)
		assert.Equal(t, containerPoolKey(attemptID, "_default", "alpine:3.20"), de.WorkspaceOwner("_default"))
	})
}
