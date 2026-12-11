package module_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/module/qaconformance"
)

// stubSaga is a fake saga binary for the qa backend module. State lives in
// $SAGA_STUB_DIR (one file per question); `saga answer` follows the stub's own
// shape: saga answer <id> human|judge <text>.
const stubSaga = `#!/usr/bin/env bash
set -euo pipefail
s="${SAGA_STUB_DIR:?}"; mkdir -p "$s"
echo "$@" >> "$s/log"
case "$1" in
  ask)
    shift; file=""
    while [ $# -gt 0 ]; do case "$1" in --file) file="$2"; shift ;; esac; shift; done
    n=$(jq '.questions | length' "$file"); ids=()
    for i in $(seq "$n"); do
      c=$(( $(cat "$s/next" 2>/dev/null || echo 0) + 1 )); echo "$c" > "$s/next"
      echo '[]' > "$s/Q$c.answers"; ids+=("Q$c")
      jq -r ".questions[$((i - 1))].prompt" "$file" > "$s/Q$c.prompt"
    done
    printf '%s\n' "${ids[@]}" | jq -R . | jq -sc '{batch:"B1",questions:.}' ;;
  show)
    jq -c --arg id "$2" --arg p "$(cat "$s/$2.prompt")" '{id:$id,prompt:$p,status:{state:(if length>0 then "in-force" else "open" end)},answers:.}' "$s/$2.answers" ;;
  answer)
    who="$3"; [ "$who" != judge ] || who=agent
    jq -c --arg k "$who" --arg t "$4" '. + [{author:$k,select:[1],status:null,text:$t}]' "$s/$2.answers" > "$s/$2.tmp" && mv "$s/$2.tmp" "$s/$2.answers" ;;
  *) echo "stub saga: unsupported: $*" >&2; exit 2 ;;
esac
`

const stubClocheKV = `#!/usr/bin/env bash
case "$1" in
  get) [ -e "$KV_DIR/$2" ] || { echo "kv: $2 not set" >&2; exit 1; }; cat "$KV_DIR/$2" ;;
  set) printf '%s' "$3" > "$KV_DIR/$2" ;;
  *) exit 2 ;;
esac
`

type sagaBackend struct {
	qaconformance.Runner
	t   *testing.T
	dir string
}

func newSagaBackend(t *testing.T) *sagaBackend {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	write(t, filepath.Join(bin, "saga"), stubSaga)
	write(t, filepath.Join(bin, "cloche"), stubClocheKV)
	require.NoError(t, os.Chmod(filepath.Join(bin, "saga"), 0o755))
	require.NoError(t, os.Chmod(filepath.Join(bin, "cloche"), 0o755))
	mod, err := filepath.Abs(filepath.Join("..", "..", ".cloche", "modules", "saga"))
	require.NoError(t, err)
	return &sagaBackend{t: t, dir: dir, Runner: qaconformance.Runner{
		ModuleDir:  mod,
		ProjectDir: filepath.Join(dir, "project"),
		KVDir:      filepath.Join(dir, "kv"),
		Env: []string{
			"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"SAGA_STUB_DIR=" + filepath.Join(dir, "state"),
			"SAGA_PROJECT=cloche", "SAGA_FEATURE=cloche/qa-backends",
		},
	}}
}

func (b *sagaBackend) Answer(id, who, text string) error {
	cmd := exec.Command(filepath.Join(b.dir, "bin", "saga"), "answer", id, who, text)
	cmd.Env = append(os.Environ(), b.Env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("saga answer: %v: %s", err, out)
	}
	return nil
}

func TestSagaModulePassesQAConformance(t *testing.T) {
	qaconformance.Run(t, func(t *testing.T) qaconformance.Backend { return newSagaBackend(t) })
}

