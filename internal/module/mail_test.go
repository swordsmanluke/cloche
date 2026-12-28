package module_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/module/sagatest"
)

// stubMailCloche is a fake cloche binary for the mail qa module: kv get/set
// and the `cloche mail` commands the scripts use, printing what
// cmd/cloche/mail.go prints (boxes, send, check --json); show is refused, as it is for a step. State lives in
// $MAIL_STUB_DIR; `mail _answer` is the stub's own way to answer a question.
const stubMailCloche = `#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  get) [ -e "$KV_DIR/$2" ] || { echo "kv: $2 not set" >&2; exit 1; }; cat "$KV_DIR/$2"; exit 0 ;;
  set) printf '%s' "$3" > "$KV_DIR/$2"; exit 0 ;;
  mail) shift ;;
  *) exit 2 ;;
esac
s="${MAIL_STUB_DIR:?}"; mkdir -p "$s/msgs" "$s/ans"
echo "$@" >> "$s/log"
cmd="$1"; shift
case "$cmd" in
  boxes)
    [ -e "$s/boxes" ] || { echo "no mailboxes"; exit 0; }
    { echo "NAME  TYPE  ADDRESSES"; cat "$s/boxes"; } ;;
  send)
    addr="$1"; shift; subject=""; file=""
    while [ $# -gt 0 ]; do case "$1" in
      --subject) subject="$2"; shift ;; --questions) file="$2"; shift ;; --attach) echo "$2" >> "$s/attach"; shift ;;
    esac; shift; done
    # The daemon refuses an unknown address and a mailbox that is not a qa mailbox.
    row=$(awk -v a="$addr" '{ for (i = 3; i <= NF; i++) { x = $i; sub(/,$/, "", x); if (x == a) { print; exit } } }' "$s/boxes" 2>/dev/null || true)
    [ -n "$row" ] || { echo "address \"$addr\": not found" >&2; exit 1; }
    [ "$(awk '{ print $2 }' <<<"$row")" = qa ] || { echo "address \"$addr\": a $(awk '{ print $2 }' <<<"$row") mailbox takes no question batch" >&2; exit 1; }
    n=$(( $(cat "$s/next" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$s/next"
    cp "$file" "$s/msgs/m$n.json"
    echo "sent m$n to $addr" ;;
  show) echo "stub cloche: mail show is human-only; a step may not call it" >&2; exit 1 ;;
  check)
    # A step checks its own task address: no mailbox. A check consumes what it
    # returns, as the daemon does; what _answer delivered is returned once.
    [ "$#" = 1 ] && [ "$1" = --json ] || { echo "stub cloche: step check takes no mailbox: $*" >&2; exit 1; }
    mkdir -p "$s/inbox"
    files=$(ls "$s/inbox" 2>/dev/null | sort -n || true)
    if [ -z "$files" ]; then echo '[]'; exit 0; fi
    ( cd "$s/inbox" && jq -s . $files ); ( cd "$s/inbox" && rm -f $files ) ;;
  _answer)
    who="$2"; [ "$who" != judge ] || who=agent
    if [ "$who" = agent ] && [ "$(sed -n 1p "$s/ans/$1" 2>/dev/null)" = human ]; then exit 0; fi
    printf '%s\n%s\n' "$who" "$3" > "$s/ans/$1"
    # Delivery to the asker's task address: what writeMessagesJSON prints for the
    # delivered message, {id, answers: [{id, prompt, selected, other, text, author}]}.
    m="${1%.*}"; i="${1##*.}"; mkdir -p "$s/inbox"
    n=$(( $(cat "$s/dnext" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$s/dnext"
    jq -n --arg id "$1" --arg prompt "$(jq -r ".questions[$((i - 1))].prompt" "$s/msgs/$m.json")" \
      --arg text "$3" --arg by "$who" --arg d "d$n" \
      '{id: $d, answers: [{id: $id, prompt: $prompt, selected: [], other: "", text: $text, author: $by}]}' > "$s/inbox/$n" ;;
  *) echo "stub cloche: unsupported: mail $cmd" >&2; exit 2 ;;
esac
`

type mailBackend struct {
	sagatest.Runner
	t        *testing.T
	dir      string
	startDir string
	runID    string // "r1" when empty
	taskID   string // CLOCHE_TASK_ID, unset when empty
}

