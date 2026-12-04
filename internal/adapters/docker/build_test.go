package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// defaultSpec is the build spec of a project's default image
// (.cloche/Dockerfile, project root as context) tagged image.
func defaultSpec(dir, image string) ports.ImageSpec {
	return ports.ImageSpec{Tag: image, Name: "default", Dockerfile: filepath.Join(dir, ".cloche", "Dockerfile"), Context: dir}
}

func TestHashBytes(t *testing.T) {
	h1 := hashBytes([]byte("hello"))
	h2 := hashBytes([]byte("hello"))
	h3 := hashBytes([]byte("world"))

	assert.Equal(t, h1, h2, "same input should produce same hash")
	assert.NotEqual(t, h1, h3, "different input should produce different hash")
	assert.Len(t, h1, 64, "SHA-256 hex digest should be 64 chars")
}

func TestEnsureImage_NoDockerfile(t *testing.T) {
	rt := &Runtime{}
	dir := t.TempDir()

	// No .cloche/Dockerfile — should succeed (nothing to validate)
	err := rt.EnsureImage(context.Background(), dir, defaultSpec(dir, "test-image:latest"))
	assert.NoError(t, err)
}

func TestImageLabel_NonexistentImage(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}

	_, err := imageLabel(context.Background(), "cloche-nonexistent-image-xyz:latest", dockerfileHashLabel)
	assert.Error(t, err)
}

func TestEnsureImage_BuildsWhenImageMissing(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}

	dir := t.TempDir()
	dockerfileDir := filepath.Join(dir, ".cloche")
	require.NoError(t, os.MkdirAll(dockerfileDir, 0755))

	// Write a minimal Dockerfile
	dockerfile := []byte("FROM alpine:latest\nRUN echo hello\n")
	require.NoError(t, os.WriteFile(filepath.Join(dockerfileDir, "Dockerfile"), dockerfile, 0644))

	image := "cloche-test-ensure-build:latest"
	// Clean up any pre-existing image
	exec.Command("docker", "rmi", "-f", image).Run()
	defer exec.Command("docker", "rmi", "-f", image).Run()

	rt := &Runtime{}
	err := rt.EnsureImage(context.Background(), dir, defaultSpec(dir, image))
	require.NoError(t, err)

	// Verify the image exists and has the label
	label, err := imageLabel(context.Background(), image, dockerfileHashLabel)
	require.NoError(t, err)
	assert.Equal(t, hashBytes(dockerfile), label)
}

func TestEnsureImage_SkipsWhenUpToDate(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}

	dir := t.TempDir()
	dockerfileDir := filepath.Join(dir, ".cloche")
	require.NoError(t, os.MkdirAll(dockerfileDir, 0755))

	dockerfile := []byte("FROM alpine:latest\nRUN echo skip-test\n")
	require.NoError(t, os.WriteFile(filepath.Join(dockerfileDir, "Dockerfile"), dockerfile, 0644))

	image := "cloche-test-ensure-skip:latest"
	exec.Command("docker", "rmi", "-f", image).Run()
	defer exec.Command("docker", "rmi", "-f", image).Run()

	rt := &Runtime{}

	// First call: builds
	err := rt.EnsureImage(context.Background(), dir, defaultSpec(dir, image))
	require.NoError(t, err)

	// Second call with same Dockerfile: should skip (no rebuild)
	err = rt.EnsureImage(context.Background(), dir, defaultSpec(dir, image))
	require.NoError(t, err)

	// Image should still have the correct label
	label, err := imageLabel(context.Background(), image, dockerfileHashLabel)
	require.NoError(t, err)
	assert.Equal(t, hashBytes(dockerfile), label)
}

// TestBuildImage_StreamsOutputLineByLine verifies that buildImage streams
// docker build's combined stdout/stderr through the onLine callback one line
// at a time, using a fake "docker" executable on PATH instead of the real
// thing so the test doesn't need Docker installed.
func TestBuildImage_StreamsOutputLineByLine(t *testing.T) {
	fakeDockerDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  build)\n" +
		"    echo \"Step 1/2 : FROM alpine\"\n" +
		"    echo \"Step 2/2 : RUN false\" >&2\n" +
		"    exit 1\n" +
		"    ;;\n" +
		"  *)\n" +
		"    exit 0\n" +
		"    ;;\n" +
		"esac\n"
	require.NoError(t, os.WriteFile(filepath.Join(fakeDockerDir, "docker"), []byte(script), 0755))
	t.Setenv("PATH", fakeDockerDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	dockerfile := []byte("FROM alpine:latest\nRUN false\n")
	dockerfilePath := filepath.Join(dir, "Dockerfile")
	require.NoError(t, os.WriteFile(dockerfilePath, dockerfile, 0644))

	var lines []string
	err := buildImage(context.Background(), dir, ports.ImageSpec{Tag: "fake-image:latest", Name: "default", Dockerfile: dockerfilePath, Context: dir}, hashBytes(dockerfile), dockerfile, func(line string) {
		lines = append(lines, line)
	})

	require.Error(t, err)
	assert.Contains(t, lines, "Step 1/2 : FROM alpine")
	assert.Contains(t, lines, "Step 2/2 : RUN false")
}

