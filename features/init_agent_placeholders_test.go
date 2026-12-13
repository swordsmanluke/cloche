//go:build !windows

package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initAgentPlaceholdersScenarios) }

const placeholderMarker = "TODO(cloche-init)"

// fillDetect is the shell test a stub uses to tell the "fill in the
// placeholders" request from the workflow-build request: only the former
// carries this sentence in its prompt.
const fillDetect = `grep -q 'Fill in the TODO(cloche-init) placeholders' %s/claude.prompt`

// stubFillDockerfile answers a fill request with a completed Dockerfile.
const stubFillDockerfile = `printf '` + "```" + `.cloche/Dockerfile\n'
sed '/TODO(cloche-init)/d' .cloche/Dockerfile
printf '` + "```" + `\n'
`

// stubFillEverywhere answers a fill request with every allow-listed file that
// still has a placeholder, placeholders replaced.
const stubFillEverywhere = `for f in .cloche/develop.cloche .cloche/Dockerfile .cloche/prompts/implement.md; do
  if grep -q 'TODO(cloche-init)' "$f" 2>/dev/null; then
    printf '` + "```" + `%s\n' "$f"
    sed 's/TODO(cloche-init)/filled/g' "$f"
    printf '` + "```" + `\n'
  fi
done
`

// stubFillAndOverreach also answers with files init must never let it write.
const stubFillAndOverreach = stubFillDockerfile + `printf '` + "```" + `README.md\nOVERWRITTEN BY AGENT\n` + "```" + `\n'
printf '` + "```" + `.cloche/prompts/claude_commands/review.md\nOVERWRITTEN BY AGENT\n` + "```" + `\n'
`

const stubBrokenWorkflow = `printf 'workflow develop {\n  step broken {\n' > .cloche/develop.cloche
`

type placeholderWorld struct {
	*importWorld
}

// agent installs a stub named claude (the first and only agent on PATH) that
// runs fill when it is asked to fill placeholders and build otherwise.
func (p *placeholderWorld) agent(build, fill string) error {
	body := fmt.Sprintf("if "+fillDetect+"; then\n  echo fill >> %s/fill.requests\n%s  exit 0\nfi\n%s",
		p.stubDir, p.stubDir, fill, build)
	return p.onPath("claude", body)
}

func (p *placeholderWorld) fillRequests() int {
	b, _ := os.ReadFile(filepath.Join(p.stubDir, "fill.requests"))
	return strings.Count(string(b), "fill")
}

