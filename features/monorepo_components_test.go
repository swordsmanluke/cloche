package features_test

// Step definitions for monorepo_components.feature. L1 (this layer) binds the
// config, selection, recorded path set, run-start errors and validate steps:
// they drive the real cloche binary against the real gRPC server, sqlite store
// and a monorepo built in a temporary directory. The steps that look inside the
// container (L2) seed a real local workspace through the production filtered
// pack and read it back with git.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/prompt"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initMonorepoComponentsScenarios) }

// compDecl is one [[components]] entry of the scenario's project.
type compDecl struct {
	name, repo string
	paths      []string
	dependsOn  []string
}

type monorepoWorld struct {
	runBaseWorld

	repoName string
	comps    []*compDecl
	shared   []string
	missing  []string // paths the base commit lacks
	extra    string   // appended to config.toml
	built    bool

	runOut string // output of the last run command
	runErr error
	valOut string // output of the last `cloche validate`
	valErr error
}

func (w *monorepoWorld) component(name string) *compDecl {
	for _, c := range w.comps {
		if c.name == name {
			return c
		}
	}
	return nil
}

// configToml renders .cloche/config.toml for the declared monorepo.
func (w *monorepoWorld) configToml() string {
	var b strings.Builder
	b.WriteString("[intent]\nscan_after_tasks = false\n\n")
	fmt.Fprintf(&b, "[[repositories]]\nname = %q\npath = \"./repos/%s\"\nshared = %s\n\n", w.repoName, w.repoName, tomlList(w.shared))
	for _, c := range w.comps {
		fmt.Fprintf(&b, "[[components]]\nname = %q\nrepo = %q\npaths = %s\n", c.name, c.repo, tomlList(c.paths))
		if len(c.dependsOn) > 0 {
			fmt.Fprintf(&b, "depends_on = %s\n", tomlList(c.dependsOn))
		}
		b.WriteString("\n")
	}
	return b.String() + w.extra
}

func tomlList(items []string) string {
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = fmt.Sprintf("%q", it)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

const compGateWorkflow = `workflow gate {
  host {}
  step check {
    run     = "test -f ok.marker"
    results = [success, fail]
  }
  check:success -> done
  check:fail    -> abort
}
`

// commitMonorepoFiles writes a file under each given path of the monorepo and
// commits them.
func (w *monorepoWorld) commitMonorepoFiles(paths ...string) error {
	mono := filepath.Join(w.project, "repos", w.repoName)
	for _, p := range paths {
		file := filepath.Join(mono, p)
		if filepath.Ext(p) == "" {
			file = filepath.Join(file, "file.txt")
		}
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(p+"\n"), 0o644); err != nil {
			return err
		}
	}
	if err := baseBranchGit(mono, "add", "-A"); err != nil {
		return err
	}
	return baseBranchGit(mono, "commit", "-q", "-m", "add paths")
}

// build creates the project, the monorepo at its base commit and the daemon.
func (w *monorepoWorld) build() error {
	if w.built {
		return nil
	}
	w.built = true
	if err := w.tempDir(); err != nil {
		return err
	}
	if err := baseBranchRepo(w.project); err != nil {
		return err
	}
	cloche := filepath.Join(w.project, ".cloche")
	if err := os.MkdirAll(cloche, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.project, ".gitignore"), []byte("repos/\n.cloche/\n"), 0o644); err != nil {
		return err
	}
	if err := baseBranchGit(w.project, "add", ".gitignore"); err != nil {
		return err
	}
	if err := baseBranchGit(w.project, "commit", "-q", "-m", "ignore"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(cloche, "host.cloche"), []byte(baseBranchWorkflows), 0o644); err != nil {
		return err
	}
	if err := w.addWorkflow("build", runBaseBuildWorkflow); err != nil {
		return err
	}
	if err := w.addHostWorkflow(""); err != nil {
		return err
	}
	if err := w.addWorkflow("gate", compGateWorkflow); err != nil {
		return err
	}
	if err := baseBranchRepo(filepath.Join(w.project, "repos", w.repoName)); err != nil {
		return err
	}
	var paths []string
	for _, c := range w.comps {
		paths = append(paths, c.paths...)
	}
	paths = append(paths, w.shared...)
	paths = append(paths, "other/README.md")
	var present []string
	for _, p := range paths {
		if !slices.Contains(w.missing, p) {
			present = append(present, p)
		}
	}
	if err := w.commitMonorepoFiles(present...); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(cloche, "config.toml"), []byte(w.configToml()), 0o644); err != nil {
		return err
	}
	if err := w.start(); err != nil {
		return err
	}
	return w.fake.install(w.dir)
}

