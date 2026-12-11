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

func TestApplyProfile_DRA(t *testing.T) {
	cfg := ports.ContainerConfig{Image: "proj:latest"}
	require.NoError(t, ApplyProfile(&cfg, "dra-perf", map[string]string{"container.profile": "dra"}))
	assert.Equal(t, DRAImage, cfg.Image)
	require.NotNil(t, cfg.Locked)
	assert.Equal(t, []string{".cloche/dras/dra-perf/notes.md"}, cfg.Locked.WritablePaths)
	assert.Contains(t, cfg.Locked.AllowHosts, "api.anthropic.com")
}

func TestApplyProfile_ExplicitImageAndNotes(t *testing.T) {
	cfg := ports.ContainerConfig{Image: "proj:latest"}
	require.NoError(t, ApplyProfile(&cfg, "w", map[string]string{
		"container.profile": "dra", "container.image": "my-dra:1", "container.notes": ".cloche/dras/x/notes.md",
	}))
	assert.Equal(t, "proj:latest", cfg.Image, "explicit image is chosen by the caller's resolution, not overridden")
	assert.Equal(t, []string{".cloche/dras/x/notes.md"}, cfg.Locked.WritablePaths)
}

func TestApplyProfile_NoProfileIsNoop(t *testing.T) {
	cfg := ports.ContainerConfig{Image: "proj:latest"}
	require.NoError(t, ApplyProfile(&cfg, "w", map[string]string{}))
	assert.Nil(t, cfg.Locked)
}

func TestApplyProfile_Rejects(t *testing.T) {
	for _, notes := range []string{"../x", "/etc/passwd", "a/../../b", ".", "a'b"} {
		cfg := ports.ContainerConfig{}
		err := ApplyProfile(&cfg, "w", map[string]string{"container.profile": "dra", "container.notes": notes})
		assert.Error(t, err, notes)
		assert.Nil(t, cfg.Locked)
	}
	err := ApplyProfile(&ports.ContainerConfig{}, "w", map[string]string{"container.profile": "typo"})
	assert.ErrorContains(t, err, "unknown container profile")
}

func TestDRAProfile_Forwards(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:50051")
	t.Setenv("CLOCHE_HTTP", "")
	lc := DRAProfile(".cloche/dras/a/notes.md")
	assert.Equal(t, []string{"host.docker.internal:50051"}, lc.ForwardAddrs)
}

// The DRA API (`cloche tasks ...`) lives on the HTTP listener, so the sidecar
// must forward that port as well as gRPC, once each.
func TestDRAProfile_ForwardsHTTPPort(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "0.0.0.0:50051")
	for _, httpAddr := range []string{"127.0.0.1:8080", "0.0.0.0:8080", "localhost:8080", ":8080", "http://localhost:8080"} {
		t.Setenv("CLOCHE_HTTP", httpAddr)
		argv, err := egressCmd(DRAProfile("n.md"))
		require.NoError(t, err, httpAddr)
		assert.Contains(t, strings.Join(argv, " "),
			"--forward :50051=host.docker.internal:50051 --forward :8080=host.docker.internal:8080", httpAddr)
	}

	// Same port for both: one sidecar listener, not two.
	t.Setenv("CLOCHE_ADDR", "0.0.0.0:8080")
	t.Setenv("CLOCHE_HTTP", "localhost:8080")
	argv, err := egressCmd(DRAProfile("n.md"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(strings.Join(argv, " "), "--forward"), argv)
}

