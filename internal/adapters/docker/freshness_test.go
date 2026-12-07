package docker

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// inspectCalls counts the docker inspect invocations the fake recorded.
func inspectCalls(t *testing.T, fake *fakedocker.Fake) int {
	t.Helper()
	calls, err := fake.Calls()
	require.NoError(t, err)
	n := 0
	for _, c := range calls {
		if len(c) > 0 && (c[0] == "inspect" || (c[0] == "image" && len(c) > 1 && c[1] == "inspect")) {
			n++
		}
	}
	return n
}

func freshnessSetup(t *testing.T) (*fakedocker.Fake, *Runtime, string, ports.ImageSpec) {
	t.Helper()
	fake := installFakeDocker(t)
	require.NoError(t, fake.AddImage("python:3", nil))
	dir, spec := imageProject(t)
	rt := &Runtime{}
	built, err := rt.EnsureImageWithOutput(context.Background(), dir, spec, nil)
	require.NoError(t, err)
	require.True(t, built)
	return fake, rt, dir, spec
}

func TestEnsureImage_FreshnessCacheHitSkipsInspectChecks(t *testing.T) {
	fake, rt, dir, s := freshnessSetup(t)
	// A start right after the build (which recorded the result): a hit costs only the single base-image inspect.
	require.NoError(t, fake.ResetCalls())
	built, err := rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)
	assert.False(t, built)
	assert.Equal(t, 1, inspectCalls(t, fake), "cache hit: only the base image inspect")
}

func TestEnsureImage_FreshnessCacheMissRunsFullChecks(t *testing.T) {
	fake, rt, dir, s := freshnessSetup(t)
	imageFreshness.forget(s.Tag) // a daemon restart: nothing cached yet
	require.NoError(t, fake.ResetCalls())
	_, err := rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)
	// base id + hash label + source dir label + base id + digest label
	assert.GreaterOrEqual(t, inspectCalls(t, fake), 4)
}

func TestEnsureImage_FreshnessInvalidatedByDockerfileChange(t *testing.T) {
	fake, rt, dir, s := freshnessSetup(t)
	_, err := rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(s.Dockerfile, []byte("FROM python:3\nARG PYTHON_VERSION\nRUN echo changed\n"), 0o644))
	require.NoError(t, fake.ResetCalls())
	built, err := rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)
	assert.True(t, built, "a changed Dockerfile must rebuild, not hit the cache")
}

func TestEnsureImage_FreshnessInvalidatedByBaseImageChange(t *testing.T) {
	fake, rt, dir, s := freshnessSetup(t)
	_, err := rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)
	_, err = rt.EnsureImageWithOutput(context.Background(), dir, s, nil) // cached
	require.NoError(t, err)

	require.NoError(t, fake.SetImageID("python:3", "sha256:replaced"))
	require.NoError(t, fake.ResetCalls())
	built, err := rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)
	assert.True(t, built, "a replaced base image must rebuild, not hit the cache")
}

func TestEnsureImage_FreshnessCacheIsPerDaemon(t *testing.T) {
	fake, rt, dir, s := freshnessSetup(t)
	_, err := rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)

	t.Setenv("DOCKER_HOST", "tcp://other-daemon:2375")
	require.NoError(t, fake.ResetCalls())
	_, err = rt.EnsureImageWithOutput(context.Background(), dir, s, nil)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, inspectCalls(t, fake), 4, "another daemon starts with an empty cache")
}

func TestEnsureImage_FreshnessNotCachedWhenBaseUnavailable(t *testing.T) {
	fake := installFakeDocker(t) // python:3 is not local
	dir, spec := imageProject(t)
	rt := &Runtime{}
	_, err := rt.EnsureImageWithOutput(context.Background(), dir, spec, nil)
	require.NoError(t, err)
	require.NoError(t, fake.ResetCalls())
	_, err = rt.EnsureImageWithOutput(context.Background(), dir, spec, nil)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, inspectCalls(t, fake), 3, "no cache without a resolvable base image")
}
