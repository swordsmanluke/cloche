package features_test

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/drawaketest"
)

func init() { registerScenarios(initDRAImageGitScenarios) }

func initDRAImageGitScenarios(ctx *godog.ScenarioContext) {
	initDRAImageGitImageScenarios(ctx)    // L1
	initDRAImageGitDoctorScenarios(ctx)   // L2
	initDRAImageGitLockdownScenarios(ctx) // L2
}

// draSeedFiles are committed in the seeded wake's project.
var draSeedFiles = map[string]string{
	"README.md":   "seeded readme\n",
	"src/main.go": "package main\n",
}

// draImageToolProbes are the commands looked for on the image's PATH.
var draImageToolProbes = []string{"git", "go", "gcc", "cc", "make", "bd", "gh", "saga"}

// draImageCredentialProbe prints every git credential setting, stored credential
// and SSH key it finds. It requires git, so a stale image cannot pass trivially.
const draImageCredentialProbe = `git --version >/dev/null || exit 3
git config --system --get-regexp '^credential\.'
for h in /root /home/agent; do HOME=$h git config --global --get-regexp '^credential\.'; done
find /root /home /etc \( -name .git-credentials -o -name .netrc -o -path '*/git/credentials' -o -path '*/.ssh/id_*' -o -name 'ssh_host_*_key' \) -print
grep -rl 'PRIVATE KEY-----' /root /home /etc/ssh 2>/dev/null
true`

// runInDRAImage runs a shell script as root in a throwaway DRA container.
func runInDRAImage(script string) (string, error) {
	out, err := exec.Command("docker", "run", "--rm", "--entrypoint", "sh", docker.DRAImage, "-c", script).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("running a probe in %s: %w: %s", docker.DRAImage, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// initDRAImageGitImageScenarios binds the L1 scenarios. All but the docs one
// skip without Docker or a built DRA image; a stale image fails them.
func initDRAImageGitImageScenarios(ctx *godog.ScenarioContext) {
	var (
		wake        *drawaketest.Wake
		wakeErr     error
		tools       []string
		credentials string
		imageDocs   map[string]string // source -> its text on one line
	)
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if wake != nil {
			wake.Close()
		}
		wake, wakeErr, tools, credentials, imageDocs = nil, nil, nil, "", nil
		return c, nil
	})

	ctx.Step(`^a rebuilt DRA image and a DRA project with committed files$`, dockerImageOrSkip)
	ctx.Step(`^a DRA wake container is started for that project$`, func(c context.Context) error {
		wake, wakeErr = drawaketest.StartSeeded(c, "seed", draSeedFiles)
		return nil
	})
	ctx.Step(`^the wake container starts without a seeding error$`, func() error {
		return wakeErr
	})
	ctx.Step(`^the committed files are present in the wake container's workspace$`, func(c context.Context) error {
		for name, want := range draSeedFiles {
			out, code, err := wake.Exec(c, "cat", "/workspace/"+name)
			if err != nil {
				return err
			}
			if code != 0 || out != want {
				return fmt.Errorf("/workspace/%s: exit %d, content %q, want %q", name, code, out, want)
			}
		}
		return nil
	})

	ctx.Step(`^a rebuilt DRA image$`, dockerImageOrSkip)
	ctx.Step(`^the tools in the DRA image are listed$`, func() error {
		out, err := runInDRAImage("for t in " + strings.Join(draImageToolProbes, " ") +
			`; do command -v "$t" >/dev/null && echo "$t"; done; true`)
		tools = strings.Fields(out)
		return err
	})
	ctx.Step(`^"([^"]*)" is available in the DRA image$`, func(tool string) error {
		if !slices.Contains(tools, tool) {
			return fmt.Errorf("%s is not in the DRA image (found: %v)", tool, tools)
		}
		return nil
	})
	ctx.Step(`^none of "([^"]*)" is available in the DRA image$`, func(list string) error {
		for _, tool := range strings.Split(list, ", ") {
			if !slices.Contains(draImageToolProbes, tool) {
				return fmt.Errorf("%s was not probed for", tool)
			}
			if slices.Contains(tools, tool) {
				return fmt.Errorf("%s must not be in the DRA image", tool)
			}
		}
		return nil
	})

	ctx.Step(`^the DRA image is searched for git push credentials$`, func() error {
		var err error
		credentials, err = runInDRAImage(draImageCredentialProbe)
		return err
	})
	ctx.Step(`^no git credential helper, stored credential or SSH key is found$`, func() error {
		if credentials != "" {
			return fmt.Errorf("credentials in the DRA image:\n%s", credentials)
		}
		return nil
	})

	ctx.Step(`^the DRA image description is read in the docs and the Dockerfile header$`, func() error {
		doc, err := os.ReadFile("../docs/dras.md")
		if err != nil {
			return err
		}
		_, section, found := strings.Cut(string(doc), "### The image\n")
		if !found {
			return fmt.Errorf(`docs/dras.md has no "The image" section`)
		}
		section, _, _ = strings.Cut(section, "\n###")
		dockerfile, err := os.ReadFile("../docker/cloche-dra/Dockerfile")
		if err != nil {
			return err
		}
		header, _, _ := strings.Cut(string(dockerfile), "\nFROM ")
		oneLine := func(s string) string {
			return strings.Join(strings.Fields(strings.NewReplacer("#", " ", "`", "").Replace(s)), " ")
		}
		imageDocs = map[string]string{"docs/dras.md": oneLine(section), "Dockerfile header": oneLine(header)}
		return nil
	})
	ctx.Step(`^both say git is present for the workspace seed$`, func() error {
		for source, text := range imageDocs {
			if !strings.Contains(text, "git") || !strings.Contains(text, "for the workspace seed only") {
				return fmt.Errorf("%s does not say git is there for the workspace seed: %s", source, text)
			}
		}
		return nil
	})
	ctx.Step(`^both still say the image has no push credentials and no tracker CLI$`, func() error {
		// The header lists what is left out under "out:"; the docs say "no ...".
		_, out, _ := strings.Cut(imageDocs["Dockerfile header"], "out:")
		for _, want := range []string{"tracker CLI (bd, gh)", "git push credentials"} {
			if !strings.Contains(out, want) {
				return fmt.Errorf("Dockerfile header does not list %q as left out", want)
			}
		}
		for _, want := range []string{"no tracker CLI (bd, gh)", "no git push credentials"} {
			if !strings.Contains(imageDocs["docs/dras.md"], want) {
				return fmt.Errorf("docs/dras.md does not say %q", want)
			}
		}
		return nil
	})
}