// newMailBackendWith builds a backend whose boxes file is boxes (lines of
// "name type address") and whose environment names QA_MAILBOX = mailbox.
func newMailBackendWith(t *testing.T, mailbox, boxes string) *mailBackend {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	write(t, filepath.Join(bin, "cloche"), stubMailCloche)
	require.NoError(t, os.Chmod(filepath.Join(bin, "cloche"), 0o755))
	if boxes != "" {
		write(t, filepath.Join(dir, "state", "boxes"), boxes)
	}
	mod, err := filepath.Abs(filepath.Join("..", "..", ".cloche", "modules", "mail"))
	require.NoError(t, err)
	env := []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"MAIL_STUB_DIR=" + filepath.Join(dir, "state"),
	}
	if mailbox != "" {
		env = append(env, "QA_MAILBOX="+mailbox)
	}
	return &mailBackend{t: t, dir: dir, Runner: sagatest.Runner{
		ModuleDir:  mod,
		ProjectDir: filepath.Join(dir, "project"),
		KVDir:      filepath.Join(dir, "kv"),
		Env:        env,
	}}
}

func newMailBackend(t *testing.T) *mailBackend {
	return newMailBackendWith(t, "questions", "questions  qa  @questions\ngeneral  general  @general\n")
}

func (b *mailBackend) Answer(id, who, text string) error {
	cmd := exec.Command(filepath.Join(b.dir, "bin", "cloche"), "mail", "_answer", id, who, text)
	cmd.Env = append(os.Environ(), b.Env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("answer: %v: %s", err, out)
	}
	return nil
}

func (b *mailBackend) log() string {
	data, err := os.ReadFile(filepath.Join(b.dir, "state", "log"))
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(b.t, err)
	return string(data)
}

func (b *mailBackend) run() string {
	if b.runID == "" {
		return "r1"
	}
	return b.runID
}

func (b *mailBackend) runDir() string { return filepath.Join(b.ProjectDir, ".cloche", "runs", b.run()) }

// runScript runs one mail script for run "r1" and returns the kv after it.
func (b *mailBackend) runScript(script string, kv map[string]string) (map[string]string, string, error) {
	require.NoError(b.t, os.MkdirAll(b.runDir(), 0o755))
	require.NoError(b.t, os.RemoveAll(b.KVDir))
	require.NoError(b.t, os.MkdirAll(b.KVDir, 0o755))
	for k, v := range kv {
		write(b.t, filepath.Join(b.KVDir, k), v)
	}
	cmd := exec.Command("bash", filepath.Join(b.ModuleDir, "scripts", script))
	cmd.Dir = b.startDir
	cmd.Env = append(append(os.Environ(), b.Env...),
		"KV_DIR="+b.KVDir, "CLOCHE_PROJECT_DIR="+b.ProjectDir, "CLOCHE_RUN_ID="+b.run())
	if b.taskID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_TASK_ID="+b.taskID)
	}
	out, err := cmd.CombinedOutput()
	got := map[string]string{}
	entries, rerr := os.ReadDir(b.KVDir)
	require.NoError(b.t, rerr)
	for _, e := range entries {
		got[e.Name()] = string(mustRead(b.t, filepath.Join(b.KVDir, e.Name())))
	}
	return got, string(out), err
}

func (b *mailBackend) post(body string) (map[string]string, string, error) {
	require.NoError(b.t, os.MkdirAll(b.runDir(), 0o755))
	write(b.t, filepath.Join(b.runDir(), "q.json"), body)
	return b.runScript("post.sh", map[string]string{"questions_file": ".cloche/runs/" + b.run() + "/q.json"})
}

func TestMailModulePassesQAConformance(t *testing.T) {
	sagatest.Run(t, func(t *testing.T) sagatest.Backend { return newMailBackend(t) })
}

// The saga module ignores the mailbox value.
func TestSagaModuleIgnoresTheMailboxEnv(t *testing.T) {
	sagatest.Run(t, func(t *testing.T) sagatest.Backend {
		b := newSagaBackend(t)
		b.Env = append(b.Env, "QA_MAILBOX=questions")
		return b
	})
}