func initAgentPlaceholdersScenarios(ctx *godog.ScenarioContext) {
	p := &placeholderWorld{importWorld: &importWorld{}}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*p.importWorld = importWorld{}
		return c, p.setup()
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		p.cleanup()
		return c, nil
	})

	run := func(args ...string) func() error {
		return func() error {
			p.answer("Which agent should build the workflow?", "claude")
			return p.runCloche(args, true)
		}
	}
	noPlaceholder := func(rel string) error {
		got, err := p.read(rel)
		if err != nil {
			return err
		}
		if strings.Contains(got, placeholderMarker) {
			return fmt.Errorf("%s still contains %s:\n%s\noutput:\n%s", rel, placeholderMarker, got, p.output)
		}
		return nil
	}

	ctx.Step(`^a placeholder project with a go\.mod file and agent material under "\.claude/commands/"$`, func() error {
		p.files["go.mod"] = "module example.com/placeholder\n\ngo 1.22\n"
		return p.projectWith(".claude/commands/review.md")
	})
	ctx.Step(`^a placeholder stub agent that builds a valid workflow and, when asked to fill placeholders, replaces them in "\.cloche/Dockerfile"$`, func() error {
		return p.agent(stubValidWorkflow, stubFillDockerfile)
	})
	ctx.Step(`^a placeholder stub agent that builds a valid workflow and, when asked to fill placeholders, replaces them everywhere$`, func() error {
		return p.agent(stubValidWorkflow, stubFillEverywhere)
	})
	ctx.Step(`^a placeholder stub agent that also tries to write to "README\.md" and "\.cloche/prompts/claude_commands/review\.md"$`, func() error {
		return p.agent(stubValidWorkflow, stubFillAndOverreach)
	})
	ctx.Step(`^a placeholder stub agent that writes a workflow the parser rejects$`, func() error {
		return p.agent(stubBrokenWorkflow, stubFillDockerfile)
	})
	ctx.Step(`^a placeholder stub agent that builds a valid workflow$`, func() error {
		return p.agent(stubValidWorkflow, stubFillDockerfile)
	})

	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal and picks the placeholder stub agent$`, run("init", "--new"))
	ctx.Step(`^the user runs "cloche init \-\-new \-\-no\-llm" in a terminal and picks the placeholder stub agent$`, run("init", "--new", "--no-llm"))

	ctx.Step(`^the placeholder project workflow parses$`, func() error {
		wf, err := p.read(".cloche/develop.cloche")
		if err != nil {
			return err
		}
		if !strings.Contains(wf, "claude_commands/review.md") {
			return fmt.Errorf("workflow is not the agent-built one:\n%s\noutput:\n%s", wf, p.output)
		}
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		cmd := exec.Command(bin, "validate")
		cmd.Dir, cmd.Env = p.proj, p.env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("cloche validate failed: %v\n%s", err, out)
		}
		return nil
	})
	ctx.Step(`^"\.cloche/Dockerfile" no longer contains "TODO\(cloche-init\)"$`, func() error {
		return noPlaceholder(".cloche/Dockerfile")
	})
	ctx.Step(`^the placeholder stub agent was asked to fill placeholders after the build$`, func() error {
		if p.fillRequests() != 1 {
			return fmt.Errorf("expected one fill request, got %d; calls:\n%s\noutput:\n%s", p.fillRequests(), p.calls("claude"), p.output)
		}
		// The build request is the first call and the fill request a later one.
		if n := strings.Count(p.calls("claude"), "\n"); n < 2 {
			return fmt.Errorf("agent was called %d time(s), want the build then the fill:\n%s", n, p.calls("claude"))
		}
		return nil
	})
	ctx.Step(`^no file under "\.cloche/" outside "docs/" contains "TODO\(cloche-init\)"$`, func() error {
		return filepath.WalkDir(filepath.Join(p.proj, ".cloche"), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// The bundled tutorials document the marker; they are not placeholders.
				if d.Name() == "docs" {
					return filepath.SkipDir
				}
				return nil
			}
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			if strings.Contains(string(b), placeholderMarker) {
				rel, _ := filepath.Rel(p.proj, path)
				return fmt.Errorf("%s still contains %s; output:\n%s", rel, placeholderMarker, p.output)
			}
			return nil
		})
	})
	ctx.Step(`^"README\.md" is unchanged$`, func() error {
		got, err := p.read("README.md")
		if err != nil {
			return err
		}
		if got != "# project\n" {
			return fmt.Errorf("README.md changed: %q", got)
		}
		if p.fillRequests() == 0 {
			return fmt.Errorf("agent was never asked to fill placeholders, so the check proves nothing; output:\n%s", p.output)
		}
		return nil
	})
	ctx.Step(`^"\.cloche/prompts/claude_commands/review\.md" is unchanged from what the build produced$`, func() error {
		// The build stub copies .claude/commands/review.md verbatim.
		want, err := p.read(".claude/commands/review.md")
		if err != nil {
			return err
		}
		got, err := p.read(".cloche/prompts/claude_commands/review.md")
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("review.md changed: %q, want %q", got, want)
		}
		return nil
	})
	ctx.Step(`^init reports the placeholder\-run workflow as invalid$`, func() error {
		return p.outputHas("the generated workflow is invalid")
	})
	ctx.Step(`^the scaffold workflow is used for the placeholder project$`, func() error {
		wf, err := p.read(".cloche/develop.cloche")
		if err != nil {
			return err
		}
		if strings.Contains(wf, "broken") || !strings.Contains(wf, "step fix-tests") {
			return fmt.Errorf("develop.cloche is not the standard scaffold:\n%s", wf)
		}
		return nil
	})
	ctx.Step(`^the placeholder stub agent was never asked to fill placeholders$`, func() error {
		if p.calls("claude") == "" {
			return fmt.Errorf("the build agent was never run, so the check proves nothing; output:\n%s", p.output)
		}
		if n := p.fillRequests(); n != 0 {
			return fmt.Errorf("agent was asked to fill placeholders %d time(s)", n)
		}
		return nil
	})
}