func TestLockedWrapperCmd(t *testing.T) {
	cmd := lockedWrapperCmd([]string{"cloche-agent"}, []string{".cloche/dras/a/notes.md"})
	assert.Contains(t, cmd, "-exec chown -h root:root {} +")
	assert.Contains(t, cmd, "! -type l -exec chmod go-w,u-w {} +")
	assert.Contains(t, cmd, "chown agent:agent '/workspace/.cloche/dras/a/notes.md'")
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
		cmd := exec.Command("/bin/sh", "-c", lockedWrapperCmd([]string{"cloche-agent"}, []string{"n.md"}))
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

// The DRA image must not ship build tools, a tracker CLI or git (CLOCHE-A128).
func TestDRADockerfile_NoBuildTools(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "docker", "cloche-dra", "Dockerfile"))
	require.NoError(t, err)
	// Only the final stage ships; the stages before the last FROM are builders.
	text := string(data)
	final := text[strings.LastIndex(text, "\nFROM "):]
	for _, banned := range []string{" golang", "gcc", "build-essential", " make", "/usr/local/go", " gh ", " bd ", "openssh", "id_ed25519", "gh_token"} {
		assert.NotContains(t, final, banned, "final DRA image stage must not include %q", banned)
	}
	for _, want := range []string{"cloche-agent", "/cloche ", "claude-code", "ca-certificates git "} {
		assert.Contains(t, final, want)
	}
	assert.NotContains(t, strings.ToLower(text), "saga", "the DRA image ships no saga binary")
}

func draImageOrSkip(t *testing.T) {
	t.Helper()
	skipDockerIfUnavailable(t)
	if err := exec.Command("docker", "image", "inspect", DRAImage).Run(); err != nil {
		t.Skip(DRAImage + " not built; run `make docker-dra`")
	}
}

func TestDRAImage_HasNoBuildTools(t *testing.T) {
	draImageOrSkip(t)
	for _, tool := range []string{"go", "gcc", "cc", "make", "bd", "gh"} {
		out, err := exec.Command("docker", "run", "--rm", "--entrypoint", "sh", DRAImage, "-c", "command -v "+tool).CombinedOutput()
		assert.Error(t, err, "%s must not be in the DRA image (found: %s)", tool, out)
	}
	out, err := exec.Command("docker", "run", "--rm", "--entrypoint", "sh", DRAImage, "-c", "command -v saga").CombinedOutput()
	assert.Error(t, err, "saga must not be in the DRA image (found: %s)", out)
	for _, tool := range []string{"cloche-agent", "cloche", "clo", "claude", "git"} {
		out, err := exec.Command("docker", "run", "--rm", "--entrypoint", "sh", DRAImage, "-c", "command -v "+tool).CombinedOutput()
		assert.NoError(t, err, "%s must be in the DRA image: %s", tool, out)
	}
}

func TestLockedContainer_ProjectWriteFails(t *testing.T) {
	draImageOrSkip(t)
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
	locked := &ports.LockedConfig{WritablePaths: []string{"notes.md"}}
	// The run ID names the container, and the features suite runs this test
	// too, possibly at the same time.
	suffix := fmt.Sprintf("-%d", time.Now().UnixNano())
	// run runs cmd as the agent user in a fresh locked container, passes the
	// stopped container to after (if any) and returns the exit code.
	run := func(id string, after func(cid string), cmd ...string) int {
		cid, err := rt.Start(ctx, ports.ContainerConfig{
			Image: DRAImage, RunID: id + suffix, ProjectDir: proj, SeedPush: seed, Cmd: cmd, Locked: locked,
		})
		require.NoError(t, err)
		defer rt.Remove(ctx, cid)
		code, err := rt.Wait(ctx, cid)
		require.NoError(t, err)
		require.NotEqual(t, lockdownFailedExitCode, code, "lock-down failed")
		if after != nil {
			after(cid)
		}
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

	writeBack := func(cid string) {
		sess := &ContainerSession{ContainerID: cid, hostProjectDir: proj, locked: locked}
		require.NoError(t, copyWritableOut(ctx, rt, sess))
	}
	// Cmd is joined into the wrapper's shell script, hence the quotes.
	assert.Equal(t, 0, run("lock-w3", writeBack, "sh", "-c", "'echo remembered > /workspace/notes.md'"), "notes.md is writable")
	got, err := os.ReadFile(filepath.Join(proj, "notes.md"))
	require.NoError(t, err)
	assert.Equal(t, "remembered\n", string(got), "notes.md is written back to the host")
}

// fakeDockerLog installs a fake docker that logs argv and reports an egress
// network label for inspect.
func fakeDockerLog(t *testing.T) string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\ncase \"$1\" in inspect) echo cloche-dra-x;; esac\nexit 0\n"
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
	assert.Contains(t, calls, "rm -f cloche-dra-x-egress")
	assert.NotContains(t, calls, "rm -f main1")
	assert.NotContains(t, calls, "network rm")
}

