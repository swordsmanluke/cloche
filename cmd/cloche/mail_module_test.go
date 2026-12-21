package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	grpcadapter "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/mailid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// modFixture runs the real mail module scripts as workflow steps against an
// in-process daemon: each script reaches the daemon through a `cloche` shim
// that re-execs this test binary's main() with the run's credential (run id
// and secret, never the human key), and keeps kv in a directory per run.
type modFixture struct {
	t       *testing.T
	human   pb.ClocheServiceClient
	addr    string
	project string
	bin     string
	home    string
	module  string
	store   *sqlite.Store
}

func newModFixture(t *testing.T) *modFixture {
	t.Helper()
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := grpcadapter.NewClocheServer(store, nil)
	srv.SetMailStore(store)
	srv.SetMailKey(integrationMailKey)
	srv.SetMailAttachmentDir(filepath.Join(t.TempDir(), "mail-attachments"))
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterClocheServiceServer(gs, srv)
	go gs.Serve(lis)
	t.Cleanup(gs.Stop)
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go gs.Serve(tcp)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })

	root := t.TempDir()
	f := &modFixture{t: t, store: store, human: pb.NewClocheServiceClient(conn), addr: tcp.Addr().String(),
		project: filepath.Join(root, "proj"), bin: filepath.Join(root, "bin"), home: filepath.Join(root, "home")}
	f.module, _ = filepath.Abs(filepath.Join("..", "..", ".cloche", "modules", "mail"))

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(f.project, ".cloche"), 0o755))
	must(os.MkdirAll(f.bin, 0o755))
	must(os.MkdirAll(f.home, 0o755))
	must(os.WriteFile(filepath.Join(f.project, ".cloche", "dev.cloche"), []byte(`workflow dev {
  mail {
    send = ["questions"]
  }
  step build {
    run = "true"
    results = [done]
  }
  build:done -> done
}
`), 0o644))
	shim := "#!/usr/bin/env bash\n" +
		"case \"$1\" in\n" +
		"  get) [ -e \"$KV_DIR/$2\" ] || { echo \"kv: $2 not set\" >&2; exit 1; }; cat \"$KV_DIR/$2\"; exit 0 ;;\n" +
		"  set) printf '%s' \"$3\" > \"$KV_DIR/$2\"; exit 0 ;;\n" +
		"  mail) CLOCHE_TEST_RUN_MAIN=1 exec \"$TEST_BINARY\" \"$@\" ;;\n" +
		"esac\nexit 2\n"
	must(os.WriteFile(filepath.Join(f.bin, "cloche"), []byte(shim), 0o755))
	mail(t, f.human, "create", "questions", "--type", "qa")
	return f
}

// startRun records a running run of task "task-1" (each attempt is a new run
// of the same task) and returns a runner for its steps.
func (f *modFixture) startRun(id string) *modRun {
	f.t.Helper()
	if err := f.store.CreateRun(context.Background(), &domain.Run{ID: id, WorkflowName: "dev", State: domain.RunStateRunning,
		ActiveSteps: []string{"build"}, ProjectDir: f.project, TaskID: "task-1"}); err != nil {
		f.t.Fatal(err)
	}
	return &modRun{f: f, id: id, kv: filepath.Join(f.t.TempDir(), "kv")}
}

type modRun struct {
	f      *modFixture
	id, kv string
}

