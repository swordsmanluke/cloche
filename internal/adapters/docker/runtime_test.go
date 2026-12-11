package docker_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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

func TestDockerRuntime_StartAndStop(t *testing.T) {
	skipIfNoDocker(t)

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))

	ctx := context.Background()
	containerID, err := rt.Start(ctx, ports.ContainerConfig{
		Image:        "alpine:latest",
		WorkflowName: "test",
		ProjectDir:   dir,
		RunID:        "test-run-1",
		Cmd:          []string{"sleep", "30"},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, containerID)
	defer rt.Remove(ctx, containerID)

	err = rt.Stop(ctx, containerID)
	assert.NoError(t, err)
}

func TestDockerRuntime_Wait(t *testing.T) {
	skipIfNoDocker(t)

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))

	ctx := context.Background()
	containerID, err := rt.Start(ctx, ports.ContainerConfig{
		Image:        "alpine:latest",
		WorkflowName: "test",
		ProjectDir:   dir,
		RunID:        "test-run-2",
		Cmd:          []string{"echo", "hello"},
	})
	require.NoError(t, err)
	defer rt.Remove(ctx, containerID)

	exitCode, err := rt.Wait(ctx, containerID)
	require.NoError(t, err)
	assert.Equal(t, 0, exitCode)
}

func TestDockerRuntime_ContainerSize(t *testing.T) {
	skipIfNoDocker(t)

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))

	ctx := context.Background()
	containerID, err := rt.Start(ctx, ports.ContainerConfig{
		Image:        "alpine:latest",
		WorkflowName: "test",
		ProjectDir:   dir,
		RunID:        "test-run-size",
		Cmd:          []string{"echo", "hello"},
	})
	require.NoError(t, err)
	defer rt.Remove(ctx, containerID)

	_, err = rt.Wait(ctx, containerID)
	require.NoError(t, err)

	size, err := rt.ContainerSize(ctx, containerID)
	require.NoError(t, err)
	assert.Greater(t, size, int64(0))
}

func TestDockerRuntime_FilesPresent(t *testing.T) {
	skipIfNoDocker(t)

	rt, err := docker.NewRuntime()
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "testfile.txt"), []byte("hello"), 0644))

	ctx := context.Background()
	// Run cat on the copied file to verify it exists in container
	containerID, err := rt.Start(ctx, ports.ContainerConfig{
		Image:        "alpine:latest",
		WorkflowName: "test",
		ProjectDir:   dir,
		RunID:        "test-run-3",
		Cmd:          []string{"cat", "/workspace/testfile.txt"},
	})
	require.NoError(t, err)
	defer rt.Remove(ctx, containerID)

	exitCode, err := rt.Wait(ctx, containerID)
	require.NoError(t, err)
	assert.Equal(t, 0, exitCode, "cat should succeed — file was copied into container")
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
