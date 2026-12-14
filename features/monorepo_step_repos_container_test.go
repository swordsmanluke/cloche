package features_test

// Step definitions for monorepo_step_repos_container.feature
// (wrapped_cloche-0hi): `cloche run` of a host workflow that calls a container
// workflow with a "workflow" step carrying repos, against a real daemon with
// real extraction. A local directory stands in for each container
// (landingWorld), reached through the stand-in docker CLI.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initMonorepoStepReposContainerScenarios) }

type containerStepWorld struct {
	*stepReposWorld

	workflow   string // the container workflow
	implement  string // the step before the workflow step
	check      string // the workflow step
	finish     string
	implAct    func(ws string) error
	checkRepos []string
}

func (w *containerStepWorld) monorepoFor(_, _, _, _ string) error {
	if err := w.stepReposWorld.monorepo("", "", "", "", ""); err != nil {
		return err
	}
	activeCheckFixes = w.checkFixes
	return nil
}

func (w *containerStepWorld) containerWorkflow(workflow, implement, check, finish string) error {
	w.workflow, w.implement, w.check, w.finish = workflow, implement, check, finish
	return nil
}

func (w *containerStepWorld) implementChanged(step, path string) error {
	if step != w.implement {
		return fmt.Errorf("%q is not the workflow's first step %q", step, w.implement)
	}
	w.implAct = writes(path)
	return nil
}

func (w *containerStepWorld) declaresRepos(step, list string) error {
	if step != w.check {
		return fmt.Errorf("%q is not the workflow step %q", step, w.check)
	}
	w.checkRepos = strings.Split(list, ", ")
	return nil
}

// workflows writes the host workflow, the container workflow with the
// workflow step, and the workflow that step calls.
func (w *containerStepWorld) workflows() error {
	scriptStep := func(name string) string {
		return fmt.Sprintf("  step %s {\n    run     = \"true\"\n    results = [success, fail]\n  }\n", name)
	}
	parent := fmt.Sprintf("workflow %s {\n  container {\n    id = \"billing\"\n  }\n", w.workflow) +
		scriptStep(w.implement) + dispatchStep(w.check, "check", w.checkRepos) + scriptStep(w.finish) +
		fmt.Sprintf("  %[1]s:success -> %[2]s\n  %[1]s:fail -> abort\n  %[2]s:success -> %[3]s\n  %[2]s:fail -> abort\n  %[3]s:success -> done\n  %[3]s:fail -> abort\n}\n",
			w.implement, w.check, w.finish)
	// keep.sh records the branch the parent publishes: a successful run clears
	// its KV.
	keep := "set -e\nbranch=$(cloche get child_branch)\n" +
		"git -C " + w.repo + " update-ref refs/published/child_branch \"refs/heads/$branch\"\n"
	host := "workflow main {\n  host {}\n" + dispatchStep("develop", w.workflow, nil) +
		"  step keep {\n    run     = \"bash .cloche/keep.sh\"\n    results = [success, fail]\n  }\n" +
		"  develop:success -> keep\n  develop:fail -> abort\n  keep:success -> done\n  keep:fail -> abort\n}\n"
	files := map[string]string{"main.cloche": host, w.workflow + ".cloche": parent, "check.cloche": containerWorkflow("check"), "keep.sh": keep}
	for name, src := range files {
		if err := writeIn(w.repo, ".cloche/"+name, src); err != nil {
			return err
		}
	}
	return nil
}

