package features_test

// The @L2 steps of monorepo_step_repos.feature: `cloche run` and `cloche
// resume` of the host workflow against a real daemon, with real extraction and
// the bundled merge-result script as its "merge" step.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// seededStart is what one container held right after seeding, and the result
// develop had published then.
type seededStart struct {
	files   []string
	heads   map[string]string // repo dir ("." or a nested repo) -> HEAD
	develop map[string]string // repo dir -> tip of develop's branch
}

type stepSeeding struct {
	repoDirs  []string // "." or the separate repositories
	noDevelop bool
	develop   func(ws string) error
	devFiles  map[string]string // path -> content develop left ("" = deleted)
	starts    []seededStart
	checkFile string
}

func (w *stepReposWorld) dirs() []string {
	if w.seeding.repoDirs == nil {
		return []string{"."}
	}
	return w.seeding.repoDirs
}

func (w *stepReposWorld) startSeeded(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	id, err := w.daemonStart(ctx, cfg)
	if err != nil {
		return "", err
	}
	ws := w.daemon.workspaces[len(w.daemon.workspaces)-1]
	start := seededStart{files: w.daemon.held[len(w.daemon.held)-1], heads: map[string]string{}, develop: map[string]string{}}
	slices.Sort(start.files)
	for _, dir := range w.dirs() {
		if head, err := w.git(filepath.Join(ws, dir), "rev-parse", "HEAD"); err == nil {
			start.heads[dir] = head
		}
		if tip, err := w.git(filepath.Join(w.repo, dir), "rev-parse", "refs/heads/cloche/"+cfg.AttemptID+"-shared"); err == nil {
			start.develop[dir] = tip
		}
	}
	w.seeding.starts = append(w.seeding.starts, start)
	return id, nil
}

