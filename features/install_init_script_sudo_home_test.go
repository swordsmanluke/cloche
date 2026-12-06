package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

// BDD contract for wrapped_cloche-8np: install-init-script.sh run under sudo
// must default PREFIX to the installing user's home, not /root.
//
//   L1 - shell test running the script as if under sudo (stubbed user_home,
//        fake unit dir and systemctl); fails on current code
//   L2 - PREFIX defaults to the installing user's home when run via sudo

func init() { registerScenarios(initInstallSudoHomeScenarios) }

func initInstallSudoHomeScenarios(ctx *godog.ScenarioContext) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		dir := sudoHomeW.dir
		sudoHomeW = sudoHomeWorld{}
		if dir != "" {
			if err := os.RemoveAll(dir); err != nil {
				return c, fmt.Errorf("removing sandbox: %w", err)
			}
		}
		return c, nil
	})
	ctx.Step(`^the install script is run via sudo by user "([^"]*)" whose home is a temporary directory$`, sudoHomeRunViaSudo)
	ctx.Step(`^the install script is run directly by user "([^"]*)" with no SUDO_USER$`, sudoHomeRunDirect)
	ctx.Step(`^the unit generator runs without PREFIX set$`, sudoHomeRunNoPrefix)
	ctx.Step(`^the unit generator runs with PREFIX set to a custom directory$`, sudoHomeRunCustomPrefix)
	ctx.Step(`^the generated unit has ExecStart pointing at (\w+)'s home "([^"]*)"$`, sudoHomeExecStartUnderHome)
	ctx.Step(`^the generated unit has ExecStart pointing at the custom directory's "([^"]*)"$`, sudoHomeExecStartUnderPrefix)
	ctx.Step(`^the generated unit mentions no path under "([^"]*)"$`, sudoHomeNoPathUnder)
	ctx.Step(`^the generated unit PATH starts with (\w+)'s home "([^"]*)"$`, sudoHomePathStartsWith)
	ctx.Step(`^nothing was written under "([^"]*)" and the real systemctl was not invoked$`, sudoHomeNothingTouched)
}

// sudoHomeWorld is the sandbox for scripts/install-init-script_sudo_home_test.sh
// --sandbox: it runs the real installer under fake id/getent/sudo/systemctl
// (fakeId, fakeGetent, fakeSudo, fakeSystemctl) against a temp CLOCHE_INIT_ROOT.
type sudoHomeWorld struct {
	dir, mode, out string
	etcBefore      string
}

var sudoHomeW sudoHomeWorld

const sudoHomeRealUnit = "/etc/systemd/system/cloched.service"

func sudoHomeRunSandbox(prefix string) error {
	if sudoHomeW.mode == "" {
		return fmt.Errorf("no Given step set the run mode")
	}
	dir, err := os.MkdirTemp("", "install-sudo-home-")
	if err != nil {
		return err
	}
	sudoHomeW.dir = dir
	_, statErr := os.Lstat(sudoHomeRealUnit)
	sudoHomeW.etcBefore = fmt.Sprint(statErr == nil)
	args := []string{"../scripts/install-init-script_sudo_home_test.sh", "--sandbox", dir, sudoHomeW.mode}
	if prefix != "" {
		args = append(args, prefix)
	}
	out, err := exec.Command("bash", args...).CombinedOutput()
	sudoHomeW.out = string(out)
	if err != nil {
		return fmt.Errorf("sandbox run failed: %w\n%s", err, out)
	}
	return nil
}

func sudoHomeRunViaSudo(_ context.Context, user string) error {
	return sudoHomeSetMode("sudo", user)
}
func sudoHomeRunDirect(_ context.Context, user string) error {
	return sudoHomeSetMode("direct", user)
}
func sudoHomeSetMode(mode, user string) error {
	if user != "alice" { // the shell harness fixes the fake user
		return fmt.Errorf("sandbox only knows user alice, got %q", user)
	}
	sudoHomeW = sudoHomeWorld{mode: mode}
	return nil
}
func sudoHomeRunNoPrefix(context.Context) error { return sudoHomeRunSandbox("") }
func sudoHomeRunCustomPrefix(context.Context) error {
	return sudoHomeRunSandbox(os.TempDir() + "/custom-prefix")
}

// sudoHomeUnit returns the unit file the sandboxed installer wrote.
func sudoHomeUnit() (string, error) {
	b, err := os.ReadFile(sudoHomeW.dir + "/root/etc/systemd/system/cloched.service")
	if err != nil {
		return "", fmt.Errorf("unit not written: %w\n%s", err, sudoHomeW.out)
	}
	return string(b), nil
}

func sudoHomeLine(unit, prefix string) string {
	for _, l := range strings.Split(unit, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

func sudoHomeExecStartUnderHome(_ context.Context, _, rel string) error {
	return sudoHomeCheckExec(sudoHomeW.dir + "/home/alice/" + rel)
}
func sudoHomeExecStartUnderPrefix(_ context.Context, rel string) error {
	return sudoHomeCheckExec(os.TempDir() + "/custom-prefix/" + rel)
}
func sudoHomeCheckExec(want string) error {
	unit, err := sudoHomeUnit()
	if err != nil {
		return err
	}
	if got := sudoHomeLine(unit, "ExecStart="); got != "ExecStart="+want {
		return fmt.Errorf("ExecStart = %q, want %q", got, "ExecStart="+want)
	}
	return nil
}
func sudoHomeNoPathUnder(_ context.Context, root string) error {
	unit, err := sudoHomeUnit()
	if err != nil {
		return err
	}
	if strings.Contains(unit, root) {
		return fmt.Errorf("unit mentions %s:\n%s", root, unit)
	}
	return nil
}
func sudoHomePathStartsWith(_ context.Context, _, rel string) error {
	unit, err := sudoHomeUnit()
	if err != nil {
		return err
	}
	want := `Environment="PATH=` + sudoHomeW.dir + "/home/alice/" + rel + ":"
	if got := sudoHomeLine(unit, "Environment=\"PATH="); !strings.HasPrefix(got, want) {
		return fmt.Errorf("PATH line = %q, want prefix %q", got, want)
	}
	return nil
}
func sudoHomeNothingTouched(_ context.Context, root string) error {
	if root != "/etc" {
		return fmt.Errorf("unsupported root %q", root)
	}
	_, err := os.Lstat(sudoHomeRealUnit)
	if (err == nil) != (sudoHomeW.etcBefore == "true") {
		return fmt.Errorf("%s changed during the run", sudoHomeRealUnit)
	}
	log, err := os.ReadFile(sudoHomeW.dir + "/state/systemctl.log")
	if err != nil || !strings.Contains(string(log), "systemctl") {
		return fmt.Errorf("fakeSystemctl was not called; output:\n%s", sudoHomeW.out)
	}
	if _, err := os.Stat(sudoHomeW.dir + "/root/etc/systemd/system/cloched.service"); err != nil {
		return fmt.Errorf("unit not written to the fake root: %w\n%s", err, sudoHomeW.out)
	}
	return nil
}
