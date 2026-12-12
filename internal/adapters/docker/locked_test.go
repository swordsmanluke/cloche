package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

func TestApplyLockdown_Locked(t *testing.T) {
	cfg := ports.ContainerConfig{Image: "proj:latest"}
	require.NoError(t, ApplyLockdown(&cfg, map[string]string{
		"container.locked": "true", "container.network_allow": "api.example.com, github.com",
	}))
	assert.Equal(t, "proj:latest", cfg.Image, "the workflow's own image is kept")
	require.NotNil(t, cfg.Locked)
	assert.Equal(t, []string{"api.example.com", "github.com"}, cfg.Locked.AllowHosts)
}

func TestApplyLockdown_DefaultsToModelAPI(t *testing.T) {
	for _, allow := range []string{"", "*"} {
		cfg := ports.ContainerConfig{}
		require.NoError(t, ApplyLockdown(&cfg, map[string]string{"container.locked": "true", "container.network_allow": allow}))
		assert.Equal(t, []string{"api.anthropic.com"}, cfg.Locked.AllowHosts, allow)
	}
}

func TestApplyLockdown_NotLockedIsNoop(t *testing.T) {
	for _, wf := range []map[string]string{{}, {"container.locked": "false"}, {"container.network_allow": "github.com"}} {
		cfg := ports.ContainerConfig{Image: "proj:latest"}
		require.NoError(t, ApplyLockdown(&cfg, wf))
		assert.Nil(t, cfg.Locked, "%v", wf)
	}
}

func TestApplyLockdown_RejectsOtherValues(t *testing.T) {
	cfg := ports.ContainerConfig{}
	err := ApplyLockdown(&cfg, map[string]string{"container.locked": "yes"})
	assert.ErrorContains(t, err, "must be true or false")
	assert.Nil(t, cfg.Locked, "never a silent fall-back to an unrestricted container")
}

func TestLockedConfig_Forwards(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:50051")
	t.Setenv("CLOCHE_HTTP", "")
	assert.Equal(t, []string{"host.docker.internal:50051"}, lockedConfig(nil).ForwardAddrs)
}

// The sidecar must forward the daemon's HTTP port as well as gRPC, once each.
func TestLockedConfig_ForwardsHTTPPort(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "0.0.0.0:50051")
	for _, httpAddr := range []string{"127.0.0.1:8080", "0.0.0.0:8080", "localhost:8080", ":8080", "http://localhost:8080"} {
		t.Setenv("CLOCHE_HTTP", httpAddr)
		argv, err := egressCmd(lockedConfig(nil))
		require.NoError(t, err, httpAddr)
		assert.Contains(t, strings.Join(argv, " "),
			"--forward :50051=host.docker.internal:50051 --forward :8080=host.docker.internal:8080", httpAddr)
	}

	// Same port for both: one sidecar listener, not two.
	t.Setenv("CLOCHE_ADDR", "0.0.0.0:8080")
	t.Setenv("CLOCHE_HTTP", "localhost:8080")
	argv, err := egressCmd(lockedConfig(nil))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(strings.Join(argv, " "), "--forward"), argv)
}

func TestLockedWrapperCmd(t *testing.T) {
	cmd := lockedWrapperCmd([]string{"cloche-agent"})
	assert.Contains(t, cmd, "-exec chown -h root:root {} +")
	assert.Contains(t, cmd, "! -type l -exec chmod go-w,u-w {} +")
	assert.NotContains(t, cmd, "chown -R agent:agent /workspace ")
	assert.NotContains(t, cmd, "; exec")
	assert.Contains(t, cmd, " && exec gosu agent cloche-agent")
	assert.Contains(t, cmd, "|| true; }")
	assert.Contains(t, cmd, "lock-down could not be applied")
	// Only the .claude chown may be allowed to fail.
	assert.Equal(t, 1, strings.Count(cmd, "|| true"))
}

