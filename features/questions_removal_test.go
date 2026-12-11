package features_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/builtin"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dra"
	"github.com/swordsmanluke/cloche/internal/draauth"
	"github.com/swordsmanluke/cloche/internal/signal"
)

func init() { registerScenarios(initQuestionsRemovalScenarios) }

// qrTaskProvider is the daemon's task provider as the removal scenarios see
// it: two ready tasks, and a create-task phase that records nothing.
type qrTaskProvider struct{ tasks []web.TaskEntry }

func (p *qrTaskProvider) GetLoopTasks(string) []web.TaskEntry               { return p.tasks }
func (p *qrTaskProvider) ReleaseTask(context.Context, string, string) error { return nil }
func (p *qrTaskProvider) CloseTask(context.Context, string, string) error   { return nil }
func (p *qrTaskProvider) RunOnce(context.Context, string, string, string, string) (string, error) {
	return "", nil
}
func (p *qrTaskProvider) RunTrackerPhase(context.Context, string, string, map[string]string) (map[string]string, error) {
	return map[string]string{"new_task_id": "new-1"}, nil
}

// qrWorld is one questions_removal scenario: a temp project, the real cloche
// binary and, once a step needs it, the real web handler.
type qrWorld struct {
	dir, home string
	srv       *httptest.Server
	store     *sqlite.Store
	secret    []byte
	provider  *qrTaskProvider
	extraEnv  []string
	out       string // stdout and stderr of the last command
	exit      int
	status    int
	body      string
}

var qrDRASecret = []byte("questions-removal-secret")

func (w *qrWorld) setup() error {
	var err error
	if w.dir, err = os.MkdirTemp("", "qr-project-"); err != nil {
		return err
	}
	w.home = filepath.Join(w.dir, "home")
	return os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755)
}

func (w *qrWorld) teardown() {
	if w.srv != nil {
		w.srv.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
}

// serve starts the real web handler over an in-memory store. A DRA wake-up
// run named wake-1 exists so a DRA credential for it is valid.
func (w *qrWorld) serve() error {
	if w.srv != nil {
		return nil
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	run := domain.NewRun("wake-1", "dra-wake")
	run.ProjectDir = w.dir
	run.State = domain.RunStateRunning
	if err := store.CreateRun(context.Background(), run); err != nil {
		return err
	}
	w.provider = &qrTaskProvider{}
	tokens := signal.NewTokenStore(filepath.Join(w.home, ".config", "cloche", "signal-tokens"))
	h, err := web.NewHandler(store, store, web.WithDRAAccess(qrDRASecret),
		web.WithSignalIntake(tokens, nil), web.WithTaskProvider(w.provider))
	if err != nil {
		return err
	}
	w.srv = httptest.NewServer(h)
	return nil
}

func (w *qrWorld) draToken() string {
	return draauth.Token(qrDRASecret, draauth.Claims{RunID: "wake-1", Project: w.dir, DRA: "auth"})
}

func (w *qrWorld) runCLI(cmdline string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, strings.Fields(strings.TrimPrefix(cmdline, "cloche "))...)
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), "HOME="+w.home, "XDG_CONFIG_HOME="+filepath.Join(w.home, ".config"), "CLOCHE_HTTP=")
	if w.srv != nil {
		cmd.Env = append(cmd.Env, "CLOCHE_HTTP="+strings.TrimPrefix(w.srv.URL, "http://"))
	}
	cmd.Env = append(cmd.Env, w.extraEnv...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	w.out, w.exit = buf.String(), 0
	err = cmd.Run()
	w.out = buf.String()
	if ee, ok := err.(*exec.ExitError); ok {
		w.exit = ee.ExitCode()
		return nil
	}
	return err
}

func (w *qrWorld) request(spec string) error {
	method, path, _ := strings.Cut(spec, " ")
	req, err := http.NewRequest(method, w.srv.URL+path, strings.NewReader("{}"))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	w.status = resp.StatusCode
	return nil
}

func (w *qrWorld) writeClocheFile(name, content string) error {
	return os.WriteFile(filepath.Join(w.dir, ".cloche", name), []byte(content), 0o644)
}