// runCloche starts `cloche run workflow --repos repos` and waits for the run to
// end when one started.
func (w *monorepoWorld) runWithRepos(workflow string, repos ...string) error {
	if err := w.build(); err != nil {
		return err
	}
	w.runOut, w.runErr = w.cloche("run", workflow, "--repos", strings.Join(repos, ","))
	if w.runErr != nil {
		return nil
	}
	_, rest, ok := strings.Cut(w.runOut, "Started run: ")
	if !ok {
		return fmt.Errorf("no run reported:\n%s", w.runOut)
	}
	w.runID, _, _ = strings.Cut(rest, "\n")
	return w.waitForRunEnd(w.runID)
}

func (w *monorepoWorld) startsContainer(repos ...string) error {
	if err := w.runWithRepos("build", repos...); err != nil {
		return err
	}
	if w.runErr != nil {
		return w.runErr
	}
	if len(w.fake.starts) == 0 {
		return fmt.Errorf("no container was started")
	}
	return nil
}

// attempts returns the attempts of the one task the scenario's runs created.
func (w *monorepoWorld) attempts() ([]*domain.Attempt, error) {
	tasks, err := w.store.ListTasks(context.Background(), "")
	if err != nil || len(tasks) != 1 {
		return nil, fmt.Errorf("want one task, got %d: %v", len(tasks), err)
	}
	w.taskID = tasks[0].ID
	list, err := w.store.ListAttempts(context.Background(), w.taskID)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Attempt, 0, len(list))
	for _, a := range list {
		full, err := w.store.GetAttempt(context.Background(), a.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, full)
	}
	return out, nil
}

func (w *monorepoWorld) recordedPathSet(a *domain.Attempt) []string { return a.PathSet[w.repoName] }

// defect edits the declared project so `cloche validate` has one thing to
// reject.
func (w *monorepoWorld) defect(desc string) error {
	switch {
	case desc == "a component naming an unknown repository":
		w.comps = append(w.comps, &compDecl{name: "stray", repo: "nowhere", paths: []string{"x"}})
	case desc == "a component named like a repository":
		w.comps = append(w.comps, &compDecl{name: w.repoName, repo: w.repoName, paths: []string{"services/billing"}})
	case strings.HasPrefix(desc, `a component path "`):
		p := strings.TrimSuffix(strings.TrimPrefix(desc, `a component path "`), `"`)
		w.comps = append(w.comps, &compDecl{name: "stray", repo: w.repoName, paths: []string{p}})
		w.missing = append(w.missing, p) // never committed
	case desc == "components that depend on each other in a cycle":
		w.component("billing").dependsOn = []string{"ledger"}
		w.component("ledger").dependsOn = []string{"billing"}
	case desc == "a component depending on an unknown component":
		w.component("billing").dependsOn = []string{"nothing-here"}
	case desc == "a component depending on a component of another repository":
		w.extra += "[[repositories]]\nname = \"other\"\npath = \"./repos/other\"\n\n" +
			"[[components]]\nname = \"foreign\"\nrepo = \"other\"\npaths = [\"x\"]\n\n"
		w.component("billing").dependsOn = []string{"foreign"}
	case desc == "a component of a repository outside the project root":
		w.extra += "[[repositories]]\nname = \"elsewhere\"\npath = \"../elsewhere\"\n\n" +
			"[[components]]\nname = \"away\"\nrepo = \"elsewhere\"\npaths = [\"x\"]\n\n"
	default:
		return fmt.Errorf("unknown defect %q", desc)
	}
	return nil
}

