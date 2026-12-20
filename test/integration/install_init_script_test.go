package integration_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/config"
)

// These tests run the real Makefile `install` recipe and
// scripts/install-init-script.sh against a fake host in a temp dir:
//
//	<dir>/repo     copy of Makefile + the script, with fake bin/ binaries
//	<dir>/fakebin  fake sudo, id, pgrep, pkill, cloche and service managers
//	<dir>/toolbin  symlinks to the real coreutils the recipe needs
//	<dir>/root     fake filesystem root (CLOCHE_INIT_ROOT)
//	<dir>/state    fake daemon / sudo / service-manager bookkeeping
//
// Nothing touches the real host: make runs with -o build -o docker-build.

const installUser = "installer"

type installHost struct {
	dir      string
	sudoMode string // "allow", "deny" or "absent"
	before   map[string]string
	out      string
	exitCode int
	port     int  // the daemon's gRPC port for this host: a free ephemeral one
	noLookup bool // leave readlink out of PATH so no listener can be attributed
}

func (h *installHost) p(parts ...string) string {
	return filepath.Join(append([]string{h.dir}, parts...)...)
}

func writeExec(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o755))
}

// newInstallHost creates a fake host: "systemd" or "init.d".
func newInstallHost(t *testing.T, kind string) *installHost {
	t.Helper()
	h := &installHost{dir: t.TempDir(), sudoMode: "allow"}
	dirs := []string{"root/etc", "prefix", "home", "state", "fakebin", "toolbin"}
	if kind == "systemd" {
		dirs = append(dirs, "root/run/systemd/system", "root/etc/systemd/system")
	} else {
		dirs = append(dirs, "root/etc/init.d")
	}
	for _, d := range dirs {
		require.NoError(t, os.MkdirAll(h.p(d), 0o755))
	}
	// Stand-in daemons run as a process named cloched, as the pid check needs.
	sleepBin, err := exec.LookPath("sleep")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(h.p("fakeproc"), 0o755))
	require.NoError(t, os.Symlink(sleepBin, h.p("fakeproc", "cloched")))
	h.port = freePort(t)
	return h
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func (h *installHost) unitPath() string { return h.p("root/etc/systemd/system/cloched.service") }