// fakeDoctorDocker is a `docker` for doctor: every command succeeds, and each
// image named in a `run` is logged to @LOG@. A probe in the DRA image runs
// @DRA_PROBE@.
const fakeDoctorDocker = `#!/bin/sh
if [ "$1" = run ] && [ "$5" = cloche-dra:latest ]; then
  echo "$5" >> @LOG@
  @DRA_PROBE@
fi
exit 0
`

const (
	// The rebuilt image: the real probe script, against this host's git.
	usableGitProbe = `exec sh -c "$7"`
	// An image built before git was added to it.
	noGitProbe = `echo "sh: 1: git: not found" >&2; exit 127`
)

// initDRAImageGitDoctorScenarios binds the doctor scenarios. They run the real
// `cloche doctor` against a fake docker, so they need no daemon. Doctor's other
// checks may fail here; only the DRA image git lines are read.
func initDRAImageGitDoctorScenarios(ctx *godog.ScenarioContext) {
	var dir, output string
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if dir != "" {
			os.RemoveAll(dir)
		}
		dir, output = "", ""
		return c, nil
	})
	setup := func(workflow, probe string) error {
		var err error
		if dir, err = os.MkdirTemp("", "bdd-doctor-dra-"); err != nil {
			return err
		}
		script := strings.NewReplacer("@LOG@", "'"+filepath.Join(dir, "runs.log")+"'", "@DRA_PROBE@", probe).Replace(fakeDoctorDocker)
		for name, f := range map[string]struct {
			content string
			mode    os.FileMode
		}{
			"bin/docker":               {script, 0o755},
			"project/.cloche/w.cloche": {workflow, 0o644},
		} {
			p := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(f.content), f.mode); err != nil {
				return err
			}
		}
		return nil
	}
	const draWorkflow = "workflow \"w\" {\n  container {\n    profile = \"dra\"\n  }\n}\n"
	const plainWorkflow = "workflow \"w\" {\n}\n"

	ctx.Step(`^a doctor project with a DRA and a DRA image with a usable git$`, func() error {
		return setup(draWorkflow, usableGitProbe)
	})
	ctx.Step(`^a doctor project with a DRA and a DRA image with no git$`, func() error {
		return setup(draWorkflow, noGitProbe)
	})
	ctx.Step(`^a doctor project without a DRA and a DRA image with no git$`, func() error {
		return setup(plainWorkflow, noGitProbe)
	})
	ctx.Step(`^doctor is run on the DRA image project$`, func(c context.Context) error {
		bin, err := questionsBinary() // the shared build of cmd/cloche
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(c, bin, "doctor", "--verbose", "--project", filepath.Join(dir, "project"))
		cmd.Env = append(os.Environ(),
			"PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
			"HOME="+dir, "CLOCHE_ADDR=127.0.0.1:1")
		// The exit code reflects every check, so it is not looked at.
		out, err := cmd.CombinedOutput()
		output = string(out)
		if !strings.Contains(output, "Checking Docker...") {
			return fmt.Errorf("cloche doctor did not run: %v\n%s", err, output)
		}
		return nil
	})

	// gitCheck returns the DRA image git check's status line and the indented
	// remediation under it, or "" if doctor printed no such check.
	gitCheck := func() (status, remediation string) {
		_, rest, found := strings.Cut(output, "Checking DRA image git...")
		if !found {
			return "", ""
		}
		lines := strings.Split(rest, "\n")
		for _, l := range lines[1:] {
			if !strings.HasPrefix(l, "  ") {
				break
			}
			remediation += l + "\n"
		}
		return strings.TrimSpace(lines[0]), remediation
	}
	ctx.Step(`^doctor reports the DRA image's git as supported$`, func() error {
		if status, _ := gitCheck(); !strings.HasPrefix(status, "ok") {
			return fmt.Errorf("DRA image git status %q, want ok:\n%s", status, output)
		}
		return nil
	})
	ctx.Step(`^doctor reports a failure for the DRA image's git$`, func() error {
		if status, _ := gitCheck(); status != "FAIL" {
			return fmt.Errorf("DRA image git status %q, want FAIL:\n%s", status, output)
		}
		return nil
	})
	ctx.Step(`^the suggested fix for the DRA image is "([^"]*)"$`, func(fix string) error {
		if _, remediation := gitCheck(); !strings.Contains(remediation, fix) {
			return fmt.Errorf("remediation does not suggest %q:\n%s", fix, output)
		}
		return nil
	})
	ctx.Step(`^doctor reports nothing about the DRA image's git$`, func() error {
		if strings.Contains(output, "DRA image git") {
			return fmt.Errorf("doctor checked the DRA image's git:\n%s", output)
		}
		if runs, err := os.ReadFile(filepath.Join(dir, "runs.log")); !os.IsNotExist(err) {
			return fmt.Errorf("doctor started a DRA container: %q %v", runs, err)
		}
		return nil
	})
}

