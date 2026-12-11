package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	grpclib "google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module/qaconformance"
)

// Step definitions for features/saga_ask_workflows.feature (bead
// wrapped_cloche-l6z). The saga module in this repository runs under a real
// daemon server, with scripts calling the real `cloche get|set` over gRPC.
// Saga is a stub; the module's poll interval and timeout are shortened.

// sagaflowStub keeps one JSON file per question, in the shape real
// `saga show --json` emits. The files fail-ask and fail-show make it fail.
const sagaflowStub = `#!/usr/bin/env bash
set -euo pipefail
s="${SAGAFLOW_STUB_DIR:?}"
echo "$*" >> "$s/log"
case "$1" in
  ask)
    [ ! -e "$s/fail-ask" ] || exit 1
    shift; file=""
    while [ $# -gt 0 ]; do case "$1" in --file) file="$2"; shift ;; esac; shift; done
    n=$(jq '.questions | length' "$file"); ids=()
    for i in $(seq "$n"); do
      c=$(( $(cat "$s/next" 2>/dev/null || echo 0) + 1 )); echo "$c" > "$s/next"
      jq --arg id "Q$c" ".questions[$((i - 1))] | {id: \$id, prompt, answers: [],
        options: [(.options // []) | to_entries[] | {position: (.key + 1), label: .value.label}]}" "$file" > "$s/Q$c.tmp"
      mv "$s/Q$c.tmp" "$s/Q$c.json"
      ids+=("Q$c")
    done
    printf '%s\n' "${ids[@]}" | jq -R . | jq -sc '{batch:"B1",questions:.}' ;;
  show) [ ! -e "$s/fail-show" ] || exit 1; cat "$s/$2.json" ;;
  *) exit 2 ;;
esac
`

// sagaflowJudge stands in for the judge's agent. It records the prompt and the
// ids it was able to read, then behaves as the file judge-mode says.
const sagaflowJudge = `#!/usr/bin/env bash
s="${SAGAFLOW_STUB_DIR:?}"
cat > "$s/judge-prompt"
cloche get question_ids > "$s/judge-ids" 2>&1
case "$(cat "$s/judge-mode" 2>/dev/null)" in
  failing) echo "judge broke"; exit 1 ;;
  "timing out") exec sleep 30 ;;
  "hitting its token limit")
    printf '{"type":"result","result":"CLOCHE_RESULT:%s:success","usage":{"input_tokens":1,"output_tokens":600000}}\n' "$CLOCHE_RESULT_NONCE" ;;
  *) echo "CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success" ;;
esac
`

const sagaflowQuestions = `{"title":"T","context":"C","backend":{"feature":"cloche/sagaflow"},"questions":[` +
	`{"prompt":"Which store?","options":[{"label":"Postgres"},{"label":"SQLite"}]},` +
	`{"prompt":"Ship when?","options":[{"label":"Now"},{"label":"Later"}]}]}`

type sagaflow struct {
	dir, stub string
	store     *sqlite.Store
	srv       *adaptgrpc.ClocheServer
	grpc      *grpclib.Server
	restore   []func()

	timeout  string // the wait step's
	runID    string
	posted   []string
	hostFile string
	suite    string

	bad   string // a prep that writes a bad question file
	judge string // how the stub judge behaves
	task  string // the task the run belongs to; each run is a new attempt
	twice bool   // the caller can call "ask" a second time (see start)
	first string // question_ids of the earlier ask
}

