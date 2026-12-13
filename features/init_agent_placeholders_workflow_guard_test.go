//go:build !windows

package features_test

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initAgentPlaceholdersWorkflowGuardScenarios) }

// stubFillWithBogusWorkflow answers a fill request with a bogus workflow
// (which was never sent, as it has no placeholders) and a completed Dockerfile.
const stubFillWithBogusWorkflow = `printf '` + "```" + `.cloche/develop.cloche\nBOGUS WORKFLOW\n` + "```" + `\n'
` + stubFillDockerfile

// builtWorkflow is the workflow the build stub writes, taken from its heredoc.
func builtWorkflow() string {
	const start = "<<'WF'\n"
	i := strings.Index(stubValidWorkflow, start)
	rest := stubValidWorkflow[i+len(start):]
	return rest[:strings.Index(rest, "\nWF\n")+1]
}

func initAgentPlaceholdersWorkflowGuardScenarios(ctx *godog.ScenarioContext) {
	p := &placeholderWorld{importWorld: &importWorld{}}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*p.importWorld = importWorld{}
		return c, p.setup()
	})
	ctx.After(func(c context.Context, sc *godog.Scenario, err error) (context.Context, error) {
		p.cleanup()
		return c, nil
	})

	ctx.Step(`^a guard project with a go\.mod file and agent material under "\.claude/commands/"$`, func() error {
		p.files["go.mod"] = "module example.com/guard\n\ngo 1.22\n"
		return p.projectWith(".claude/commands/review.md")
	})
	ctx.Step(`^a guard stub agent that builds a valid workflow without placeholders and answers the fill request with a bogus "\.cloche/develop\.cloche" and a completed Dockerfile$`, func() error {
		return p.agent(stubValidWorkflow, stubFillWithBogusWorkflow)
	})
	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal and picks the guard stub agent$`, func() error {
		p.answer("Which agent should build the workflow?", "claude")
		return p.runCloche([]string{"init", "--new"}, true)
	})
	ctx.Step(`^the guard project workflow is exactly what the agent built$`, func() error {
		got, err := p.read(".cloche/develop.cloche")
		if err != nil {
			return err
		}
		if want := builtWorkflow(); got != want {
			return fmt.Errorf("workflow changed:\n%s\nwant:\n%s\noutput:\n%s", got, want, p.output)
		}
		return nil
	})
	ctx.Step(`^the guard project workflow passes "cloche validate"$`, func() error {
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
	ctx.Step(`^the guard stub agent was asked to fill placeholders once$`, func() error {
		if n := p.fillRequests(); n != 1 {
			return fmt.Errorf("expected one fill request, got %d; output:\n%s", n, p.output)
		}
		return nil
	})
	ctx.Step(`^the guard project Dockerfile no longer contains "TODO\(cloche-init\)"$`, func() error {
		got, err := p.read(".cloche/Dockerfile")
		if err != nil {
			return err
		}
		if strings.Contains(got, placeholderMarker) {
			return fmt.Errorf("Dockerfile still has %s:\n%s\noutput:\n%s", placeholderMarker, got, p.output)
		}
		return nil
	})
}