func TestSagaModule_AskUsesBindProjectAndFileFeature(t *testing.T) {
	b := newSagaBackend(t)
	f := filepath.Join(t.TempDir(), "q.json")
	write(t, f, `{"title":"T","questions":[{"prompt":"one"}],"backend":{"feature":"cloche/from-file"}}`)
	_, err := b.AskAsync(f)
	require.NoError(t, err)
	logged, err := os.ReadFile(filepath.Join(b.dir, "state", "log"))
	require.NoError(t, err)
	assert.Contains(t, string(logged), "ask -p cloche -f cloche/from-file --file ")
}

// runScript runs one saga script for run "r1" and returns the kv after it.
func (b *sagaBackend) runScript(script string, kv map[string]string) (map[string]string, string, error) {
	require.NoError(b.t, os.MkdirAll(b.runDir(), 0o755))
	require.NoError(b.t, os.RemoveAll(b.KVDir))
	require.NoError(b.t, os.MkdirAll(b.KVDir, 0o755))
	for k, v := range kv {
		write(b.t, filepath.Join(b.KVDir, k), v)
	}
	args := strings.Fields(script)
	args[0] = filepath.Join(b.ModuleDir, "scripts", args[0])
	cmd := exec.Command("bash", args...)
	cmd.Env = append(append(os.Environ(), b.Env...),
		"KV_DIR="+b.KVDir, "CLOCHE_PROJECT_DIR="+b.ProjectDir, "CLOCHE_RUN_ID=r1")
	out, err := cmd.CombinedOutput()
	got := map[string]string{}
	entries, rerr := os.ReadDir(b.KVDir)
	require.NoError(b.t, rerr)
	for _, e := range entries {
		data, rerr := os.ReadFile(filepath.Join(b.KVDir, e.Name()))
		require.NoError(b.t, rerr)
		got[e.Name()] = string(data)
	}
	return got, string(out), err
}

func (b *sagaBackend) runDir() string { return filepath.Join(b.ProjectDir, ".cloche", "runs", "r1") }

func TestSagaModule_QuestionsFileMustBeAPlainFileInTheRunDir(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "q.json")
	write(t, outside, qaconformance.QuestionsFileBody)
	cases := map[string]func(t *testing.T, dir string) string{
		"relative escape": func(t *testing.T, dir string) string {
			write(t, filepath.Join(dir, "..", "q.json"), qaconformance.QuestionsFileBody)
			return ".cloche/runs/r1/../q.json"
		},
		"symlinked subdirectory": func(t *testing.T, dir string) string {
			require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(dir, "sub")))
			return ".cloche/runs/r1/sub/q.json"
		},
		"directory": func(t *testing.T, dir string) string {
			require.NoError(t, os.Mkdir(filepath.Join(dir, "q.json"), 0o755))
			return ".cloche/runs/r1/q.json"
		},
		"fifo": func(t *testing.T, dir string) string {
			require.NoError(t, exec.Command("mkfifo", filepath.Join(dir, "q.json")).Run())
			return ".cloche/runs/r1/q.json"
		},
		"dot dot": func(*testing.T, string) string { return ".cloche/runs/r1/.." },
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			b := newSagaBackend(t)
			require.NoError(t, os.MkdirAll(b.runDir(), 0o755))
			// A forged temp_file_dir must not move the boundary.
			_, out, err := b.runScript("ask.sh", map[string]string{
				"questions_file": plant(t, b.runDir()), "temp_file_dir": filepath.Dir(outside)})
			require.Error(t, err, out)
			assert.NoFileExists(t, filepath.Join(b.dir, "state", "log"), "nothing may reach saga")
		})
	}
}

func TestSagaModule_BadQuestionIDsAreRefused(t *testing.T) {
	for _, script := range []string{"await.sh", "wait.sh", "read.sh"} {
		for _, id := range []string{"--server=http://evil", "../x", "a/b", "*"} {
			b := newSagaBackend(t)
			_, out, err := b.runScript(script, map[string]string{"question_ids": id})
			require.Error(t, err, "%s %s", script, id)
			assert.Contains(t, out, "bad question id")
			assert.NoFileExists(t, filepath.Join(b.dir, "state", "log"))
		}
	}
}