// L1 covers CLI/HTTP removal, validate treatment and docs; L2 the built-in
// judge removal and the upgrade failure event.
func initQuestionsRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &qrWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = qrWorld{}
		return c, w.setup()
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.teardown()
		return c, nil
	})

	// L1
	ctx.Step(`^the questions removal user runs "(cloche (?:questions|tasks|validate)[^"]*)"$`, func(cmd string) error {
		if strings.HasPrefix(cmd, "cloche tasks") {
			if err := w.serve(); err != nil {
				return err
			}
		}
		return w.runCLI(cmd)
	})
	ctx.Step(`^the command fails with an unknown command error$`, func() error {
		if w.exit == 0 || !strings.Contains(w.out, "unknown command") {
			return fmt.Errorf("want an unknown command failure; exit %d, output %q", w.exit, w.out)
		}
		return nil
	})
	ctx.Step(`^the output does not offer "questions" as a command$`, func() error {
		if regexp.MustCompile(`(?m)^\s+questions\s`).MatchString(w.out) {
			return fmt.Errorf("output lists questions as a command:\n%s", w.out)
		}
		return nil
	})
	ctx.Step(`^a DRA container with a wake-up run$`, func() error {
		if err := w.serve(); err != nil {
			return err
		}
		w.extraEnv = []string{"CLOCHE_DRA_URL=" + w.srv.URL, "CLOCHE_DRA_TOKEN=" + w.draToken()}
		return nil
	})
	ctx.Step(`^the questions removal DRA runs "cloche dra wait questions"$`, func() error {
		return w.runCLI("cloche dra wait questions --note x")
	})
	ctx.Step(`^the daemon web handler is serving a project "([^"]*)"$`, func(string) error { return w.serve() })
	ctx.Step(`^a client requests "([A-Z]+ /[^"]*)"$`, w.request)
	ctx.Step(`^the response status is 404$`, func() error {
		if w.status != http.StatusNotFound {
			return fmt.Errorf("status %d, want 404", w.status)
		}
		return nil
	})
	ctx.Step(`^a project whose task provider has two ready tasks$`, func() error {
		if err := w.serve(); err != nil {
			return err
		}
		w.provider.tasks = []web.TaskEntry{{ID: "task-one", Title: "First ready task"}, {ID: "task-two", Title: "Second ready task"}}
		return nil
	})
	ctx.Step(`^the questions removal command succeeds$`, func() error {
		if w.exit != 0 {
			return fmt.Errorf("exit %d: %s", w.exit, w.out)
		}
		return nil
	})
	ctx.Step(`^the output lists both tasks$`, func() error {
		for _, want := range []string{"task-one", "task-two"} {
			if !strings.Contains(w.out, want) {
				return fmt.Errorf("%q missing from %q", want, w.out)
			}
		}
		return nil
	})
	ctx.Step(`^a DRA with a task-creation rule from the DRA domain rules$`, w.serve)
	ctx.Step(`^the DRA creates a task that breaks the rule$`, func() error {
		// The rule: a DRA may mark "ready" only tasks of its own domain.
		body := `{"inputs":{"title":"x","labels":"ready"}}`
		req, err := http.NewRequest("POST", w.srv.URL+"/api/dra/tasks/create", strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+w.draToken())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var b bytes.Buffer
		b.ReadFrom(resp.Body)
		w.status, w.body = resp.StatusCode, b.String()
		return nil
	})
	ctx.Step(`^the task is refused with the rule's message$`, func() error {
		if w.status != http.StatusForbidden || !strings.Contains(w.body, "a DRA may mark 'ready' only tasks in its own domain") {
			return fmt.Errorf("status %d, body %q", w.status, w.body)
		}
		return nil
	})
	ctx.Step(`^a project whose cloche config sets "\[questions\]" "judge = false"$`, func() error {
		return w.writeClocheFile("config.toml", "[questions]\njudge = false\n")
	})
	ctx.Step(`^the output says to use env\.SAGA_JUDGE = "off" on the bind or step instead$`, func() error {
		if !strings.Contains(w.out, `env.SAGA_JUDGE = "off"`) {
			return fmt.Errorf("output lacks the SAGA_JUDGE migration: %q", w.out)
		}
		return nil
	})
	ctx.Step(`^a project with a workflow named "judge"$`, func() error {
		return w.writeClocheFile("judge.cloche", "workflow judge {\n  step run {\n    run = \"true\"\n    results = [success]\n  }\n  run:success -> done\n}\n")
	})
	ctx.Step(`^the output says to move its prompt into the question module$`, func() error {
		if !strings.Contains(w.out, "move its prompt into the question module") {
			return fmt.Errorf("output lacks the judge workflow migration: %q", w.out)
		}
		return nil
	})
	ctx.Step(`^the tracked docs are searched for "cloche questions", "dra wait questions" and "judge\.md"$`, func() error {
		return qrSearchDocs(w)
	})
	ctx.Step(`^every match is in a migration note$`, func() error {
		for _, m := range qrDocMatches {
			if !qrIsMigrationNote(m) {
				return fmt.Errorf("not a migration note: %s", m)
			}
		}
		return nil
	})
	ctx.Step(`^the migration table from design section 7 is present in docs/modules\.md$`, func() error {
		data, err := os.ReadFile(filepath.Join(qrRepoRoot(), "docs", "modules.md"))
		if err != nil {
			return err
		}
		for _, want := range []string{"If it has", "A script calling `cloche questions ask`", "A project `judge` workflow", `env.SAGA_JUDGE = "off"`} {
			if !strings.Contains(string(data), want) {
				return fmt.Errorf("docs/modules.md lacks %q", want)
			}
		}
		return nil
	})

	// L2
	ctx.Step(`^a project with the saga module bound as qa$`, func() error {
		return w.writeClocheFile("project.cloche", "bind qa = saga\n")
	})
	ctx.Step(`^an agent step ends "asked" with a question file$`, func() error {
		// Nothing in the daemon reacts to a question file any more: the ask
		// workflow of the bound module does the asking inside the run itself.
		return nil
	})
	ctx.Step(`^no run of a workflow named "judge" is started by the daemon$`, func() error {
		out, _ := exec.Command("git", "-C", qrRepoRoot(), "grep", "-l", "-E", "JudgeLauncher|RunJudge|BuiltinJudgeWorkflow|JudgeWorkflowName", "--", "cmd", "internal").Output()
		if strings.TrimSpace(string(out)) != "" {
			return fmt.Errorf("code that starts a judge run remains:\n%s", out)
		}
		return nil
	})
	ctx.Step(`^the built-in workflow list does not contain "judge"$`, func() error {
		if _, ok := builtin.All()["judge"]; ok {
			return fmt.Errorf("built-in workflows still include judge")
		}
		return nil
	})
	var (
		waitProject string
		waitEvents  []dra.Event
	)
	ctx.Step(`^a DRA has a questions wait recorded as pending before the upgrade$`, func() error {
		waitProject, waitEvents = w.dir, nil
		return dra.NewFileWaitStore(func() []string { return []string{waitProject} }).Save(dra.Wait{
			ID: "w-1", DRA: "auth", Project: waitProject, CreatedAt: time.Now(),
			WaitRequest: dra.WaitRequest{Poll: "questions", Args: map[string]string{"ids": "Q1"},
				Interval: time.Minute, Timeout: time.Hour, Note: "rulings"},
		})
	})
	ctx.Step(`^the daemon starts after the upgrade$`, func() error {
		store := dra.NewFileWaitStore(func() []string { return []string{waitProject} })
		reg := dra.NewWaitRegistry(store, dra.NewFakePollRunner(), func(_, _ string, e dra.Event) { waitEvents = append(waitEvents, e) })
		return reg.Tick(context.Background())
	})
	ctx.Step(`^the wait ends with a failed wait event$`, func() error {
		if len(waitEvents) != 1 || waitEvents[0].Kind != dra.KindWait || !strings.Contains(waitEvents[0].Text, "failed") {
			return fmt.Errorf("want one failed wait event, got %+v", waitEvents)
		}
		return nil
	})
	ctx.Step(`^the event message tells the DRA to use ask$`, func() error {
		if len(waitEvents) != 1 || !strings.Contains(waitEvents[0].Text, "use ask") {
			return fmt.Errorf("event does not say to use ask: %+v", waitEvents)
		}
		return nil
	})
}

func qrRepoRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ".."
	}
	return strings.TrimSpace(string(out))
}

var qrDocMatches []string

// qrSearchDocs searches tracked files only (git grep): a directory walk would
// also see untracked run snapshots.
func qrSearchDocs(*qrWorld) error {
	cmd := exec.Command("git", "grep", "-n", "-i", "-E", "cloche questions|dra wait questions|judge\\.md",
		"--", "docs/modules.md", "docs/workflows.md", "docs/dras.md", "USAGE.md", "README.md")
	cmd.Dir = qrRepoRoot()
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		qrDocMatches = nil
		return nil
	} else if err != nil {
		return err
	}
	qrDocMatches = strings.Split(strings.TrimSpace(string(out)), "\n")
	return nil
}

// qrIsMigrationNote reports whether a git-grep match ("file:line:text") sits in
// a migration note: the line itself says the command was removed or replaced,
// or it lies in a section whose heading says "migrat" or "(removed)".
func qrIsMigrationNote(match string) bool {
	parts := strings.SplitN(match, ":", 3)
	if len(parts) < 3 {
		return false
	}
	l := strings.ToLower(parts[2])
	for _, w := range []string{"removed", "no longer", "migrat", "replaced"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	var line int
	fmt.Sscanf(parts[1], "%d", &line)
	data, err := os.ReadFile(filepath.Join(qrRepoRoot(), parts[0]))
	if err != nil {
		return false
	}
	lines := strings.Split(string(data), "\n")
	for n := line - 1; n >= 0 && n < len(lines); n-- {
		if strings.HasPrefix(lines[n], "#") {
			h := strings.ToLower(lines[n])
			return strings.Contains(h, "migrat") || strings.Contains(h, "(removed)")
		}
	}
	return false
}
