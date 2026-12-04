package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
)

// fakeImageKV is a map-backed stand-in for the run's KV store, fed to
// resolveImageTemplate and DaemonExecutor.imageKV in tests.
type fakeImageKV map[string]string

func (kv fakeImageKV) get(key string) (string, bool) {
	v, ok := kv[key]
	return v, ok
}

func TestResolveImageTemplate(t *testing.T) {
	kv := fakeImageKV{"image": "web", "ver": "3.12"}.get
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
			lookup := kv
			if tc.name == "unset key" {
				lookup = fakeImageKV{}.get
			}
			got, err := resolveImageTemplate(tc.ref, lookup)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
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

// The production executor fails a templated image closed: the step errors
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
	de.imageKV = fakeImageKV{"image": "alpine:3.20"}.get
	defer de.Close(true)

	_, err := de.Execute(engine.WithWorkflow(context.Background(), wf), wf.Steps["build"])
	require.NoError(t, err)
	assert.Equal(t, 1, rt.n)
	assert.Equal(t, containerPoolKey("att-tmpl", "_default", "alpine:3.20"), de.WorkspaceOwner("_default"))
}