func (h *installHost) buildSandbox(t *testing.T) string {
	t.Helper()
	for src, dst := range map[string]string{
		"../../Makefile":                       "repo/Makefile",
		"../../scripts/install-init-script.sh": "repo/scripts/install-init-script.sh",
		"../../scripts/cloched-pid.sh":         "repo/scripts/cloched-pid.sh",
	} {
		b, err := os.ReadFile(src)
		require.NoError(t, err)
		writeExec(t, h.p(dst), string(b))
	}
	state := h.p("state")
	// Service-manager fakes log "<root|user> <cmd> <args>" (root = run via the
	// fake sudo) and refuse to change anything unless run as root.
	svcPrelude := fmt.Sprintf(`#!/bin/sh
who=user; [ "${FAKE_SUDO:-}" = 1 ] && who=root
echo "$who $(basename "$0") $*" >> %q/service.log
[ $who = root ] || { echo "$(basename "$0"): access denied" >&2; exit 1; }
`, state)
	// A fake daemon is a real process (sleep) whose pid is in the pid file,
	// like the one cloched writes; stopping it kills that pid.
	startDaemon := func(label string) string {
		return fmt.Sprintf("%q 300 >/dev/null 2>&1 </dev/null &\necho $! >> %q/allpids\necho $! > %q/cloched.pid\necho %s >> %q/procs\n", h.p("fakeproc", "cloched"), state, state, label, state)
	}
	// The fake only stops a process that really is a cloched, like the real one.
	stopDaemon := fmt.Sprintf("p=$(cat %q/cloched.pid 2>/dev/null)\n[ \"$(cat /proc/$p/comm 2>/dev/null)\" = cloched ] && kill $p 2>/dev/null\n: > %q/procs\n", state, state)
	svcStartStop := "  start)\n" + startDaemon("service") + "  ;;\n  stop)\n" + stopDaemon + "  ;;\n"
	fakes := map[string]string{
		"repo/bin/cloched":      fmt.Sprintf("#!/bin/sh\ntouch %q/cloched.started\n[ -e %q/old.exited ] && touch %q/old_gone_at_start\n", state, state, state) + startDaemon("nohup"),
		"repo/bin/cloche":       "#!/bin/sh\nexit 0\n",
		"repo/bin/cloche-agent": "#!/bin/sh\nexit 0\n",
		"fakebin/pgrep":         fmt.Sprintf("#!/bin/sh\necho \"pgrep $*\" >> %q/pgrep.log\ncat %q/procs %q/foreign 2>/dev/null\n", state, state, state),
		// The install must never kill by name.
		"fakebin/pkill": fmt.Sprintf("#!/bin/sh\necho \"pkill $*\" >> %q/pkill.log\nexit 1\n", state),
		// shutdown stops the daemon, unless a "hung" marker says it ignores it.
		"fakebin/cloche": fmt.Sprintf("#!/bin/sh\n[ \"$1\" = shutdown ] || exit 1\n[ -f %q/hung ] && exit 1\n[ -s %q/cloched.pid ] || exit 1\n", state, state) + stopDaemon,
		"fakebin/id": "#!/bin/sh\ncase \"$1\" in\n  -u) echo 1000 ;;\n  -un|-nu) echo " + installUser +
			" ;;\n  -gn|-ng) echo " + installUser + " ;;\n  *) echo 'uid=1000(" + installUser + ")' ;;\nesac\n",
		"fakebin/systemctl":   svcPrelude + "case \"$1\" in\n" + svcStartStop + "esac\n",
		"fakebin/update-rc.d": svcPrelude,
		"fakebin/service":     svcPrelude + "case \"$2\" in\n" + svcStartStop + "esac\n",
	}
	if h.sudoMode != "absent" {
		deny := "0"
		if h.sudoMode == "deny" {
			deny = "1"
		}
		// Fake sudo: logs each call, then grants or denies.
		fakes["fakebin/sudo"] = fmt.Sprintf(`#!/bin/sh
echo "sudo $*" >> %q/sudo.log
if [ %s = 1 ]; then
  [ "$1" = -v ] && echo "sudo: 3 incorrect password attempts" >&2
  exit 1
fi
case "$1" in
  -n) [ "$2" = true ] && exit 0; shift ;;
  -v) exit 0 ;;
esac
FAKE_SUDO=1 exec "$@"
`, state, deny)
	}
	for rel, content := range fakes {
		writeExec(t, h.p(rel), content)
	}
	t.Cleanup(func() {
		for _, pid := range strings.Fields(h.readOptional("state", "allpids")) {
			if n, err := strconv.Atoi(pid); err == nil {
				_ = syscall.Kill(n, syscall.SIGKILL)
			}
		}
	})
	for _, tool := range []string{"bash", "sh", "env", "install", "mkdir", "seq", "sleep", "nohup", "cat", "printf", "rm", "touch", "cut", "sed", "tr", "chmod", "basename", "kill", "dirname"} {
		if real, err := exec.LookPath(tool); err == nil {
			require.NoError(t, os.Symlink(real, h.p("toolbin", tool)))
		}
	}
	if !h.noLookup {
		if real, err := exec.LookPath("readlink"); err == nil {
			require.NoError(t, os.Symlink(real, h.p("toolbin", "readlink")))
		}
	}
	return h.p("fakebin") + ":" + h.p("toolbin")
}

// snapshot maps every file under the fake root to its content.
func (h *installHost) snapshot(t *testing.T) map[string]string {
	t.Helper()
	snap := map[string]string{}
	root := h.p("root")
	require.NoError(t, filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		b, err := os.ReadFile(path)
		snap[rel] = string(b)
		return err
	}))
	return snap
}

// makeInstall runs `make <args>` (e.g. "install INSTALL_LAUNCHER=1").
func (h *installHost) makeInstall(t *testing.T, args ...string) {
	t.Helper()
	makeBin, err := exec.LookPath("make")
	if err != nil {
		t.Skip("make not available")
	}
	pathEnv := h.buildSandbox(t)
	h.before = h.snapshot(t)
	full := append([]string{"-C", h.p("repo"), "-o", "build", "-o", "docker-build"}, args...)
	full = append(full, "PREFIX="+h.p("prefix"))
	cmd := exec.Command(makeBin, full...)
	// daemon-addr:ok runs only make, sh or the cloched-pid script; no cloche binary is started, so the daemon address is never dialled.
	cmd.Env = []string{"PATH=" + pathEnv, "HOME=" + h.p("home"), "USER=" + installUser, "CLOCHE_INIT_ROOT=" + h.p("root"),
		"CLOCHE_PID_FILE=" + h.p("state", "cloched.pid"), "CLOCHE_STOP_TIMEOUT=2", "CLOCHE_KILL_TIMEOUT=5",
		"CLOCHE_GRPC_PORT=" + strconv.Itoa(h.port), "CLOCHE_PORT_TIMEOUT=10"}
	if v := os.Getenv("CLOCHE_LOG"); v != "" {
		// daemon-addr:ok runs only make, sh or the cloched-pid script; no cloche binary is started, so the daemon address is never dialled.
		cmd.Env = append(cmd.Env, "CLOCHE_LOG="+v)
	}
	out, err := cmd.CombinedOutput()
	h.out = string(out)
	if ee, ok := err.(*exec.ExitError); ok {
		h.exitCode = ee.ExitCode()
	} else {
		require.NoError(t, err)
	}
}