// initDRAImageGitLockdownScenarios binds the lock-down scenarios, which need a
// real Docker daemon and the DRA image.
func initDRAImageGitLockdownScenarios(ctx *godog.ScenarioContext) {
	var (
		wake          *drawaketest.Wake
		before        map[string]string
		writeCodes    map[string]int // target -> exit code of the agent's write
		logs, written string
	)
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if wake != nil {
			wake.Close()
		}
		wake, before, writeCodes, logs, written = nil, nil, nil, "", ""
		return c, nil
	})

	// hostProject reads what the wake must not change on the host.
	hostProject := func() (map[string]string, error) {
		files := map[string]string{}
		for _, name := range []string{"README.md", "src/main.go", ".git/config", ".git/HEAD", ".git/refs/heads/master"} {
			data, err := os.ReadFile(filepath.Join(wake.ProjectDir(), name))
			if err != nil {
				return nil, err
			}
			files[name] = string(data)
		}
		return files, nil
	}

	ctx.Step(`^a locked DRA wake container seeded with a git repository$`, func(c context.Context) error {
		if err := dockerImageOrSkip(); err != nil {
			return err
		}
		var err error
		if wake, err = drawaketest.StartSeeded(c, "lock", draSeedFiles); err != nil {
			return err
		}
		if out, code, err := wake.Exec(c, "test", "-f", "/workspace/.git/HEAD"); err != nil || code != 0 {
			return fmt.Errorf("the wake container has no seeded .git: exit %d %v %s", code, err, out)
		}
		before, err = hostProject()
		return err
	})

	ctx.Step(`^the agent user tries to write to a project file and into "([^"]*)"$`, func(c context.Context, gitDir string) error {
		writeCodes = map[string]int{}
		for _, target := range []string{"/workspace/README.md", "/workspace/" + gitDir + "/config"} {
			_, code, err := wake.Exec(c, "sh", "-c", `echo changed >> "$1"`, "sh", target)
			if err != nil {
				return err
			}
			writeCodes[target] = code
		}
		return nil
	})
	ctx.Step(`^both writes are refused inside the wake container$`, func() error {
		for target, code := range writeCodes {
			if code == 0 {
				return fmt.Errorf("the agent user wrote to %s", target)
			}
		}
		return nil
	})
	ctx.Step(`^the project on the host is unchanged after the wake$`, func(c context.Context) error {
		if _, err := wake.Finish(c); err != nil {
			return err
		}
		after, err := hostProject()
		if err != nil {
			return err
		}
		if !maps.Equal(before, after) {
			return fmt.Errorf("host project changed:\nbefore %q\nafter  %q", before, after)
		}
		return nil
	})

	ctx.Step(`^the agent user writes to the DRA's notes\.md and the wake finishes$`, func(c context.Context) error {
		written = "remembered by this wake\n"
		out, code, err := wake.Exec(c, "sh", "-c", `printf %s "$1" > "$2"`, "sh", written, "/workspace/"+wake.NotesPath())
		if err != nil || code != 0 {
			return fmt.Errorf("writing notes.md: exit %d %v %s", code, err, out)
		}
		logs, err = wake.Finish(c)
		return err
	})
	ctx.Step(`^the wake finishes without a git ownership error$`, func() error {
		if strings.Contains(logs, "dubious ownership") {
			return fmt.Errorf("git refused the root-owned repository:\n%s", logs)
		}
		return nil
	})
	ctx.Step(`^the new notes\.md content is written back to the host project$`, func() error {
		got, err := os.ReadFile(filepath.Join(wake.ProjectDir(), wake.NotesPath()))
		if err != nil {
			return err
		}
		if string(got) != written {
			return fmt.Errorf("host notes.md is %q, want %q", got, written)
		}
		return nil
	})
}
