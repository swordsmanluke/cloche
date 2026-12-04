package grpc

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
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

// tarFSRuntime gives fakeAgentRuntime an in-memory filesystem per container
// and the tar/dir capabilities the workspace sync uses. CopyTarFrom names
// entries like `docker cp <id>:<src> -` does: "<base of src>/<rel>".
type tarFSRuntime struct {
	*fakeAgentRuntime
	fs      map[string]map[string]string // container -> absolute path -> contents
	failOp  string                       // "CopyTarFrom" | "CopyTarTo" | "EmptyDir" | "MatchDirOwner"
	ops     []string
	chowned []string
}

func newTarFSRuntime() *tarFSRuntime {
	rt := &tarFSRuntime{fakeAgentRuntime: newFakeAgentRuntime(), fs: map[string]map[string]string{}}
	rt.pool = docker.NewContainerPool(rt)
	return rt
}

func (r *tarFSRuntime) op(name string) error {
	r.ops = append(r.ops, name)
	if r.failOp == name {
		return fmt.Errorf("%s: forced failure", name)
	}
	return nil
}

func (r *tarFSRuntime) CopyTarFrom(_ context.Context, id, src string, w io.Writer) error {
	if err := r.op("CopyTarFrom"); err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	base := path.Base(src)
	if err := tw.WriteHeader(&tar.Header{Name: base + "/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		return err
	}
	for p, body := range r.fs[id] {
		rel, ok := strings.CutPrefix(p, src+"/")
		if !ok {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: base + "/" + rel, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, body); err != nil {
			return err
		}
	}
	return tw.Close()
}

func (r *tarFSRuntime) CopyTarTo(_ context.Context, id string, rd io.Reader, dst string) error {
	if err := r.op("CopyTarTo"); err != nil {
		return err
	}
	tr := tar.NewReader(rd)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg {
			r.fs[id][path.Join(dst, hdr.Name)] = string(body)
		}
	}
}

func (r *tarFSRuntime) EmptyDir(_ context.Context, id, dir string) error {
	if err := r.op("EmptyDir"); err != nil {
		return err
	}
	for p := range r.fs[id] {
		if strings.HasPrefix(p, dir+"/") {
			delete(r.fs[id], p)
		}
	}
	return nil
}

func (r *tarFSRuntime) MatchDirOwner(_ context.Context, id, dir string) error {
	if err := r.op("MatchDirOwner"); err != nil {
		return err
	}
	r.chowned = append(r.chowned, id+":"+dir)
	return nil
}

func TestPoolWorkspaceSyncer_CopiesEditsAndDeletions(t *testing.T) {
	rt := newTarFSRuntime()
	rt.fs["owner"] = map[string]string{"/workspace/new.txt": "new", "/workspace/sub/kept.go": "kept", "/etc/hosts": "owner"}
	rt.fs["target"] = map[string]string{"/workspace/README.md": "stale", "/workspace/sub/kept.go": "old", "/etc/hosts": "target"}

	require.NoError(t, NewWorkspaceSyncer(rt.pool).Sync(context.Background(), "owner", "target"))

	assert.Equal(t, map[string]string{
		"/workspace/new.txt":     "new",
		"/workspace/sub/kept.go": "kept",
		"/etc/hosts":             "target",
	}, rt.fs["target"], "the target's /workspace mirrors the owner's, deletions included; nothing outside it changes")
	assert.Equal(t, []string{"CopyTarFrom", "EmptyDir", "CopyTarTo", "MatchDirOwner"}, rt.ops)
	assert.Equal(t, []string{"target:/workspace"}, rt.chowned)
}

// A failed sync never touches the owner, and a failed read of the owner
// leaves the target as it was (it is emptied only once the archive exists).
func TestPoolWorkspaceSyncer_Failures(t *testing.T) {
	for _, op := range []string{"CopyTarFrom", "EmptyDir", "CopyTarTo", "MatchDirOwner"} {
		t.Run(op, func(t *testing.T) {
			rt := newTarFSRuntime()
			rt.failOp = op
			rt.fs["owner"] = map[string]string{"/workspace/a.txt": "a"}
			rt.fs["target"] = map[string]string{"/workspace/old.txt": "old"}

			err := NewWorkspaceSyncer(rt.pool).Sync(context.Background(), "owner", "target")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "workspace sync")
			assert.Contains(t, err.Error(), op+": forced failure")
			assert.Equal(t, map[string]string{"/workspace/a.txt": "a"}, rt.fs["owner"])
			if op == "CopyTarFrom" {
				assert.Equal(t, map[string]string{"/workspace/old.txt": "old"}, rt.fs["target"])
			}
		})
	}
}

func TestRebaseTar(t *testing.T) {
	build := func(hdrs ...*tar.Header) *bytes.Buffer {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, h := range hdrs {
			require.NoError(t, tw.WriteHeader(h))
			if h.Size > 0 {
				_, err := tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
				require.NoError(t, err)
			}
		}
		require.NoError(t, tw.Close())
		return &buf
	}

	var out bytes.Buffer
	require.NoError(t, rebaseTar(build(
		&tar.Header{Name: "workspace/", Typeflag: tar.TypeDir, Mode: 0o755},
		&tar.Header{Name: "workspace/a.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
		&tar.Header{Name: "workspace/b.txt", Typeflag: tar.TypeLink, Linkname: "workspace/a.txt"},
		&tar.Header{Name: "workspace/l", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		&tar.Header{Name: "workspace/sub/in", Typeflag: tar.TypeSymlink, Linkname: "../a.txt"},
		&tar.Header{Name: "workspace/sub/top", Typeflag: tar.TypeSymlink, Linkname: ".."},
		&tar.Header{Name: "workspace/sub/out", Typeflag: tar.TypeSymlink, Linkname: "../../etc/hostname"},
	), &out, "/workspace"))

	tr := tar.NewReader(&out)
	var got []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		got = append(got, hdr.Name+" -> "+hdr.Linkname)
	}
	assert.Equal(t, []string{
		"a.txt -> ", "b.txt -> a.txt", "l -> /etc/passwd",
		"sub/in -> ../a.txt", "sub/top -> ..", "sub/out -> /etc/hostname",
	}, got,
		"the top directory is dropped, names and hard links are rebased; symlinks inside /workspace are kept, "+
			"a relative one escaping it is made absolute because docker cp refuses to extract it")

	err := rebaseTar(build(&tar.Header{Name: "etc/passwd", Typeflag: tar.TypeReg, Mode: 0o644}), io.Discard, "/workspace")
	assert.ErrorContains(t, err, "outside workspace/")
}