// startDaemon runs a stand-in for the installed daemon: a real process whose
// pid is in the pid file, as cloched writes it.
func (h *installHost) startDaemon(t *testing.T, label string, ignoreTerm bool) *exec.Cmd {
	t.Helper()
	script := "exec " + h.p("fakeproc", "cloched") + " 300"
	if ignoreTerm {
		script = "trap '' TERM; " + script // ignored signals survive exec
	}
	cmd := exec.Command("sh", "-c", script)
	require.NoError(t, cmd.Start())
	go func() { _ = cmd.Wait() }() // reap, so a killed daemon is gone, not a zombie
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	require.NoError(t, os.WriteFile(h.p("state", "cloched.pid"), []byte(fmt.Sprintf("%d\n", cmd.Process.Pid)), 0o644))
	require.NoError(t, os.WriteFile(h.p("state", "procs"), []byte(label+"\n"), 0o644))
	return cmd
}

func (h *installHost) read(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(h.p(parts...))
	require.NoError(t, err, h.out)
	return string(b)
}

func (h *installHost) readOptional(parts ...string) string {
	b, _ := os.ReadFile(h.p(parts...))
	return string(b)
}

func (h *installHost) requireInstalled(t *testing.T) {
	t.Helper()
	require.Equal(t, 0, h.exitCode, h.out)
	for _, b := range []string{"cloche", "cloched", "cloche-agent"} {
		assert.FileExists(t, h.p("prefix", "bin", b))
	}
}

func (h *installHost) assertServiceLogInOrder(t *testing.T, want ...string) {
	t.Helper()
	var lines []string
	if log := h.readOptional("state", "service.log"); log != "" {
		lines = strings.Split(log, "\n")
	}
	i := 0
	for _, line := range lines {
		if i < len(want) && line == want[i] {
			i++
		}
	}
	require.Equal(t, len(want), i, "service manager calls %q missing from:\n%s", want, strings.Join(lines, "\n"))
}

func (h *installHost) assertRootUnchanged(t *testing.T) {
	t.Helper()
	assert.Equal(t, h.before, h.snapshot(t), "fake root must be untouched")
}

func TestInstall_SystemdHostInstallsUnitThatLoadsTheEnvFile(t *testing.T) {
	h := newInstallHost(t, "systemd")
	envFile := h.p("home", ".config", "cloche", "env")
	require.NoError(t, os.MkdirAll(filepath.Dir(envFile), 0o755))
	require.NoError(t, os.WriteFile(envFile, []byte("PROJECT_REGION=eu\n"), 0o600))

	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)

	unit := h.read(t, "root/etc/systemd/system/cloched.service")
	assert.Contains(t, unit, "ExecStart="+h.p("prefix", "bin", "cloched")+"\n")
	assert.Regexp(t, `(?m)^User=`+installUser+`$`, unit)
	// One optional EnvironmentFile line, from the installing user's home,
	// after the PATH line.
	var envLines []string
	for _, line := range strings.Split(unit, "\n") {
		if strings.HasPrefix(line, "EnvironmentFile=") {
			envLines = append(envLines, line)
		}
	}
	assert.Equal(t, []string{"EnvironmentFile=-" + h.p("home") + "/.config/cloche/env"}, envLines)
	assert.Less(t, strings.Index(unit, "\nEnvironment=\"PATH="), strings.Index(unit, "\nEnvironmentFile="), unit)
	h.assertServiceLogInOrder(t, "root systemctl daemon-reload", "root systemctl enable cloched.service")
	// The installer never touches an existing env file.
	assert.Equal(t, "PROJECT_REGION=eu\n", h.read(t, "home", ".config", "cloche", "env"))
	// sudo is first asked for after the binaries are installed.
	assert.NotEmpty(t, h.readOptional("state", "sudo.log"))
}

func TestInstall_InitdHostInstallsExecutableScriptWithoutEnvFile(t *testing.T) {
	h := newInstallHost(t, "init.d")
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)

	assert.Regexp(t, `(?m)^==> Boot mechanism: init\.d$`, h.out)
	path := h.p("root/etc/init.d/cloched")
	fi, err := os.Lstat(path)
	require.NoError(t, err, h.out)
	assert.Equal(t, os.FileMode(0o755), fi.Mode().Perm())
	script := h.read(t, "root/etc/init.d/cloched")
	assert.Contains(t, script, `DAEMON="`+h.p("prefix", "bin", "cloched")+`"`+"\n")
	assert.Regexp(t, `(?m)^RUN_AS="`+installUser+`"$`, script)
	assert.NotContains(t, script, `RUN_AS="root"`)
	assert.NotContains(t, script, ".config/cloche/env")
	h.assertServiceLogInOrder(t, "root update-rc.d cloched defaults")
}

