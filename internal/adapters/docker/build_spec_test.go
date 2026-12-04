package docker

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func TestBuildHash(t *testing.T) {
	df := []byte("FROM alpine:3.20\nARG PYTHON_VERSION\n")

	t.Run("no args is the Dockerfile hash alone", func(t *testing.T) {
		// Keeps an existing default image's label valid across the upgrade.
		assert.Equal(t, hashBytes(df), buildHash(df, nil))
		assert.Equal(t, hashBytes(df), buildHash(df, map[string]string{}))
	})
	t.Run("changes with the Dockerfile", func(t *testing.T) {
		args := map[string]string{"A": "1"}
		assert.NotEqual(t, buildHash(df, args), buildHash(append(df, '#'), args))
	})
	t.Run("changes with an arg value or name", func(t *testing.T) {
		base := buildHash(df, map[string]string{"PYTHON_VERSION": "3.12"})
		assert.NotEqual(t, base, buildHash(df, map[string]string{"PYTHON_VERSION": "3.13"}))
		assert.NotEqual(t, base, buildHash(df, map[string]string{"PY_VERSION": "3.12"}))
		assert.NotEqual(t, base, buildHash(df, nil))
	})
	t.Run("ignores arg order", func(t *testing.T) {
		a := map[string]string{}
		a["A"], a["B"], a["C"] = "1", "2", "3"
		b := map[string]string{}
		b["C"], b["B"], b["A"] = "3", "2", "1"
		assert.Equal(t, buildHash(df, a), buildHash(df, b))
	})
	t.Run("field boundaries are unambiguous", func(t *testing.T) {
		assert.NotEqual(t,
			buildHash(df, map[string]string{"A": "1\x00B=2"}),
			buildHash(df, map[string]string{"A": "1", "B": "2"}))
	})
}

// installFakeDocker puts a fake docker command first on PATH for the test.
func installFakeDocker(t *testing.T) *fakedocker.Fake {
	t.Helper()
	fake, err := fakedocker.Install(t.TempDir())
	require.NoError(t, err)
	t.Setenv("PATH", fake.BinDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
	return fake
}

// imageProject writes a project with a Dockerfile for image web and returns
// the project dir and web's build spec.
func imageProject(t *testing.T) (string, ports.ImageSpec) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "services", "web"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "services", "web", "Dockerfile"), []byte("FROM python:3\nARG PYTHON_VERSION\n"), 0o644))
	return dir, ports.ImageSpec{
		Tag:        "proj-cloche-agent-web:latest",
		Name:       "web",
		Dockerfile: filepath.Join(dir, "services", "web", "Dockerfile"),
		Context:    filepath.Join(dir, "services", "web"),
		Args:       map[string]string{"PYTHON_VERSION": "3.12", "DEBUG": "1"},
	}
}

func TestEnsureImage_BuildSpecPassesDockerfileContextAndSortedArgs(t *testing.T) {
	fake := installFakeDocker(t)
	dir, spec := imageProject(t)
	rt := &Runtime{}

	built, err := rt.EnsureImageWithOutput(context.Background(), dir, spec, nil)
	require.NoError(t, err)
	assert.True(t, built)

	builds, err := fake.Builds()
	require.NoError(t, err)
	require.Len(t, builds, 1)
	assert.Equal(t, spec.Tag, builds[0].Tag)
	assert.Equal(t, spec.Dockerfile, builds[0].Dockerfile)
	assert.Equal(t, spec.Context, builds[0].Context)
	assert.Equal(t, []string{"DEBUG=1", "PYTHON_VERSION=3.12"}, builds[0].BuildArgs)
	assert.Equal(t, buildHash([]byte("FROM python:3\nARG PYTHON_VERSION\n"), spec.Args), builds[0].Labels[dockerfileHashLabel])
	assert.Equal(t, dir, builds[0].Labels[sourceDirLabel])

	// Up to date: a second ensure builds nothing.
	require.NoError(t, fake.ResetCalls())
	built, err = rt.EnsureImageWithOutput(context.Background(), dir, spec, nil)
	require.NoError(t, err)
	assert.False(t, built)
	builds, _ = fake.Builds()
	assert.Empty(t, builds)

	// A changed arg rebuilds.
	spec.Args = map[string]string{"PYTHON_VERSION": "3.13", "DEBUG": "1"}
	built, err = rt.EnsureImageWithOutput(context.Background(), dir, spec, nil)
	require.NoError(t, err)
	assert.True(t, built)
	builds, _ = fake.Builds()
	require.Len(t, builds, 1)
	assert.Contains(t, builds[0].BuildArgs, "PYTHON_VERSION=3.13")
}