func (w *containerStepWorld) checkFixes(path string) error {
	w.seeding.checkFile = path
	if err := w.startDaemon(); err != nil {
		return err
	}
	if err := w.workflows(); err != nil {
		return err
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	w.daemon.docker.setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	w.daemon.docker.setenv("CLOCHE_ADDR", w.daemon.cli.addr)

	// One turn per step the containers run: implement and finish in the billing
	// container, the check's own step in its container.
	w.daemon.turns = []agentTurn{
		{result: "success", act: w.implAct},
		{result: "success", act: writes(path)},
		{result: "success"},
	}
	// The attempt selects the billing component: its container is a subset.
	if err := w.clocheRun("run", "main", "--repos", "billing"); err != nil {
		return err
	}
	run, err := w.landingWorld.run()
	if err != nil {
		return err
	}
	if run.State != "succeeded" {
		log, _ := w.stepLog("develop")
		return fmt.Errorf("run is %s: %s\ndevelop: %s", run.State, run.ErrorMessage, log)
	}
	return nil
}

// containers: the billing container, then the check's.
func (w *containerStepWorld) starts() (billing, check seededStart, err error) {
	if len(w.seeding.starts) != 2 {
		return billing, check, fmt.Errorf("%d containers started, want 2 (billing, check)", len(w.seeding.starts))
	}
	return w.seeding.starts[0], w.seeding.starts[1], nil
}

func (w *containerStepWorld) checkSeededWithBillingChange() error {
	billing, check, err := w.starts()
	if err != nil {
		return err
	}
	head := check.heads["."]
	if head == "" || head == billing.heads["."] {
		return fmt.Errorf("the check container was seeded at %q, the billing container's base is %q", head, billing.heads["."])
	}
	if err := w.holdsFiles(w.repo, head, map[string]string{w.implChange(): "agent " + w.implChange() + "\n"}); err != nil {
		return fmt.Errorf("the check container's seed lacks the billing change: %w", err)
	}
	// repos = "mono" is the whole repository, though the billing container holds a subset.
	if !slices.Equal(check.files, stepReposFiles) {
		return fmt.Errorf("the check container holds %v, want the whole repository %v", check.files, stepReposFiles)
	}
	return nil
}

// implChange is the file the billing container's first step changed.
func (w *containerStepWorld) implChange() string { return "services/billing/billing.go" }

func (w *containerStepWorld) billingHoldsComponent(name string) error {
	billing, _, err := w.starts()
	if err != nil {
		return err
	}
	if slices.Contains(billing.files, "services/ledger/ledger.go") {
		return fmt.Errorf("the billing container held the %s component from the start", name)
	}
	ws := w.daemon.workspaces[0]
	for _, f := range stepReposFiles {
		if !strings.HasPrefix(f, stepReposPaths[name]+"/") {
			continue
		}
		want := "base " + f + "\n"
		if f == w.seeding.checkFile {
			want = "agent " + f + "\n"
		}
		got, err := os.ReadFile(filepath.Join(ws, f))
		if err != nil || string(got) != want {
			return fmt.Errorf("billing container: %s = %q (%v), want %q", f, got, err, want)
		}
	}
	return nil
}

func (w *containerStepWorld) extractionLandsBoth() error {
	dir, rev, err := w.published("child_branch")
	if err != nil {
		return err
	}
	files := map[string]string{
		w.implChange():           "agent " + w.implChange() + "\n",
		w.seeding.checkFile:      "agent " + w.seeding.checkFile + "\n",
		"services/ledger/old.go": "base services/ledger/old.go\n",
		"docs/outside.md":        "base docs/outside.md\n",
	}
	if err := w.holdsFiles(dir, rev, files); err != nil {
		return err
	}
	// One result branch: the fix did not get one of its own.
	out, err := w.git(w.repo, "for-each-ref", "--format=%(refname)", "refs/heads/cloche/")
	if err != nil {
		return err
	}
	for _, ref := range strings.Fields(out) {
		if strings.Contains(ref, "-repos-") || strings.Contains(ref, "-ckpt-") {
			return fmt.Errorf("a branch of the check step is left behind: %s", ref)
		}
	}
	return nil
}

func initMonorepoStepReposContainerScenarios(ctx *godog.ScenarioContext) {
	w := &containerStepWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = containerStepWorld{stepReposWorld: &stepReposWorld{landingWorld: &landingWorld{}}}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.landingWorld != nil && w.tmp != "" {
			w.stopDaemon()
			if w.store != nil {
				w.store.Close()
			}
			os.RemoveAll(w.tmp)
		}
		return c, nil
	})

	ctx.Step(`^a container-step monorepo "([^"]*)" where "([^"]*)" depends on "([^"]*)", beside "([^"]*)"$`, w.monorepoFor)
	ctx.Step(`^a container workflow "([^"]*)" with "([^"]*)", a "([^"]*)" workflow step and "([^"]*)"$`, w.containerWorkflow)
	ctx.Step(`^"([^"]*)" changed "([^"]*)" in the billing container$`, w.implementChanged)
	ctx.Step(`^the container-step "([^"]*)" declares repos "([^"]*)"$`, w.declaresRepos)
	ctx.Step(`^the check container was seeded with the billing change$`, w.checkSeededWithBillingChange)
	ctx.Step(`^the billing container holds the whole "([^"]*)" component with the fix$`, w.billingHoldsComponent)
	ctx.Step(`^the billing extraction lands both the billing change and the ledger fix$`, w.extractionLandsBoth)
}
