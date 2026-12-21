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

func TestApplyNetworkAllow_NoListIsUnrestricted(t *testing.T) {
	for _, wf := range []map[string]string{{}, {"container.network_allow": ""},
		{"container.network_allow": "*"}, {"container.network_allow": " * "}} {
		cfg := ports.ContainerConfig{Image: "proj:latest"}
		ApplyNetworkAllow(&cfg, wf)
		assert.Nil(t, cfg.Egress, "%v", wf)
	}
}

// With a list: egress is restricted to it and the daemon.
func TestApplyNetworkAllow_ListRestrictsEgress(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:50051")
	t.Setenv("CLOCHE_HTTP", "http://127.0.0.1:8080")
	cfg := ports.ContainerConfig{}
	ApplyNetworkAllow(&cfg, map[string]string{"container.network_allow": "github.com"})
	require.NotNil(t, cfg.Egress)
	assert.Equal(t, []string{"github.com"}, cfg.Egress.AllowHosts, "only the listed host, no model API added")
	assert.Equal(t, []string{"host.docker.internal:50051", "host.docker.internal:8080"}, cfg.Egress.ForwardAddrs,
		"the daemon's gRPC and HTTP ports are reachable though unlisted")
	args := strings.Join(networkAllowArgs("n", "10.0.0.2"), " ")
	assert.Contains(t, args, "--network n")
	assert.Contains(t, args, "HTTPS_PROXY=")
}

func TestEgressCmd_ListOnlyAllowsListedHosts(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:50051")
	t.Setenv("CLOCHE_HTTP", "")
	cfg := ports.ContainerConfig{}
	ApplyNetworkAllow(&cfg, map[string]string{"container.network_allow": "github.com, *.example.com:8443"})
	argv, err := egressCmd(cfg.Egress, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"--listen", ":3128",
		"--allow", "github.com:443", "--allow", "*.example.com:8443", "--forward", ":50051=host.docker.internal:50051"}, argv)
}

func TestEgressConfig_Forwards(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:50051")
	t.Setenv("CLOCHE_HTTP", "")
	assert.Equal(t, []string{"host.docker.internal:50051"}, egressConfig(nil).ForwardAddrs)
}

// The sidecar must forward the daemon's HTTP port as well as gRPC, once each.
func TestEgressConfig_ForwardsHTTPPort(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "0.0.0.0:50051")
	for _, httpAddr := range []string{"127.0.0.1:8080", "0.0.0.0:8080", "localhost:8080", ":8080", "http://localhost:8080"} {
		t.Setenv("CLOCHE_HTTP", httpAddr)
		argv, err := egressCmd(egressConfig(nil), "")
		require.NoError(t, err, httpAddr)
		assert.Contains(t, strings.Join(argv, " "),
			"--forward :50051=host.docker.internal:50051 --forward :8080=host.docker.internal:8080", httpAddr)
	}

	// Same port for both: one sidecar listener, not two.
	t.Setenv("CLOCHE_ADDR", "0.0.0.0:8080")
	t.Setenv("CLOCHE_HTTP", "localhost:8080")
	argv, err := egressCmd(egressConfig(nil), "")
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(strings.Join(argv, " "), "--forward"), argv)
}

func TestEgressCmd(t *testing.T) {
	argv, err := egressCmd(&ports.EgressConfig{
		AllowHosts:   []string{"api.anthropic.com"},
		ForwardAddrs: []string{"host.docker.internal:50051"},
	}, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"--listen", ":3128",
		"--allow", "api.anthropic.com:443", "--forward", ":50051=host.docker.internal:50051"}, argv)
	_, err = egressCmd(&ports.EgressConfig{AllowHosts: []string{"*"}}, "")
	assert.Error(t, err, "a wildcard-everything allowlist is refused")
}

func TestNetworkAllowArgs_NoDefaultRoute(t *testing.T) {
	args := strings.Join(networkAllowArgs("net1", "10.0.0.2"), " ")
	assert.Contains(t, args, "--network net1")
	assert.Contains(t, args, "host.docker.internal:10.0.0.2")
	assert.Contains(t, args, "HTTPS_PROXY=http://10.0.0.2:3128")
	assert.NotContains(t, args, "--privileged")
	assert.NotContains(t, args, "cap-add")
}

// fakeDockerLog installs a fake docker that logs argv and reports an egress
// network label for inspect.
func fakeDockerLog(t *testing.T) string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1\" in inspect) echo cloche-egress-x;; esac\nexit 0\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// Stopping a container with an allowlist (the end of a failed or kept run) removes the
// sidecar but not the main container or the network.
func TestStop_RemovesSidecarKeepsContainerAndNetwork(t *testing.T) {
	log := fakeDockerLog(t)
	require.NoError(t, (&Runtime{}).Stop(context.Background(), "main1"))
	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "stop main1")
	assert.Contains(t, calls, "rm -f cloche-egress-x-sidecar")
	assert.NotContains(t, calls, "rm -f main1")
	assert.NotContains(t, calls, "network rm")
}

