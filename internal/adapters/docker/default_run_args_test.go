package docker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// fakeDockerCalls installs a fake docker that logs each call's argv, one line
// per call, and succeeds. It returns the log path.
func fakeDockerCalls(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\nexit 0\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func callsOf(t *testing.T, log string) []string {
	t.Helper()
	data, _ := os.ReadFile(log)
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// createLine is the `docker create` call of the main container, with the
// test's temp directory replaced so it can be compared to a golden line.
func createLine(t *testing.T, calls []string, proj string) string {
	t.Helper()
	for _, c := range calls {
		if strings.HasPrefix(c, "create ") {
			return strings.ReplaceAll(c, proj, "<proj>")
		}
	}
	t.Fatalf("no docker create call in %q", calls)
	return ""
}

// A run with neither network_allow nor recording is created with exactly the
// arguments it had before the network sidecars existed, and nothing of the
// sidecar machinery is touched. This is a deliberate guard: it must pass before
// and after the sidecar work.
func TestStart_DefaultRunArgsAreUnchanged(t *testing.T) {
	log := fakeDockerCalls(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLOCHE_ADDR", "")
	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-default", ProjectDir: proj,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	ApplyNetworkAllow(&cfg, map[string]string{})
	require.Nil(t, cfg.Egress)
	_, _ = (&Runtime{}).Start(context.Background(), cfg)

	calls := callsOf(t, log)
	got := createLine(t, calls, proj)
	assert.Equal(t, goldenDefaultCreate, got)
	for _, c := range calls {
		assert.False(t, strings.HasPrefix(c, "network "), "default run touched a network: %q", c)
		assert.False(t, strings.HasPrefix(c, "build"), "default run built an image: %q", c)
		assert.False(t, strings.Contains(c, "sidecar"), "default run mentions a sidecar: %q", c)
	}
	for _, bad := range []string{"--network", "_proxy=", "_PROXY="} {
		assert.NotContains(t, got, bad)
	}
}