func TestParseBaseImage(t *testing.T) {
	tests := []struct {
		name       string
		dockerfile string
		want       string
	}{
		{
			name:       "simple FROM",
			dockerfile: "FROM ubuntu:22.04\nRUN echo hello\n",
			want:       "ubuntu:22.04",
		},
		{
			name:       "FROM with AS stage",
			dockerfile: "FROM golang:1.21 AS builder\nRUN go build\nFROM alpine:3.18\nCOPY --from=builder /app /app\n",
			want:       "alpine:3.18",
		},
		{
			name:       "multi-stage uses last FROM",
			dockerfile: "FROM node:18 AS frontend\nRUN npm build\nFROM golang:1.21 AS backend\nRUN go build\nFROM ubuntu:22.04\nCOPY --from=frontend /dist /dist\n",
			want:       "ubuntu:22.04",
		},
		{
			name:       "FROM scratch",
			dockerfile: "FROM scratch\nCOPY app /app\n",
			want:       "scratch",
		},
		{
			name:       "no FROM",
			dockerfile: "RUN echo hello\n",
			want:       "",
		},
		{
			name:       "comments and blank lines",
			dockerfile: "# This is a comment\n\nFROM alpine:latest\nRUN echo hello\n",
			want:       "alpine:latest",
		},
		{
			name:       "lowercase from",
			dockerfile: "from ubuntu:20.04\nRUN echo hello\n",
			want:       "ubuntu:20.04",
		},
		{
			name:       "FROM with platform",
			dockerfile: "FROM --platform=linux/amd64 golang:1.21\nRUN echo hello\n",
			want:       "golang:1.21",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseBaseImage([]byte(tt.dockerfile))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIsBaseImageStale_NoLabel(t *testing.T) {
	// When the built image doesn't have the base digest label, staleness
	// cannot be determined — should return false.
	// This is a unit-level test that doesn't need Docker since we test with
	// a nonexistent image that will fail the imageLabel call.
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}
	content := []byte("FROM alpine:latest\nRUN echo hello\n")
	stale, _ := isBaseImageStale(context.Background(), "cloche-nonexistent-image-xyz:latest", content)
	assert.False(t, stale)
}

func TestEnsureImage_StoresBaseImageDigest(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}

	dir := t.TempDir()
	dockerfileDir := filepath.Join(dir, ".cloche")
	require.NoError(t, os.MkdirAll(dockerfileDir, 0755))

	dockerfile := []byte("FROM alpine:latest\nRUN echo base-digest-test\n")
	require.NoError(t, os.WriteFile(filepath.Join(dockerfileDir, "Dockerfile"), dockerfile, 0644))

	image := "cloche-test-base-digest:latest"
	exec.Command("docker", "rmi", "-f", image).Run()
	defer exec.Command("docker", "rmi", "-f", image).Run()

	rt := &Runtime{}
	err := rt.EnsureImage(context.Background(), dir, defaultSpec(dir, image))
	require.NoError(t, err)

	// Verify the base image digest label was stored
	label, err := imageLabel(context.Background(), image, baseImageDigestLabel)
	require.NoError(t, err)
	assert.NotEmpty(t, label, "base image digest label should be set")

	// The stored digest should match the current alpine:latest image ID
	alpineID, err := baseImageID(context.Background(), "alpine:latest")
	require.NoError(t, err)
	assert.Equal(t, alpineID, label)
}

func TestEnsureImage_RebuildsWhenSourceDirDiffers(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}

	// Dir A — first build.
	dirA := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dirA, ".cloche"), 0755))
	dockerfile := []byte("FROM alpine:latest\nRUN echo source-dir-test\n")
	require.NoError(t, os.WriteFile(filepath.Join(dirA, ".cloche", "Dockerfile"), dockerfile, 0644))

	image := "cloche-test-source-dir:latest"
	exec.Command("docker", "rmi", "-f", image).Run()
	defer exec.Command("docker", "rmi", "-f", image).Run()

	rt := &Runtime{}
	require.NoError(t, rt.EnsureImage(context.Background(), dirA, defaultSpec(dirA, image)))

	storedDir, err := rt.ImageSourceDir(context.Background(), image)
	require.NoError(t, err)
	assert.Equal(t, dirA, storedDir, "source dir label should point to dir A")

	// Dir B — same Dockerfile content (hash matches), but different source dir.
	dirB := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dirB, ".cloche"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dirB, ".cloche", "Dockerfile"), dockerfile, 0644))

	// EnsureImage should detect the source dir mismatch and rebuild.
	require.NoError(t, rt.EnsureImage(context.Background(), dirB, defaultSpec(dirB, image)))

	storedDir, err = rt.ImageSourceDir(context.Background(), image)
	require.NoError(t, err)
	assert.Equal(t, dirB, storedDir, "source dir label should be updated to dir B after rebuild")
}