func (w *sagaflow) setup() error {
	if w.dir != "" {
		return nil
	}
	dir, err := os.MkdirTemp("", "sagaflow-")
	if err != nil {
		return err
	}
	w.dir, w.stub = dir, filepath.Join(dir, "stub")
	bin := filepath.Join(dir, "bin")
	cloche, err := questionsBinary()
	if err != nil {
		return err
	}
	for _, d := range []string{w.stub, bin, filepath.Join(dir, ".cloche")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := os.Symlink(cloche, filepath.Join(bin, "cloche")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(bin, "saga"), []byte(sagaflowStub), 0o755); err != nil {
		return err
	}
	// ask runs the judge by default, so no scenario may find a real agent.
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(sagaflowJudge), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte("[intent]\nscan_after_tasks = false\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".cloche", "project.cloche"),
		[]byte("bind qa = saga { env.SAGA_PROJECT = \"cloche\" }\n"), 0o644); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(":memory:"); err != nil {
		return err
	}
	rt := newSimgRuntime()
	w.srv = adaptgrpc.NewClocheServerWithCaptures(w.store, w.store, rt, simgProjectImage)
	w.srv.SetTaskStore(w.store)
	w.srv.SetContainerPool(rt.pool)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	w.grpc = grpclib.NewServer()
	pb.RegisterClocheServiceServer(w.grpc, w.srv)
	go func() { _ = w.grpc.Serve(ln) }()
	for k, v := range map[string]string{
		"PATH":              bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"CLOCHE_ADDR":       ln.Addr().String(),
		"SAGAFLOW_STUB_DIR": w.stub,
		"SAGA_BIN":          filepath.Join(bin, "saga"),
	} {
		old, had := os.LookupEnv(k)
		if err := os.Setenv(k, v); err != nil {
			return err
		}
		w.restore = append(w.restore, func() {
			if had {
				_ = os.Setenv(k, old)
			} else {
				_ = os.Unsetenv(k)
			}
		})
	}
	return nil
}

// close ends any run still waiting before the project is removed.
func (w *sagaflow) close() {
	if w.srv != nil {
		// A failing check ends a waiting ask. Errors are ignored: this is best-effort
		// cleanup, and the scenario's own steps have already judged the run.
		_ = os.WriteFile(filepath.Join(w.stub, "fail-show"), nil, 0o644)
		if w.runID != "" {
			_, _ = w.finished()
		}
		w.srv.BeginShutdown()
		w.srv.WaitHostRuns(5 * time.Second)
		w.grpc.Stop()
		w.store.Close()
	}
	for _, f := range w.restore {
		f()
	}
	os.RemoveAll(w.dir)
}

// installModule copies the repository's saga module into the project, polling
// every second.
func (w *sagaflow) installModule() error {
	src := filepath.Join("..", ".cloche", "modules", "saga")
	dst := filepath.Join(w.dir, ".cloche", "modules", "saga")
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dst, "qa.cloche"))
	if err != nil {
		return err
	}
	out := strings.Replace(string(data), `interval = "60s"`, `interval = "1s"`, 1)
	out = strings.Replace(out, `timeout  = "72h"`, `timeout  = "`+w.timeout+`"`, 1)
	if out == string(data) || !strings.Contains(out, `interval = "1s"`) {
		return fmt.Errorf("saga's qa.cloche no longer polls every 60s")
	}
	if w.judge == "timing out" {
		out = strings.ReplaceAll(out, `prompt  = file("prompts/judge.md")`,
			`prompt  = file("prompts/judge.md")`+"\n    timeout = \"1s\"")
		if !strings.Contains(out, `timeout = "1s"`) {
			return fmt.Errorf("saga's qa.cloche no longer has the judge's prompt line")
		}
	}
	return os.WriteFile(filepath.Join(dst, "qa.cloche"), []byte(out), 0o644)
}