// A link to a directory at the answers path is replaced, not moved into.
func TestSagaModule_ReadReplacesASymlinkAtTheAnswersPath(t *testing.T) {
	b := newSagaBackend(t)
	require.NoError(t, os.MkdirAll(b.runDir(), 0o755))
	target := t.TempDir()
	path := filepath.Join(b.runDir(), "answers-Q1.json")
	require.NoError(t, os.Symlink(target, path))
	write(t, filepath.Join(b.dir, "bin", "saga"), "#!/bin/sh\necho '{\"answers\":[{\"author\":\"human\",\"text\":\"x\"}]}'\n")

	kv, out, err := b.runScript("read.sh", map[string]string{"question_ids": "Q1"})
	require.NoError(t, err, out)
	assert.Equal(t, ".cloche/runs/r1/answers-Q1.json", kv["answers_path"])
	info, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular())
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm(), "a container user must be able to read it")
	left, err := os.ReadDir(target)
	require.NoError(t, err)
	assert.Empty(t, left)
	staged, err := filepath.Glob(filepath.Join(b.ProjectDir, ".cloche", "runs", ".saga-answers-*"))
	require.NoError(t, err)
	assert.Empty(t, staged)
}

func TestSagaModule_FilesShip(t *testing.T) {
	dir := filepath.Join("..", "..", ".cloche", "modules", "saga")
	judge, err := os.ReadFile(filepath.Join(dir, "judge.md"))
	require.NoError(t, err)
	for _, want := range []string{"saga guide", "saga search --follow", "saga answer --judge", "saga hold"} {
		assert.Contains(t, string(judge), want)
	}
	_, err = os.Stat(filepath.Join(dir, "asking.md"))
	assert.NoError(t, err)
}

// readRealShape runs read.sh against a saga stub that prints the given JSON
// verbatim for `saga show`, i.e. the shape real Saga emits (string author,
// possibly null status), and returns the one entry of the answers file.
func readRealShape(t *testing.T, showJSON string) (qaconformance.Answer, error) {
	b := newSagaBackend(t)
	fixture := filepath.Join(b.dir, "show.json")
	write(t, fixture, showJSON)
	write(t, filepath.Join(b.dir, "bin", "saga"), "#!/usr/bin/env bash\ncat "+fixture+"\n")
	require.NoError(t, os.Chmod(filepath.Join(b.dir, "bin", "saga"), 0o755))
	got, err := b.Read([]string{"Q1"})
	if err != nil {
		return qaconformance.Answer{}, err
	}
	require.Len(t, got, 1)
	return got[0], nil
}

func TestSagaModule_ReadPrefersHumanOverAgent(t *testing.T) {
	got, err := readRealShape(t, `{"id":"Q1","prompt":"p","answers":[`+
		`{"author":"human","status":null,"text":"human says"},`+
		`{"author":"agent","status":null,"text":"agent says"}]}`)
	require.NoError(t, err)
	assert.Equal(t, qaconformance.Answer{ID: "Q1", Prompt: "p", Selected: []string{}, Text: "human says", Author: "human"}, got)
}

