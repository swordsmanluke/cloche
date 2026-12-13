package features_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// BDD contract for wrapped_cloche-izv: the generated cloched systemd unit loads
// an optional ~/.config/cloche/env.
//
//   L1 - EnvironmentFile= line in the generated unit, install script header
//   L2 - docs/INSTALL.md
//
// Host setup, `make install`, sudo and docs-opening steps are shared with
// install_init_script_test.go and install_init_script_sudo_home_test.go.

func init() { registerScenarios(initClochedEnvFileScenarios) }

func initClochedEnvFileScenarios(ctx *godog.ScenarioContext) {
	// --- Given / When ---
	ctx.Step(`^the installing user's cloched env file contains "([^"]*)"$`, envFileContains)

	// --- Then: generated service ---
	ctx.Step(`^the generated unit loads the optional env file from the installing user's home$`, envFileUnitLoadsFromUserHome)
	ctx.Step(`^the generated unit loads the optional env file from alice's home$`, envFileUnitLoadsFromAliceHome)
	ctx.Step(`^the env file line comes after the unit's PATH line$`, envFileLineAfterPath)
	ctx.Step(`^the installing user's cloched env file still contains only "([^"]*)"$`, envFileUnchanged)
	ctx.Step(`^the init\.d script does not reference the cloched env file$`, envFileNotInInitd)

	// --- Then: script header ---

	// --- Then: docs ---
}

// envFileHeader is the install script header read by the current scenario.
var envFileHeader string

// envFilePath is the installing user's env file in the fake host.
func envFilePath() string { return installW.p("home", ".config", "cloche", "env") }

func envFileContains(line string) error {
	if err := os.MkdirAll(filepath.Dir(envFilePath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(envFilePath(), []byte(line+"\n"), 0o600)
}

// envFileUnitLine checks the unit has exactly one EnvironmentFile= line and
// that it optionally loads the env file under home.
func envFileUnitLine(unit, home string) error {
	var got []string
	for _, line := range strings.Split(unit, "\n") {
		if strings.HasPrefix(line, "EnvironmentFile=") {
			got = append(got, line)
		}
	}
	want := "EnvironmentFile=-" + home + "/.config/cloche/env"
	if len(got) != 1 || got[0] != want {
		return fmt.Errorf("EnvironmentFile lines = %q, want only %q:\n%s", got, want, unit)
	}
	return nil
}

func envFileUnitLoadsFromUserHome() error {
	unit, err := installRenderedService()
	if err != nil {
		return err
	}
	return envFileUnitLine(unit, installW.p("home"))
}

func envFileUnitLoadsFromAliceHome() error {
	unit, err := sudoHomeUnit()
	if err != nil {
		return err
	}
	return envFileUnitLine(unit, sudoHomeW.dir+"/home/alice")
}

func envFileLineAfterPath() error {
	unit, err := installRenderedService()
	if err != nil {
		return err
	}
	path := strings.Index(unit, "\nEnvironment=\"PATH=")
	file := strings.Index(unit, "\nEnvironmentFile=")
	if path < 0 || file < path {
		return fmt.Errorf("EnvironmentFile= does not follow the PATH line:\n%s", unit)
	}
	return nil
}

func envFileUnchanged(line string) error {
	b, err := os.ReadFile(envFilePath())
	if err != nil {
		return err
	}
	if string(b) != line+"\n" {
		return fmt.Errorf("env file = %q, want %q", b, line+"\n")
	}
	return nil
}

func envFileNotInInitd() error {
	script, err := os.ReadFile(installW.p("root", "etc/init.d/cloched"))
	if err != nil {
		return err
	}
	if strings.Contains(string(script), ".config/cloche/env") {
		return fmt.Errorf("init.d script references the env file:\n%s", script)
	}
	return nil
}

// envFileDocsHas checks the env file section of docs/INSTALL.md, so that text
// elsewhere in the document cannot satisfy a step.
func envFileDocsHas(wants ...string) error {
	b, err := os.ReadFile("../docs/INSTALL.md")
	if err != nil {
		return err
	}
	const heading = "\n#### Extra environment variables for cloched (systemd only)\n"
	_, section, found := strings.Cut(string(b), heading)
	if !found {
		return fmt.Errorf("docs/INSTALL.md has no %q section", strings.TrimSpace(heading))
	}
	section, _, _ = strings.Cut(section, "\n#### ")
	// Collapse whitespace so the checks do not depend on where the prose wraps.
	section = strings.Join(strings.Fields(section), " ")
	for _, want := range wants {
		if !strings.Contains(section, want) {
			return fmt.Errorf("env file docs do not say %q:\n%s", want, section)
		}
	}
	return nil
}

func envFileDocsExample() error {
	return envFileDocsHas("``` # ~/.config/cloche/env PROJECT_REGION=eu")
}

func envFileDocsNotShell() error {
	return envFileDocsHas("The file is not shell", "no `export` and no `$VAR` expansion")
}

func envFileDocsOverride() error {
	return envFileDocsHas("Values in the file override the installer's `HOME` and `PATH`", "whatever the line order")
}

func envFileDocsRestart() error {
	return envFileDocsHas("Restart `cloched` after editing the file", "sudo systemctl restart cloched")
}

func envFileDocsExistingUntouched() error {
	return envFileDocsHas("`make install` leaves an existing unit untouched")
}

func envFileDocsUpgrade() error {
	return envFileDocsHas("EnvironmentFile=-<home>/.config/cloche/env", "sudo systemctl daemon-reload",
		"remove the unit", "`make install INSTALL_LAUNCHER=1` again")
}