func TestInstall_ExistingUnitIsLeftUntouched(t *testing.T) {
	h := newInstallHost(t, "systemd")
	require.NoError(t, os.WriteFile(h.unitPath(), []byte("# hand-edited cloched unit\n[Service]\nUser=someone\n"), 0o644))
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	assert.Regexp(t, `(?m)^==> cloched service already installed at \S+, leaving untouched$`, h.out)
	h.assertRootUnchanged(t)
}

func TestInstall_WithoutInstallLauncherTheStepIsSkippedWithoutSudo(t *testing.T) {
	for name, existing := range map[string]bool{"no unit installed": false, "existing unit": true} {
		t.Run(name, func(t *testing.T) {
			h := newInstallHost(t, "systemd")
			if existing {
				require.NoError(t, os.WriteFile(h.unitPath(), []byte("[Service]\nUser=someone\n"), 0o644))
			}
			h.makeInstall(t, "install")
			h.requireInstalled(t)
			assert.Empty(t, h.readOptional("state", "sudo.log"), "sudo must not be requested")
			assert.Equal(t, 1, strings.Count(h.out, "==> Boot-time init script step skipped"), h.out)
			h.assertRootUnchanged(t)
		})
	}
}

func TestInstall_UnusableSudoWarnsAndStillSucceeds(t *testing.T) {
	for _, mode := range []string{"deny", "absent"} {
		t.Run(mode, func(t *testing.T) {
			h := newInstallHost(t, "systemd")
			h.sudoMode = mode
			h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
			h.requireInstalled(t)
			assert.Regexp(t, `(?m)^==> WARNING: boot-time init script `+regexp.QuoteMeta("/etc/systemd/system/cloched.service")+` was NOT installed`, h.out)
			h.assertRootUnchanged(t)
			// The daemon is still started directly.
			assert.FileExists(t, h.p("state", "cloched.started"), h.out)
			assert.Regexp(t, `(?m)^==> cloched running \(pid \d+\)$`, h.out)
		})
	}
}

func TestInstall_WithAnInstalledUnitClochedRestartsThroughTheServiceManager(t *testing.T) {
	h := newInstallHost(t, "systemd")
	unit := "[Service]\nUser=" + installUser + "\nExecStart=" + h.p("prefix", "bin", "cloched") + "\n"
	require.NoError(t, os.WriteFile(h.unitPath(), []byte(unit), 0o644))
	h.startDaemon(t, "service", false)

	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	h.assertServiceLogInOrder(t, "root systemctl stop cloched.service", "root systemctl start cloched.service")
	assert.Equal(t, []string{"service"}, strings.Fields(h.read(t, "state", "procs")), "exactly one cloched must run")
}

// The sudo-home shell test runs the installer as if under sudo (HOME=/root,
// SUDO_USER=alice) and asserts ExecStart and PATH under alice's home, no
// /root, an explicit PREFIX winning, and the real /etc untouched.
func TestInstallScript_UnderSudoUsesTheInstallingUsersHome(t *testing.T) {
	out, err := exec.Command("bash", "../../scripts/install-init-script_sudo_home_test.sh").CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "PASS")

	// The env file line also names alice's home, never root's.
	dir := t.TempDir()
	sb, err := exec.Command("bash", "../../scripts/install-init-script_sudo_home_test.sh", "--sandbox", dir, "sudo").CombinedOutput()
	require.NoError(t, err, string(sb))
	b, err := os.ReadFile(filepath.Join(dir, "root/etc/systemd/system/cloched.service"))
	require.NoError(t, err)
	assert.Contains(t, string(b), "\nEnvironmentFile=-"+dir+"/home/alice/.config/cloche/env\n")
	assert.NotContains(t, string(b), "/root")
}

func pidAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// Dev containers hold cloched/fakecloched processes (zombies, live test
// daemons) that a name match finds too. The install waits on the stopped
// daemon's pid only: it finishes at once, kills nothing by name, and leaves
// the foreign process alone.
func TestInstall_ForeignClochedProcessesDoNotBlockTheInstall(t *testing.T) {
	h := newInstallHost(t, "init.d")
	daemon := h.startDaemon(t, "old", false)
	foreign := exec.Command("sleep", "300")
	require.NoError(t, foreign.Start())
	go func() { _ = foreign.Wait() }()
	t.Cleanup(func() { _ = foreign.Process.Kill() })
	require.NoError(t, os.WriteFile(h.p("state", "foreign"), []byte(fmt.Sprintf("%d\n", foreign.Process.Pid)), 0o644))

	start := time.Now()
	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.Less(t, time.Since(start), 8*time.Second, "must not wait out the timeouts")
	assert.NotContains(t, h.out, "SIGKILL")
	assert.Empty(t, h.readOptional("state", "pkill.log"), "never pkill by name")
	assert.Eventually(t, func() bool { return !pidAlive(daemon.Process.Pid) }, 2*time.Second, 50*time.Millisecond, "the old daemon was stopped")
	assert.True(t, pidAlive(foreign.Process.Pid), "the foreign process must survive")
	assert.Regexp(t, `(?m)^==> cloched running \(pid \d+\)$`, h.out)
}