// Remove still removes the network, and tolerates the sidecar being gone.
func TestRemove_RemovesNetworkAfterSidecarGone(t *testing.T) {
	log := fakeDockerLog(t)
	require.NoError(t, (&Runtime{}).Remove(context.Background(), "main1"))
	data, _ := os.ReadFile(log)
	assert.Contains(t, string(data), "network rm cloche-dra-x")
	assert.Contains(t, string(data), "rm -f main1")
}

// RemoveEgressNetwork removes the sidecar and the network of a stopped,
// kept container: it disconnects the container first and never removes it.
func TestRemoveEgressNetwork_KeepsContainer(t *testing.T) {
	log := fakeDockerLog(t)
	(&Runtime{}).RemoveEgressNetwork(context.Background(), "main1")
	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "rm -f cloche-dra-x-egress")
	assert.Contains(t, calls, "network disconnect -f cloche-dra-x main1")
	assert.Contains(t, calls, "network rm cloche-dra-x")
	assert.Less(t, strings.Index(calls, "network disconnect"), strings.Index(calls, "network rm"))
	assert.NotContains(t, calls, "rm -f main1")
}

// fakeDockerSweep installs a fake docker that logs argv and reports two
// leftover egress networks: cloche-dra-dead (stopped main container "dead",
// plus a sidecar) and cloche-dra-live (main container "live" still running),
// and a stray sidecar cloche-dra-gone-egress whose network is already gone.
func fakeDockerSweep(t *testing.T) string {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$1 $2 $4" in
"network ls "*) printf 'cloche-dra-dead\ncloche-dra-live\nbridge\n' ;;
"ps -a name=cloche-dra-") printf 'cloche-dra-dead-egress\ncloche-dra-live-egress\ncloche-dra-gone-egress\n' ;;
"ps -a label=cloche.egress-network=cloche-dra-dead") echo "dead exited" ;;
"ps -a label=cloche.egress-network=cloche-dra-live") echo "live running" ;;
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
	assert.Equal(t, []string{"cloche-dra-dead", "cloche-dra-gone"}, swept)

	data, _ := os.ReadFile(log)
	calls := string(data)
	assert.Contains(t, calls, "network disconnect -f cloche-dra-dead dead")
	assert.Contains(t, calls, "rm -f cloche-dra-dead-egress")
	assert.Contains(t, calls, "network rm cloche-dra-dead")
	assert.Less(t, strings.Index(calls, "network disconnect"), strings.Index(calls, "network rm cloche-dra-dead"))
	assert.Contains(t, calls, "rm -f cloche-dra-gone-egress")
	assert.NotContains(t, calls, "rm -f dead")
	assert.NotContains(t, calls, "rm -f cloche-dra-live-egress")
	assert.NotContains(t, calls, "network rm cloche-dra-live")
	assert.NotContains(t, calls, "network rm bridge")
}

// symlinkCopyRuntime stands in for a container that wrote a symlink where the
// host expects a regular file: CopyFrom leaves a symlink at dst.
type symlinkCopyRuntime struct {
	ports.ContainerRuntime
	target string
}

func (r symlinkCopyRuntime) CopyFrom(_ context.Context, _, _, dst string) error {
	if err := os.Remove(dst); err != nil {
		return err
	}
	return os.Symlink(r.target, dst)
}

func TestCopyWritableOut_RefusesContainerWrittenSymlink(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	require.NoError(t, os.WriteFile(secret, []byte("host secret"), 0o600))
	proj := t.TempDir()
	sess := &ContainerSession{ContainerID: "c", hostProjectDir: proj,
		locked: &ports.LockedConfig{WritablePaths: []string{"notes.md"}}}
	err := copyWritableOut(context.Background(), symlinkCopyRuntime{target: secret}, sess)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing notes.md from container")
	assert.NoFileExists(t, filepath.Join(proj, "notes.md"), "nothing may be published to the host")
}
