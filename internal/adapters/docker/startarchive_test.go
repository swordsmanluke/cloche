package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

type archiveEntry struct {
	hdr  tar.Header
	body string
}

func readArchive(t *testing.T, b []byte) map[string]archiveEntry {
	t.Helper()
	out := map[string]archiveEntry{}
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		require.NoError(t, err)
		data, _ := io.ReadAll(tr)
		out[h.Name] = archiveEntry{*h, string(data)}
	}
}

func fullStartInput(t *testing.T) startArchiveInput {
	t.Helper()
	proj, ext, stage := t.TempDir(), t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(proj, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(proj, "sub", "a.txt"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(proj, "run.sh"), []byte("#!/bin/sh"), 0o755))
	require.NoError(t, os.Chmod(filepath.Join(proj, "run.sh"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(proj, "skip.log"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ext, "mod.cloche"), []byte("m"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(stage, "main.go"), []byte("overridden"), 0o644))
	return startArchiveInput{
		ProjectDir: proj,
		Patterns:   []ignorePattern{{pattern: "*.log", matchBase: true}},
		StageDir:   stage,
		Manifest:   overridesManifest{Version: overridesManifestVersion, Files: map[string]string{"main.go": "sha256:x"}},
		ExtraDirs:  []ports.ExtraDir{{Src: ext, Dst: ".cloche/modules/ext"}},
		TaskID:     "task-1",
		Prompt:     "do it",
		AuthFiles:  map[string][]byte{".credentials.json": []byte(`{"tok":1}`)},
		ClaudeJSON: []byte(`{"ui":1}`),
	}
}

func TestBuildStartArchive_ContentsOwnersAndAuth(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, buildStartArchive(&buf, fullStartInput(t)))
	got := readArchive(t, buf.Bytes())

	assert.Equal(t, "#!/bin/sh", got["workspace/run.sh"].body, "project file present")
	assert.Equal(t, int64(0o755), got["workspace/run.sh"].hdr.Mode&0o777)
	assert.Equal(t, "a", got["workspace/sub/a.txt"].body)
	assert.NotContains(t, got, "workspace/skip.log", "ignored files stay out")
	assert.Equal(t, "m", got["workspace/.cloche/modules/ext/mod.cloche"].body, "external module dir")
	assert.Equal(t, "do it", got["workspace/.cloche/runs/task-1/prompt.txt"].body)
	assert.Equal(t, `{"tok":1}`, got["home/agent/.claude/.credentials.json"].body, "auth is a file in the archive")
	assert.Equal(t, `{"ui":1}`, got["home/agent/.claude.json"].body)

	man := got["etc/cloche/overrides.json"]
	assert.Contains(t, man.body, "main.go")
	assert.Zero(t, man.hdr.Uid, "manifest is root-owned so the agent cannot rewrite it")
	assert.Zero(t, man.hdr.Gid)
	assert.Equal(t, os.Getuid(), got["home/agent/.claude/.credentials.json"].hdr.Uid)

	for name := range got {
		assert.NotEqual(t, "workspace/", name, "the workspace dir itself is not re-stamped")
		assert.NotEqual(t, "home/agent/.claude/", name)
	}
}

func TestBuildStartArchive_OverridesWinOverProject(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, buildStartArchive(&buf, fullStartInput(t)))
	// Later entries overwrite earlier ones on extraction: the override entry
	// must come after the project's.
	tr := tar.NewReader(&buf)
	var bodies []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		if h.Name == "workspace/main.go" {
			b, _ := io.ReadAll(tr)
			bodies = append(bodies, string(b))
		}
	}
	assert.Equal(t, []string{"package main", "overridden"}, bodies)
}

func TestSendStartArchive_IssuesExactlyOneCopy(t *testing.T) {
	orig := dockerCopyArchive
	t.Cleanup(func() { dockerCopyArchive = orig })
	copies := 0
	var captured []byte
	dockerCopyArchive = func(ctx context.Context, id string, r io.Reader) error {
		copies++
		var err error
		captured, err = io.ReadAll(r)
		return err
	}
	require.NoError(t, sendStartArchive(context.Background(), "c1", fullStartInput(t)))
	assert.Equal(t, 1, copies)
	assert.Contains(t, readArchive(t, captured), "workspace/main.go")
}

func TestSendStartArchive_BuildErrorFailsTheCopy(t *testing.T) {
	orig := dockerCopyArchive
	t.Cleanup(func() { dockerCopyArchive = orig })
	dockerCopyArchive = func(ctx context.Context, id string, r io.Reader) error {
		_, err := io.Copy(io.Discard, r)
		return err
	}
	in := startArchiveInput{ProjectDir: filepath.Join(t.TempDir(), "missing")}
	err := sendStartArchive(context.Background(), "c1", in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "building start-up archive")
}

// symlinkCopyRuntime stands in for a container that wrote a symlink where the
// host expects a regular file: CopyFrom leaves a symlink at dst.
type symlinkCopyRuntime struct {
	ports.ContainerRuntime
	target string
}

func (r symlinkCopyRuntime) CopyFrom(ctx context.Context, id, src, dst string) error {
	_ = os.Remove(dst)
	return os.Symlink(r.target, dst)
}

func TestCopyWritableOut_RefusesContainerWrittenSymlink(t *testing.T) {
	host := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secret, []byte("host secret"), 0o600))
	sess := &ContainerSession{
		ContainerID:    "c1",
		locked:         &ports.LockedConfig{WritablePaths: []string{"notes.md"}},
		hostProjectDir: host,
	}
	err := copyWritableOut(context.Background(), symlinkCopyRuntime{target: secret}, sess)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing")
	_, statErr := os.Stat(filepath.Join(host, "notes.md"))
	assert.True(t, os.IsNotExist(statErr), "nothing was published")
}
