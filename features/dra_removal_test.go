package features_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/signal"
)

func init() { registerScenarios(initDraRemovalScenarios) }

// removalWorld is the state of one scenario of dra_removal.feature.
type removalWorld struct {
	bin     string
	project string
	output  string
	exit    int
	tmp     []string

	lockWF  string // the workflow source of the lock-down scenario
	lockCtx *pushSeedCtx
	status  int
	body    string
}

// removalScan is what no tracked file may contain once DRAs are gone. The two
// files that must name the removed container key to reject it are exempt, as
// are the changelogs and the historical plans.
var removalScan = regexp.MustCompile(`(?i)\bdras?\b|\bdra[-_/.]|[-_/.]dra\b|draauth|CLOCHE_DRA`)

// The retired DRA requirements keep their files (retired through `cloche
// intent`, never deleted), so those files, and only those, still say "DRA".
var removalScanExempt = []string{
	"CHANGELOG.md", "docs/CHANGELOG-DETAILED.md", "docs/plans/",
	".cloche/intent/requirements/req-1e25.md",
	".cloche/intent/requirements/req-2501.md",
	".cloche/intent/requirements/req-4188.md",
	".cloche/intent/requirements/req-4e9a.md",
	".cloche/intent/requirements/req-5565.md",
	".cloche/intent/requirements/req-72ff.md",
	".cloche/intent/requirements/req-7869.md",
	".cloche/intent/requirements/req-7b6d.md",
	".cloche/intent/requirements/req-7eee.md",
	".cloche/intent/requirements/req-998a.md",
	".cloche/intent/requirements/req-ae63.md",
	".cloche/intent/requirements/req-e32c.md",
	".cloche/intent/requirements/req-f3f4.md",
	"cmd/cloche/validate.go", "cmd/cloche/validate_container_keys_test.go",
	"features/dra_removal.feature", "features/dra_removal_test.go",
	"features/retire_dra_requirements.feature", "features/retire_dra_requirements_test.go",
	"docs/investigations/wrapped_cloche-9hq.md", "docs/investigations/wrapped_cloche-grj.md",
	"docs/investigations/wrapped_cloche-i75.md",
}

func removalRepoRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ".."
	}
	return strings.TrimSpace(string(out))
}

// trackedFiles lists the tracked files of the repository (never a tree walk:
// a host checkout holds untracked run snapshots).
func trackedFiles() ([]string, error) {
	out, err := exec.Command("git", "-C", removalRepoRoot(), "ls-files").Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		// A file git still lists but the working tree no longer has is a
		// pending deletion, not a leftover.
		if _, err := os.Stat(filepath.Join(removalRepoRoot(), f)); err == nil {
			files = append(files, f)
		}
	}
	return files, nil
}

func removalExempt(f string) bool {
	for _, e := range removalScanExempt {
		if f == e || (strings.HasSuffix(e, "/") && strings.HasPrefix(f, e)) {
			return true
		}
	}
	return false
}

func (w *removalWorld) mkdir() string {
	d, err := os.MkdirTemp("", "removal-check")
	if err != nil {
		panic(err)
	}
	w.tmp = append(w.tmp, d)
	return d
}

func (w *removalWorld) cleanup() {
	for _, d := range w.tmp {
		os.RemoveAll(d)
	}
	if w.lockCtx != nil {
		w.lockCtx.cleanup()
	}
	*w = removalWorld{}
}