func (w *monorepoWorld) validate() error {
	if err := w.build(); err != nil {
		return err
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "validate")
	cmd.Dir = w.project
	cmd.Env = append(os.Environ(), "HOME="+w.dir, "CLOCHE_ADDR="+w.addr)
	out, err := cmd.CombinedOutput()
	w.valOut, w.valErr = string(out), err
	return nil
}

func (w *monorepoWorld) resume() error {
	attempts, err := w.attempts()
	if err != nil {
		return err
	}
	if len(attempts) != 1 {
		return fmt.Errorf("want one attempt before resume, got %d", len(attempts))
	}
	// A new path for billing, present at the base, so a re-resolved set would differ.
	w.component("billing").paths = append(w.component("billing").paths, "libs/extra")
	if err := w.commitMonorepoFiles("libs/extra"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.project, ".cloche", "config.toml"), []byte(w.configToml()), 0o644); err != nil {
		return err
	}
	// The gate step passes now.
	if err := os.WriteFile(filepath.Join(w.project, "ok.marker"), nil, 0o644); err != nil {
		return err
	}
	if out, err := w.cloche("resume", w.runID); err != nil {
		return fmt.Errorf("resume: %v\n%s", err, out)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		list, err := w.attempts()
		if err == nil && len(list) == 2 && list[1].Result != domain.AttemptResultRunning {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("resumed attempt did not finish: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// monoDir is the monorepo's host checkout.
func (w *monorepoWorld) monoDir() string { return filepath.Join(w.project, "repos", w.repoName) }

// containerMono is the monorepo's checkout in the last container.
func (w *monorepoWorld) containerMono() string {
	return filepath.Join(w.fake.ws, "repos", w.repoName)
}

func (w *monorepoWorld) containerGit(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", w.containerMono(), "-c", "safe.directory=*"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s in the container: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// treeHolds checks each path exists in the container's checkout of the monorepo.
func (w *monorepoWorld) treeHolds(paths ...string) error {
	for _, p := range paths {
		if _, err := os.Stat(filepath.Join(w.containerMono(), p)); err != nil {
			return fmt.Errorf("container working tree lacks %s: %v", p, err)
		}
	}
	return nil
}

func (w *monorepoWorld) treeAbsent(p string) error {
	if _, err := os.Stat(filepath.Join(w.containerMono(), p)); err == nil {
		return fmt.Errorf("container working tree holds %s", p)
	}
	return nil
}

// startEnv returns the value of an env var the daemon gave the last container.
func (w *monorepoWorld) startEnv(name string) (string, error) {
	if len(w.fake.starts) == 0 {
		return "", fmt.Errorf("no container was started")
	}
	for _, kv := range w.fake.starts[len(w.fake.starts)-1].Env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v, nil
		}
	}
	return "", fmt.Errorf("container was started without %s", name)
}

// assemblePrompt renders the agent prompt a step with template tmpl gets in a
// container whose CLOCHE_SUBSET_PATHS is subset (an empty one is unset).
func (w *monorepoWorld) assemblePrompt(tmpl, subset string) (string, error) {
	old, had := os.LookupEnv(domain.SubsetPathsEnvVar)
	os.Setenv(domain.SubsetPathsEnvVar, subset)
	defer func() {
		if had {
			os.Setenv(domain.SubsetPathsEnvVar, old)
		} else {
			os.Unsetenv(domain.SubsetPathsEnvVar)
		}
	}()
	step := &domain.Step{Name: "implement", Config: map[string]string{"prompt": "paths=" + tmpl + "\n"}}
	return (&prompt.Adapter{}).AssemblePrompt(context.Background(), step, w.dir, "nonce")
}

func (w *monorepoWorld) preambleContains(text string) error {
	subset, err := w.startEnv("CLOCHE_SUBSET_PATHS")
	if err != nil {
		return err
	}
	out, err := w.assemblePrompt("{{ $subset_paths }}", subset)
	if err != nil {
		return err
	}
	if !strings.Contains(out, "## Paths in this container") || !strings.Contains(out, text) {
		return fmt.Errorf("prompt preamble lacks %q:\n%s", text, out)
	}
	return nil
}

func initMonorepoComponentsScenarios(ctx *godog.ScenarioContext) {
	w := &monorepoWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = monorepoWorld{}
		w.fake = &runBaseRuntime{}
		w.runtime = w.fake
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.teardown()
		w.fake.restoreEnv()
		return c, nil
	})

	ctx.Step(`^a\ monorepo\ project\ "([^"]*)"\ with\ components\ "([^"]*)",\ "([^"]*)"\ and\ "([^"]*)"$`, func(repo, a, b, c string) error {
		w.repoName = repo
		for _, n := range []string{a, b, c} {
			w.comps = append(w.comps, &compDecl{name: n, repo: repo})
		}
		return nil
	})
	ctx.Step(`^"([^"]*)"\ owns\ "([^"]*)"\ and\ depends\ on\ "([^"]*)"$`, func(name, path, dep string) error {
		c := w.component(name)
		c.paths, c.dependsOn = []string{path}, []string{dep}
		return nil
	})
	ctx.Step(`^"([^"]*)"\ owns\ "([^"]*)"$`, func(name, path string) error {
		w.component(name).paths = []string{path}
		return nil
	})
	ctx.Step(`^the\ repository\ shares\ "([^"]*)"$`, func(path string) error {
		w.shared = append(w.shared, path)
		return nil
	})

	ctx.Step(`^a\ task\ with\ repos\ "([^"]*)"\ starts\ a\ container$`, func(r string) error { return w.startsContainer(r) })
	ctx.Step(`^a\ task\ with\ repos\ "([^"]*)"\ and\ "([^"]*)"\ starts\ a\ container$`, func(a, b string) error {
		return w.startsContainer(a, b)
	})
	ctx.Step(`^no\ path\ set\ is\ recorded\ on\ the\ attempt$`, func() error {
		attempts, err := w.attempts()
		if err != nil {
			return err
		}
		for _, a := range attempts {
			if len(a.PathSet) != 0 {
				return fmt.Errorf("attempt %s records the path set %v, want none", a.ID, a.PathSet)
			}
		}
		return nil
	})

	ctx.Step(`^a\ task\ with\ repos\ "([^"]*)"\ has\ an\ attempt$`, func(r string) error {
		if err := w.runWithRepos("gate", r); err != nil {
			return err
		}
		if w.runErr != nil {
			return w.runErr
		}
		return nil
	})
	ctx.Step(`^the\ attempt\ records\ the\ path\ set\ "([^"]*)",\ "([^"]*)"\ and\ "([^"]*)"$`, func(a, b, c string) error {
		attempts, err := w.attempts()
		if err != nil {
			return err
		}
		if got, want := w.recordedPathSet(attempts[0]), []string{a, b, c}; !slices.Equal(got, want) {
			return fmt.Errorf("attempt path set = %v, want %v", got, want)
		}
		return nil
	})
	ctx.Step(`^the\ attempt\ is\ resumed\ after\ the\ config\ adds\ "([^"]*)"\ to\ "([^"]*)"$`, func(path, comp string) error {
		if path != "libs/extra" || comp != "billing" {
			return fmt.Errorf("step is written for adding libs/extra to billing")
		}
		return w.resume()
	})
	ctx.Step(`^the\ resumed\ attempt\ still\ has\ the\ original\ path\ set$`, func() error {
		attempts, err := w.attempts()
		if err != nil {
			return err
		}
		first, second := w.recordedPathSet(attempts[0]), w.recordedPathSet(attempts[1])
		if len(first) == 0 || !slices.Equal(first, second) {
			return fmt.Errorf("resumed attempt path set = %v, want the original %v", second, first)
		}
		if slices.Contains(second, "libs/extra") {
			return fmt.Errorf("resumed attempt picked up the config edit: %v", second)
		}
		return nil
	})

	ctx.Step(`^a\ task\ with\ repos\ "([^"]*)"\ is\ dispatched$`, func(r string) error {
		// The orchestrate host workflow dispatches the container workflow.
		return w.runWithRepos("orchestrate", r)
	})
	ctx.Step(`^the\ run\ fails\ naming\ "([^"]*)"\ as\ unknown$`, func(name string) error {
		if w.runErr == nil {
			return fmt.Errorf("cloche run succeeded:\n%s", w.runOut)
		}
		msg := w.runErr.Error()
		if !strings.Contains(msg, fmt.Sprintf("unknown repo %q", name)) {
			return fmt.Errorf("error does not name %q as unknown: %v", name, msg)
		}
		return nil
	})
	ctx.Step(`^no\ container\ was\ started$`, func() error {
		if n := len(w.fake.starts); n != 0 {
			return fmt.Errorf("%d containers started, want none", n)
		}
		return nil
	})
	ctx.Step(`^the\ base\ commit\ has\ no\ "([^"]*)"$`, func(path string) error {
		w.missing = append(w.missing, path)
		return nil
	})
	ctx.Step(`^the\ dispatching\ step\ fails\ naming\ "([^"]*)"$`, func(path string) error {
		if w.runErr != nil {
			return w.runErr
		}
		run, err := w.store.GetRun(context.Background(), w.runID)
		if err != nil {
			return err
		}
		if run.State != domain.RunStateFailed {
			return fmt.Errorf("run %s is %s, want failed", w.runID, run.State)
		}
		if !strings.Contains(run.ErrorMessage, path) {
			return fmt.Errorf("run error %q does not name %q", run.ErrorMessage, path)
		}
		return nil
	})

	ctx.Step(`^a\ config\ with\ (.*)$`, func(defect string) error { return w.defect(defect) })
	ctx.Step(`^the\ user\ runs\ "([^"]*)"\ on\ the\ monorepo\ project$`, func(cmd string) error {
		if cmd != "cloche validate" {
			return fmt.Errorf("unsupported command %q", cmd)
		}
		return w.validate()
	})
	ctx.Step(`^validation\ fails\ with\ an\ error\ mentioning\ "([^"]*)"$`, func(text string) error {
		if w.valErr == nil {
			return fmt.Errorf("cloche validate succeeded:\n%s", w.valOut)
		}
		if !strings.Contains(w.valOut, text) {
			return fmt.Errorf("validate output does not mention %q:\n%s", text, w.valOut)
		}
		return nil
	})
	ctx.Step(`^a\ \[\[repositories\]\]\ entry\ whose\ path\ is\ a\ plain\ subdirectory\ of\ another\ git\ repository$`, func() error {
		// services/billing is a plain directory of the monorepo, not a checkout.
		w.extra += "[[repositories]]\nname = \"billing-dir\"\npath = \"./repos/mono/services/billing\"\n\n"
		return nil
	})
	ctx.Step(`^validation\ fails\ with\ an\ error\ that\ points\ at\ "([^"]*)"$`, func(text string) error {
		if w.valErr == nil {
			return fmt.Errorf("cloche validate succeeded:\n%s", w.valOut)
		}
		if !strings.Contains(w.valOut, text) {
			return fmt.Errorf("validate output does not point at %q:\n%s", text, w.valOut)
		}
		return nil
	})
	ctx.Step(`^it\ does\ not\ mention\ "([^"]*)"$`, func(text string) error {
		if strings.Contains(w.valOut, text) {
			return fmt.Errorf("validate output mentions %q:\n%s", text, w.valOut)
		}
		return nil
	})

	// L2: what the container holds and is told.
	ctx.Step(`^the\ container\ working\ tree\ holds\ "([^"]*)",\ "([^"]*)"\ and\ "([^"]*)"$`, func(a, b, c string) error {
		return w.treeHolds(a, b, c)
	})
	ctx.Step(`^the\ container\ working\ tree\ holds\ "([^"]*)"$`, func(a string) error { return w.treeHolds(a) })
	ctx.Step(`^the\ container\ working\ tree\ does\ not\ hold\ "([^"]*)"$`, func(p string) error { return w.treeAbsent(p) })
	ctx.Step(`^"([^"]*)"\ is\ absent\ from\ the\ container\ working\ tree$`, func(p string) error { return w.treeAbsent(p) })
	ctx.Step(`^"git\ status"\ in\ the\ container\ is\ clean$`, func() error {
		out, err := w.containerGit("status", "--porcelain")
		if err != nil {
			return err
		}
		if out != "" {
			return fmt.Errorf("git status is not clean:\n%s", out)
		}
		return nil
	})
	ctx.Step(`^the\ container\ HEAD\ is\ the\ host's\ base\ commit$`, func() error {
		got, err := w.containerGit("rev-parse", "HEAD")
		if err != nil {
			return err
		}
		want, err := simgGit(w.monoDir(), "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		if strings.TrimSpace(want) != got {
			return fmt.Errorf("container HEAD = %s, host base = %s", got, want)
		}
		return nil
	})
	ctx.Step(`^"git\ ls-files"\ in\ the\ container\ lists\ "([^"]*)"$`, func(p string) error {
		out, err := w.containerGit("ls-files")
		if err != nil {
			return err
		}
		if !strings.Contains("\n"+out+"\n", "\n"+p+"/") {
			return fmt.Errorf("git ls-files does not list %s:\n%s", p, out)
		}
		return nil
	})
	ctx.Step(`^the\ blobs\ under\ "([^"]*)"\ are\ absent\ from\ the\ container\ object\ store$`, func(p string) error {
		out, err := simgGit(w.monoDir(), "rev-parse", "HEAD:"+p+"/file.txt")
		if err != nil {
			return err
		}
		oid := strings.TrimSpace(out)
		if _, err := w.containerGit("cat-file", "-e", oid); err == nil {
			return fmt.Errorf("blob %s of %s is in the container object store", oid, p)
		}
		return nil
	})
	ctx.Step(`^CLOCHE_REPOS\ lists\ "([^"]*)"$`, func(want string) error {
		got, err := w.startEnv("CLOCHE_REPOS")
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("CLOCHE_REPOS = %q, want %q", got, want)
		}
		return nil
	})
	ctx.Step(`^CLOCHE_SUBSET_PATHS\ lists\ "([^"]*)",\ "([^"]*)"\ and\ "([^"]*)"$`, func(a, b, c string) error {
		got, err := w.startEnv("CLOCHE_SUBSET_PATHS")
		if err != nil {
			return err
		}
		if want := strings.Join([]string{a, b, c}, ","); got != want {
			return fmt.Errorf("CLOCHE_SUBSET_PATHS = %q, want %q", got, want)
		}
		return nil
	})
	ctx.Step(`^a\ prompt\ using\ "([^"]*)"\ renders\ those\ same\ paths$`, func(tmpl string) error {
		got, err := w.startEnv("CLOCHE_SUBSET_PATHS")
		if err != nil {
			return err
		}
		out, err := w.assemblePrompt(tmpl, got)
		if err != nil {
			return err
		}
		if !strings.Contains(out, "paths="+got+"\n") {
			return fmt.Errorf("prompt does not render %q:\n%s", got, out)
		}
		return nil
	})
	ctx.Step(`^the\ prompt\ preamble\ tells\ the\ agent\ to\ end\ the\ step\ in\ fail\ naming\ the\ path\ or\ component\ it\ needs$`, func() error {
		return w.preambleContains("end the step with the fail result and name the path or component you need")
	})
	ctx.Step(`^the\ prompt\ preamble\ forbids\ "([^"]*)"$`, func(what string) error {
		return w.preambleContains(what)
	})
}