// loadBoth loads both qa modules and returns the registry.
func loadBoth(t *testing.T) *module.Registry {
	dir := t.TempDir()
	for _, name := range []string{"saga", "mail"} {
		src, err := filepath.Abs(filepath.Join("..", "..", ".cloche", "modules", name))
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche", "modules"), 0o755))
		require.NoError(t, exec.Command("cp", "-R", src, filepath.Join(dir, ".cloche", "modules", name)).Run())
	}
	write(t, filepath.Join(dir, ".cloche", module.ProjectFile), "module saga { }\nmodule mail { }\n")
	reg, err := module.Load(dir)
	require.NoError(t, err)
	return reg
}

func TestMailModule_SameInterfaceAsSaga(t *testing.T) {
	reg := loadBoth(t)
	mail, saga := reg.Modules["mail"], reg.Modules["saga"]
	require.NotNil(t, mail)
	require.NotNil(t, saga)
	assert.Equal(t, "qa", mail.Interface)
	assert.ElementsMatch(t, []string{"ask", "ask-async", "await-answer", "read-answer"}, mail.Exports)
	assert.ElementsMatch(t, saga.Exports, mail.Exports)
	for _, name := range mail.Exports {
		m, s := mail.Workflows[name].Contract, saga.Workflows[name].Contract
		require.NotNil(t, m, name)
		assert.ElementsMatch(t, s.KV, m.KV, "%s kv", name)
		assert.ElementsMatch(t, s.Out, m.Out, "%s out", name)
	}
}

func TestMailModule_AskWaitsAtAPollStepAndHasNoJudge(t *testing.T) {
	path := filepath.Join("..", "..", ".cloche", "modules", "mail", "qa.cloche")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	wfs, err := dsl.ParseAll(string(src), dsl.WithSourceFile(path))
	require.NoError(t, err)

	wait := wfs["ask"].Steps["wait"]
	require.NotNil(t, wait)
	assert.Equal(t, domain.StepTypePoll, wait.Type)
	assert.NotEmpty(t, wait.Config["interval"])
	assert.NotEmpty(t, wait.Config["timeout"])
	assert.Equal(t, "collect", wireTarget(wfs["ask"], "wait", "answered"))

	for name, wf := range wfs {
		for sn, st := range wf.Steps {
			assert.NotEqual(t, domain.StepTypeAgent, st.Type, "%s step %s is an agent step", name, sn)
			assert.NotContains(t, sn, "judge")
		}
	}
	assert.NoDirExists(t, filepath.Join("..", "..", ".cloche", "modules", "mail", "prompts"))
}

func TestMailModule_WaitPollsUntilEveryQuestionIsAnswered(t *testing.T) {
	b := newMailBackend(t)
	body := `{"title":"T","questions":[{"prompt":"a"},{"prompt":"b"},{"prompt":"c"}]}`
	kv, out, err := b.post(body)
	require.NoError(t, err, out)
	ids := kv["question_ids"]
	require.Equal(t, "m1.1\nm1.2\nm1.3\n", strings.TrimRight(ids, "\n")+"\n")
	require.NoError(t, b.Answer("m1.1", "human", "x"))
	require.NoError(t, b.Answer("m1.3", "human", "x"))
	_, out, err = b.runScript("wait.sh", map[string]string{"question_ids": ids})
	require.NoError(t, err, out)
	assert.NotContains(t, out, "CLOCHE_RESULT")
	assert.Contains(t, out, "m1.2")
	require.NoError(t, b.Answer("m1.2", "human", "x"))
	_, out, err = b.runScript("wait.sh", map[string]string{"question_ids": ids})
	require.NoError(t, err, out)
	assert.Contains(t, out, "CLOCHE_RESULT:answered")
}

// postTwo posts two questions and returns the kv holding their ids.
func postTwo(t *testing.T, b *mailBackend) map[string]string {
	kv, out, err := b.post(`{"title":"T","questions":[{"prompt":"a"},{"prompt":"b"}]}`)
	require.NoError(t, err, out)
	require.Equal(t, "m1.1\nm1.2", strings.TrimSpace(kv["question_ids"]))
	return map[string]string{"question_ids": kv["question_ids"]}
}

func collected(t *testing.T, b *mailBackend, kv map[string]string) []map[string]any {
	kv, out, err := b.runScript("read.sh", kv)
	require.NoError(t, err, out)
	var answers []map[string]any
	require.NoError(t, json.Unmarshal(mustRead(t, filepath.Join(b.ProjectDir, kv["answers_path"])), &answers))
	return answers
}