// A daemon that ignores shutdown and SIGTERM is killed by its pid after the
// timeout; the foreign process is still left alone.
func TestInstall_HungDaemonIsKilledByPidNotByName(t *testing.T) {
	h := newInstallHost(t, "init.d")
	daemon := h.startDaemon(t, "old", true)
	foreign := exec.Command("sleep", "300")
	require.NoError(t, foreign.Start())
	go func() { _ = foreign.Wait() }()
	t.Cleanup(func() { _ = foreign.Process.Kill() })
	require.NoError(t, os.WriteFile(h.p("state", "foreign"), []byte(fmt.Sprintf("%d\n", foreign.Process.Pid)), 0o644))
	require.NoError(t, os.WriteFile(h.p("state", "hung"), nil, 0o644))

	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.Contains(t, h.out, fmt.Sprintf("cloched (pid %d) still running after 2s, sending SIGKILL", daemon.Process.Pid))
	assert.False(t, pidAlive(daemon.Process.Pid), "the hung daemon was killed")
	assert.Empty(t, h.readOptional("state", "pkill.log"), "never pkill by name")
	assert.True(t, pidAlive(foreign.Process.Pid), "the foreign process must survive")
}

// logLine returns the value after prefix on the first line starting with it.
func logLine(t *testing.T, text, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("no line starting %q in:\n%s", prefix, text)
	return ""
}

// initdLog evaluates the generated script's LOG assignment under sh, with
// CLOCHE_LOG set to override (or unset when empty).
func initdLog(t *testing.T, script, override string) string {
	t.Helper()
	assign := "LOG=" + logLine(t, script, "LOG=")
	cmd := exec.Command("sh", "-c", `RUN_HOME=/nonexistent; `+assign+`; printf %s "$LOG"`)
	// daemon-addr:ok runs only make, sh or the cloched-pid script; no cloche binary is started, so the daemon address is never dialled.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if override != "" {
		// daemon-addr:ok runs only make, sh or the cloched-pid script; no cloche binary is started, so the daemon address is never dialled.
		cmd.Env = append(cmd.Env, "CLOCHE_LOG="+override)
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func TestInstall_InitdScriptLogsToTheDefaultLogPath(t *testing.T) {
	h := newInstallHost(t, "init.d")
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	script := h.read(t, "root/etc/init.d/cloched")
	assert.NotContains(t, script, "/tmp/cloched.log")
	want := h.p("home", ".config", "cloche", "cloched.log")
	assert.Equal(t, want, initdLog(t, script, ""))
	// CLOCHE_LOG wins when set.
	assert.Equal(t, "/var/tmp/x.log", initdLog(t, script, "/var/tmp/x.log"))
}

func TestInstall_SystemdUnitAppendsToTheDefaultLogPath(t *testing.T) {
	h := newInstallHost(t, "systemd")
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	unit := h.read(t, "root/etc/systemd/system/cloched.service")
	want := "append:" + h.p("home", ".config", "cloche", "cloched.log")
	assert.Equal(t, want, logLine(t, unit, "StandardOutput="))
	assert.Equal(t, want, logLine(t, unit, "StandardError="))
	assert.DirExists(t, h.p("home", ".config", "cloche"))
	assert.Less(t, strings.Index(unit, "[Service]"), strings.Index(unit, "StandardOutput="))
	assert.Less(t, strings.Index(unit, "StandardOutput="), strings.Index(unit, "[Install]"))
}

func TestInstall_LogPathMatchesConfigDefaultLogPath(t *testing.T) {
	for _, kind := range []string{"systemd", "init.d"} {
		h := newInstallHost(t, kind)
		h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
		h.requireInstalled(t)
		t.Setenv("HOME", h.p("home"))
		t.Setenv("CLOCHE_LOG", "")
		want := config.DefaultLogPath()
		if kind == "systemd" {
			unit := h.read(t, "root/etc/systemd/system/cloched.service")
			assert.Equal(t, "append:"+want, logLine(t, unit, "StandardOutput="))
		} else {
			assert.Equal(t, want, initdLog(t, h.read(t, "root/etc/init.d/cloched"), ""))
		}
	}
}

func TestInstall_MakeFallbackLaunchLogsToTheDefaultLogPath(t *testing.T) {
	h := newInstallHost(t, "init.d")
	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.FileExists(t, h.p("home", ".config", "cloche", "cloched.log"))
}

func TestInstall_MakeFallbackLaunchHonorsClocheLog(t *testing.T) {
	h := newInstallHost(t, "init.d")
	custom := h.p("state", "custom", "x.log")
	t.Setenv("CLOCHE_LOG", custom)
	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.FileExists(t, custom)
	assert.NoFileExists(t, h.p("home", ".config", "cloche", "cloched.log"))
}

func TestNoTmpClochedLogPath(t *testing.T) {
	out, err := exec.Command("git", "-C", "../..", "grep", "-n", "/tmp/cloched.log", "--", "Makefile", "docs", "scripts", "cmd", "internal", ":!docs/CHANGELOG-DETAILED.md", ":!*_test.go").CombinedOutput()
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return // no matches
	}
	require.NoError(t, err, string(out))
	t.Errorf("stale /tmp/cloched.log references:\n%s", out)
}

