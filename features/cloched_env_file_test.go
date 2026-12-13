package features_test

import (
	"errors"
	"fmt"
	"io/fs"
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
	ctx.Step(`^the installing user has no cloched env file$`, envFileAbsent)
	ctx.Step(`^the installing user's cloched env file contains "([^"]*)"$`, envFileContains)
	ctx.Step(`^the reader opens the install script header$`, envFileReaderOpensHeader)

	// --- Then: generated service ---
	ctx.Step(`^the generated unit loads the optional env file from the installing user's home$`, envFileUnitLoadsFromUserHome)
	ctx.Step(`^the generated unit loads the optional env file from alice's home$`, envFileUnitLoadsFromAliceHome)
	ctx.Step(`^the env file line comes after the unit's PATH line$`, envFileLineAfterPath)
	ctx.Step(`^the installing user still has no cloched env file$`, envFileStillAbsent)
	ctx.Step(`^the installing user's cloched env file still contains only "([^"]*)"$`, envFileUnchanged)
	ctx.Step(`^the init\.d script does not reference the cloched env file$`, envFileNotInInitd)

	// --- Then: script header ---
	ctx.Step(`^the header says the env file is optional and takes KEY=value lines, not shell$`, envFileHeaderSyntax)
	ctx.Step(`^the header says the env file overrides the installer's HOME and PATH$`, envFileHeaderOverride)
	ctx.Step(`^the header says init\.d installs do not read the env file$`, envFileHeaderInitd)

	// --- Then: docs ---
	ctx.Step(`^it says "([^"]*)" is optional, in the home of the user cloched runs as$`, envFileDocsLocation)
	ctx.Step(`^it says only systemd installs read the env file, not init\.d installs$`, envFileDocsSystemdOnly)
	ctx.Step(`^it shows an example env file of KEY=value lines$`, envFileDocsExample)
	ctx.Step(`^it warns that the env file is not shell, with no export and no variable expansion$`, envFileDocsNotShell)
	ctx.Step(`^it says env file values override the installer's HOME and PATH$`, envFileDocsOverride)
	ctx.Step(`^it says to restart cloched after editing the env file$`, envFileDocsRestart)
	ctx.Step(`^it says make install leaves an existing unit untouched$`, envFileDocsExistingUntouched)
	ctx.Step(`^it says to add the EnvironmentFile line by hand or reinstall the unit, then daemon-reload$`, envFileDocsUpgrade)
}

// envFileHeader is the install script header read by the current scenario.
var envFileHeader string

// envFilePath is the installing user's env file in the fake host.
func envFilePath() string { return installW.p("home", ".config", "cloche", "env") }

func envFileAbsent() error {
	return envFileStillAbsent()
}

func envFileContains(line string) error {
	if err := os.MkdirAll(filepath.Dir(envFilePath()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(envFilePath(), []byte(line+"\n"), 0o600)
}

func envFileReaderOpensHeader() error {
	b, err := os.ReadFile("../scripts/install-init-script.sh")
	if err != nil {
		return err
	}
	// The header is the leading comment block; join it into one line so the
	// checks do not depend on where the prose wraps.
	var words []string
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "#") {
			break
		}
		words = append(words, strings.Fields(strings.TrimPrefix(line, "#"))...)
	}
	envFileHeader = strings.Join(words, " ")
	return nil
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

func envFileStillAbsent() error {
	if _, err := os.Lstat(envFilePath()); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("want no env file at %s, lstat error: %v", envFilePath(), err)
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

func envFileHeaderHas(wants ...string) error {
	for _, want := range wants {
		if !strings.Contains(envFileHeader, want) {
			return fmt.Errorf("script header does not say %q:\n%s", want, envFileHeader)
		}
	}
	return nil
}

func envFileHeaderSyntax() error {
	return envFileHeaderHas("~/.config/cloche/env", "file is optional", "KEY=value lines, not shell")
}

func envFileHeaderOverride() error {
	return envFileHeaderHas("OVERRIDE the installer's HOME and PATH")
}

func envFileHeaderInitd() error {
	return envFileHeaderHas("init.d script has no equivalent and does not read the file")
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

func envFileDocsLocation(path string) error {
	return envFileDocsHas("`"+path+"` in the home of the user `cloched` runs as", "The file is optional")
}

func envFileDocsSystemdOnly() error {
	return envFileDocsHas("Only systemd installs read it; init.d installs do not")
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