func TestMailModule_MultiLineAnswerWithIndentedLineDoesNotForgeAnEntry(t *testing.T) {
	b := newMailBackend(t)
	kv := postTwo(t, b)
	text := "first\n  m1.2  fake\nlast"
	require.NoError(t, b.Answer("m1.1", "human", text))
	_, out, err := b.runScript("wait.sh", kv)
	require.NoError(t, err, out)
	assert.NotContains(t, out, "CLOCHE_RESULT:answered")
	assert.Contains(t, out, "m1.2", "m1.2 is still open")
	require.NoError(t, b.Answer("m1.2", "human", "real"))
	answers := collected(t, b, kv)
	require.Len(t, answers, 2)
	assert.Equal(t, text, answers[0]["text"])
	assert.Equal(t, "real", answers[1]["text"])
}

func TestMailModule_AnswerContainingAttachmentsLineIsNotTruncated(t *testing.T) {
	b := newMailBackend(t)
	kv := postTwo(t, b)
	text := "before\nAttachments:\nafter"
	require.NoError(t, b.Answer("m1.1", "human", text))
	require.NoError(t, b.Answer("m1.2", "human", "x"))
	assert.Equal(t, text, collected(t, b, kv)[0]["text"])
}

func TestMailModule_WaitAndCollectAgreeOnWhatAnsweredMeans(t *testing.T) {
	b := newMailBackend(t)
	kv := postTwo(t, b)
	require.NoError(t, b.Answer("m1.1", "human", "x"))
	require.NoError(t, b.Answer("m1.2", "human", ""))
	_, out, err := b.runScript("wait.sh", kv)
	require.NoError(t, err, out)
	assert.NotContains(t, out, "CLOCHE_RESULT:answered")
	assert.Contains(t, out, "m1.2")
	_, out, err = b.runScript("read.sh", kv)
	require.Error(t, err, out)
}