// start runs a host workflow that runs prep, calls the saga workflow and
// records what came back.
func (w *sagaflow) start(call, prep string) error {
	if err := w.setup(); err != nil {
		return err
	}
	if err := w.installModule(); err != nil {
		return err
	}
	record := `for k in question_ids answers_path questions_open temp_file_dir; do ` +
		`if v=$(cloche get $k 2>/dev/null); then printf %s "$v" > "$CLOCHE_PROJECT_DIR/out-$k"; fi; done`
	next := "done"
	var again string
	if w.twice {
		next = "gate"
		again = fmt.Sprintf(`  step gate {
    run     = "cd $CLOCHE_PROJECT_DIR; until [ -e go ] || [ -e stop ]; do sleep 0.05; done; [ -e go ] && echo CLOCHE_RESULT:again || echo CLOCHE_RESULT:stop"
    results = [again, stop, fail]
  }
  step repeat {
    workflow_name = %q
    results       = [success, fail]
  }
  step repeated {
    run     = "bash $CLOCHE_PROJECT_DIR/record.sh"
    results = [success, fail]
  }
  gate:again       -> repeat
  gate:stop        -> done
  gate:fail        -> abort
  repeat:success   -> repeated
  repeat:fail      -> failed
  repeated:success -> done
  repeated:fail    -> abort
`, call)
	}
	files := map[string]string{
		"prep.sh":   "set -e\ncd \"$CLOCHE_PROJECT_DIR\"\ndir=$(cloche get temp_file_dir)\n" + prep,
		"record.sh": record + "\n",
		".cloche/caller.cloche": fmt.Sprintf(`workflow caller {
  host { }
  step prep {
    run     = "bash $CLOCHE_PROJECT_DIR/prep.sh"
    results = [success, fail]
  }
  step call {
    workflow_name = %q
    results       = [success, fail]
  }
  step succeeded {
    run     = "bash $CLOCHE_PROJECT_DIR/record.sh"
    results = [success, fail]
  }
  step failed {
    run     = "bash $CLOCHE_PROJECT_DIR/record.sh; touch $CLOCHE_PROJECT_DIR/call-failed"
    results = [success, fail]
  }
  prep:success      -> call
  prep:fail         -> abort
  call:success      -> succeeded
  call:fail         -> failed
  succeeded:success -> %s
  succeeded:fail    -> abort
  failed:success    -> abort
  failed:fail       -> abort
%s}
`, call, next, again),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(w.dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	old, err := filepath.Glob(filepath.Join(w.dir, "out-*"))
	if err != nil {
		return err
	}
	for _, f := range append(old, filepath.Join(w.dir, "call-failed")) {
		_ = os.Remove(f)
	}
	resp, err := w.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{ProjectDir: w.dir, WorkflowName: "caller", IssueId: w.task})
	if err != nil {
		return err
	}
	w.runID = resp.RunId
	return nil
}

// askPrep writes the question file into the run's temp directory.
func askPrep() string {
	return "printf %s '" + sagaflowQuestions + "' > \"$dir/questions.json\"\ncloche set questions_file \"$dir/questions.json\"\n"
}

func (w *sagaflow) until(what string, check func(*domain.Run) error) (*domain.Run, error) {
	var run *domain.Run
	err := sagaflowEventually(func() (err error) {
		// A host run is recorded shortly after RunWorkflow returns its id.
		if run, err = w.store.GetRun(context.Background(), w.runID); err != nil {
			return err
		}
		return check(run)
	})
	if err != nil {
		return nil, fmt.Errorf("timed out waiting for %s: %w", what, err)
	}
	return run, nil
}

func (w *sagaflow) finished() (*domain.Run, error) {
	return w.until("the run to end", func(r *domain.Run) error {
		if domain.IsActiveRunState(r.State) {
			return fmt.Errorf("run is %s", r.State)
		}
		return nil
	})
}

func (w *sagaflow) waiting() error {
	_, err := w.until("the run to wait", func(r *domain.Run) error {
		if r.State != domain.RunStateWaiting {
			return fmt.Errorf("run is %s %s", r.State, r.ErrorMessage)
		}
		return nil
	})
	return err
}

// succeeds checks the call succeeded and set the keys.
func (w *sagaflow) succeeds(keys ...string) error {
	run, err := w.finished()
	if err != nil {
		return err
	}
	if run.State != domain.RunStateSucceeded {
		return fmt.Errorf("run %s: %s", run.State, run.ErrorMessage)
	}
	for _, k := range keys {
		if w.out(k) == "" {
			return fmt.Errorf("%s was not set", k)
		}
	}
	return nil
}

func (w *sagaflow) fails() error {
	run, err := w.finished()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(w.dir, "call-failed")); err != nil || run.State != domain.RunStateFailed {
		return fmt.Errorf("the call did not fail: run %s %s", run.State, run.ErrorMessage)
	}
	return nil
}

// out is the value the caller saw in a kv key after the call.
func (w *sagaflow) out(key string) string {
	b, err := os.ReadFile(filepath.Join(w.dir, "out-"+key))
	if err != nil {
		return ""
	}
	return string(b)
}

type sagaflowQuestion struct {
	ID      string           `json:"id"`
	Prompt  string           `json:"prompt"`
	Options []map[string]any `json:"options"`
	Answers []map[string]any `json:"answers"`
}