func TestInstall_SystemdUnitHonorsClocheLogAtInstall(t *testing.T) {
	h := newInstallHost(t, "systemd")
	custom := h.p("state", "custom dir", "x.log")
	t.Setenv("CLOCHE_LOG", custom)
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	unit := h.read(t, "root/etc/systemd/system/cloched.service")
	assert.Equal(t, "append:"+custom, logLine(t, unit, "StandardOutput="))
	assert.Equal(t, "append:"+custom, logLine(t, unit, "StandardError="))
	assert.DirExists(t, filepath.Dir(custom))
}

func TestInstall_SystemdUnitRejectsNonAbsoluteClocheLog(t *testing.T) {
	for _, bad := range []string{"logs/x.log", "~/x.log"} {
		t.Run(bad, func(t *testing.T) {
			h := newInstallHost(t, "systemd")
			t.Setenv("CLOCHE_LOG", bad)
			h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
			h.requireInstalled(t)
			unit := h.read(t, "root/etc/systemd/system/cloched.service")
			def := "append:" + h.p("home", ".config", "cloche", "cloched.log")
			assert.Equal(t, def, logLine(t, unit, "StandardOutput="))
			assert.Equal(t, def, logLine(t, unit, "StandardError="))
			assert.NotContains(t, unit, bad)
			assert.Contains(t, h.out, "ignoring CLOCHE_LOG")
		})
	}
}

func TestInstall_SystemdUnitEscapesPercentInClocheLog(t *testing.T) {
	h := newInstallHost(t, "systemd")
	custom := h.p("state", "a%h.log")
	t.Setenv("CLOCHE_LOG", custom)
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	unit := h.read(t, "root/etc/systemd/system/cloched.service")
	want := "append:" + h.p("state", "a%%h.log")
	assert.Equal(t, want, logLine(t, unit, "StandardOutput="))
	assert.Equal(t, want, logLine(t, unit, "StandardError="))
}

func TestInstall_InitdSuFallbackQuotesLogPath(t *testing.T) {
	h := newInstallHost(t, "init.d")
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	script := h.read(t, "root/etc/init.d/cloched")
	dir := t.TempDir()
	logPath := filepath.Join(dir, "log dir", "x.log")
	// Stub su (executes its -c string) and hide start-stop-daemon and pgrep.
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	writeExec(t, filepath.Join(bin, "su"), "#!/bin/sh\nwhile [ \"$1\" != -c ]; do shift; done\nsh -c \"$2\"\n")
	writeExec(t, filepath.Join(bin, "pgrep"), "#!/bin/sh\nexit 1\n")
	writeExec(t, filepath.Join(bin, "nohup"), "#!/bin/sh\nexec \"$@\"\n")
	sp := filepath.Join(dir, "cloched.init")
	require.NoError(t, os.WriteFile(sp, []byte(script), 0o755))
	run := exec.Command("/bin/sh", sp, "start")
	// daemon-addr:ok runs only make, sh or the cloched-pid script; no cloche binary is started, so the daemon address is never dialled.
	run.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "CLOCHE_LOG=" + logPath}
	out, err := run.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.NotContains(t, script, ">> $LOG")
	t.Cleanup(func() { time.Sleep(500 * time.Millisecond) })
	assert.Eventually(t, func() bool { _, err := os.Stat(logPath); return err == nil }, 3*time.Second, 50*time.Millisecond, string(out))
}

// holder is a stand-in old daemon that listens on the install's gRPC port
// and writes no pid file. It runs as a process named cloched. On SIGTERM it
// takes exitDelay to exit (or never, if ignoreTerm); with selfExit > 0 it
// exits on its own after that many seconds. It writes state/old.exited just
// before it goes.
func (h *installHost) holder(t *testing.T, exitDelay, selfExit float64, ignoreTerm bool) *exec.Cmd {
	t.Helper()
	return h.namedHolder(t, "cloched", exitDelay, selfExit, ignoreTerm)
}

