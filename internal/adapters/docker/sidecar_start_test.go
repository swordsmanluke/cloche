package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/swordsmanluke/cloche/internal/netinfo"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/disclosure"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/sidecar"
)

// sidecarFixture replaces the sidecar's outside dependencies: a temp state
// root, a docker that "builds" the sidecar image on request, no CA unless set.
// Every other docker call goes to the fake docker on PATH.
type sidecarFixture struct {
	root  string
	calls []string
	ca    config.SidecarConfig
	built bool
	id    string
}

func useFakeSidecar(t *testing.T) *sidecarFixture {
	t.Helper()
	f := &sidecarFixture{root: t.TempDir(), id: "sha256:fakeimage"}
	old := sidecarDeps
	t.Cleanup(func() { sidecarDeps = old })
	sidecarDeps.root = func() string { return f.root }
	sidecarDeps.caConfig = func() (config.SidecarConfig, error) { return f.ca, nil }
	sidecarDeps.docker = func(ctx context.Context, args ...string) (string, error) {
		f.calls = append(f.calls, strings.Join(args, " "))
		switch {
		case args[0] == "build":
			f.built = true
			return "", nil
		case args[0] == "image" && args[1] == "inspect":
			if !f.built {
				return "", fmt.Errorf("no such image")
			}
			labels := map[string]string{}
			for k, v := range sidecar.Labels(sidecar.Expected()) {
				labels[k] = v
			}
			out, _ := json.Marshal([]any{map[string]any{"Id": f.id, "Config": map[string]any{"Labels": labels}}})
			return string(out), nil
		}
		if args[0] == "inspect" { // the sidecar's address on its network
			f.calls = append(f.calls, "inspect")
			_, _ = dockerRun(ctx, args...)
			return "10.0.0.2", nil
		}
		return dockerRun(ctx, args...)
	}
	t.Setenv("HOME", t.TempDir())
	oldNotice := noticeStore
	t.Cleanup(func() { noticeStore = oldNotice })
	nsPath := filepath.Join(t.TempDir(), "notices.json")
	noticeStore = func() disclosure.NoticeStore { return &disclosure.FileStore{Path: nsPath} }
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:50051")
	t.Setenv("CLOCHE_HTTP", "")
	return f
}

func egressStartCfg(t *testing.T) (ports.ContainerConfig, string) {
	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-eg", ProjectDir: proj,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	ApplyNetworkAllow(&cfg, map[string]string{"container.network_allow": "github.com"})
	return cfg, proj
}

func lineWith(calls []string, prefix string) string {
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return c
		}
	}
	return ""
}

// The sidecar runs from its own image, never the project's, with labels saying
// what it is and which run it belongs to; the network is labelled too.
func TestStart_SidecarRunsFromItsOwnImageWithLabels(t *testing.T) {
	log := fakeDockerCalls(t)
	f := useFakeSidecar(t)
	cfg, proj := egressStartCfg(t)
	_, err := (&Runtime{}).Start(context.Background(), cfg)
	t.Logf("start: %v", err)

	calls := callsOf(t, log)
	sidecarCreate := lineWith(calls, "create --name cloche-egress-run-eg-sidecar")
	require.NotEmpty(t, sidecarCreate, "%v", calls)
	assert.Contains(t, sidecarCreate, sidecar.Tag())
	assert.NotContains(t, sidecarCreate, "proj:latest", "never the project's image")
	assert.NotContains(t, sidecarCreate, "cloche-agent")
	assert.Contains(t, sidecarCreate, "--label cloche.kind=network-sidecar")
	assert.Contains(t, sidecarCreate, "--label cloche.run=run-eg")
	assert.NotContains(t, sidecarCreate, " -v ", "no CA configured: no mount")
	netCreate := lineWith(calls, "network create")
	assert.Contains(t, netCreate, "--label cloche.kind=network-sidecar-net")
	assert.Contains(t, netCreate, "--label cloche.run=run-eg")
	assert.True(t, f.built, "built from the daemon's own context")
	assert.Contains(t, strings.Join(f.calls, "\n"), "--label cloche.sidecar.sha256.Dockerfile="+sidecar.Expected()["Dockerfile"])

	// What the web UI reads back.
	_, err = os.Stat(filepath.Join(proj, ".cloche", "logs", "network", "run-eg", "sidecar.json"))
	assert.NoError(t, err)
}