func (w *sagaflow) question(id string) (sagaflowQuestion, error) {
	var q sagaflowQuestion
	b, err := os.ReadFile(filepath.Join(w.stub, id+".json"))
	if err != nil {
		return q, err
	}
	return q, json.Unmarshal(b, &q)
}

// answer records an answer by author in the stub.
func (w *sagaflow) answer(id, author string, answer map[string]any) error {
	q, err := w.question(id)
	if err != nil {
		return err
	}
	answer["author"], answer["status"] = author, nil
	q.Answers = append(q.Answers, answer)
	b, err := json.Marshal(q)
	if err != nil {
		return err
	}
	tmp := filepath.Join(w.stub, id+".tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(w.stub, id+".json"))
}

func (w *sagaflow) postedIDs() ([]string, error) {
	files, err := filepath.Glob(filepath.Join(w.stub, "Q*.json"))
	var ids []string
	for _, f := range files {
		ids = append(ids, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	return ids, err
}

func (w *sagaflow) allOpen(want int) error {
	ids, err := w.postedIDs()
	if err != nil {
		return err
	}
	if want >= 0 && len(ids) != want {
		return fmt.Errorf("posted %v, want %d questions", ids, want)
	}
	for _, id := range ids {
		q, err := w.question(id)
		if err != nil {
			return err
		}
		if len(q.Answers) != 0 {
			return fmt.Errorf("%s is no longer open", id)
		}
	}
	log, err := os.ReadFile(filepath.Join(w.stub, "log"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if line != "" && !strings.HasPrefix(line, "ask ") && !strings.HasPrefix(line, "show ") {
			return fmt.Errorf("saga was told to %q", line)
		}
	}
	return nil
}

func (w *sagaflow) answerEvery() error {
	if err := sagaflowEventually(func() error {
		ids, err := w.postedIDs()
		if err == nil && len(ids) != 2 {
			err = fmt.Errorf("posted %v", ids)
		}
		w.posted = ids
		return err
	}); err != nil {
		return err
	}
	for _, id := range w.posted {
		if err := w.answer(id, "human", map[string]any{"select": []int{1}, "text": "fine"}); err != nil {
			return err
		}
	}
	return nil
}

func sagaflowEventually(check func() error) error {
	var err error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err = check(); err == nil {
			return nil
		}
	}
	return err
}

// answers reads the file at the call's answers_path.
func (w *sagaflow) answers() ([]map[string]any, error) {
	b, err := os.ReadFile(filepath.Join(w.dir, w.out("answers_path")))
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	return out, json.Unmarshal(b, &out)
}

// wantAnswers compares the answers file with the JSON text.
func (w *sagaflow) wantAnswers(want string) error {
	got, err := w.answers()
	if err != nil {
		return err
	}
	var expected []map[string]any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		return err
	}
	g, err := json.Marshal(got)
	if err != nil {
		return err
	}
	e, err := json.Marshal(expected)
	if err != nil {
		return err
	}
	if string(g) != string(e) {
		return fmt.Errorf("answers = %s, want %s", g, e)
	}
	return nil
}

const sagaflowEveryAnswer = `[
 {"id":"Q1","prompt":"Which store?","selected":["Postgres"],"other":"","text":"fine","author":"human"},
 {"id":"Q2","prompt":"Ship when?","selected":["Now"],"other":"","text":"fine","author":"human"}]`

func (w *sagaflow) answersFileName() error {
	ids := strings.Fields(w.out("question_ids"))
	if len(ids) == 0 {
		return fmt.Errorf("no question_ids")
	}
	want := w.out("temp_file_dir") + "/answers-" + ids[0] + ".json"
	if got := w.out("answers_path"); got != want {
		return fmt.Errorf("answers_path = %q, want %q", got, want)
	}
	return nil
}

// seed posts two questions into the stub without a workflow.
func (w *sagaflow) seed() error {
	if err := w.setup(); err != nil {
		return err
	}
	f := filepath.Join(w.dir, "seed.json")
	if err := os.WriteFile(f, []byte(sagaflowQuestions), 0o644); err != nil {
		return err
	}
	if out, err := exec.Command(filepath.Join(w.dir, "bin", "saga"), "ask", "--file", f).CombinedOutput(); err != nil {
		return fmt.Errorf("seeding: %v: %s", err, out)
	}
	return nil
}

func (w *sagaflow) call(name string, ids ...string) error {
	return w.start(name, "cloche set question_ids '"+strings.Join(ids, "\n")+"'\n")
}

func (w *sagaflow) register(ctx *godog.ScenarioContext) {
	var prep string
	ctx.Step(`^a sagaflow question file with two choice questions in the run's temp directory$`, func() error {
		prep = askPrep()
		return w.setup()
	})
	ctx.Step(`^a sagaflow step calls "(ask|ask-async)"$`, func(name string) error {
		if w.bad != "" {
			return w.start(name, w.bad)
		}
		return w.start(name, prep)
	})
	ctx.Step(`^the sagaflow run is waiting and both questions are open in Saga$`, func() error {
		if err := w.waiting(); err != nil {
			return err
		}
		return w.allOpen(2)
	})
	ctx.Step(`^a person answers one sagaflow question by picking an option with a comment and the other under "Other"$`, func() error {
		if err := w.answer("Q1", "human", map[string]any{"select": []int{2}, "text": "keep it small"}); err != nil {
			return err
		}
		return w.answer("Q2", "human", map[string]any{"other": "after the freeze"})
	})
	ctx.Step(`^the sagaflow call succeeds with "question_ids" and "answers_path"$`, func() error {
		return w.succeeds("question_ids", "answers_path")
	})
	ctx.Step(`^the sagaflow answers file is "answers\-<first id>\.json" in the run's temp directory$`, w.answersFileName)
	ctx.Step(`^each sagaflow entry has "id", "prompt", "selected", "other", "text" and "author"$`, func() error {
		got, err := w.answers()
		if err != nil {
			return err
		}
		for _, e := range got {
			for _, k := range []string{"id", "prompt", "selected", "other", "text", "author"} {
				if _, ok := e[k]; !ok {
					return fmt.Errorf("entry lacks %q: %v", k, e)
				}
			}
			if len(e) != 6 {
				return fmt.Errorf("entry has extra keys: %v", e)
			}
		}
		if len(got) != 2 {
			return fmt.Errorf("%d entries, want 2", len(got))
		}
		return nil
	})
	ctx.Step(`^the sagaflow entries keep the picked label, the comment and the "Other" text, with empty values where unused$`, func() error {
		return w.wantAnswers(`[
 {"id":"Q1","prompt":"Which store?","selected":["SQLite"],"other":"","text":"keep it small","author":"human"},
 {"id":"Q2","prompt":"Ship when?","selected":[],"other":"after the freeze","text":"","author":"human"}]`)
	})

	ctx.Step(`^a sagaflow question answered by the judge and also by a person$`, func() error {
		if err := w.seed(); err != nil {
			return err
		}
		// The judge answers last; Saga records it as "agent".
		if err := w.answer("Q1", "human", map[string]any{"text": "the person's"}); err != nil {
			return err
		}
		return w.answer("Q1", "agent", map[string]any{"text": "the judge's"})
	})
	ctx.Step(`^the sagaflow "read\-answer" workflow is called for that question$`, func() error {
		return w.call("read-answer", "Q1")
	})
	ctx.Step(`^the sagaflow entry holds the person's answer and the author Saga recorded for it$`, func() error {
		if err := w.succeeds("answers_path"); err != nil {
			return err
		}
		return w.wantAnswers(`[{"id":"Q1","prompt":"Which store?","selected":[],"other":"","text":"the person's","author":"human"}]`)
	})

	ctx.Step(`^the sagaflow call succeeds with "question_ids" while the questions are still open$`, func() error {
		if err := w.succeeds("question_ids"); err != nil {
			return err
		}
		w.posted = strings.Fields(w.out("question_ids"))
		return w.allOpen(2)
	})
	ctx.Step(`^the sagaflow "await\-answer" workflow reports both ids in "questions_open"$`, func() error {
		if err := w.call("await-answer", w.posted...); err != nil {
			return err
		}
		if err := w.succeeds("questions_open"); err != nil {
			return err
		}
		if got := strings.Fields(w.out("questions_open")); strings.Join(got, ",") != strings.Join(w.posted, ",") || len(got) != 2 {
			return fmt.Errorf("questions_open = %v, want %v", got, w.posted)
		}
		return nil
	})
	ctx.Step(`^a person answers every sagaflow question$`, w.answerEvery)
	ctx.Step(`^the sagaflow "await\-answer" workflow reports no open questions$`, func() error {
		if err := w.call("await-answer", w.posted...); err != nil {
			return err
		}
		if err := w.succeeds(); err != nil {
			return err
		}
		if got := w.out("questions_open"); got != "" {
			return fmt.Errorf("questions_open = %q", got)
		}
		return nil
	})
	ctx.Step(`^the sagaflow "read\-answer" workflow writes the same JSON answers file as "ask" to "answers_path"$`, func() error {
		if err := w.call("read-answer", w.posted...); err != nil {
			return err
		}
		if err := w.succeeds("answers_path"); err != nil {
			return err
		}
		if err := w.answersFileName(); err != nil {
			return err
		}
		return w.wantAnswers(sagaflowEveryAnswer)
	})

	ctx.Step(`^two sagaflow questions of which only one is answered$`, func() error {
		if err := w.seed(); err != nil {
			return err
		}
		return w.answer("Q1", "human", map[string]any{"text": "yes"})
	})
	ctx.Step(`^the sagaflow "read\-answer" workflow is called for both$`, func() error {
		return w.call("read-answer", "Q1", "Q2")
	})
	ctx.Step(`^the sagaflow call fails and sets no "answers_path"$`, func() error {
		if err := w.fails(); err != nil {
			return err
		}
		if got := w.out("answers_path"); got != "" {
			return fmt.Errorf("answers_path = %q", got)
		}
		return nil
	})

	ctx.Step(`^the sagaflow Saga stub is set so that (.+)$`, func(problem string) error {
		switch problem {
		case "posting fails":
			return os.WriteFile(filepath.Join(w.stub, "fail-ask"), nil, 0o644)
		case "checking for the answer fails":
			return os.WriteFile(filepath.Join(w.stub, "fail-show"), nil, 0o644)
		case "nobody answers before the timeout":
			w.timeout = "3s"
			return nil
		}
		return fmt.Errorf("unknown problem %q", problem)
	})
	ctx.Step(`^the sagaflow call fails$`, w.fails)
	ctx.Step(`^every sagaflow question that was posted is still open in Saga$`, func() error {
		want := 2
		if _, err := os.Stat(filepath.Join(w.stub, "fail-ask")); err == nil {
			want = 0
		}
		return w.allOpen(want)
	})

	ctx.Step(`^a sagaflow questions_file that is (.+)$`, func(location string) error {
		if err := w.setup(); err != nil {
			return err
		}
		outside := filepath.Join(w.dir, "outside.json")
		if err := os.WriteFile(outside, []byte(sagaflowQuestions), 0o644); err != nil {
			return err
		}
		switch location {
		case "a symlink to a file elsewhere on the host":
			prep = "ln -s '" + outside + "' \"$dir/questions.json\"\ncloche set questions_file \"$dir/questions.json\"\n"
		case "outside the run's temp directory":
			prep = "cloche set questions_file '" + outside + "'\n"
		case "in a subdirectory of the run's temp directory":
			prep = "mkdir \"$dir/sub\"\ncp '" + outside + "' \"$dir/sub/questions.json\"\ncloche set questions_file \"$dir/sub/questions.json\"\n"
		default:
			return fmt.Errorf("unknown location %q", location)
		}
		return nil
	})
	ctx.Step(`^nothing was posted to the sagaflow Saga stub$`, func() error {
		log, err := os.ReadFile(filepath.Join(w.stub, "log"))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("saga was called: %s", log)
	})

	ctx.Step(`^a sagaflow symlink to a host file planted at the answers file path$`, func() error {
		w.hostFile = filepath.Join(w.dir, "host-file")
		prep += "ln -s '" + w.hostFile + "' \"$dir/answers-Q1.json\"\n"
		return os.WriteFile(w.hostFile, []byte("untouched"), 0o644)
	})
	ctx.Step(`^a sagaflow step calls "ask" and a person answers$`, func() error {
		if err := w.start("ask", prep); err != nil {
			return err
		}
		if err := w.waiting(); err != nil {
			return err
		}
		return w.answerEvery()
	})
	ctx.Step(`^the sagaflow host file is unchanged$`, func() error {
		if err := w.succeeds("answers_path"); err != nil {
			return err
		}
		b, err := os.ReadFile(w.hostFile)
		if err != nil || string(b) != "untouched" {
			return fmt.Errorf("host file = %q (%v)", b, err)
		}
		return nil
	})
	ctx.Step(`^the sagaflow answers path is a regular file holding the answers$`, func() error {
		info, err := os.Lstat(filepath.Join(w.dir, w.out("answers_path")))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("answers path is %s", info.Mode())
		}
		return w.wantAnswers(sagaflowEveryAnswer)
	})

	ctx.Step(`^the sagaflow conformance suite runs the saga module against the stub$`, func() error {
		out, err := exec.Command("go", "test", "../internal/module/", "-run", "^TestSagaModulePassesQAConformance$", "-count=1", "-v").CombinedOutput()
		w.suite = string(out)
		if err != nil {
			return fmt.Errorf("conformance: %v\n%s", err, out)
		}
		return nil
	})
	ctx.Step(`^every sagaflow conformance check passes, including a blocking "ask" answered while it waits$`, func() error {
		for _, c := range qaconformance.Checks() {
			if !strings.Contains(w.suite, "--- PASS: TestSagaModulePassesQAConformance/"+c.Name+" ") {
				return fmt.Errorf("check %s did not pass:\n%s", c.Name, w.suite)
			}
		}
		if !strings.Contains(w.suite, "/blocking-ask ") {
			return fmt.Errorf("the suite has no blocking ask check:\n%s", w.suite)
		}
		return nil
	})
}

// answerWhileWaiting answers every question once the run waits for it. A run
// that never waits (ask-async) is left alone.
func (w *sagaflow) answerWhileWaiting(call string) error {
	if call != "ask" {
		return nil
	}
	if err := w.waiting(); err != nil {
		return err
	}
	return w.answerEvery()
}

// askedAndTimedOut runs the first attempt of a task whose ask nobody answers.
func (w *sagaflow) askedAndTimedOut() error {
	w.task, w.timeout = "sagaflow-task", "2s"
	if err := w.start("ask", askPrep()); err != nil {
		return err
	}
	if err := w.fails(); err != nil {
		return err
	}
	w.timeout, w.first = "72h", w.out("question_ids")
	if w.first == "" {
		return fmt.Errorf("the first attempt set no question_ids")
	}
	return nil
}

func (w *sagaflow) registerL2(ctx *godog.ScenarioContext) {
	ctx.Step(`^a sagaflow question file that lists no questions$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		w.bad = `printf %s '{"title":"T","questions":[],"backend":{"feature":"cloche/sagaflow"}}' > "$dir/questions.json"` +
			"\ncloche set questions_file \"$dir/questions.json\"\n"
		return nil
	})
	ctx.Step(`^the sagaflow judge is (left at its default|switched off with SAGA_JUDGE|failing|timing out|hitting its token limit)$`, func(judge string) error {
		if err := w.setup(); err != nil {
			return err
		}
		w.judge = judge
		if judge == "switched off with SAGA_JUDGE" {
			return os.WriteFile(filepath.Join(w.dir, ".cloche", "project.cloche"),
				[]byte("bind qa = saga {\n  env.SAGA_PROJECT = \"cloche\"\n  env.SAGA_JUDGE = \"off\"\n}\n"), 0o644)
		}
		return os.WriteFile(filepath.Join(w.stub, "judge-mode"), []byte(judge), 0o644)
	})
	ctx.Step(`^a sagaflow step calls "(ask|ask-async)" and any wait is answered by a person$`, func(call string) error {
		if err := w.start(call, askPrep()); err != nil {
			return err
		}
		return w.answerWhileWaiting(call)
	})
	ctx.Step(`^the sagaflow judge (was run|was not run)$`, func(ran string) error {
		if _, err := w.finished(); err != nil {
			return err
		}
		prompt, err := os.ReadFile(filepath.Join(w.stub, "judge-prompt"))
		if ran == "was not run" {
			if !os.IsNotExist(err) {
				return fmt.Errorf("the judge ran (%v)", err)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("the judge did not run: %w", err)
		}
		if !strings.Contains(string(prompt), "Never replace a human answer") {
			return fmt.Errorf("judge prompt lacks the rules:\n%s", prompt)
		}
		// The task has no prompt of its own, so none may be made up from
		// an earlier step's output.
		if strings.Contains(string(prompt), "## User Request") {
			return fmt.Errorf("judge prompt carries a user request:\n%s", prompt)
		}
		ids, err := os.ReadFile(filepath.Join(w.stub, "judge-ids"))
		if err != nil {
			return err
		}
		if got := strings.Join(strings.Fields(string(ids)), " "); got != "Q1 Q2" {
			return fmt.Errorf("the judge read question_ids %q", got)
		}
		return nil
	})
	ctx.Step(`^the sagaflow call succeeds with "question_ids"$`, func() error {
		return w.succeeds("question_ids")
	})

	ctx.Step(`^a sagaflow task whose first attempt asked a question file and timed out$`, w.askedAndTimedOut)
	ctx.Step(`^a later sagaflow attempt of that task asks the identical file and a person answers$`, func() error {
		if err := w.start("ask", askPrep()); err != nil {
			return err
		}
		return w.answerWhileWaiting("ask")
	})
	ctx.Step(`^the sagaflow call returns the same "question_ids" as the first attempt$`, func() error {
		if err := w.succeeds("question_ids", "answers_path"); err != nil {
			return err
		}
		if got := w.out("question_ids"); got != w.first {
			return fmt.Errorf("question_ids = %q, want %q", got, w.first)
		}
		return w.wantAnswers(sagaflowEveryAnswer)
	})
	ctx.Step(`^the sagaflow later attempt posted nothing$`, func() error {
		ids, err := w.postedIDs()
		if err != nil {
			return err
		}
		if len(ids) != 2 {
			return fmt.Errorf("saga holds %v, want only the first attempt's two", ids)
		}
		return nil
	})

	// The first ask is answered and its run held open, so it can ask again.
	ctx.Step(`^a sagaflow task that has already asked a question file$`, func() error {
		w.task, w.twice = "sagaflow-task", true
		if err := w.start("ask", askPrep()); err != nil {
			return err
		}
		if err := w.answerWhileWaiting("ask"); err != nil {
			return err
		}
		return sagaflowEventually(func() error {
			if w.first = w.out("question_ids"); w.first == "" || w.out("answers_path") == "" {
				return fmt.Errorf("the first ask has not returned")
			}
			return nil
		})
	})
	ctx.Step(`^(the same sagaflow attempt asks the identical file again|a later sagaflow attempt asks a reworded file)$`, func(repeat string) error {
		if strings.HasPrefix(repeat, "the same") {
			return os.WriteFile(filepath.Join(w.dir, "go"), nil, 0o644)
		}
		if err := os.WriteFile(filepath.Join(w.dir, "stop"), nil, 0o644); err != nil {
			return err
		}
		if err := w.succeeds(); err != nil {
			return err
		}
		w.twice = false
		return w.start("ask", strings.Replace(askPrep(), "Ship when?", "When do we ship?", 1))
	})
	ctx.Step(`^the sagaflow call returns new "question_ids"$`, func() error {
		if err := sagaflowEventually(func() error {
			ids, err := w.postedIDs()
			if err == nil && len(ids) != 4 {
				err = fmt.Errorf("saga holds %v, want four questions", ids)
			}
			return err
		}); err != nil {
			return err
		}
		for _, id := range []string{"Q3", "Q4"} {
			if err := w.answer(id, "human", map[string]any{"text": "again"}); err != nil {
				return err
			}
		}
		if err := w.succeeds("question_ids"); err != nil {
			return err
		}
		if got := strings.Join(strings.Fields(w.out("question_ids")), " "); got != "Q3 Q4" {
			return fmt.Errorf("question_ids = %q (first %q)", got, w.first)
		}
		return nil
	})
}

func init() { registerScenarios(initSagaAskWorkflowScenarios) }

func initSagaAskWorkflowScenarios(ctx *godog.ScenarioContext) {
	w := &sagaflow{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		*w = sagaflow{timeout: "72h"}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})
	w.register(ctx)
	w.registerL2(ctx)
}