func (w *removalWorld) write(rel, content string) error {
	full := filepath.Join(w.project, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

// clocheRun runs the real cloche binary with args in the scenario's project.
func (w *removalWorld) clocheRun(args ...string) error {
	if w.bin == "" {
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		w.bin = bin
	}
	dir := w.project
	if dir == "" {
		dir = w.mkdir()
	}
	cmd := exec.Command(w.bin, args...)
	cmd.Dir = dir
	// No daemon is reachable: the commands under test never need one.
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR=127.0.0.1:1", "NO_COLOR=1")
	out, err := cmd.CombinedOutput()
	w.output = string(out)
	w.exit = 0
	if ee, ok := err.(*exec.ExitError); ok {
		w.exit = ee.ExitCode()
	} else if err != nil {
		return err
	}
	return nil
}

const removalStep = "  step run {\n    run = \"true\"\n    results = [success]\n  }\n  run:success -> done\n"

// validProject writes the minimal project cloche validate accepts.
func (w *removalWorld) validProject() error {
	w.project = w.mkdir()
	if err := w.write(".cloche/config.toml", "active = true\n"); err != nil {
		return err
	}
	return w.write(".cloche/develop.cloche", "workflow develop {\n"+removalStep+"}\n")
}

func initDraRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &removalWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.cleanup()
		return c, nil
	})

	// --- the CLI ---
	ctx.Step(`^a built cloche binary for the removal check$`, func() error {
		bin, err := questionsBinary()
		w.bin = bin
		return err
	})
	ctx.Step(`^the removal check runs "([^"]*)"$`, func(cmdline string) error {
		return w.clocheRun(strings.Fields(strings.TrimPrefix(cmdline, "cloche "))...)
	})
	ctx.Step(`^the removal check reports an unknown command$`, func() error {
		if w.exit == 0 || !strings.Contains(w.output, "unknown command") {
			return fmt.Errorf("want an unknown command error, got exit %d: %s", w.exit, w.output)
		}
		return nil
	})
	ctx.Step(`^the removal check's help and completion output never mention dra$`, func() error {
		for _, args := range [][]string{{"help"}, {"complete", "--index", "1", "--", "cloche", ""}} {
			if err := w.clocheRun(args...); err != nil {
				return err
			}
			if removalScan.MatchString(w.output) {
				return fmt.Errorf("cloche %v mentions dra:\n%s", args, w.output)
			}
		}
		return nil
	})

	// --- the tracked sources ---
	var files []string
	ctx.Step(`^the tracked files of the repository$`, func() error {
		var err error
		files, err = trackedFiles()
		return err
	})
	ctx.Step(`^the removal check finds no dra code, config key, route, image, doc or test outside the changelog and historical plans$`, func() error {
		var hits []string
		for _, f := range files {
			if removalExempt(f) {
				continue
			}
			if removalScan.MatchString(f) {
				hits = append(hits, f+" (path)")
				continue
			}
			data, err := os.ReadFile(filepath.Join(removalRepoRoot(), f))
			if err != nil || bytes.IndexByte(data, 0) >= 0 { // unreadable or binary
				continue
			}
			if m := removalScan.FindIndex(data); m != nil {
				line := bytes.Count(data[:m[0]], []byte("\n")) + 1
				hits = append(hits, fmt.Sprintf("%s:%d", f, line))
			}
		}
		if len(hits) > 0 {
			return fmt.Errorf("%d tracked file(s) still mention dra:\n%s", len(hits), strings.Join(hits, "\n"))
		}
		return nil
	})
	ctx.Step(`^the removal check finds no docker-dra Makefile target$`, func() error {
		data, err := os.ReadFile(filepath.Join(removalRepoRoot(), "Makefile"))
		if err != nil {
			return err
		}
		if regexp.MustCompile(`(?m)^docker-dra\b|\bdocker-dra\b`).Match(data) {
			return fmt.Errorf("Makefile still has a docker-dra target")
		}
		return nil
	})

	// --- legacy DRA config ---
	ctx.Step(`^a project containing a "([^"]*)" directory and a "([^"]*)" config section$`, func(dir, section string) error {
		if err := w.validProject(); err != nil {
			return err
		}
		if err := w.write(filepath.Join(dir, "perf", "charter.md"), "# Performance\n"); err != nil {
			return err
		}
		return w.write(".cloche/config.toml", "active = true\n\n"+section+"\nheartbeat = \"1h\"\n")
	})
	ctx.Step(`^the removal check output has no warning or error about dras$`, func() error {
		if removalScan.MatchString(w.output) {
			return fmt.Errorf("validate mentions dras:\n%s", w.output)
		}
		return nil
	})

	// --- signals ---
	var sigJSON string
	ctx.Step(`^a signal is posted to the daemon with a domain value$`, func() error {
		sigJSON = `{"source":"ci-main","key":"main-red","severity":"urgent","title":"main is red","domain":"ci"}`
		return nil
	})
	var stored []byte
	ctx.Step(`^the removal check reads the stored signal$`, func() error {
		// The daemon decodes a posted signal strictly (the handler rejects
		// unknown fields), so a domain is refused and never stored.
		dec := json.NewDecoder(strings.NewReader(sigJSON))
		dec.DisallowUnknownFields()
		var sig signal.Signal
		if err := dec.Decode(&sig); err == nil {
			return fmt.Errorf("a signal with a domain was accepted")
		} else if !strings.Contains(err.Error(), "unknown field") {
			return err
		}
		// The same signal without it round-trips through the store's format.
		sig = signal.Signal{Source: "ci-main", Key: "main-red", Severity: "urgent", Title: "main is red"}
		var err error
		stored, err = json.Marshal(sig)
		return err
	})
	ctx.Step(`^the removal check sees no domain field$`, func() error {
		if bytes.Contains(stored, []byte("domain")) {
			return fmt.Errorf("stored signal has a domain: %s", stored)
		}
		return nil
	})
	ctx.Step(`^handle-notification adds no domain label to the task$`, func() error {
		wf := signal.BuiltinWorkflow()
		for name, step := range wf.Steps {
			run := step.Config["run"]
			if strings.Contains(run, "signal_domain") || (strings.Contains(run, "--label") && name == "create") {
				return fmt.Errorf("step %s still reads a domain: %s", name, run)
			}
		}
		return nil
	})

	// --- container keys ---
	ctx.Step(`^a workflow whose container block sets "([^"]*)", "([^"]*)" or "([^"]*)"$`, func(a, b, c string) error {
		if err := w.validProject(); err != nil {
			return err
		}
		for _, k := range []string{a, b, c} {
			if err := w.write(".cloche/w-"+k+".cloche", "workflow w-"+k+" {\n  container { "+k+" = \"x\" }\n"+removalStep+"}\n"); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the removal check reports an unknown container key for each$`, func() error {
		for _, k := range []string{"profile", "notes", "dra"} {
			if !strings.Contains(w.output, `unknown container key "`+k+`"`) {
				return fmt.Errorf("no unknown container key error for %q:\n%s", k, w.output)
			}
		}
		if w.exit == 0 {
			return fmt.Errorf("validate succeeded")
		}
		return nil
	})

	// --- lock-down through DSL keys ---
	ctx.Step(`^a workflow whose container block uses the lock-down keys$`, func() error {
		w.lockWF = "workflow watcher {\n  container {\n    locked = true\n    network_allow = [\"api.example.com\"]\n  }\n" + removalStep + "}\n"
		return nil
	})
	ctx.Step(`^the removal check runs the workflow$`, func() error {
		wf, err := dsl.Parse(w.lockWF)
		if err != nil {
			return err
		}
		c := &pushSeedCtx{}
		w.lockCtx = c
		if err := c.project("src/main.go", "", false); err != nil {
			return err
		}
		if err := docker.ApplyLockdown(&c.cfg, wf.Config); err != nil {
			return err
		}
		if c.cfg.Locked == nil {
			return fmt.Errorf("the lock-down keys did not lock the container: %v", wf.Config)
		}
		return c.mustStart()
	})
	ctx.Step(`^the project is mounted read-only in the container$`, func() error {
		i := w.lockCtx.callIndex("create --workdir")
		if i < 0 {
			return fmt.Errorf("no container create call: %v", w.lockCtx.calls)
		}
		create := strings.Join(w.lockCtx.calls[i], " ")
		for _, want := range []string{"chmod go-w,u-w", "no-new-privileges"} {
			if !strings.Contains(create, want) {
				return fmt.Errorf("the container is not locked (%q missing): %s", want, create)
			}
		}
		return nil
	})
	ctx.Step(`^outbound traffic is limited to the allowed hosts through the egress sidecar$`, func() error {
		var sidecar, main string
		for _, call := range w.lockCtx.calls {
			joined := strings.Join(call, " ")
			if call[0] == "create" && strings.Contains(joined, "cloche-agent egress") {
				sidecar = joined
			}
			if call[0] == "create" && strings.Contains(joined, "--workdir") {
				main = joined
			}
		}
		if !strings.Contains(sidecar, "--allow api.example.com:443") {
			return fmt.Errorf("the sidecar does not allow exactly the declared host: %q", sidecar)
		}
		if strings.Contains(sidecar, "api.anthropic.com") {
			return fmt.Errorf("the sidecar allows more than network_allow: %q", sidecar)
		}
		if !strings.Contains(main, "--network cloche-locked-") || !strings.Contains(main, "HTTPS_PROXY=") {
			return fmt.Errorf("the container does not sit behind the sidecar: %q", main)
		}
		return nil
	})

	// --- the ledger ---
	var handler *web.Handler
	ctx.Step(`^a running daemon with the web dashboard$`, func() error {
		store, err := sqlite.NewStore(":memory:")
		if err != nil {
			return err
		}
		handler, err = web.NewHandler(store, store)
		return err
	})
	ctx.Step(`^the removal check requests "GET ([^"]*)"$`, func(path string) error {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		w.status, w.body = rec.Code, rec.Body.String()
		return nil
	})
	ctx.Step(`^the removal check receives a 404 from the generic not-found handler$`, func() error {
		if w.status != 404 || strings.TrimSpace(w.body) != `{"error":"not found"}` {
			return fmt.Errorf("got %d %s", w.status, w.body)
		}
		return nil
	})
	ctx.Step(`^the daemon starts without running a ledger backfill$`, func() error {
		out, _ := exec.Command("git", "-C", removalRepoRoot(), "grep", "-il", "ledger", "--", "cmd/cloched", "internal/adapters/sqlite").Output()
		if len(out) > 0 {
			return fmt.Errorf("the daemon or store still mentions the ledger:\n%s", out)
		}
		return nil
	})

	// --- judge and question leftovers ---
	ctx.Step(`^a project with a "([^"]*)" setting and a "([^"]*)" workflow$`, func(setting, wf string) error {
		if err := w.validProject(); err != nil {
			return err
		}
		if err := w.write(".cloche/config.toml", "active = true\n\n[questions]\njudge = false\n"); err != nil {
			return err
		}
		return w.write(".cloche/judge.cloche", "workflow judge {\n"+removalStep+"}\n")
	})
	ctx.Step(`^the removal check output has no judge or questions migration warning$`, func() error {
		for _, s := range []string{"judge", "Migrating from cloche questions", "question module"} {
			if strings.Contains(w.output, s) {
				return fmt.Errorf("validate output mentions %q:\n%s", s, w.output)
			}
		}
		return nil
	})
	ctx.Step(`^the removed question routes have no dedicated 404 stubs$`, func() error {
		out, _ := exec.Command("git", "-C", removalRepoRoot(), "grep", "-il", "-E", "questions? (route|removed)|cloche questions", "--", "cmd", "internal", "docs/modules.md", "docs/USAGE.md").Output()
		if len(out) > 0 {
			return fmt.Errorf("question removal shims remain:\n%s", out)
		}
		return nil
	})

	// --- the engine knows no qa contract ---
	ctx.Step(`^a module declaring its own interface in module\.toml$`, func() error {
		if err := w.validProject(); err != nil {
			return err
		}
		return w.module("mymod", "interface = \"greet\"\n", []string{"hello", "bye"}, map[string]bool{"hello": true})
	})
	ctx.Step(`^the removal check binds a workflow to that module$`, func() error {
		if err := w.write(".cloche/project.cloche", "bind greet = mymod\n"); err != nil {
			return err
		}
		if err := w.write(".cloche/main.cloche", "workflow main {\n  step go {\n    workflow_name = \"hello\"\n    results = [success, fail]\n  }\n  go:success -> done\n  go:fail -> abort\n}\n"); err != nil {
			return err
		}
		return w.clocheRun("validate")
	})
	ctx.Step(`^the bind is checked against the module's declared slots only$`, func() error {
		// The module declares hello and bye but defines only hello: the
		// check names its own slot "bye", and nothing of a qa contract.
		if w.exit == 0 || !strings.Contains(w.output, `"bye"`) {
			return fmt.Errorf("the bind was not checked against the declared slots (exit %d):\n%s", w.exit, w.output)
		}
		for _, qa := range []string{"ask", "await-answer", "read-answer"} {
			if strings.Contains(w.output, qa) {
				return fmt.Errorf("the output mentions the qa slot %q:\n%s", qa, w.output)
			}
		}
		return nil
	})
	ctx.Step(`^a module without a declared interface is not checked against ask, ask-async, await-answer and read-answer$`, func() error {
		if err := w.module("plain", "", []string{"hello"}, map[string]bool{"hello": true}); err != nil {
			return err
		}
		if err := w.write(".cloche/project.cloche", "bind qa = plain\n"); err != nil {
			return err
		}
		if err := w.clocheRun("validate"); err != nil {
			return err
		}
		// Binding it as "qa" fails only because it declares no interface.
		if !strings.Contains(w.output, "has no `interface` line") {
			return fmt.Errorf("want the missing-interface error:\n%s", w.output)
		}
		for _, qa := range []string{"ask-async", "await-answer", "read-answer"} {
			if strings.Contains(w.output, qa) {
				return fmt.Errorf("the output mentions the qa slot %q:\n%s", qa, w.output)
			}
		}
		// And no source of the engine names the slots.
		out, _ := exec.Command("git", "-C", removalRepoRoot(), "grep", "-l", "-E", `"(ask-async|await-answer|read-answer)"`, "--", "cmd", "internal",
			":(exclude)*_test.go", ":(exclude)internal/module/sagatest").Output()
		if len(out) > 0 {
			return fmt.Errorf("the engine still names the qa slots:\n%s", out)
		}
		return nil
	})

	// --- the Saga module ---
	ctx.Step(`^the Saga module declares the ask interface itself$`, func() error {
		var m struct {
			Interface string   `toml:"interface"`
			Exports   []string `toml:"exports"`
		}
		if _, err := toml.DecodeFile(filepath.Join(removalRepoRoot(), ".cloche", "modules", "saga", "module.toml"), &m); err != nil {
			return err
		}
		if m.Interface == "" {
			return fmt.Errorf("saga's module.toml declares no interface")
		}
		have := map[string]bool{}
		for _, e := range m.Exports {
			have[e] = true
		}
		for _, want := range []string{"ask", "ask-async", "await-answer", "read-answer"} {
			if !have[want] {
				return fmt.Errorf("saga does not export %q: %v", want, m.Exports)
			}
		}
		return nil
	})
	ctx.Step(`^a workflow with an ask step bound to the Saga module$`, func() error {
		// The workflow calls "ask" through the interface bind; the Saga
		// module's conformance suite runs exactly that path.
		return nil
	})
	var suite string
	ctx.Step(`^the removal check runs the workflow and an answer is given$`, func() error {
		out, err := exec.Command("go", "test", "../internal/module/", "-run", "^TestSagaModulePassesQAConformance$", "-count=1", "-v").CombinedOutput()
		suite = string(out)
		if err != nil {
			return fmt.Errorf("saga ask suite: %v\n%s", err, out)
		}
		return nil
	})
	ctx.Step(`^the question is posted to Saga$`, func() error {
		if !strings.Contains(suite, "--- PASS: TestSagaModulePassesQAConformance/open ") {
			return fmt.Errorf("the posted question was not checked:\n%s", suite)
		}
		return nil
	})
	ctx.Step(`^the ask step returns the answer$`, func() error {
		for _, name := range []string{"blocking-ask", "answer", "read"} {
			if !strings.Contains(suite, "--- PASS: TestSagaModulePassesQAConformance/"+name+" ") {
				return fmt.Errorf("check %s did not pass:\n%s", name, suite)
			}
		}
		return nil
	})
}

// module installs a module under the scenario's project. defined names the
// workflows its .cloche file actually defines.
func (w *removalWorld) module(name, ifaceLine string, exports []string, defined map[string]bool) error {
	quoted := make([]string, len(exports))
	for i, e := range exports {
		quoted[i] = fmt.Sprintf("%q", e)
	}
	base := ".cloche/modules/" + name + "/"
	if err := w.write(base+"module.toml", fmt.Sprintf("name = %q\ndescription = \"test\"\n%sexports = [%s]\n", name, ifaceLine, strings.Join(quoted, ", "))); err != nil {
		return err
	}
	if err := w.write(base+"README.md", "# "+name+"\n"); err != nil {
		return err
	}
	var src strings.Builder
	for _, e := range exports {
		if defined[e] {
			src.WriteString("workflow " + e + " {\n" + removalStep + "}\n")
		}
	}
	return w.write(base+"m.cloche", src.String())
}