// A configured CA is mounted read-only into the sidecar and into the agent's
// container (where the TLS clients are), never writable.
func TestStart_CAMountedReadOnlyIntoSidecarAndAgent(t *testing.T) {
	log := fakeDockerCalls(t)
	f := useFakeSidecar(t)
	f.ca = config.SidecarConfig{CAPath: "/etc/corp-ca", Source: "/home/u/.config/cloche/config"}
	cfg, proj := egressStartCfg(t)
	_, _ = (&Runtime{}).Start(context.Background(), cfg)

	info, err := netinfo.Load(proj, "run-eg")
	require.NoError(t, err)
	require.NotNil(t, info.Sidecar)
	var kinds []string
	for _, c := range info.Sidecar.Customisations {
		kinds = append(kinds, c.Kind)
	}
	assert.Contains(t, kinds, "ca", "the egress path still records the CA")

	calls := callsOf(t, log)
	sidecarCreate := lineWith(calls, "create --name cloche-egress-run-eg-sidecar")
	assert.Contains(t, sidecarCreate, "-v /etc/corp-ca:/etc/cloche/ca:ro")
	assert.Contains(t, sidecarCreate, "--ca-dir /etc/cloche/ca")
	for _, c := range calls {
		if strings.HasPrefix(c, "create ") && !strings.Contains(c, "cloche-egress-run-eg-sidecar") {
			assert.Contains(t, c, "-v /etc/corp-ca:/etc/cloche/ca:ro")
			assert.NotContains(t, c, "/etc/corp-ca:/etc/cloche/ca ")
		}
	}
}

// With a network_allow list the main container flips as the plan says: it joins
// the sidecar's network, gets the proxy variables and loses the default DNS.
func TestStart_AllowListFlipsTheDefaultRunAssertions(t *testing.T) {
	log := fakeDockerCalls(t)
	useFakeSidecar(t)
	cfg, proj := egressStartCfg(t)
	_, _ = (&Runtime{}).Start(context.Background(), cfg)
	main := createLine(t, callsOf(t, log), proj)
	for _, line := range callsOf(t, log) {
		if strings.HasPrefix(line, "create ") && strings.Contains(line, "proj:latest") {
			main = line
		}
	}
	assert.Contains(t, main, "--network cloche-egress-run-eg")
	assert.Contains(t, main, "HTTPS_PROXY=")
	assert.NotContains(t, main, "--dns")
}

// A changed byte in the sidecar's files: the run fails, naming the file and
// both checksums, and docker is never asked to build, create a network or run.
func TestStart_TamperedSidecarFileFailsTheRunBeforeAnyDocker(t *testing.T) {
	log := fakeDockerCalls(t)
	f := useFakeSidecar(t)
	dir := sidecar.Dir(f.root)
	require.NoError(t, sidecar.WriteMissing(dir))
	p := filepath.Join(dir, "main.go")
	data, _ := os.ReadFile(p)
	tampered := append(data, []byte("\n// hi\n")...)
	require.NoError(t, os.WriteFile(p, tampered, 0o644))

	cfg, _ := egressStartCfg(t)
	_, err := (&Runtime{}).Start(context.Background(), cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "main.go")
	assert.Contains(t, err.Error(), sidecar.Expected()["main.go"])
	assert.Contains(t, err.Error(), sidecar.Sum(tampered))
	assert.Empty(t, f.calls, "no build or image command")
	for _, c := range callsOf(t, log) {
		assert.False(t, strings.HasPrefix(c, "network create"), c)
		assert.False(t, strings.HasPrefix(c, "run"), c)
		assert.False(t, strings.HasPrefix(c, "create "), c)
		assert.False(t, strings.HasPrefix(c, "start"), c)
	}
}