func TestMailModule_AskAndAskAsyncAgreeOnIDs(t *testing.T) {
	b := newMailBackend(t)
	f := filepath.Join(t.TempDir(), "q.json")
	write(t, f, sagatest.QuestionsFileBody)
	async, err := b.AskAsync(f)
	require.NoError(t, err)
	b2 := newMailBackend(t)
	var waited []string
	ids, _, err := b2.Ask(f, func(w []string) error {
		waited = w
		for _, id := range w {
			if err := b2.Answer(id, "human", "y"); err != nil {
				return err
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, async, ids)
	assert.Equal(t, ids, waited)
}

func TestMailModule_PostsAttachmentsNamedInTheQuestionFile(t *testing.T) {
	b := newMailBackend(t)
	for _, f := range []string{"attach/a.txt", "attach/b.txt"} {
		write(t, filepath.Join(b.ProjectDir, f), "content")
	}
	body := `{"title":"T","questions":[{"prompt":"1","attach":"attach/a.txt"},{"prompt":"2","attach":"attach/b.txt"},{"prompt":"3","attach":"attach/a.txt"}]}`
	_, out, err := b.post(body)
	require.NoError(t, err, out)
	log := b.log()
	assert.Contains(t, log, "send @questions --subject T --questions ")
	assert.Equal(t, 1, strings.Count(log, filepath.Join(b.ProjectDir, "attach/a.txt")), "an attachment named twice is sent once")
	assert.Contains(t, log, "--attach "+filepath.Join(b.ProjectDir, "attach/b.txt"))
	posted := string(mustRead(t, filepath.Join(b.dir, "state", "msgs", "m1.json")))
	assert.NotContains(t, posted, "backend")
}

func TestMailModule_PostsEveryAttachmentOfAQuestion(t *testing.T) {
	b := newMailBackend(t)
	for _, f := range []string{"attach/a.txt", "attach/b.txt", "attach/c.txt"} {
		write(t, filepath.Join(b.ProjectDir, f), "content")
	}
	body := `{"title":"T","questions":[{"prompt":"1","attach":["attach/a.txt","attach/b.txt"]},{"prompt":"2","attach":"attach/c.txt"},{"prompt":"3","attach":["attach/a.txt"]},{"prompt":"4","attach":[]}]}`
	_, out, err := b.post(body)
	require.NoError(t, err, out)
	log := b.log()
	for _, f := range []string{"attach/a.txt", "attach/b.txt", "attach/c.txt"} {
		assert.Equal(t, 1, strings.Count(log, "--attach "+filepath.Join(b.ProjectDir, f)), f)
	}
}

func TestMailModule_BadAttachListsPostNothing(t *testing.T) {
	for name, attach := range map[string]string{
		"a number":            `3`,
		"an object":           `{"a":1}`,
		"a list with numbers": `["attach/a.txt",3]`,
		"an empty entry":      `["attach/a.txt",""]`,
		"a missing file":      `["attach/a.txt","attach/gone.txt"]`,
		"one that escapes":    `["attach/a.txt","../outside.txt"]`,
		"two with one name":   `["attach/a.txt","other/a.txt"]`,
	} {
		t.Run(name, func(t *testing.T) {
			b := newMailBackend(t)
			write(t, filepath.Join(b.ProjectDir, "attach/a.txt"), "content")
			write(t, filepath.Join(b.ProjectDir, "other/a.txt"), "different")
			write(t, filepath.Join(b.dir, "outside.txt"), "x")
			_, out, err := b.post(`{"title":"T","questions":[{"prompt":"p","attach":` + attach + `}]}`)
			require.Error(t, err, out)
			assert.NotContains(t, b.log(), "send", "nothing may be posted")
		})
	}
}

func TestMailModule_UnsafeAttachmentsPostNothing(t *testing.T) {
	cases := map[string]func(b *mailBackend) string{
		"missing": func(b *mailBackend) string { return "attach/gone.txt" },
		"absolute": func(b *mailBackend) string {
			write(t, filepath.Join(b.ProjectDir, "abs.txt"), "x")
			return filepath.Join(b.ProjectDir, "abs.txt")
		},
		"escapes the project": func(b *mailBackend) string {
			write(t, filepath.Join(b.dir, "outside.txt"), "x")
			return "../outside.txt"
		},
		"symlink": func(b *mailBackend) string {
			write(t, filepath.Join(b.dir, "secret.txt"), "x")
			require.NoError(t, os.MkdirAll(filepath.Join(b.ProjectDir, "attach"), 0o755))
			require.NoError(t, os.Symlink(filepath.Join(b.dir, "secret.txt"), filepath.Join(b.ProjectDir, "attach", "link.txt")))
			return "attach/link.txt"
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			b := newMailBackend(t)
			path := setup(b)
			_, out, err := b.post(`{"title":"T","questions":[{"prompt":"p","attach":"` + path + `"}]}`)
			require.Error(t, err, out)
			assert.NotContains(t, b.log(), "send", "nothing may be posted")
		})
	}
}

func TestMailModule_MailboxIsPostedTo(t *testing.T) {
	b := newMailBackendWith(t, "other", "questions  qa  @questions\nother  qa  @other, @alias\n")
	_, out, err := b.post(sagatest.QuestionsFileBody)
	require.NoError(t, err, out)
	assert.Contains(t, b.log(), "send @other ")
}

func TestMailModule_BadMailboxFailsBothAsksAndPostsNothing(t *testing.T) {
	const boxes = "questions  qa  @questions\ngeneral  general  @general\n"
	cases := map[string]struct {
		mailbox, boxes string
		want           []string
	}{
		"not named": {"", boxes, []string{"QA_MAILBOX", "bind qa = mail { env.QA_MAILBOX"}},
		"no such":   {"ghost", boxes, []string{`address "@ghost": not found`}},
		"no boxes":  {"ghost", "", []string{`address "@ghost": not found`}},
		"general":   {"general", boxes, []string{`address "@general": a general mailbox takes no question batch`}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b := newMailBackendWith(t, c.mailbox, c.boxes)
			_, out, err := b.post(sagatest.QuestionsFileBody)
			require.Error(t, err, out)
			for _, w := range c.want {
				assert.Contains(t, out, w)
			}
			assert.NoFileExists(t, filepath.Join(b.dir, "state", "msgs", "m1.json"), "nothing may be stored")
		})
	}
}

func TestMailModule_BothAsksRunThePostStep(t *testing.T) {
	path := filepath.Join("..", "..", ".cloche", "modules", "mail", "qa.cloche")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	wfs, err := dsl.ParseAll(string(src), dsl.WithSourceFile(path))
	require.NoError(t, err)
	for _, name := range []string{"ask", "ask-async"} {
		assert.Contains(t, wfs[name].Steps["post"].Config["run"], "scripts/post.sh", name)
	}
}

// A check consumes the message it returns, so an answer read by one poll must
// still be there for the next poll and for the collect step.
func TestMailModule_AnswersReadByEarlierPollsSurviveTheCheckThatConsumedThem(t *testing.T) {
	b := newMailBackend(t)
	kv := postTwo(t, b)
	require.NoError(t, b.Answer("m1.1", "human", "one"))
	_, out, err := b.runScript("wait.sh", kv)
	require.NoError(t, err, out)
	assert.NotContains(t, out, "CLOCHE_RESULT")
	assert.NotContains(t, out, "m1.1")
	require.NoError(t, b.Answer("m1.2", "human", "two"))
	_, out, err = b.runScript("wait.sh", kv)
	require.NoError(t, err, out)
	assert.Contains(t, out, "CLOCHE_RESULT:answered")
	// Both checks have consumed their messages; collect finds nothing new.
	answers := collected(t, b, kv)
	require.Len(t, answers, 2)
	assert.Equal(t, "one", answers[0]["text"])
	assert.Equal(t, "two", answers[1]["text"])
	// And again: collect is repeatable.
	assert.Len(t, collected(t, b, kv), 2)
}

// A later attempt of the same task is a new run with the same task id: an
// answer that arrived (and was consumed) before it started is still found.
func TestMailModule_ALaterAttemptOfTheTaskFindsAnAnswerAlreadyConsumed(t *testing.T) {
	b := newMailBackend(t)
	b.taskID = "task-7"
	kv := postTwo(t, b)
	require.NoError(t, b.Answer("m1.1", "human", "one"))
	require.NoError(t, b.Answer("m1.2", "human", "two"))
	_, out, err := b.runScript("await.sh", kv)
	require.NoError(t, err, out)

	b.runID = "r2"
	got, out, err := b.runScript("await.sh", kv)
	require.NoError(t, err, out)
	assert.Equal(t, "", strings.TrimSpace(got["questions_open"]))
	_, out, err = b.runScript("wait.sh", kv)
	require.NoError(t, err, out)
	assert.Contains(t, out, "CLOCHE_RESULT:answered")
	answers := collected(t, b, kv)
	require.Len(t, answers, 2)
	assert.Equal(t, "two", answers[1]["text"])
}

// Another task's answers are not found: the store is per task.
func TestMailModule_AnswersAreKeptPerTask(t *testing.T) {
	b := newMailBackend(t)
	b.taskID = "task-7"
	kv := postTwo(t, b)
	require.NoError(t, b.Answer("m1.1", "human", "one"))
	_, out, err := b.runScript("await.sh", kv)
	require.NoError(t, err, out)
	b.taskID = "task-8"
	got, out, err := b.runScript("await.sh", kv)
	require.NoError(t, err, out)
	assert.Equal(t, "m1.1\nm1.2", strings.TrimSpace(got["questions_open"]))
}

// A step may not read a message by id or name a mailbox: no script does.
func TestMailModule_NoScriptCallsAHumanOnlyMailCommand(t *testing.T) {
	b := newMailBackend(t)
	kv := postTwo(t, b)
	require.NoError(t, b.Answer("m1.1", "human", "a"))
	require.NoError(t, b.Answer("m1.2", "human", "b"))
	for _, s := range []string{"await.sh", "wait.sh", "read.sh"} {
		_, out, err := b.runScript(s, kv)
		require.NoError(t, err, s+": "+out)
	}
	for _, line := range strings.Split(strings.TrimSpace(b.log()), "\n") {
		f := strings.Fields(line)
		switch f[0] {
		case "boxes", "send", "_answer":
		case "check":
			assert.Equal(t, []string{"check", "--json"}, f, "check names no mailbox")
		default:
			t.Errorf("a step may not call: cloche mail %s", line)
		}
	}
	cmd := exec.Command("git", "grep", "-n", "mail show", "--", ".cloche/modules/mail/scripts")
	cmd.Dir = filepath.Join("..", "..")
	outb, _ := cmd.Output()
	for _, l := range strings.Split(strings.TrimSpace(string(outb)), "\n") {
		if l != "" && !strings.Contains(l, "#") {
			t.Errorf("script calls mail show: %s", l)
		}
	}
}
