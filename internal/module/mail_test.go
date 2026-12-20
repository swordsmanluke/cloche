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
// cmd/cloche/mail.go prints (boxes, send, show). State lives in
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
    n=$(( $(cat "$s/next" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$s/next"
    cp "$file" "$s/msgs/m$n.json"
    echo "sent m$n to $addr" ;;
  show)
    f="$s/msgs/$1.json"; [ -e "$f" ] || { echo "no such message: $1" >&2; exit 1; }
    if [ "${2:-}" = --json ]; then
      # What writeMessageJSON prints: {id, answers: [{id, prompt, selected, other, text, author}]}.
      { for i in $(seq "$(jq '.questions | length' "$f")"); do
          a="$s/ans/$1.$i"; [ -e "$a" ] || continue
          jq -n --arg id "$1.$i" --arg prompt "$(jq -r ".questions[$((i - 1))].prompt" "$f")" \
            --arg text "$(tail -n +2 "$a")" --arg by "$(sed -n 1p "$a")" \
            '{id: $id, prompt: $prompt, selected: [], other: "", text: $text, author: $by}'
        done; } | jq -s --arg m "$1" '{id: $m, answers: .}'
      exit 0
    fi
    printf 'ID:      %s\nSubject: %s\nThread:  %s\n' "$1" "$(jq -r .title "$f")" "$1"
    printf '\nQuestions: %s\n' "$(jq -r .title "$f")" ;;
  _answer)
    who="$2"; [ "$who" != judge ] || who=agent
    if [ "$who" = agent ] && [ "$(sed -n 1p "$s/ans/$1" 2>/dev/null)" = human ]; then exit 0; fi
    printf '%s\n%s\n' "$who" "$3" > "$s/ans/$1" ;;
  *) echo "stub cloche: unsupported: mail $cmd" >&2; exit 2 ;;
esac
`

type mailBackend struct {
	sagatest.Runner
	t        *testing.T
	dir      string
	startDir string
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

func (b *mailBackend) runDir() string { return filepath.Join(b.ProjectDir, ".cloche", "runs", "r1") }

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
		"KV_DIR="+b.KVDir, "CLOCHE_PROJECT_DIR="+b.ProjectDir, "CLOCHE_RUN_ID=r1")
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
	return b.runScript("post.sh", map[string]string{"questions_file": ".cloche/runs/r1/q.json"})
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
		"no such":   {"ghost", boxes, []string{`"ghost" does not exist`, "cloche mail create ghost --type qa"}},
		"no boxes":  {"ghost", "", []string{`"ghost" does not exist`, "--type qa"}},
		"general":   {"general", boxes, []string{`"general" is a general mailbox, not a qa mailbox`, "--type qa"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b := newMailBackendWith(t, c.mailbox, c.boxes)
			_, out, err := b.post(sagatest.QuestionsFileBody)
			require.Error(t, err, out)
			for _, w := range c.want {
				assert.Contains(t, out, w)
			}
			assert.NotContains(t, b.log(), "send")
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
