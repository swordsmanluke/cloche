package docker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/config"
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

func TestMainCAArgs(t *testing.T) {
	mount, env := mainCAArgs(config.SidecarConfig{}, false)
	assert.Empty(t, mount)
	assert.Empty(t, env)

	mount, env = mainCAArgs(config.SidecarConfig{CAPath: "/etc/corp-ca"}, true)
	assert.Equal(t, []string{"-v", "/etc/corp-ca:" + caMount + ":ro"}, mount)
	assert.Equal(t, []string{"-e", "SSL_CERT_DIR=" + caMount}, env)

	mount, env = mainCAArgs(config.SidecarConfig{CAPath: "/etc/corp.pem"}, false)
	assert.Equal(t, []string{"-v", "/etc/corp.pem:" + caMount + ":ro"}, mount)
	assert.Equal(t, []string{"-e", "SSL_CERT_FILE=" + caMount, "-e", "NODE_EXTRA_CA_CERTS=" + caMount}, env)
}

func TestStart_DaemonCAMountedReadOnlyInMainContainer(t *testing.T) {
	log := fakeDockerCalls(t)
	f := useFakeSidecar(t)
	caDir := t.TempDir()
	f.ca = config.SidecarConfig{CAPath: caDir, Source: "/c"}
	cfg, _ := egressStartCfg(t)
	// A run's own env tries to name its own CA: the daemon's value must win.
	cfg.Env = append(cfg.Env, "SSL_CERT_DIR=/evil", "SSL_CERT_FILE=/evil", "NODE_EXTRA_CA_CERTS=/evil")
	_, _ = (&Runtime{}).Start(context.Background(), cfg)

	var got string
	for _, c := range callsOf(t, log) {
		if strings.HasPrefix(c, "create ") && strings.Contains(c, "proj:latest") {
			got = c
		}
	}
	require.NotEmpty(t, got)
	assert.Contains(t, got, "-v "+caDir+":"+caMount+":ro ")
	assert.NotContains(t, got, caDir+":"+caMount+" ")
	assert.Contains(t, got, "-e SSL_CERT_DIR="+caMount)
	// The daemon's value comes last, so docker takes it over the run's.
	assert.Greater(t, strings.LastIndex(got, "SSL_CERT_DIR="+caMount), strings.LastIndex(got, "SSL_CERT_DIR=/evil"))
}

// Without an allowlist nothing is disclosed, so the daemon CA is not mounted.
func TestStart_NoEgress_DaemonCANotMounted(t *testing.T) {
	log := fakeDockerCalls(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLOCHE_ADDR", "")
	t.Setenv("CLOCHE_EXTRA_ENV", "")
	caDir := t.TempDir()
	old := sidecarDeps.caConfig
	sidecarDeps.caConfig = func() (config.SidecarConfig, error) { return config.SidecarConfig{CAPath: caDir, Source: "/c"}, nil }
	t.Cleanup(func() { sidecarDeps.caConfig = old })
	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-noca", ProjectDir: proj,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	_, _ = (&Runtime{}).Start(context.Background(), cfg)

	got := createLine(t, callsOf(t, log), proj)
	require.NotEmpty(t, got)
	assert.NotContains(t, got, caDir)
	assert.NotContains(t, got, ":ro ")
	for _, v := range []string{"SSL_CERT_DIR", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		assert.NotContains(t, got, v)
	}
}

// A broken daemon CA config cannot fail a start that never uses it.
func TestStart_NoEgress_CAConfigErrorDoesNotFailStart(t *testing.T) {
	log := fakeDockerCalls(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLOCHE_ADDR", "")
	t.Setenv("CLOCHE_EXTRA_ENV", "")
	old := sidecarDeps.caConfig
	sidecarDeps.caConfig = func() (config.SidecarConfig, error) { return config.SidecarConfig{}, fmt.Errorf("bad ca_path") }
	t.Cleanup(func() { sidecarDeps.caConfig = old })
	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-badca", ProjectDir: proj,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	_, err := (&Runtime{}).Start(context.Background(), cfg)
	// The fake docker never reports the container running, so Start may fail
	// for that; NoError cannot be asserted here. It must not be the CA error.
	if err != nil {
		assert.NotContains(t, err.Error(), "bad ca_path")
	}
	// The start got as far as creating the container.
	createLine(t, callsOf(t, log), proj)
}

// A start with an allowlist does use the CA config, so its error still fails it.
func TestStart_Egress_CAConfigErrorFailsStart(t *testing.T) {
	fakeDockerCalls(t)
	useFakeSidecar(t)
	sidecarDeps.caConfig = func() (config.SidecarConfig, error) { return config.SidecarConfig{}, fmt.Errorf("bad ca_path") }
	cfg, _ := egressStartCfg(t)
	_, err := (&Runtime{}).Start(context.Background(), cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad ca_path")
}