// script runs one module script as this run's step and returns its output.
func (r *modRun) script(name string, kv map[string]string) (string, error) {
	t := r.f.t
	t.Helper()
	if err := os.MkdirAll(filepath.Join(r.f.project, ".cloche", "runs", r.id), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.kv, 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range kv {
		if err := os.WriteFile(filepath.Join(r.kv, k), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", filepath.Join(r.f.module, "scripts", name))
	cmd.Env = append(os.Environ(),
		"PATH="+r.f.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TEST_BINARY="+os.Args[0], "KV_DIR="+r.kv, "HOME="+r.f.home,
		"CLOCHE_ADDR="+r.f.addr, "CLOCHE_PROJECT_DIR="+r.f.project,
		"CLOCHE_RUN_ID="+r.id, "CLOCHE_STEP=build", "CLOCHE_TASK_ID=task-1",
		mailid.SecretEnv+"="+string(integrationMailKey.RunSecret(r.id)), "QA_MAILBOX=questions")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *modRun) get(name string) string {
	data, _ := os.ReadFile(filepath.Join(r.kv, name))
	return string(data)
}

// post writes a question file and runs post.sh; it returns the ids it posted.
func (r *modRun) post(titles ...string) []string {
	t := r.f.t
	t.Helper()
	type q struct {
		Prompt string `json:"prompt"`
	}
	var qs []q
	for _, p := range titles {
		qs = append(qs, q{p})
	}
	body, _ := json.Marshal(map[string]any{"title": "T", "questions": qs})
	dir := filepath.Join(r.f.project, ".cloche", "runs", r.id)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "q.json"), body, 0o644)
	out, err := r.script("post.sh", map[string]string{"questions_file": ".cloche/runs/" + r.id + "/q.json"})
	if err != nil {
		t.Fatalf("post.sh: %v\n%s", err, out)
	}
	return strings.Fields(r.get("question_ids"))
}

// answer is the human answering one batch, with the human key.
func (f *modFixture) answer(msg string, texts ...string) {
	f.t.Helper()
	type a struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	var as []a
	for i, tx := range texts {
		as = append(as, a{msg + "." + string(rune('1'+i)), tx})
	}
	data, _ := json.Marshal(as)
	file := filepath.Join(f.t.TempDir(), "answers.json")
	os.WriteFile(file, data, 0o644)
	mail(f.t, f.human, "answer", msg, "--answers", file)
}

func readAnswers(t *testing.T, r *modRun) []map[string]any {
	t.Helper()
	path := r.get("answers_path")
	if path == "" {
		t.Fatal("answers_path not set")
	}
	data, err := os.ReadFile(filepath.Join(r.f.project, path))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func idsOf(msg string, n int) string {
	var ids []string
	for i := 1; i <= n; i++ {
		ids = append(ids, msg+"."+string(rune('0'+i)))
	}
	return strings.Join(ids, "\n")
}

func wantTexts(t *testing.T, got []map[string]any, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("answers = %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i]["text"] != w {
			t.Fatalf("answer %d = %v, want %q", i, got[i], w)
		}
	}
}

// ask: post, a human answers, wait reports answered, collect writes every answer.
func TestMailModuleAgainstDaemon_AskAsAStep(t *testing.T) {
	f := newModFixture(t)
	r := f.startRun("run-1")
	ids := r.post("first?", "second?")
	if len(ids) != 2 {
		t.Fatalf("ids = %v", ids)
	}
	msg := strings.SplitN(ids[0], ".", 2)[0]
	kv := map[string]string{"question_ids": strings.Join(ids, "\n")}

	out, err := r.script("wait.sh", kv)
	if err != nil || strings.Contains(out, "CLOCHE_RESULT") {
		t.Fatalf("wait before the answer: %v\n%s", err, out)
	}
	f.answer(msg, "one", "two")
	out, err = r.script("wait.sh", kv)
	if err != nil || !strings.Contains(out, "CLOCHE_RESULT:answered") {
		t.Fatalf("wait after the answer: %v\n%s", err, out)
	}
	if out, err := r.script("read.sh", kv); err != nil {
		t.Fatalf("read.sh: %v\n%s", err, out)
	}
	wantTexts(t, readAnswers(t, r), "one", "two")
}

// ask-async, then await-answer and read-answer.
func TestMailModuleAgainstDaemon_AskAsyncAwaitAndRead(t *testing.T) {
	f := newModFixture(t)
	r := f.startRun("run-1")
	ids := r.post("first?", "second?")
	msg := strings.SplitN(ids[0], ".", 2)[0]
	kv := map[string]string{"question_ids": strings.Join(ids, "\n")}

	if out, err := r.script("await.sh", kv); err != nil {
		t.Fatalf("await.sh: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(r.get("questions_open")); got != idsOf(msg, 2) {
		t.Fatalf("open before = %q", got)
	}
	if out, err := r.script("read.sh", kv); err == nil {
		t.Fatalf("read.sh with no answer must fail:\n%s", out)
	}
	f.answer(msg, "one", "two")
	if out, err := r.script("await.sh", kv); err != nil {
		t.Fatalf("await.sh: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(r.get("questions_open")); got != "" {
		t.Fatalf("open after = %q", got)
	}
	if out, err := r.script("read.sh", kv); err != nil {
		t.Fatalf("read.sh: %v\n%s", err, out)
	}
	wantTexts(t, readAnswers(t, r), "one", "two")
}

// A second attempt of the task, started after the answer arrived and was
// consumed by the first attempt's check, still finds the answer.
func TestMailModuleAgainstDaemon_LaterAttemptFindsAnswerThatArrivedEarlier(t *testing.T) {
	f := newModFixture(t)
	r1 := f.startRun("run-1")
	ids := r1.post("first?", "second?")
	msg := strings.SplitN(ids[0], ".", 2)[0]
	kv := map[string]string{"question_ids": strings.Join(ids, "\n")}
	f.answer(msg, "one", "two")
	if out, err := r1.script("await.sh", kv); err != nil { // consumes the delivered message
		t.Fatalf("await.sh: %v\n%s", err, out)
	}

	r2 := f.startRun("run-2")
	out, err := r2.script("wait.sh", kv)
	if err != nil || !strings.Contains(out, "CLOCHE_RESULT:answered") {
		t.Fatalf("attempt 2 wait: %v\n%s", err, out)
	}
	if out, err := r2.script("read.sh", kv); err != nil {
		t.Fatalf("attempt 2 read.sh: %v\n%s", err, out)
	}
	wantTexts(t, readAnswers(t, r2), "one", "two")
}

// An answer that arrived before attempt 2 and was never read by attempt 1 is
// found by attempt 2 too (it is still at the task address).
func TestMailModuleAgainstDaemon_LaterAttemptFindsAnswerNobodyRead(t *testing.T) {
	f := newModFixture(t)
	r1 := f.startRun("run-1")
	ids := r1.post("only?")
	msg := strings.SplitN(ids[0], ".", 2)[0]
	f.answer(msg, "yes")
	r2 := f.startRun("run-2")
	kv := map[string]string{"question_ids": strings.Join(ids, "\n")}
	if out, err := r2.script("read.sh", kv); err != nil {
		t.Fatalf("read.sh: %v\n%s", err, out)
	}
	wantTexts(t, readAnswers(t, r2), "yes")
}

// runStoreAnswers sources the mail lib with a stub `cloche` whose `mail check
// --json` prints checkOut, and runs store_answers. No daemon is involved.
func runStoreAnswers(t *testing.T, checkOut string, prep func(store string)) (store, stderr string, err error) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if e := os.MkdirAll(bin, 0o755); e != nil {
		t.Fatal(e)
	}
	out := filepath.Join(dir, "check.out")
	if e := os.WriteFile(out, []byte(checkOut), 0o644); e != nil {
		t.Fatal(e)
	}
	stub := "#!/usr/bin/env bash\n[ \"$1 $2\" = \"mail check\" ] && exec cat " + out + "\nexit 1\n"
	if e := os.WriteFile(filepath.Join(bin, "cloche"), []byte(stub), 0o755); e != nil {
		t.Fatal(e)
	}
	proj := filepath.Join(dir, "proj")
	store = filepath.Join(proj, ".cloche", "runs", "mail-answers", "task-1")
	if e := os.MkdirAll(store, 0o755); e != nil {
		t.Fatal(e)
	}
	if prep != nil {
		prep(store)
	}
	lib, _ := filepath.Abs(filepath.Join("..", "..", ".cloche", "modules", "mail", "scripts", "lib.sh"))
	cmd := exec.Command("bash", "-c", `source "$LIB"; store_answers`)
	cmd.Env = append(os.Environ(), "LIB="+lib, "PATH="+bin+":"+os.Getenv("PATH"),
		"CLOCHE_PROJECT_DIR="+proj, "CLOCHE_TASK_ID=task-1")
	var eb strings.Builder
	cmd.Stderr = &eb
	err = cmd.Run()
	return store, eb.String(), err
}

func answerBatch(ids ...string) string {
	var msgs []map[string]any
	var answers []map[string]any
	for _, id := range ids {
		answers = append(answers, map[string]any{"id": id, "prompt": "p", "selected": []string{}, "other": "", "text": "ans-" + id, "author": "a"})
	}
	msgs = append(msgs, map[string]any{"answers": answers})
	b, _ := json.Marshal(msgs)
	return string(b)
}

func storedText(t *testing.T, store, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(store, id+".json"))
	if err != nil {
		t.Fatalf("answer %s not stored: %v", id, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	s, _ := m["text"].(string)
	return s
}

func TestMailLib_StoreAnswersKeepsValidAnswersAroundBadID(t *testing.T) {
	store, stderr, err := runStoreAnswers(t, answerBatch("q1", "../x", "q2"), nil)
	if err == nil {
		t.Error("want non-zero exit after storing the valid answers")
	}
	if !strings.Contains(stderr, "../x") {
		t.Errorf("stderr does not name the bad id: %q", stderr)
	}
	if got := storedText(t, store, "q1"); got != "ans-q1" {
		t.Errorf("q1 = %q", got)
	}
	if got := storedText(t, store, "q2"); got != "ans-q2" {
		t.Errorf("q2 = %q", got)
	}
	if _, e := os.Stat(filepath.Join(store, "..", "x.json")); e == nil {
		t.Error("a file was written for the bad id")
	}
}

func TestMailLib_StoreAnswersWriteFailureKeepsOthers(t *testing.T) {
	store, stderr, err := runStoreAnswers(t, answerBatch("q1", "q2", "q3"), func(store string) {
		if e := os.MkdirAll(filepath.Join(store, "q2.json", "sub"), 0o755); e != nil {
			t.Fatal(e)
		}
	})
	if err == nil {
		t.Error("want non-zero exit when a write fails")
	}
	if !strings.Contains(stderr, "q2") {
		t.Errorf("stderr does not name q2: %q", stderr)
	}
	storedText(t, store, "q1")
	storedText(t, store, "q3")
}

func TestMailLib_StoreAnswersMalformedCheckOutputFails(t *testing.T) {
	store, stderr, err := runStoreAnswers(t, "not json{", nil)
	if err == nil {
		t.Error("want non-zero exit for malformed check output")
	}
	if !strings.Contains(stderr, "cannot parse") {
		t.Errorf("stderr is not a clear error: %q", stderr)
	}
	if ents, _ := os.ReadDir(store); len(ents) != 0 {
		t.Errorf("store not empty: %v", ents)
	}
}
