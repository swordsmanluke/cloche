package docker_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func skipIfNoDocker(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available, skipping integration test")
	}
}

// seededConfig commits a temp project holding testfile.txt and returns a config
// that seeds a container from that commit (CLOCHE-A236). It skips the test
// without Docker or cloche-base, which has the git the seed needs.
//
// Only a wrapped container can be seeded, so cmd must start with
// "cloche-agent".
func seededConfig(t *testing.T, cmd ...string) ports.ContainerConfig {
	t.Helper()
	skipIfNoDocker(t)
	const image = "cloche-base:latest"
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		t.Skip(image + " not available")
	}

	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "testfile.txt"), []byte("hello"), 0644))
	git("init", "-q", "-b", "master")
	git("add", "-A")
	git("commit", "-q", "-m", "base")

	return ports.ContainerConfig{
		Image:        image,
		WorkflowName: "test",
		ProjectDir:   dir,
		SeedPush:     &ports.PushSeed{RepoDir: dir, BaseSHA: git("rev-parse", "HEAD"), Branch: "master"},
		// Unique: the features suite runs these tests too, possibly at the
		// same time, and the run ID names the container.
		RunID: fmt.Sprintf("test-run-%d", time.Now().UnixNano()),
		Cmd:   cmd,
	}
}

func TestDockerRuntime_StartAndStop(t *testing.T) {
	// The egress proxy runs until it is signalled.
	cfg := seededConfig(t, "cloche-agent", "egress")

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	ctx := context.Background()
	containerID, err := rt.Start(ctx, cfg)
	require.NoError(t, err)
	assert.NotEmpty(t, containerID)
	defer rt.Remove(ctx, containerID)

	err = rt.Stop(ctx, containerID)
	assert.NoError(t, err)
}

func TestDockerRuntime_Wait(t *testing.T) {
	cfg := seededConfig(t, "cloche-agent", "--version")

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	ctx := context.Background()
	containerID, err := rt.Start(ctx, cfg)
	require.NoError(t, err)
	defer rt.Remove(ctx, containerID)

	exitCode, err := rt.Wait(ctx, containerID)
	require.NoError(t, err)
	assert.Equal(t, 0, exitCode)
}

func TestDockerRuntime_ContainerSize(t *testing.T) {
	cfg := seededConfig(t, "cloche-agent", "--version")

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	ctx := context.Background()
	containerID, err := rt.Start(ctx, cfg)
	require.NoError(t, err)
	defer rt.Remove(ctx, containerID)

	_, err = rt.Wait(ctx, containerID)
	require.NoError(t, err)

	size, err := rt.ContainerSize(ctx, containerID)
	require.NoError(t, err)
	assert.Greater(t, size, int64(0))
}

func TestDockerRuntime_FilesPresent(t *testing.T) {
	cfg := seededConfig(t, "cloche-agent", "--version")
	// An uncommitted edit: the container must hold the committed content.
	require.NoError(t, os.WriteFile(filepath.Join(cfg.ProjectDir, "testfile.txt"), []byte("uncommitted"), 0644))

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	ctx := context.Background()
	containerID, err := rt.Start(ctx, cfg)
	require.NoError(t, err)
	defer rt.Remove(ctx, containerID)

	exitCode, err := rt.Wait(ctx, containerID)
	require.NoError(t, err)
	require.Equal(t, 0, exitCode)

	// The test's own temp dir receives the copy, so it is checked to be a
	// regular file before it is read: the container wrote it.
	got := filepath.Join(t.TempDir(), "testfile.txt")
	require.NoError(t, rt.CopyFrom(ctx, containerID, "/workspace/testfile.txt", got))
	info, err := os.Lstat(got)
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular(), "testfile.txt from the container is not a regular file")
	content, err := os.ReadFile(got)
	require.NoError(t, err)
	require.Equal(t, "hello", string(content))
	t.Log("found the committed testfile.txt in /workspace")
}

// fakeDockerCLI puts a `docker` on PATH that runs script.
func fakeDockerCLI(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n"+script+"\n"), 0755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestContainerSize_IsTheWritableLayer(t *testing.T) {
	fakeDockerCLI(t, `case "$*" in *"{{.SizeRw}}"*) echo 4096 ;; *) echo 999999 ;; esac`)
	size, err := (&docker.Runtime{}).ContainerSize(context.Background(), "c1")
	require.NoError(t, err)
	assert.Equal(t, int64(4096), size)
}

func TestContainerLookups_TellGoneFromUnanswered(t *testing.T) {
	for stderr, gone := range map[string]bool{
		"Error: No such object: c1":                true,
		"error: no such object: c1":                true,
		"Cannot connect to the Docker daemon at x": false,
	} {
		fakeDockerCLI(t, "echo '"+stderr+"' >&2; exit 1")
		rt := &docker.Runtime{}
		_, sizeErr := rt.ContainerSize(context.Background(), "c1")
		_, inspectErr := rt.Inspect(context.Background(), "c1")
		for _, err := range []error{sizeErr, inspectErr} {
			require.Error(t, err)
			assert.Equal(t, gone, errors.Is(err, ports.ErrContainerNotFound), stderr)
		}
	}
}