// A failing lock step must stop the script before gosu runs.
func TestLockedWrapperCmd_FailsClosed(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "gosu.log")
	stub := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	}
	stub("find", "exit 0")
	stub("mkdir", "exit 0")
	stub("touch", "exit 0")
	stub("chmod", "exit 0")
	stub("gosu", "echo called >> "+log)

	run := func(chownBody string) (string, error) {
		stub("chown", chownBody)
		cmd := exec.Command("/bin/sh", "-c", lockedWrapperCmd([]string{"cloche-agent"}))
		cmd.Env = []string{"PATH=" + dir}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := run("exit 1")
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, lockdownFailedExitCode, exitErr.ExitCode())
	assert.Contains(t, out, "lock-down could not be applied")
	_, statErr := os.Stat(log)
	assert.True(t, os.IsNotExist(statErr), "gosu must not run when a lock step fails")

	// Only the /home/agent/.claude chown may fail.
	_, err = run(`case "$*" in *home/agent/.claude*) exit 1;; esac`)
	require.NoError(t, err)
	_, statErr = os.Stat(log)
	assert.NoError(t, statErr, "gosu runs when only the .claude chown fails")
}

func TestEgressCmd(t *testing.T) {
	argv, err := egressCmd(&ports.LockedConfig{
		AllowHosts:   []string{"api.anthropic.com"},
		ForwardAddrs: []string{"host.docker.internal:50051"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"cloche-agent", "egress", "--listen", ":3128",
		"--allow", "api.anthropic.com:443", "--forward", ":50051=host.docker.internal:50051"}, argv)
	_, err = egressCmd(&ports.LockedConfig{AllowHosts: []string{"*"}})
	assert.Error(t, err, "a wildcard-everything allowlist is refused")
}

func TestLockedNetworkArgs_NoPrivilegesNoDefaultRoute(t *testing.T) {
	args := strings.Join(lockedNetworkArgs("net1", "10.0.0.2"), " ")
	assert.Contains(t, args, "--network net1")
	assert.Contains(t, args, "host.docker.internal:10.0.0.2")
	assert.Contains(t, args, "HTTPS_PROXY=http://10.0.0.2:3128")
	assert.Contains(t, args, "no-new-privileges")
	assert.NotContains(t, args, "--privileged")
	assert.NotContains(t, args, "cap-add")
}

// lockedImageOrSkip skips unless docker and the agent image (which has the
// agent user and gosu the lock-down wrapper needs) are available.
func lockedImageOrSkip(t *testing.T) string {
	t.Helper()
	skipDockerIfUnavailable(t)
	const image = "cloche-agent:latest"
	if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
		t.Skip(image + " not built; run `make docker-build`")
	}
	return image
}

func TestLockedContainer_ProjectWriteFails(t *testing.T) {
	image := lockedImageOrSkip(t)
	proj := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(proj, "CLAUDE.md"), []byte("x"), 0o644))
	// A container is seeded from a committed base (CLOCHE-A236), so the
	// locked workspace holds a .git as well as the project files.
	git(t, proj, "init", "-q", "-b", "master")
	git(t, proj, "add", "-A")
	git(t, proj, "commit", "-q", "-m", "base")
	seed := &ports.PushSeed{RepoDir: proj, BaseSHA: git(t, proj, "rev-parse", "HEAD"), Branch: "master"}

	rt, err := NewRuntime()
	require.NoError(t, err)
	ctx := context.Background()
	locked := &ports.LockedConfig{}
	// The run ID names the container, and the features suite runs this test
	// too, possibly at the same time.
	suffix := fmt.Sprintf("-%d", time.Now().UnixNano())
	// run runs cmd as the agent user in a fresh locked container and returns
	// the exit code.
	run := func(id string, _ func(cid string), cmd ...string) int {
		cid, err := rt.Start(ctx, ports.ContainerConfig{
			Image: image, RunID: id + suffix, ProjectDir: proj, SeedPush: seed, Cmd: cmd, Locked: locked,
		})
		require.NoError(t, err)
		defer rt.Remove(ctx, cid)
		code, err := rt.Wait(ctx, cid)
		require.NoError(t, err)
		require.NotEqual(t, lockdownFailedExitCode, code, "lock-down failed")
		return code
	}
	// The refusals below mean something only if the files are there.
	assert.Equal(t, 0, run("lock-w0", nil, "test", "-f", "/workspace/CLAUDE.md", "-a", "-f", "/workspace/.git/HEAD"),
		"the workspace is seeded, .git included")
	assert.NotEqual(t, 0, run("lock-w1", nil, "touch", "/workspace/CLAUDE.md"), "project file write must fail")
	assert.NotEqual(t, 0, run("lock-w2", nil, "touch", "/workspace/new-file"), "new project file must fail")
	assert.NotEqual(t, 0, run("lock-g1", nil, "touch", "/workspace/.git/config"), ".git file write must fail")
	assert.NotEqual(t, 0, run("lock-g2", nil, "touch", "/workspace/.git/new-file"), "new file in .git must fail")
	assert.NotEqual(t, 0, run("lock-g3", nil, "touch", "/workspace/.git/objects/new-file"), "new git object must fail")
	assert.NotEqual(t, 0, run("lock-g4", nil, "mv", "/workspace/.git", "/workspace/.git-moved"), "replacing .git must fail")
}