func TestBuildImage_RemovesTagOnFailure(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0755))
	dockerfilePath := filepath.Join(dir, ".cloche", "Dockerfile")

	image := "cloche-test-build-failure:latest"
	exec.Command("docker", "rmi", "-f", image).Run()
	defer exec.Command("docker", "rmi", "-f", image).Run()

	// Build a valid image first so the tag exists.
	validDockerfile := []byte("FROM alpine:latest\nRUN echo valid\n")
	require.NoError(t, os.WriteFile(dockerfilePath, validDockerfile, 0644))
	require.NoError(t, buildImage(context.Background(), dir, defaultSpec(dir, image), hashBytes(validDockerfile), validDockerfile, nil))

	_, err := imageLabel(context.Background(), image, dockerfileHashLabel)
	require.NoError(t, err, "image tag should exist after valid build")

	// Now attempt a build with a Dockerfile that fails.
	badDockerfile := []byte("FROM alpine:latest\nRUN nonexistent-command-xyz-that-will-fail\n")
	require.NoError(t, os.WriteFile(dockerfilePath, badDockerfile, 0644))
	err = buildImage(context.Background(), dir, defaultSpec(dir, image), hashBytes(badDockerfile), badDockerfile, nil)
	require.Error(t, err, "build should fail")

	// The tag should have been removed after the failed build.
	_, inspectErr := imageLabel(context.Background(), image, dockerfileHashLabel)
	require.Error(t, inspectErr, "image tag should be removed after failed build")
}

func TestEnsureImage_RebuildsWhenDockerfileChanges(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}

	dir := t.TempDir()
	dockerfileDir := filepath.Join(dir, ".cloche")
	require.NoError(t, os.MkdirAll(dockerfileDir, 0755))

	dockerfilePath := filepath.Join(dockerfileDir, "Dockerfile")

	// Initial Dockerfile
	v1 := []byte("FROM alpine:latest\nRUN echo v1\n")
	require.NoError(t, os.WriteFile(dockerfilePath, v1, 0644))

	image := "cloche-test-ensure-rebuild:latest"
	exec.Command("docker", "rmi", "-f", image).Run()
	defer exec.Command("docker", "rmi", "-f", image).Run()

	rt := &Runtime{}

	// Build with v1
	err := rt.EnsureImage(context.Background(), dir, defaultSpec(dir, image))
	require.NoError(t, err)

	label1, err := imageLabel(context.Background(), image, dockerfileHashLabel)
	require.NoError(t, err)
	assert.Equal(t, hashBytes(v1), label1)

	// Change Dockerfile to v2
	v2 := []byte("FROM alpine:latest\nRUN echo v2\n")
	require.NoError(t, os.WriteFile(dockerfilePath, v2, 0644))

	// Should detect change and rebuild
	err = rt.EnsureImage(context.Background(), dir, defaultSpec(dir, image))
	require.NoError(t, err)

	label2, err := imageLabel(context.Background(), image, dockerfileHashLabel)
	require.NoError(t, err)
	assert.Equal(t, hashBytes(v2), label2)
	assert.NotEqual(t, label1, label2, "label should change after rebuild")
}

func TestIsBaseImageStale_ExistingImageWithoutLabelIsStale(t *testing.T) {
	// An image built without the base digest label can't show what it was
	// built from: it must be rebuilt once rather than trusted forever.
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}
	if err := exec.Command("docker", "image", "inspect", "cloche-base:latest").Run(); err != nil {
		t.Skip("cloche-base:latest not available")
	}
	const img = "cloche-test-nolabel:latest"
	require.NoError(t, exec.Command("docker", "tag", "cloche-base:latest", img).Run())
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", img).Run() })

	stale, reason := isBaseImageStale(context.Background(), img, []byte("FROM cloche-base:latest\n"))
	assert.True(t, stale)
	assert.Contains(t, reason, "no cloche.baseimage.digest label")
}
