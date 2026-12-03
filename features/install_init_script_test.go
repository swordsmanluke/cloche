package features_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

// BDD contract for wrapped_cloche-0jz: make install registers cloched to start
// on boot (systemd or init.d), skippable via NO_INIT_SCRIPT=1, never fails.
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
	ctx.Step(`^a non-systemd host with no cloched service installed$`, installInitdHostNoUnit)
	ctx.Step(`^a systemd host with an existing "([^"]*)"$`, installSystemdHostExistingUnit)
	ctx.Step(`^a systemd host with cloched\.service installed and cloched running under it$`, installSystemdHostUnitRunning)
	ctx.Step(`^the installing user can sudo$`, installUserCanSudo)
	ctx.Step(`^sudo is denied at the password prompt$`, installSudoDenied)
	ctx.Step(`^sudo is not on the PATH$`, installSudoAbsent)
	ctx.Step(`^enabling the cloched service fails$`, installEnableFails)

	// --- When ---
	ctx.Step(`^the installing user runs "([^"]*)"$`, installUserRuns)
	ctx.Step(`^the reader opens docs/INSTALL\.md$`, installReaderOpensDocs)

	// --- Then ---
	ctx.Step(`^make install exits 0 with the cloche binaries installed$`, installExitsZeroWithBinaries)
	ctx.Step(`^sudo is first requested after the binaries are installed$`, installSudoRequestedAfterBinaries)
	ctx.Step(`^sudo is never requested$`, installSudoNeverRequested)
	ctx.Step(`^"([^"]*)" is installed and enabled to start on boot$`, installUnitInstalledAndEnabled)
	ctx.Step(`^"([^"]*)" is installed, executable and enabled to start on boot$`, installInitdScriptInstalledAndEnabled)
	ctx.Step(`^"([^"]*)" is byte-for-byte unchanged$`, installUnitUnchanged)
	ctx.Step(`^the make install output names "([^"]*)" as the boot mechanism$`, installOutputNamesMechanism)
	ctx.Step(`^the cloched service runs as the installing user, not root$`, installServiceRunsAsUser)
	ctx.Step(`^the cloched service uses the installing user's HOME and PATH$`, installServiceUsesUserEnv)
	ctx.Step(`^the make install output says the cloched service is already installed and left untouched$`, installOutputSaysUntouched)
	ctx.Step(`^the make install output has one line saying the init script step was skipped$`, installOutputSaysSkipped)
	ctx.Step(`^no cloched service file is written or changed$`, installNoServiceFileWritten)
	ctx.Step(`^the make install output has a WARNING naming "([^"]*)" as not installed$`, installOutputWarnsNotInstalled)
	ctx.Step(`^the cloched daemon is running as it was started before this feature$`, installDaemonStartedViaNohup)
	ctx.Step(`^cloched was stopped and started through the service manager$`, installRestartedViaServiceManager)
	ctx.Step(`^exactly one cloched process is running afterwards$`, installExactlyOneCloched)
	ctx.Step(`^it describes registering cloched to start on boot during make install$`, installDocsDescribeStep)
	ctx.Step(`^it documents the NO_INIT_SCRIPT=1 opt-out$`, installDocsDescribeOptOut)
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
	for _, d := range []string{"root/etc", "prefix", "home", "state", "fakebin", "toolbin"} {
		if err := os.MkdirAll(installW.p(d), 0o755); err != nil {
			return err
		}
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
	state := w.p("state")
	// Service-manager fakes log "<root|user> <cmd> <args>" (root = run via
	// the fake sudo) and refuse to change anything unless run as root.
	svcPrelude := fmt.Sprintf(`#!/bin/sh
who=user; [ "${FAKE_SUDO:-}" = 1 ] && who=root
echo "$who $(basename "$0") $*" >> %q/service.log
[ $who = root ] || { echo "$(basename "$0"): access denied" >&2; exit 1; }
`, state)
	svcStartStop := fmt.Sprintf(`  start) echo service >> %q/procs ;;
  stop) if [ -f %q/procs ]; then sed -i '/^service$/d' %q/procs; fi ;;
`, state, state, state)
	fakes := map[string]string{
		// Fake daemon: records that it was started and "runs" (one line in
		// state/procs) until pkill/shutdown.
		"repo/bin/cloched":      fmt.Sprintf("#!/bin/sh\ntouch %q/cloched.started\necho nohup >> %q/procs\n", state, state),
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

// installRenderedService returns the service file the install step wrote to
// the fake root (systemd unit or init.d script).
func installRenderedService() (string, error) {
	for _, rel := range []string{"etc/systemd/system/cloched.service", "etc/init.d/cloched"} {
		b, err := os.ReadFile(installW.p("root", rel))
		if err == nil {
			return string(b), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("make install wrote no service file:\n%s", installW.out)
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

func installOutputHas(re string) error {
	if !regexp.MustCompile(re).MatchString(installW.out) {
		return fmt.Errorf("make install output does not match %s:\n%s", re, installW.out)
	}
	return nil
}

func installReadDocs() (string, error) {
	b, err := os.ReadFile("../docs/INSTALL.md")
	return string(b), err
}

// --- Given ---

func installSystemdHostNoUnit() error {
	return installSetupHost("systemd")
}

func installInitdHostNoUnit() error {
	return installSetupHost("init.d")
}

func installSystemdHostExistingUnit(path string) error {
	if err := installSetupHost("systemd"); err != nil {
		return err
	}
	return os.WriteFile(installW.p("root", path), []byte("# hand-edited cloched unit\n[Service]\nUser=someone\n"), 0o644)
}

func installSystemdHostUnitRunning() error {
	if err := installSetupHost("systemd"); err != nil {
		return err
	}
	unit := "[Service]\nUser=" + installUser + "\nExecStart=" + installW.p("prefix", "bin", "cloched") + "\n"
	if err := os.WriteFile(installW.p("root", "etc/systemd/system/cloched.service"), []byte(unit), 0o644); err != nil {
		return err
	}
	return os.WriteFile(installW.p("state", "procs"), []byte("service\n"), 0o644)
}

func installUserCanSudo() error {
	installW.sudoMode = "allow"
	return nil
}

func installSudoDenied() error {
	installW.sudoMode = "deny"
	return nil
}

func installSudoAbsent() error {
	installW.sudoMode = "absent"
	return nil
}

func installEnableFails() error {
	return os.WriteFile(installW.p("state", "enable-fails"), nil, 0o644)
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
	cmd.Env = []string{
		"PATH=" + installW.pathEnv,
		"HOME=" + installW.p("home"),
		"USER=" + installUser,
		"CLOCHE_INIT_ROOT=" + installW.p("root"),
	}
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

func installReaderOpensDocs() error {
	_, err := installReadDocs()
	return err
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

func installSudoNeverRequested() error {
	log, err := installSudoLog()
	if err != nil {
		return err
	}
	if log != "" {
		return fmt.Errorf("sudo was requested:\n%s", log)
	}
	return nil
}

func installUnitInstalledAndEnabled(path string) error {
	if err := installServiceFileMode(path, 0o644, "ExecStart="+installW.p("prefix", "bin", "cloched")+"\n"); err != nil {
		return err
	}
	return installServiceLogInOrder("root systemctl daemon-reload", "root systemctl enable cloched.service")
}

func installInitdScriptInstalledAndEnabled(path string) error {
	if err := installServiceFileMode(path, 0o755, `DAEMON="`+installW.p("prefix", "bin", "cloched")+`"`+"\n"); err != nil {
		return err
	}
	return installServiceLogInOrder("root update-rc.d cloched defaults")
}

func installUnitUnchanged(path string) error {
	rel := strings.TrimPrefix(path, "/")
	before, ok := installW.before[rel]
	if !ok {
		return fmt.Errorf("%s did not exist before make install", path)
	}
	after, err := os.ReadFile(installW.p("root", rel))
	if err != nil {
		return err
	}
	if string(after) != before {
		return fmt.Errorf("%s changed:\nbefore: %q\nafter:  %q", path, before, after)
	}
	return nil
}

func installOutputNamesMechanism(mechanism string) error {
	return installOutputHas(`(?m)^==> Boot mechanism: ` + regexp.QuoteMeta(mechanism) + `$`)
}

func installServiceRunsAsUser() error {
	svc, err := installRenderedService()
	if err != nil {
		return err
	}
	asUser := regexp.MustCompile(`(?m)^(User=` + installUser + `|RUN_AS="` + installUser + `")$`)
	if !asUser.MatchString(svc) {
		return fmt.Errorf("service does not run as %s:\n%s", installUser, svc)
	}
	if regexp.MustCompile(`(?m)^(User=root|RUN_AS="root")$`).MatchString(svc) {
		return fmt.Errorf("service runs as root:\n%s", svc)
	}
	return nil
}

func installServiceUsesUserEnv() error {
	svc, err := installRenderedService()
	if err != nil {
		return err
	}
	home := regexp.MustCompile(`HOME="?` + regexp.QuoteMeta(installW.p("home")) + `"?\n`)
	if !home.MatchString(svc) {
		return fmt.Errorf("service does not set HOME=%s:\n%s", installW.p("home"), svc)
	}
	path := regexp.MustCompile(`PATH=[^\n]*` + regexp.QuoteMeta(installW.pathEnv))
	if !path.MatchString(svc) {
		return fmt.Errorf("service PATH does not include the user's PATH %s:\n%s", installW.pathEnv, svc)
	}
	return nil
}

func installOutputSaysUntouched() error {
	return installOutputHas(`(?m)^==> cloched service already installed at \S+, leaving untouched$`)
}

func installOutputSaysSkipped() error {
	var skipped []string
	for _, line := range strings.Split(installW.out, "\n") {
		if strings.Contains(strings.ToLower(line), "skipped") {
			skipped = append(skipped, line)
		}
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "init script") {
		return fmt.Errorf("want exactly one init-script 'skipped' line, got %q:\n%s", skipped, installW.out)
	}
	return installOutputHas(`(?m)^==> Boot-time init script step skipped`)
}

func installNoServiceFileWritten() error {
	after, err := installSnapshotRoot()
	if err != nil {
		return err
	}
	for rel, content := range after {
		if before, ok := installW.before[rel]; !ok {
			return fmt.Errorf("/%s was written", rel)
		} else if before != content {
			return fmt.Errorf("/%s was changed", rel)
		}
	}
	if len(after) != len(installW.before) {
		return fmt.Errorf("files were removed from the fake root: before %v, after %v", installW.before, after)
	}
	return nil
}

func installOutputWarnsNotInstalled(path string) error {
	return installOutputHas(`(?m)^==> WARNING: boot-time init script ` + regexp.QuoteMeta(path) + ` was NOT installed`)
}

func installDaemonStartedViaNohup() error {
	if _, err := os.Stat(installW.p("state", "cloched.started")); err != nil {
		return fmt.Errorf("cloched was not started: %w\n%s", err, installW.out)
	}
	return installOutputHas(`(?m)^==> cloched running \(pid \d+\)$`)
}

func installRestartedViaServiceManager() error {
	return installServiceLogInOrder("root systemctl stop cloched.service", "root systemctl start cloched.service")
}

func installExactlyOneCloched() error {
	b, err := os.ReadFile(installW.p("state", "procs"))
	if err != nil {
		return err
	}
	procs := strings.Fields(string(b))
	if len(procs) != 1 {
		return fmt.Errorf("want exactly one cloched running, got %q:\n%s", procs, installW.out)
	}
	return nil
}

func installDocsDescribeStep() error {
	doc, err := installReadDocs()
	if err != nil {
		return err
	}
	for _, want := range []string{"start on boot", "systemd", "init.d", "/etc/systemd/system/cloched.service", "/etc/init.d/cloched", "sudo"} {
		if !strings.Contains(doc, want) {
			return fmt.Errorf("docs/INSTALL.md does not mention %q", want)
		}
	}
	return nil
}

func installDocsDescribeOptOut() error {
	doc, err := installReadDocs()
	if err != nil {
		return err
	}
	if !strings.Contains(doc, "make install NO_INIT_SCRIPT=1") {
		return fmt.Errorf("docs/INSTALL.md does not document `make install NO_INIT_SCRIPT=1`")
	}
	return nil
}