// fakeDockerLog installs a fake docker that logs argv and reports an egress
// network label for inspect.
func fakeDockerLog(t *testing.T) string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1\" in inspect) echo cloche-locked-x;; esac\nexit 0\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// Stopping a locked container (the end of a failed or kept run) removes the
// sidecar but not the main container or the network.
func TestStop_RemovesSidecarKeepsContainerAndNetwork(t *testing.T) {
	log := fakeDockerLog(t)
	require.NoError(t, (&Runtime{}).Stop(context.Background(), "main1"))
	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "stop main1")
	assert.Contains(t, calls, "rm -f cloche-locked-x-egress")
	assert.NotContains(t, calls, "rm -f main1")
	assert.NotContains(t, calls, "network rm")
}

// Remove still removes the network, and tolerates the sidecar being gone.
func TestRemove_RemovesNetworkAfterSidecarGone(t *testing.T) {
	log := fakeDockerLog(t)
	require.NoError(t, (&Runtime{}).Remove(context.Background(), "main1"))
	data, _ := os.ReadFile(log)
	assert.Contains(t, string(data), "network rm cloche-locked-x")
	assert.Contains(t, string(data), "rm -f main1")
}

// RemoveEgressNetwork removes the sidecar and the network of a stopped,
// kept container: it disconnects the container first and never removes it.
func TestRemoveEgressNetwork_KeepsContainer(t *testing.T) {
	log := fakeDockerLog(t)
	(&Runtime{}).RemoveEgressNetwork(context.Background(), "main1")
	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "rm -f cloche-locked-x-egress")
	assert.Contains(t, calls, "network disconnect -f cloche-locked-x main1")
	assert.Contains(t, calls, "network rm cloche-locked-x")
	assert.Less(t, strings.Index(calls, "network disconnect"), strings.Index(calls, "network rm"))
	assert.NotContains(t, calls, "rm -f main1")
}

// fakeDockerSweep installs a fake docker that logs argv and reports two
// leftover egress networks: cloche-locked-dead (stopped main container "dead",
// plus a sidecar) and cloche-locked-live (main container "live" still running),
// and a stray sidecar cloche-locked-gone-egress whose network is already gone.
func fakeDockerSweep(t *testing.T) string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$1 $2 $4" in
"network ls "*) printf 'cloche-locked-dead\ncloche-locked-live\nbridge\n' ;;
"ps -a name=cloche-locked-") printf 'cloche-locked-dead-egress\ncloche-locked-live-egress\ncloche-locked-gone-egress\n' ;;
"ps -a label=cloche.egress-network=cloche-locked-dead") echo "dead exited" ;;
"ps -a label=cloche.egress-network=cloche-locked-live") echo "live running" ;;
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
	assert.Equal(t, []string{"cloche-locked-dead", "cloche-locked-gone"}, swept)

	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "network disconnect -f cloche-locked-dead dead")
	assert.Contains(t, calls, "rm -f cloche-locked-dead-egress")
	assert.Contains(t, calls, "network rm cloche-locked-dead")
	assert.Less(t, strings.Index(calls, "network disconnect"), strings.Index(calls, "network rm cloche-locked-dead"))
	assert.Contains(t, calls, "rm -f cloche-locked-gone-egress")
	assert.NotContains(t, calls, "rm -f dead")
	assert.NotContains(t, calls, "rm -f cloche-locked-live-egress")
	assert.NotContains(t, calls, "network rm cloche-locked-live")
	assert.NotContains(t, calls, "network rm bridge")
}