func TestSagaModule_ReadSkipsDeprecatedAndFailsWithoutAnswers(t *testing.T) {
	got, err := readRealShape(t, `{"id":"Q1","answers":[`+
		`{"author":"agent","status":null,"text":"first"},`+
		`{"author":"agent","status":null,"text":"later"},`+
		`{"author":"agent","status":{"state":"deprecated"},"text":"old"}]}`)
	require.NoError(t, err)
	assert.Equal(t, "later", got.Text)
	assert.Equal(t, "agent", got.Author)

	_, err = readRealShape(t, `{"id":"Q1","answers":[]}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no answer")
}

// realShowJSON renders `saga show --json` as real Saga does for a choice
// question: options[] with position/label, and answers whose "select" holds
// 1-based positions. text is omitted from the answer when nil; author is a
// string ("human"), status null.
func realShowJSON(labels []string, sel []int, text *string) string {
	opts := make([]string, 0, len(labels))
	for i, l := range labels {
		opts = append(opts, fmt.Sprintf(`{"position":%d,"label":%q}`, i+1, l))
	}
	selJSON := make([]string, 0, len(sel))
	for _, p := range sel {
		selJSON = append(selJSON, fmt.Sprint(p))
	}
	ans := `{"author":"human","select":[` + strings.Join(selJSON, ",") + `],"status":null`
	if text != nil {
		ans += fmt.Sprintf(`,"text":%q`, *text)
	}
	ans += "}"
	return `{"id":"Q1","status":{"state":"in-force"},"options":[` + strings.Join(opts, ",") + `],"answers":[` + ans + `]}`
}

func TestSagaModule_ReadChoiceAnswerShapes(t *testing.T) {
	str := func(s string) *string { return &s }
	yn := []string{"Yes", "No"}
	cases := []struct {
		name     string
		show     string
		selected []string
		other    string
		text     string
	}{
		{"selection only", realShowJSON(yn, []int{1}, nil), []string{"Yes"}, "", ""},
		{"selection plus text", realShowJSON(yn, []int{1}, str("Go ahead")), []string{"Yes"}, "", "Go ahead"},
		{"text only", realShowJSON(yn, []int{}, str("Maybe later")), []string{}, "", "Maybe later"},
		{"multi select", realShowJSON([]string{"A", "B", "C"}, []int{1, 2}, nil), []string{"A", "B"}, "", ""},
		{"other only", `{"id":"Q1","answers":[{"author":"human","other":"something else"}]}`, []string{}, "something else", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := readRealShape(t, c.show)
			require.NoError(t, err)
			assert.Equal(t, c.selected, got.Selected)
			assert.Equal(t, c.other, got.Other)
			assert.Equal(t, c.text, got.Text)
		})
	}
}

// askFile runs ask.sh on a question file of run r1 and returns the ids it set.
func (b *sagaBackend) askFile(body, task, attempt string, args ...string) (string, string, error) {
	b.Env = append(b.Env, "CLOCHE_TASK_ID="+task, "CLOCHE_ATTEMPT_ID="+attempt)
	require.NoError(b.t, os.MkdirAll(b.runDir(), 0o755))
	write(b.t, filepath.Join(b.runDir(), "q.json"), body)
	kv, out, err := b.runScript("ask.sh "+strings.Join(args, " "), map[string]string{"questions_file": ".cloche/runs/r1/q.json"})
	return strings.Join(strings.Fields(kv["question_ids"]), " "), out, err
}

func TestSagaModule_BadQuestionFilesPostNothing(t *testing.T) {
	const q = `"questions":[{"prompt":"p"}]`
	cases := map[string]struct{ body, want string }{
		"empty":             {"  \n", "is empty"},
		"not JSON":          {"title: T", "not valid JSON"},
		"two values":        {`{"title":"T",` + q + `} {}`, "more than one"},
		"not an object":     {`["p"]`, "not a JSON object"},
		"unknown key":       {`{"title":"T","extra":1,` + q + `}`, `unknown key "extra"`},
		"no title":          {`{` + q + `}`, "missing title"},
		"blank title":       {`{"title":" \t",` + q + `}`, "missing title"},
		"context not text":  {`{"title":"T","context":[],` + q + `}`, "context must be"},
		"backend not a map": {`{"title":"T","backend":"x",` + q + `}`, "backend must be"},
		"no questions":      {`{"title":"T"}`, "no questions"},
		"empty questions":   {`{"title":"T","questions":[]}`, "no questions"},
		"questions a map":   {`{"title":"T","questions":{"prompt":"p"}}`, "questions must be"},
		"null question":     {`{"title":"T","questions":[null]}`, "question 1 is missing a prompt"},
		"blank prompt":      {`{"title":"T","questions":[{"prompt":"p"},{"prompt":" "}]}`, "question 2 is missing a prompt"},
		"unknown in question": {
			`{"title":"T","questions":[{"prompt":"p","hint":"h"}]}`, `question 1: unknown key "hint"`},
		"options a string": {`{"title":"T","questions":[{"prompt":"p","options":"a"}]}`, "options must be"},
		"string option":    {`{"title":"T","questions":[{"prompt":"p","options":["a"]}]}`, "option 1 is missing a label"},
		"no label": {
			`{"title":"T","questions":[{"prompt":"p","options":[{"label":"a"},{}]}]}`, "option 2 is missing a label"},
		"unknown in option": {
			`{"title":"T","questions":[{"prompt":"p","options":[{"label":"a","value":1}]}]}`, `unknown key "value"`},
		"recommended text": {
			`{"title":"T","questions":[{"prompt":"p","options":[{"label":"a","recommended":"yes"}]}]}`, "recommended must be"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b := newSagaBackend(t)
			_, out, err := b.askFile(c.body, "t", "a1", "--reuse")
			require.Error(t, err, out)
			assert.Contains(t, out, c.want)
			assert.NoFileExists(t, filepath.Join(b.dir, "state", "log"), "nothing may reach saga")
		})
	}
}

func TestSagaModule_ReuseIsPerTaskAndOnlyAcrossAttempts(t *testing.T) {
	b := newSagaBackend(t)
	ask := func(task, attempt string, args ...string) string {
		ids, out, err := b.askFile(qaconformance.QuestionsFileBody, task, attempt, args...)
		require.NoError(t, err, out)
		return ids
	}
	assert.Equal(t, "Q1 Q2", ask("t1", "a1", "--reuse"))
	assert.Equal(t, "Q1 Q2", ask("t1", "a2", "--reuse"), "a later attempt reuses")
	assert.Equal(t, "Q3 Q4", ask("t1", "a2", "--reuse"), "asking again in the attempt posts")
	assert.Equal(t, "Q3 Q4", ask("t1", "a3", "--reuse"), "the latest ids are the ones kept")
	assert.Equal(t, "Q5 Q6", ask("t2", "a4", "--reuse"), "another task has its own")
	assert.Equal(t, "Q7 Q8", ask("t1", "a5"), "ask-async always posts")
	records, err := filepath.Glob(filepath.Join(b.ProjectDir, ".cloche", "runs", "saga-asked", "*"))
	require.NoError(t, err)
	assert.Len(t, records, 2, "one record per task, no leftover temp files")
}

func TestSagaModule_JudgeGate(t *testing.T) {
	for value, want := range map[string]string{"": "judge", "on": "judge", "off": "skip"} {
		b := newSagaBackend(t)
		b.Env = append(b.Env, "SAGA_JUDGE="+value)
		_, out, err := b.runScript("judge-gate.sh", nil)
		require.NoError(t, err)
		assert.Equal(t, "CLOCHE_RESULT:"+want+"\n", out, "SAGA_JUDGE=%q", value)
	}
}

func TestSagaModule_JudgePromptKeepsTheRules(t *testing.T) {
	dir := filepath.Join("..", "..", ".cloche", "modules", "saga")
	prompt, err := os.ReadFile(filepath.Join(dir, "prompts", "judge.md"))
	require.NoError(t, err)
	guide, err := os.ReadFile(filepath.Join(dir, "judge.md"))
	require.NoError(t, err)
	assert.Contains(t, string(prompt), strings.TrimSpace(string(guide)))
	for _, want := range []string{
		"Cite your sources.",
		"Never replace a human answer.",
		"When you are unsure, leave the question unanswered.",
		"state that as the answer",
		"permission or approval to do something is left unanswered, unless a prior ruling you can cite",
		"cloche get question_ids",
	} {
		assert.Contains(t, string(prompt), want)
	}
}
