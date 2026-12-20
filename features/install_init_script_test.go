package features_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// BDD contract for wrapped_cloche-0jz: make install registers cloched to start
// on boot (systemd or init.d) only with INSTALL_LAUNCHER=1, never fails.
//
// Steps for a layer stay pending until that layer lands:
//   L1 - make install surface, opt-out, messages, never-fail (dry-run backend)
//   L2 - real unit/init.d install + enable, restart via the service manager

func init() { registerScenarios(initInstallInitScriptScenarios) }

func initInstallInitScriptScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		installW = installWorld{sudoMode: "allow"}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if installW.dir != "" {
			if err := os.RemoveAll(installW.dir); err != nil {
				return c, fmt.Errorf("removing install sandbox: %w", err)
			}
		}
		return c, nil
	})

	// --- Given ---
	ctx.Step(`^a systemd host with no cloched service installed$`, installSystemdHostNoUnit)
	ctx.Step(`^the installing user can sudo$`, installUserCanSudo)

	// --- When ---
	ctx.Step(`^the installing user runs "([^"]*)"$`, installUserRuns)

	// --- Then ---
	ctx.Step(`^make install exits 0 with the cloche binaries installed$`, installExitsZeroWithBinaries)
	ctx.Step(`^sudo is first requested after the binaries are installed$`, installSudoRequestedAfterBinaries)
	ctx.Step(`^"([^"]*)" is installed and enabled to start on boot$`, installUnitInstalledAndEnabled)
}

// installWorld is a sandbox for running the real Makefile `install` recipe and
// scripts/install-init-script.sh against a fake host:
//
//	<dir>/repo     copy of Makefile + the script, with fake bin/ binaries
//	<dir>/fakebin  fake sudo, id, pgrep, pkill, cloche and service managers
//	               (systemctl, update-rc.d, service), first on PATH
//	<dir>/toolbin  symlinks to the real coreutils the recipe needs
//	<dir>/root     fake filesystem root (CLOCHE_INIT_ROOT)
//	<dir>/prefix   install PREFIX
//	<dir>/home     installing user's HOME
//	<dir>/state    fake daemon / sudo / service-manager bookkeeping:
//	               procs (one line per running cloched: "nohup" or "service"),
//	               sudo.log, service.log ("<root|user> <cmd> <args>")
//
// Nothing touches the real host: `make install` runs with -o build -o
// docker-build, the daemon, pgrep/pkill and sudo are fakes, and the init-script
// step inspects the fake root.
type installWorld struct {
	dir      string
	sudoMode string // "allow", "deny" or "absent"
	before   map[string]string
	pathEnv  string
	out      string
	exitCode int
}

var installW installWorld

const installUser = "installer"

func (w *installWorld) p(parts ...string) string {
	return filepath.Join(append([]string{w.dir}, parts...)...)
}

func installWriteExec(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o755)
}

func installCopy(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return installWriteExec(dst, string(b))
}

// installSetupHost creates the sandbox and a fake host of the given kind.
func installSetupHost(host string) error {
	dir, err := os.MkdirTemp("", "install-init-")
	if err != nil {
		return err
	}
	installW.dir = dir
	for _, d := range []string{"root/etc", "prefix", "home", "state", "fakebin", "toolbin", "fakeproc"} {
		if err := os.MkdirAll(installW.p(d), 0o755); err != nil {
			return err
		}
	}
	// The fake daemon runs as a process named cloched, which the pid check needs.
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		return err
	}
	if err := os.Symlink(sleepBin, installW.p("fakeproc", "cloched")); err != nil {
		return err
	}
	if host == "systemd" {
		for _, d := range []string{"root/run/systemd/system", "root/etc/systemd/system"} {
			if err := os.MkdirAll(installW.p(d), 0o755); err != nil {
				return err
			}
		}
	} else if err := os.MkdirAll(installW.p("root/etc/init.d"), 0o755); err != nil {
		return err
	}
	return nil
}