func TestEnsureImage_TwoImagesCachedSeparately(t *testing.T) {
	fake := installFakeDocker(t)
	dir, web := imageProject(t)
	cliDF := filepath.Join(dir, ".cloche", "cli.Dockerfile")
	require.NoError(t, os.MkdirAll(filepath.Dir(cliDF), 0o755))
	require.NoError(t, os.WriteFile(cliDF, []byte("FROM alpine:3.20\n"), 0o644))
	cli := ports.ImageSpec{Tag: "proj-cloche-agent-cli:latest", Name: "cli", Dockerfile: cliDF, Context: dir}
	rt := &Runtime{}
	ctx := context.Background()

	for _, spec := range []ports.ImageSpec{web, cli} {
		built, err := rt.EnsureImageWithOutput(ctx, dir, spec, nil)
		require.NoError(t, err)
		assert.True(t, built, spec.Name)
	}
	assert.NotEqual(t, fake.Label(web.Tag, dockerfileHashLabel), fake.Label(cli.Tag, dockerfileHashLabel))

	// Changing web's Dockerfile rebuilds web only.
	require.NoError(t, os.WriteFile(web.Dockerfile, []byte("FROM python:3.13\n"), 0o644))
	require.NoError(t, fake.ResetCalls())
	for _, spec := range []ports.ImageSpec{web, cli} {
		_, err := rt.EnsureImageWithOutput(ctx, dir, spec, nil)
		require.NoError(t, err)
	}
	builds, err := fake.Builds()
	require.NoError(t, err)
	require.Len(t, builds, 1)
	assert.Equal(t, web.Tag, builds[0].Tag)
}

func TestEnsureImage_RawReferenceIsPulledNeverBuilt(t *testing.T) {
	fake := installFakeDocker(t)
	dir := t.TempDir()
	// A .cloche/Dockerfile exists but must not be used for a raw reference.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "Dockerfile"), []byte("FROM alpine\n"), 0o644))
	rt := &Runtime{}
	spec := ports.ImageSpec{Tag: "alpine:3.20"}

	var lines []string
	built, err := rt.EnsureImageWithOutput(context.Background(), dir, spec, func(l string) { lines = append(lines, l) })
	require.NoError(t, err)
	assert.False(t, built)
	pulls, _ := fake.Pulls()
	assert.Equal(t, []string{"alpine:3.20"}, pulls)
	assert.Contains(t, lines, "fake pull of alpine:3.20")

	// Present now: neither pulled nor built again.
	require.NoError(t, fake.ResetCalls())
	_, err = rt.EnsureImageWithOutput(context.Background(), dir, spec, nil)
	require.NoError(t, err)
	pulls, _ = fake.Pulls()
	assert.Empty(t, pulls)
	builds, _ := fake.Builds()
	assert.Empty(t, builds)
}

func TestEnsureImage_DeclaredImageMissingDockerfileFails(t *testing.T) {
	installFakeDocker(t)
	dir := t.TempDir()
	spec := ports.ImageSpec{Tag: "p-web:latest", Name: "web", Dockerfile: filepath.Join(dir, "nope", "Dockerfile"), Context: dir}
	err := (&Runtime{}).EnsureImage(context.Background(), dir, spec)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `image "web"`)
}

func TestEnsureImage_DefaultKeepsPreUpgradeLabel(t *testing.T) {
	// A default image built before build args existed carries the plain
	// Dockerfile hash; it must count as up to date.
	fake := installFakeDocker(t)
	dir := t.TempDir()
	df := []byte("FROM alpine:3.20\n")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".cloche", "Dockerfile"), df, 0o644))
	require.NoError(t, fake.AddImage("proj-cloche-agent:latest", map[string]string{
		dockerfileHashLabel: hashBytes(df),
		sourceDirLabel:      dir,
	}))

	built, err := (&Runtime{}).EnsureImageWithOutput(context.Background(), dir, defaultSpec(dir, "proj-cloche-agent:latest"), nil)
	require.NoError(t, err)
	assert.False(t, built)
}

func TestClocheBuiltTags(t *testing.T) {
	fake := installFakeDocker(t)
	require.NoError(t, fake.AddImage("legacy-tools:latest", map[string]string{dockerfileHashLabel: "abc"}))
	require.NoError(t, fake.AddImage("alpine:3.20", nil))

	tags, err := ClocheBuiltTags(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"legacy-tools:latest"}, tags)
}