// namedHolder is holder with the listener's executable named name.
func (h *installHost) namedHolder(t *testing.T, name string, exitDelay, selfExit float64, ignoreTerm bool) *exec.Cmd {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	// The daemon must be named cloched: a symlink gives it that comm.
	require.NoError(t, os.MkdirAll(h.p("fakepy"), 0o755))
	named := h.p("fakepy", name)
	require.NoError(t, os.Symlink(py, named))
	code := fmt.Sprintf(`
import os, signal, socket, sys, time
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", %d)); s.listen(5)
def bye(*a):
    s.close(); open(%q, "w").close(); os._exit(0)
def term(*a):
    time.sleep(%f); bye()
if %v: signal.signal(signal.SIGTERM, signal.SIG_IGN)
else: signal.signal(signal.SIGTERM, term)
print("ready", flush=True)
end = time.time() + (%f or 1e9)
while time.time() < end: time.sleep(0.05)
bye()
`, h.port, h.p("state", "old.exited"), exitDelay, map[bool]string{true: "True", false: "False"}[ignoreTerm], selfExit)
	cmd := exec.Command(named, "-I", "-c", code)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	buf := make([]byte, 6)
	_, err = stdout.Read(buf)
	require.NoError(t, err)
	return cmd
}

// A daemon from before the pid file existed: no cloched.pid, but it holds the
// gRPC port. The install finds it by its listener, waits for it to exit and
// only then starts the new daemon.
func TestInstall_NoPidFileStillWaitsForOldDaemon(t *testing.T) {
	h := newInstallHost(t, "init.d")
	old := h.holder(t, 1.5, 0, false)

	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.Contains(t, h.out, fmt.Sprintf("waiting on pid %d", old.Process.Pid))
	assert.NotContains(t, h.out, "SIGKILL")
	assert.False(t, pidAlive(old.Process.Pid), "the old daemon is gone")
	assert.FileExists(t, h.p("state", "old_gone_at_start"), "the new daemon started before the old one exited:\n"+h.out)
}

// Whatever listens on the gRPC port is not necessarily cloched: it must be
// left alone and the install must abort instead of waiting on it and
// SIGKILLing it.
func TestInstall_NoPidFileNonClochedListenerAbortsInstallAndSurvives(t *testing.T) {
	h := newInstallHost(t, "init.d")
	other := h.namedHolder(t, "otherservice", 0, 0, true)

	h.makeInstall(t, "install")
	assert.NotEqual(t, 0, h.exitCode, h.out)
	assert.Regexp(t, fmt.Sprintf(`(?m)^==> ERROR: .*pid %d\b.*not cloched`, other.Process.Pid), h.out)
	assert.NotContains(t, h.out, "SIGKILL")
	assert.NotContains(t, h.out, "waiting on pid")
	assert.True(t, pidAlive(other.Process.Pid), "the non-cloched listener must survive")
	assert.NoFileExists(t, h.p("prefix", "bin", "cloched"), "nothing is installed over it")
	assert.NoFileExists(t, h.p("state", "old_gone_at_start"), "no new daemon was started")
}

func TestInstall_NoPidFileHungDaemonIsKilledByDiscoveredPid(t *testing.T) {
	h := newInstallHost(t, "init.d")
	old := h.holder(t, 0, 0, true)

	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.Contains(t, h.out, fmt.Sprintf("cloched (pid %d) still running after 2s, sending SIGKILL", old.Process.Pid))
	assert.False(t, pidAlive(old.Process.Pid), "the hung daemon was killed")
}

// With no way to attribute the listener, the install warns and still waits
// for the port to be free before starting the new daemon.
func TestInstall_NoPidFileAndUnknownListenerWarnsAndWaitsForPort(t *testing.T) {
	h := newInstallHost(t, "init.d")
	h.noLookup = true
	old := h.holder(t, 0, 3, false)

	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.Regexp(t, `(?m)^==> WARNING: no cloched pid found`, h.out)
	assert.False(t, pidAlive(old.Process.Pid))
	assert.FileExists(t, h.p("state", "old_gone_at_start"), "the new daemon started while the port was held:\n"+h.out)
}

// A pid file left behind whose pid is now an unrelated process must never get
// that process killed.
func TestInstall_StalePidFileNamingUnrelatedProcessIsNotKilled(t *testing.T) {
	h := newInstallHost(t, "init.d")
	other := exec.Command("sleep", "300")
	require.NoError(t, other.Start())
	go func() { _ = other.Wait() }()
	t.Cleanup(func() { _ = other.Process.Kill() })
	require.NoError(t, os.WriteFile(h.p("state", "cloched.pid"), []byte(fmt.Sprintf("%d\n", other.Process.Pid)), 0o644))

	h.makeInstall(t, "install")
	h.requireInstalled(t)
	assert.NotContains(t, h.out, "SIGKILL")
	assert.True(t, pidAlive(other.Process.Pid), "the unrelated process must survive")
}