// installBuildSandbox writes the repo copy, fake binaries and PATH dirs.
func installBuildSandbox() error {
	w := &installW
	if err := installCopy("../Makefile", w.p("repo", "Makefile")); err != nil {
		return err
	}
	if err := installCopy("../scripts/install-init-script.sh", w.p("repo", "scripts", "install-init-script.sh")); err != nil {
		return err
	}
	if err := installCopy("../scripts/cloched-pid.sh", w.p("repo", "scripts", "cloched-pid.sh")); err != nil {
		return err
	}
	state := w.p("state")
	// Service-manager fakes log "<root|user> <cmd> <args>" (root = run via
	// the fake sudo) and refuse to change anything unless run as root.
	svcPrelude := fmt.Sprintf(`#!/bin/sh
who=user; [ "${FAKE_SUDO:-}" = 1 ] && who=root
echo "$who $(basename "$0") $*" >> %q/service.log
[ $who = root ] || { echo "$(basename "$0"): access denied" >&2; exit 1; }
`, state)
	// A started fake daemon is a real process (sleep) whose pid is in the pid
	// file, as cloched writes it: make install waits for that.
	startDaemon := func(label string) string {
		return fmt.Sprintf("%q 30 >/dev/null 2>&1 </dev/null &\necho $! > %q/cloched.pid\necho %s >> %q/procs\n", w.p("fakeproc", "cloched"), state, label, state)
	}
	svcStartStop := "  start)\n" + startDaemon("service") + "  ;;\n" +
		fmt.Sprintf("  stop) if [ -f %q/procs ]; then sed -i '/^service$/d' %q/procs; fi ;;\n", state, state)
	fakes := map[string]string{
		// Fake daemon: records that it was started and "runs" (one line in
		// state/procs) until pkill/shutdown.
		"repo/bin/cloched":      fmt.Sprintf("#!/bin/sh\ntouch %q/cloched.started\n", state) + startDaemon("nohup"),
		"repo/bin/cloche":       "#!/bin/sh\nexit 0\n",
		"repo/bin/cloche-agent": "#!/bin/sh\nexit 0\n",
		"fakebin/pgrep":         fmt.Sprintf("#!/bin/sh\n[ -s %q/procs ] || exit 1\nsed -n '=' %q/procs | sed 's/^/424/'\n", state, state),
		"fakebin/pkill":         fmt.Sprintf("#!/bin/sh\n[ -s %q/procs ] || exit 1\n: > %q/procs\n", state, state),
		"fakebin/cloche":        fmt.Sprintf("#!/bin/sh\n[ \"$1\" = shutdown ] && [ -s %q/procs ] || exit 1\n: > %q/procs\n", state, state),
		"fakebin/id": "#!/bin/sh\ncase \"$1\" in\n  -u) echo 1000 ;;\n  -un|-nu) echo " + installUser +
			" ;;\n  -gn|-ng) echo " + installUser + " ;;\n  *) echo 'uid=1000(" + installUser + ")' ;;\nesac\n",
		"fakebin/systemctl": svcPrelude + fmt.Sprintf(`case "$1" in
  enable) if [ -f %q/enable-fails ]; then echo "Failed to enable unit" >&2; exit 1; fi ;;
`, state) + svcStartStop + "esac\n",
		"fakebin/update-rc.d": svcPrelude,
		"fakebin/service":     svcPrelude + "case \"$2\" in\n" + svcStartStop + "esac\n",
	}
	switch w.sudoMode {
	case "allow", "deny":
		deny := "0"
		if w.sudoMode == "deny" {
			deny = "1"
		}
		// Fake sudo: logs each call (and whether the binaries were already
		// installed at that moment), then grants or denies.
		fakes["fakebin/sudo"] = fmt.Sprintf(`#!/bin/sh
if [ -x %q ]; then b=yes; else b=no; fi
echo "sudo $* binaries=$b" >> %q/sudo.log
if [ %s = 1 ]; then
  [ "$1" = -v ] && echo "sudo: 3 incorrect password attempts" >&2
  exit 1
fi
case "$1" in
  -n) [ "$2" = true ] && exit 0; shift ;;
  -v) exit 0 ;;
esac
FAKE_SUDO=1 exec "$@"
`, w.p("prefix", "bin", "cloched"), state, deny)
	}
	for rel, content := range fakes {
		if err := installWriteExec(w.p(rel), content); err != nil {
			return err
		}
	}
	for _, tool := range []string{"bash", "sh", "env", "install", "mkdir", "seq", "sleep", "nohup", "cat", "printf", "rm", "touch", "cut", "sed", "tr", "chmod", "basename"} {
		real, err := exec.LookPath(tool)
		if err != nil {
			continue
		}
		if err := os.Symlink(real, w.p("toolbin", tool)); err != nil {
			return err
		}
	}
	w.pathEnv = w.p("fakebin") + ":" + w.p("toolbin")
	return nil
}

// installSnapshotRoot maps every file/symlink under the fake root to its content.
func installSnapshotRoot() (map[string]string, error) {
	snap := map[string]string{}
	root := installW.p("root")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.Type()&fs.ModeSymlink != 0 {
			t, err := os.Readlink(path)
			snap[rel] = "symlink:" + t
			return err
		}
		b, err := os.ReadFile(path)
		snap[rel] = string(b)
		return err
	})
	return snap, err
}