// runHost runs the host workflow with check's agent behaving as turn says.
func (w *stepReposWorld) runHost(turn agentTurn) error {
	if err := w.startDaemon(); err != nil {
		return err
	}
	if err := w.writeWorkflows(); err != nil {
		return err
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	merge, err := filepath.Abs("../internal/module/bundled/merge/scripts/merge-result.sh")
	if err != nil {
		return err
	}
	w.daemon.docker.setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	w.daemon.docker.setenv("CLOCHE_ADDR", w.daemon.cli.addr)

	// merge-result deletes the run branches and a successful run its KV, so
	// refs keep what was published to it.
	script := "set -e\nfor key in child_branch"
	for _, dir := range w.dirs() {
		name := dir
		if dir == "." {
			name = "mono"
		}
		script += " child_branch:" + name
	}
	script += "; do\n  branch=$(cloche get \"$key\" 2>/dev/null) || continue\n" +
		"  repo=" + w.repo + "\n  case $key in *:*) repo=$(cloche get \"child_repo_path:${key#*:}\") ;; esac\n" +
		"  git -C \"$repo\" update-ref \"refs/published/${key/:/_}\" \"refs/heads/$branch\"\ndone\nbash " + merge + "\n"
	if err := writeIn(w.repo, ".cloche/merge.sh", script); err != nil {
		return err
	}

	develop := dispatchStep("develop", "develop", nil)
	wires := "  develop:success -> check\n  develop:fail -> abort\n"
	if w.seeding.noDevelop {
		develop, wires = "", ""
	}
	host := "workflow main {\n  host {}\n" + develop + dispatchStep("check", "check", w.checkRepos) +
		"  step merge {\n    run     = \"bash .cloche/merge.sh\"\n    results = [success, fail]\n  }\n" +
		wires + "  check:success -> merge\n  check:fail -> abort\n  merge:success -> done\n  merge:fail -> abort\n}\n"
	if err := writeIn(w.repo, ".cloche/main.cloche", host); err != nil {
		return err
	}

	if !w.seeding.noDevelop {
		w.daemon.turns = []agentTurn{{result: "success", act: w.seeding.develop}}
	}
	w.daemon.turns = append(w.daemon.turns, turn)
	return w.clocheRun("run", "main")
}

// published resolves what key pointed at when the run ended: the ref the merge
// step kept, else the KV of the run that did not reach it.
func (w *stepReposWorld) published(key string) (dir, rev string, err error) {
	dir = w.repo
	if _, name, ok := strings.Cut(key, ":"); ok && name != "mono" {
		dir = filepath.Join(w.repo, name)
	}
	ref := "refs/published/" + strings.Replace(key, ":", "_", 1)
	if _, err := w.git(dir, "rev-parse", "--verify", "-q", ref); err == nil {
		return dir, ref, nil
	}
	run, err := w.landingWorld.run()
	if err != nil {
		return "", "", err
	}
	branch, ok, err := w.store.GetContextKey(context.Background(), run.TaskID, run.AttemptID, run.ID, key)
	if err != nil || !ok {
		return "", "", fmt.Errorf("%s is not published (%v)", key, err)
	}
	return dir, "refs/heads/" + branch, nil
}

// holdsFiles checks each path at rev in dir; "" content means absent.
func (w *stepReposWorld) holdsFiles(dir, rev string, files map[string]string) error {
	for path, want := range files {
		got, err := w.git(dir, "show", rev+":"+path)
		if want == "" {
			if err == nil {
				return fmt.Errorf("%s:%s exists, want it deleted", rev, path)
			}
			continue
		}
		if err != nil || got != strings.TrimSpace(want) {
			return fmt.Errorf("%s:%s = %q (%v), want %q", rev, path, got, err, strings.TrimSpace(want))
		}
	}
	return nil
}

func (w *stepReposWorld) checkChange() map[string]string {
	return map[string]string{w.seeding.checkFile: "agent " + w.seeding.checkFile + "\n"}
}

func (w *stepReposWorld) developPublished(_, path string) error {
	w.seeding.develop = writes(path)
	w.seeding.devFiles = map[string]string{path: "agent " + path + "\n"}
	return nil
}

func (w *stepReposWorld) developModified(_, changed, added, deleted string) error {
	w.seeding.devFiles = map[string]string{changed: "agent " + changed + "\n", added: "agent " + added + "\n", deleted: ""}
	w.seeding.develop = func(ws string) error {
		if err := writes(changed)(ws); err != nil {
			return err
		}
		if err := writes(added)(ws); err != nil {
			return err
		}
		return os.Remove(filepath.Join(ws, deleted))
	}
	return nil
}

func (w *stepReposWorld) noEarlierSubWorkflow(string) error {
	w.seeding.noDevelop = true
	return nil
}

func (w *stepReposWorld) checkFixes(path string) error {
	w.seeding.checkFile = path
	if err := w.runHost(agentTurn{result: "success", act: writes(path)}); err != nil {
		return err
	}
	run, err := w.landingWorld.run()
	if err != nil {
		return err
	}
	if run.State != "succeeded" {
		log, _ := w.stepLog("check")
		merge, _ := w.stepLog("merge")
		return fmt.Errorf("run is %s: %s\ncheck: %s\nmerge: %s", run.State, run.ErrorMessage, log, merge)
	}
	return nil
}

func (w *stepReposWorld) checkStart() (seededStart, error) {
	want := 2
	if w.seeding.noDevelop {
		want = 1
	}
	if len(w.seeding.starts) < want {
		return seededStart{}, fmt.Errorf("%d containers started, want %d", len(w.seeding.starts), want)
	}
	return w.seeding.starts[want-1], nil
}

func (w *stepReposWorld) startedFromDevelop(string) error {
	start, err := w.checkStart()
	if err != nil {
		return err
	}
	if start.develop["."] == "" || start.heads["."] != start.develop["."] {
		return fmt.Errorf("check started at %q, develop published %q", start.heads["."], start.develop["."])
	}
	return nil
}

func (w *stepReposWorld) holdsBoth(key string) error {
	dir, rev, err := w.published(key)
	if err != nil {
		return err
	}
	if err := w.holdsFiles(dir, rev, w.seeding.devFiles); err != nil {
		return err
	}
	return w.holdsFiles(dir, rev, w.checkChange())
}

func (w *stepReposWorld) baseBranchHoldsBoth(string) error {
	if err := w.holdsFiles(w.repo, "main", w.seeding.devFiles); err != nil {
		return err
	}
	return w.holdsFiles(w.repo, "main", w.checkChange())
}

func (w *stepReposWorld) startedFromBase() error {
	start, err := w.checkStart()
	if err != nil {
		return err
	}
	if start.heads["."] != w.base {
		return fmt.Errorf("check started at %s, base is %s", start.heads["."], w.base)
	}
	return nil
}

func (w *stepReposWorld) fixOnBase(key string) error {
	dir, rev, err := w.published(key)
	if err != nil {
		return err
	}
	if parent, err := w.git(dir, "rev-parse", rev+"^"); err != nil || parent != w.base {
		return fmt.Errorf("%s sits on %q (%v), want the base %s", key, parent, err, w.base)
	}
	return w.holdsFiles(dir, rev, w.checkChange())
}

func (w *stepReposWorld) keepsDevelops(key, _ string) error {
	dir, rev, err := w.published(key)
	if err != nil {
		return err
	}
	return w.holdsFiles(dir, rev, w.seeding.devFiles)
}

func (w *stepReposWorld) holdsFix(key string) error {
	dir, rev, err := w.published(key)
	if err != nil {
		return err
	}
	return w.holdsFiles(dir, rev, w.checkChange())
}

func (w *stepReposWorld) editsThenFails(path string) error {
	return w.runHost(agentTurn{result: "fail", act: writes(path)})
}

func (w *stepReposWorld) editsOutside(path string) error {
	return w.runHost(agentTurn{result: "success", act: func(ws string) error {
		if err := writes("services/billing/billing.go")(ws); err != nil {
			return err
		}
		return writes(path)(ws)
	}})
}

func (w *stepReposWorld) stepEndsIn(step, result string) error {
	caps, err := w.store.GetCaptures(context.Background(), w.daemon.runID)
	if err != nil {
		return err
	}
	for _, c := range caps {
		if c.StepName == step && c.Result == result {
			return nil
		}
	}
	return fmt.Errorf("step %q did not end in %q", step, result)
}

func (w *stepReposWorld) stillAtDevelop(key, _ string) error {
	start, err := w.checkStart()
	if err != nil {
		return err
	}
	dir, rev, err := w.published(key)
	if err != nil {
		return err
	}
	repoDir, _ := filepath.Rel(w.repo, dir)
	tip, err := w.git(dir, "rev-parse", rev)
	if err != nil || tip != start.develop[repoDir] {
		return fmt.Errorf("%s is at %q (%v), develop published %q", key, tip, err, start.develop[repoDir])
	}
	return nil
}

// separateRepos replaces the project's config with two nested repositories.
func (w *stepReposWorld) separateRepos(a, b string) error {
	w.seeding.repoDirs = []string{a, b}
	config := "[intent]\nscan_after_tasks = false\n"
	for _, name := range []string{a, b} {
		config += fmt.Sprintf("\n[[repositories]]\nname = %q\npath = %q\n", name, name)
		dir := filepath.Join(w.repo, name)
		if _, err := w.git(w.repo, "init", "-q", "-b", "main", dir); err != nil {
			return err
		}
		if err := writeIn(dir, name+".txt", "base\n"); err != nil {
			return err
		}
		for _, args := range [][]string{{"config", "commit.gpgsign", "false"}, {"add", "-A"}, {"commit", "-q", "-m", "base"}} {
			if _, err := w.git(dir, args...); err != nil {
				return err
			}
		}
	}
	if err := writeIn(w.repo, ".git/info/exclude", ".cloche/\n"+a+"/\n"+b+"/\n"); err != nil {
		return err
	}
	return writeIn(w.repo, ".cloche/config.toml", config)
}

func (w *stepReposWorld) developPublishedBoth(_, a, b string) error {
	w.seeding.develop = func(ws string) error {
		if err := writes(a + "/develop.txt")(ws); err != nil {
			return err
		}
		return writes(b + "/develop.txt")(ws)
	}
	return nil
}

func (w *stepReposWorld) checkFixesRepo(name string) error {
	return w.checkFixes(name + "/check.txt")
}

// repoHolds checks files named relative to the project at rev in a nested repo.
func (w *stepReposWorld) repoHolds(name, rev string, paths ...string) error {
	files := map[string]string{}
	for _, p := range paths {
		files[strings.TrimPrefix(p, name+"/")] = "agent " + p + "\n"
	}
	return w.holdsFiles(filepath.Join(w.repo, name), rev, files)
}

func (w *stepReposWorld) repoHoldsDevelopAndFix(key string) error {
	_, rev, err := w.published(key)
	if err != nil {
		return err
	}
	_, name, _ := strings.Cut(key, ":")
	return w.repoHolds(name, rev, name+"/develop.txt", w.seeding.checkFile)
}

func (w *stepReposWorld) bothReposLanded(string) error {
	fixed, _, _ := strings.Cut(w.seeding.checkFile, "/")
	for _, name := range w.dirs() {
		paths := []string{name + "/develop.txt"}
		if name == fixed {
			paths = append(paths, w.seeding.checkFile)
		}
		if err := w.repoHolds(name, "main", paths...); err != nil {
			return err
		}
	}
	return nil
}

func (w *stepReposWorld) stoppedCheck() error {
	// A result the workflow does not wire stops the run before extraction.
	return w.runHost(agentTurn{result: "crashed"})
}

func (w *stepReposWorld) movedAndReconfigured(key, component, path string) error {
	dir, rev, err := w.published(key)
	if err != nil {
		return err
	}
	moved, err := w.git(dir, "commit-tree", rev+"^{tree}", "-p", rev, "-m", "moved")
	if err != nil {
		return err
	}
	if _, err := w.git(dir, "update-ref", rev, moved); err != nil {
		return err
	}
	old := fmt.Sprintf("paths = [\"services/%s\"]", component)
	config := strings.Replace(stepReposConfig, old, fmt.Sprintf("paths = [\"services/%s\", %q]", component, path), 1)
	return writeIn(w.repo, ".cloche/config.toml", config)
}

func (w *stepReposWorld) resumesCheck() error {
	w.daemon.turns = []agentTurn{{result: "success"}}
	return w.clocheRun("resume", w.daemon.runID)
}

// rebuilt returns the original and resumed check containers.
func (w *stepReposWorld) rebuilt() (original, resumed seededStart, err error) {
	if len(w.seeding.starts) != 3 {
		return original, resumed, fmt.Errorf("%d containers started, want develop, check and the rebuilt check", len(w.seeding.starts))
	}
	return w.seeding.starts[1], w.seeding.starts[2], nil
}

func (w *stepReposWorld) samePathsRebuilt() error {
	original, resumed, err := w.rebuilt()
	if err != nil {
		return err
	}
	if !slices.Equal(original.files, resumed.files) {
		return fmt.Errorf("rebuilt container holds %v, the original held %v", resumed.files, original.files)
	}
	return nil
}

func (w *stepReposWorld) sameSeedRebuilt() error {
	original, resumed, err := w.rebuilt()
	if err != nil {
		return err
	}
	if original.heads["."] == "" || original.heads["."] != resumed.heads["."] {
		return fmt.Errorf("rebuilt container started at %q, the original at %q", resumed.heads["."], original.heads["."])
	}
	return nil
}

func initStepReposSeedingSteps(ctx *godog.ScenarioContext, w *stepReposWorld) {
	ctx.Step(`^"([^"]*)" published a change to "([^"]*)"$`, w.developPublished)
	ctx.Step(`^the check agent fixes "([^"]*)" and succeeds$`, w.checkFixes)
	ctx.Step(`^the check container started from the tip that "([^"]*)" published$`, w.startedFromDevelop)
	ctx.Step(`^"([^"]*)" holds both the develop change and the check fix$`, w.holdsBoth)
	ctx.Step(`^after "([^"]*)" the base branch holds both the develop change and the check fix$`, w.baseBranchHoldsBoth)
	ctx.Step(`^no container sub-workflow has run before "([^"]*)"$`, w.noEarlierSubWorkflow)
	ctx.Step(`^the check container started from the run's base commit$`, w.startedFromBase)
	ctx.Step(`^"([^"]*)" holds the check fix on top of the base commit$`, w.fixOnBase)
	ctx.Step(`^"([^"]*)" modified "([^"]*)", added "([^"]*)" and deleted "([^"]*)"$`, w.developModified)
	ctx.Step(`^"([^"]*)" keeps all of develop's changes under "([^"]*)"$`, w.keepsDevelops)
	ctx.Step(`^"([^"]*)" holds the check fix$`, w.holdsFix)
	ctx.Step(`^the check agent edits "([^"]*)" and then fails$`, w.editsThenFails)
	ctx.Step(`^the check agent also edits "([^"]*)" outside its set$`, w.editsOutside)
	ctx.Step(`^the "([^"]*)" step ends in "([^"]*)"$`, w.stepEndsIn)
	ctx.Step(`^"([^"]*)" still points at the tip that "([^"]*)" published$`, w.stillAtDevelop)
	ctx.Step(`^a project with separate repositories "([^"]*)" and "([^"]*)"$`, w.separateRepos)
	ctx.Step(`^"([^"]*)" published changes to both "([^"]*)" and "([^"]*)"$`, w.developPublishedBoth)
	ctx.Step(`^the check agent fixes a file in "([^"]*)" and succeeds$`, w.checkFixesRepo)
	ctx.Step(`^"([^"]*)" holds the develop change and the check fix$`, w.repoHoldsDevelopAndFix)
	ctx.Step(`^after "([^"]*)" both repositories have their changes on the base branch$`, w.bothReposLanded)
	ctx.Step(`^the check run stopped before extraction$`, w.stoppedCheck)
	ctx.Step(`^since then "([^"]*)" has moved and "([^"]*)" has gained the path "([^"]*)" in config$`, w.movedAndReconfigured)
	ctx.Step(`^the user resumes the check run$`, w.resumesCheck)
	ctx.Step(`^the rebuilt check container holds the same paths as the original$`, w.samePathsRebuilt)
	ctx.Step(`^the rebuilt check container started from the same seed commit as the original$`, w.sameSeedRebuilt)
}