// pidScript runs scripts/cloched-pid.sh with a temp HOME whose global config
// (~/.config/cloche/config, the file config.LoadGlobal reads) holds cfg, and
// no port override unless extra sets one.
func pidScript(t *testing.T, cfg string, extra []string, args ...string) (string, int) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "cloche")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	if cfg != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config"), []byte(cfg), 0o644))
	}
	// config.toml is the per-project file: the script must not read it.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[daemon]\nlisten = \"127.0.0.1:1\"\n"), 0o644))
	script, err := filepath.Abs("../../scripts/cloched-pid.sh")
	require.NoError(t, err)
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	// daemon-addr:ok runs only make, sh or the cloched-pid script; no cloche binary is started, so the daemon address is never dialled.
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CLOCHE_PORT_TIMEOUT=1"}, extra...)
	out, err := cmd.Output()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else {
		require.NoError(t, err)
	}
	return strings.TrimSpace(string(out)), code
}

func listenOn(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func TestInstall_PortLookupHonorsDaemonListenFromGlobalConfig(t *testing.T) {
	port := listenOn(t)
	cfg := fmt.Sprintf("[daemon]\nlisten = \"127.0.0.1:%d\"\n", port)

	out, _ := pidScript(t, cfg, nil, "listener")
	assert.Equal(t, strconv.Itoa(os.Getpid()), out)
	_, code := pidScript(t, cfg, nil, "wait-port")
	assert.Equal(t, 1, code, "the configured port is held")

	// Bare ":port" and "[::]:port" forms, comments and other tables.
	for _, listen := range []string{fmt.Sprintf(":%d", port), fmt.Sprintf("[::]:%d", port)} {
		cfg := fmt.Sprintf("[other]\nlisten = \"1.2.3.4:1\"\n[daemon]\n# listen = \"1.2.3.4:2\"\nlisten = %q # c\n", listen)
		out, _ := pidScript(t, cfg, nil, "listener")
		assert.Equal(t, strconv.Itoa(os.Getpid()), out, listen)
	}
}

func TestInstall_PortLookupPrecedenceMatchesDaemon(t *testing.T) {
	// Only the CLOCHE_ADDR port is held; the config port is free, so a script
	// that preferred the config would find no listener.
	envPort := listenOn(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	cfgPort := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	cfg := fmt.Sprintf("[daemon]\nlisten = \"127.0.0.1:%d\"\n", cfgPort)
	// CLOCHE_ADDR wins over config.
	_, code := pidScript(t, cfg, []string{"CLOCHE_ADDR=localhost:" + strconv.Itoa(envPort)}, "wait-port")
	assert.Equal(t, 1, code)
	out, _ := pidScript(t, cfg, []string{"CLOCHE_ADDR=localhost:" + strconv.Itoa(envPort)}, "listener")
	assert.Equal(t, strconv.Itoa(os.Getpid()), out)

	// Without config or without listen: default 50051, which nothing holds here.
	for _, c := range []string{"", "[daemon]\nother = 1\n"} {
		if l, err := net.Listen("tcp", "127.0.0.1:50051"); err == nil {
			l.Close()
			out, _ := pidScript(t, c, nil, "listener")
			assert.Empty(t, out)
		}
	}
}

func TestInstall_InitdIgnoresRelativeClocheLogWithoutWarning(t *testing.T) {
	for _, rel := range []string{"logs/x.log", "~/x.log"} {
		t.Run(rel, func(t *testing.T) {
			h := newInstallHost(t, "initd")
			t.Setenv("CLOCHE_LOG", rel)
			h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
			h.requireInstalled(t)
			assert.NotContains(t, h.out, "ignoring CLOCHE_LOG")
		})
	}
}

func TestInstall_InitdCreatesAbsoluteClocheLogDir(t *testing.T) {
	h := newInstallHost(t, "initd")
	custom := h.p("state", "newdir", "x.log")
	t.Setenv("CLOCHE_LOG", custom)
	h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
	h.requireInstalled(t)
	assert.DirExists(t, filepath.Dir(custom))
}

func TestInstall_SystemdUnitRejectsClocheLogWithNewline(t *testing.T) {
	for _, sep := range []string{"\n", "\r"} {
		t.Run(fmt.Sprintf("%q", sep), func(t *testing.T) {
			h := newInstallHost(t, "systemd")
			t.Setenv("CLOCHE_LOG", "/tmp/a.log"+sep+"ExecStart=/bin/evil")
			h.makeInstall(t, "install", "INSTALL_LAUNCHER=1")
			h.requireInstalled(t)
			unit := h.read(t, "root/etc/systemd/system/cloched.service")
			def := "append:" + h.p("home", ".config", "cloche", "cloched.log")
			assert.Equal(t, def, logLine(t, unit, "StandardOutput="))
			assert.Equal(t, def, logLine(t, unit, "StandardError="))
			assert.NotContains(t, unit, "/bin/evil")
			assert.Equal(t, 1, strings.Count(unit, "ExecStart="))
			assert.Contains(t, h.out, "ignoring CLOCHE_LOG")
		})
	}
}