// installServiceLog returns the fake service managers' call log.
func installServiceLog() (string, error) {
	b, err := os.ReadFile(installW.p("state", "service.log"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// installServiceLogInOrder checks that the service log has each wanted line,
// in order.
func installServiceLogInOrder(want ...string) error {
	log, err := installServiceLog()
	if err != nil {
		return err
	}
	lines := strings.Split(log, "\n")
	i := 0
	for _, line := range lines {
		if i < len(want) && line == want[i] {
			i++
		}
	}
	if i < len(want) {
		return fmt.Errorf("service manager calls missing %q (in order %q):\n%s\nmake install output:\n%s", want[i], want, log, installW.out)
	}
	return nil
}

// installServiceFileMode checks the installed service file is a regular file
// with the given mode that launches the installed cloched.
func installServiceFileMode(path string, mode fs.FileMode, launchLine string) error {
	full := installW.p("root", strings.TrimPrefix(path, "/"))
	fi, err := os.Lstat(full)
	if err != nil {
		return fmt.Errorf("%s not installed: %w\n%s", path, err, installW.out)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file: %v", path, fi.Mode())
	}
	if fi.Mode().Perm() != mode {
		return fmt.Errorf("%s has mode %v, want %v", path, fi.Mode().Perm(), mode)
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return err
	}
	if !strings.Contains(string(b), launchLine) {
		return fmt.Errorf("%s does not contain %q:\n%s", path, launchLine, b)
	}
	return nil
}

// --- Given ---

func installSystemdHostNoUnit() error {
	return installSetupHost("systemd")
}

func installUserCanSudo() error {
	installW.sudoMode = "allow"
	return nil
}

// --- When ---

func installUserRuns(cmdline string) error {
	fields := strings.Fields(cmdline)
	if len(fields) < 2 || fields[0] != "make" {
		return fmt.Errorf("expected a make command, got %q", cmdline)
	}
	makeBin, err := exec.LookPath("make")
	if err != nil {
		return err
	}
	if err := installBuildSandbox(); err != nil {
		return err
	}
	if installW.before, err = installSnapshotRoot(); err != nil {
		return err
	}
	// -o build -o docker-build: treat the build prerequisites as done; the
	// sandbox ships fake binaries in repo/bin instead.
	args := append([]string{"-C", installW.p("repo"), "-o", "build", "-o", "docker-build"}, fields[1:]...)
	args = append(args, "PREFIX="+installW.p("prefix"))
	cmd := exec.Command(makeBin, args...)
	cmd.Env = withDaemonAddr([]string{
		"PATH=" + installW.pathEnv,
		"HOME=" + installW.p("home"),
		"USER=" + installUser,
		"CLOCHE_INIT_ROOT=" + installW.p("root"),
		"CLOCHE_PID_FILE=" + installW.p("state", "cloched.pid"),
		"CLOCHE_GRPC_PORT=1", // never the host's real daemon port
		"CLOCHE_PORT_TIMEOUT=2",
	})
	out, err := cmd.CombinedOutput()
	installW.out = string(out)
	installW.exitCode = 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			return err
		}
		installW.exitCode = ee.ExitCode()
	}
	return nil
}

// --- Then ---

func installExitsZeroWithBinaries() error {
	if installW.exitCode != 0 {
		return fmt.Errorf("make install exited %d:\n%s", installW.exitCode, installW.out)
	}
	for _, b := range []string{"cloche", "cloched", "cloche-agent"} {
		if _, err := os.Stat(installW.p("prefix", "bin", b)); err != nil {
			return fmt.Errorf("binary %s not installed: %w", b, err)
		}
	}
	return nil
}

// installSudoLog returns the fake sudo's call log; a missing log means sudo
// was never invoked.
func installSudoLog() (string, error) {
	b, err := os.ReadFile(installW.p("state", "sudo.log"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

func installSudoRequestedAfterBinaries() error {
	log, err := installSudoLog()
	if err != nil {
		return err
	}
	if log == "" {
		return fmt.Errorf("sudo was never requested:\n%s", installW.out)
	}
	first := strings.SplitN(log, "\n", 2)[0]
	if !strings.HasSuffix(first, "binaries=yes") {
		return fmt.Errorf("first sudo call happened before the binaries were installed: %q", first)
	}
	return nil
}

func installUnitInstalledAndEnabled(path string) error {
	if err := installServiceFileMode(path, 0o644, "ExecStart="+installW.p("prefix", "bin", "cloched")+"\n"); err != nil {
		return err
	}
	return installServiceLogInOrder("root systemctl daemon-reload", "root systemctl enable cloched.service")
}