// Remove still removes the network, and tolerates the sidecar being gone.
func TestRemove_RemovesNetworkAfterSidecarGone(t *testing.T) {
	log := fakeDockerLog(t)
	require.NoError(t, (&Runtime{}).Remove(context.Background(), "main1"))
	data, _ := os.ReadFile(log)
	assert.Contains(t, string(data), "network rm cloche-egress-x")
	assert.Contains(t, string(data), "rm -f main1")
}

// RemoveEgressNetwork removes the sidecar and the network of a stopped,
// kept container: it disconnects the container first and never removes it.
func TestRemoveEgressNetwork_KeepsContainer(t *testing.T) {
	log := fakeDockerLog(t)
	(&Runtime{}).RemoveEgressNetwork(context.Background(), "main1")
	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "rm -f cloche-egress-x-sidecar")
	assert.Contains(t, calls, "network disconnect -f cloche-egress-x main1")
	assert.Contains(t, calls, "network rm cloche-egress-x")
	assert.Less(t, strings.Index(calls, "network disconnect"), strings.Index(calls, "network rm"))
	assert.NotContains(t, calls, "rm -f main1")
}

// fakeDockerSweep installs a fake docker that logs argv and reports two
// leftover egress networks: cloche-egress-dead (stopped main container "dead",
// plus a sidecar) and cloche-egress-live (main container "live" still running),
// and a stray sidecar cloche-egress-gone-sidecar whose network is already gone.
func fakeDockerSweep(t *testing.T) string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$1 $2 $4" in
"network ls "*) printf 'cloche-egress-dead\ncloche-egress-live\nbridge\n' ;;
"ps -a name=cloche-egress-") printf 'cloche-egress-dead-sidecar\ncloche-egress-live-sidecar\ncloche-egress-gone-sidecar\n' ;;
"ps -a label=cloche.egress-network=cloche-egress-dead") echo "dead exited" ;;
"ps -a label=cloche.egress-network=cloche-egress-live") echo "live running" ;;
esac
exit 0
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// The startup sweep removes egress resources whose main container is not
// running, disconnecting (not removing) a kept main container first, and
// leaves those of a running container alone.
func TestSweepOrphanedEgress(t *testing.T) {
	log := fakeDockerSweep(t)
	swept, err := SweepOrphanedEgress(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"cloche-egress-dead", "cloche-egress-gone"}, swept)

	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "network disconnect -f cloche-egress-dead dead")
	assert.Contains(t, calls, "rm -f cloche-egress-dead-sidecar")
	assert.Contains(t, calls, "network rm cloche-egress-dead")
	assert.Less(t, strings.Index(calls, "network disconnect"), strings.Index(calls, "network rm cloche-egress-dead"))
	assert.Contains(t, calls, "rm -f cloche-egress-gone-sidecar")
	assert.NotContains(t, calls, "rm -f dead")
	assert.NotContains(t, calls, "rm -f cloche-egress-live-sidecar")
	assert.NotContains(t, calls, "network rm cloche-egress-live")
	assert.NotContains(t, calls, "network rm bridge")
}

// The sweep also removes DNS-forwarder sidecars whose main container is not
// running (or gone), leaves those with a running one, and skips a sidecar
// whose main containers cannot be listed.
func TestSweepOrphanedDNS(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$1 $2 $4" in
"ps -a label=cloche.kind=network-sidecar") printf 'cloche-dns-dead\ncloche-dns-gone\ncloche-dns-live\ncloche-dns-err\ncloche-egress-x-sidecar\n' ;;
"ps -a label=cloche.dns-sidecar=cloche-dns-dead") echo "dead exited" ;;
"ps -a label=cloche.dns-sidecar=cloche-dns-live") echo "live running" ;;
"ps -a label=cloche.dns-sidecar=cloche-dns-err") echo boom >&2; exit 1 ;;
esac
exit 0
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	swept, err := SweepOrphanedEgress(context.Background())
	require.NoError(t, err)
	assert.Empty(t, swept)

	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "--filter label=cloche.kind=network-sidecar --filter name=cloche-dns-")
	assert.Contains(t, calls, "rm -f cloche-dns-dead")
	assert.Contains(t, calls, "rm -f cloche-dns-gone")
	assert.NotContains(t, calls, "rm -f cloche-dns-live")
	assert.NotContains(t, calls, "rm -f cloche-dns-err")
	assert.NotContains(t, calls, "rm -f dead")
	assert.NotContains(t, calls, "rm -f cloche-egress-x-sidecar")
}

// Fails closed: when the internal network cannot be created, a
// run errors out naming the egress setup and never creates the container
// with open networking.
func TestStart_EgressSetupFailureFailsClosed(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1 $2\" in \"network create\") echo 'no address pool' >&2; exit 1;; esac\nexit 0\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	useFakeSidecar(t)

	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-eg", ProjectDir: proj,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	ApplyNetworkAllow(&cfg, map[string]string{"container.network_allow": "github.com"})
	_, err := (&Runtime{}).Start(context.Background(), cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "egress")
	assert.Contains(t, err.Error(), "no address pool")

	calls, _ := os.ReadFile(log)
	for _, line := range strings.Split(string(calls), "\n") {
		assert.False(t, strings.HasPrefix(line, "create ") && strings.Contains(line, "proj:latest"),
			"the container must not be created after a failed egress setup: %q", line)
	}
}
