//go:build !windows

package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initAgentPlaceholdersScenarios) }

// fillDetect is the shell test a stub uses to tell the "fill in the
// placeholders" request from the workflow-build request: only the former
// carries this sentence in its prompt.
const fillDetect = `grep -q 'Fill in the TODO(cloche-init) placeholders' %s/claude.prompt`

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

	ctx.Step(`^the user runs "cloche init \-\-new" in a terminal and picks the placeholder stub agent$`, run("init", "--new"))
	ctx.Step(`^the user runs "cloche init \-\-new \-\-no\-llm" in a terminal and picks the placeholder stub agent$`, run("init", "--new", "--no-llm"))

}
