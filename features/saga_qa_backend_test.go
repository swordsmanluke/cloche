package features_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/module/sagatest"
)

func init() { registerScenarios(initSagaQAScenarios) }

// L1 steps run the saga module's scripts directly (the bind's SAGA_PROJECT is
// simulated as an env var) against a stub saga on PATH. The real saga binary
// is never used. The cloche CLI/daemon path is covered by questions_cli.
const sagaScenarioStub = `#!/usr/bin/env bash
set -euo pipefail
s="${SAGA_STUB_DIR:?}"; mkdir -p "$s"
echo "$@" >> "$s/log"
case "$1" in
  ask)
    shift; file=""
    while [ $# -gt 0 ]; do case "$1" in --file) file="$2"; shift ;; esac; shift; done
    n=$(jq '.questions | length' "$file"); ids=()
    for _ in $(seq "$n"); do
      c=$(( $(cat "$s/next" 2>/dev/null || echo 0) + 1 )); echo "$c" > "$s/next"
      echo '[]' > "$s/Q$c.answers"; ids+=("Q$c")
    done
    printf '%s\n' "${ids[@]}" | jq -R . | jq -sc '{batch:"B1",questions:.}' ;;
  show)
    jq -c --arg id "$2" '{id:$id,status:{state:(if length>0 then "in-force" else "open" end)},answers:.}' "$s/$2.answers" ;;
  answer)
    who="$3"; [ "$who" != judge ] || who=agent
    jq -c --arg k "$who" --arg t "$4" '. + [{author:$k,select:[1],status:null,text:$t}]' "$s/$2.answers" > "$s/$2.tmp" && mv "$s/$2.tmp" "$s/$2.answers" ;;
  *) exit 2 ;;
esac
`

const sagaScenarioKV = `#!/usr/bin/env bash
case "$1" in
  get) [ -e "$KV_DIR/$2" ] || exit 1; cat "$KV_DIR/$2" ;;
  set) printf '%s' "$3" > "$KV_DIR/$2" ;;
esac
`

// sagaScenarioRun is the run whose temp directory the scripts use.
const sagaScenarioRun = "scn"

func (w *sagaWorld) runDir() string { return filepath.Join(w.dir, ".cloche", "runs", sagaScenarioRun) }

type sagaWorld struct {
	dir      string
	feature  string
	ids      []string
	out      string
	rc       error
	took     time.Duration
	open     []string
	answer   string
	modules  []string
	section  string
	extraEnv []string
	args     []string
}

func (w *sagaWorld) mod() string {
	d, _ := filepath.Abs(filepath.Join("..", ".cloche", "modules", "saga"))
	return d
}

func (w *sagaWorld) setup() error {
	d, err := os.MkdirTemp("", "saga-scn-")
	if err != nil {
		return err
	}
	w.dir = d
	if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
		return err
	}
	return os.MkdirAll(w.runDir(), 0o755)
}

func (w *sagaWorld) installStub() error {
	for n, body := range map[string]string{"saga": sagaScenarioStub, "cloche": sagaScenarioKV} {
		if err := os.WriteFile(filepath.Join(w.dir, "bin", n), []byte(body), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (w *sagaWorld) installStubBinaries(names ...string) error {
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(w.dir, "bin", n), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (w *sagaWorld) env() []string {
	return append(append(os.Environ(), w.extraEnv...),
		"PATH="+filepath.Join(w.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"SAGA_STUB_DIR="+filepath.Join(w.dir, "state"), "KV_DIR="+filepath.Join(w.dir, "kv"),
		"CLOCHE_MODULE_DIR="+w.mod(), "SAGA_PROJECT=cloche", "TMPDIR="+w.dir,
		"CLOCHE_PROJECT_DIR="+w.dir, "CLOCHE_RUN_ID="+sagaScenarioRun)
}

// phase runs a module script with kv inputs and returns kv outputs.
func (w *sagaWorld) phase(script string, in map[string]string) (map[string]string, error) {
	kv := filepath.Join(w.dir, "kv")
	os.RemoveAll(kv)
	if err := os.MkdirAll(kv, 0o755); err != nil {
		return nil, err
	}
	for k, v := range in {
		if err := os.WriteFile(filepath.Join(kv, k), []byte(v), 0o644); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command("bash", append([]string{filepath.Join(w.mod(), "scripts", script)}, w.args...)...)
	cmd.Env = w.env()
	start := time.Now()
	out, err := cmd.CombinedOutput()
	w.took, w.out, w.rc = time.Since(start), string(out), err
	res := map[string]string{}
	entries, _ := os.ReadDir(kv)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(kv, e.Name()))
		res[e.Name()] = string(b)
	}
	return res, nil
}

func (w *sagaWorld) writeQuestions(feature string) (string, error) {
	f := filepath.Join(w.runDir(), "questions.json")
	body := `{"title":"T","context":"C","questions":[{"prompt":"one"},{"prompt":"two"}]`
	if feature != "" {
		body += `,"backend":{"feature":"` + feature + `"}`
	}
	return f, os.WriteFile(f, []byte(body+"}"), 0o644)
}

func (w *sagaWorld) ask() error {
	if w.feature == "" {
		w.feature = "cloche/qa-backends"
	}
	f, err := w.writeQuestions(w.feature)
	if err != nil {
		return err
	}
	res, _ := w.phase("ask.sh", map[string]string{"questions_file": f})
	if w.rc != nil {
		return fmt.Errorf("ask failed: %v: %s", w.rc, w.out)
	}
	w.ids = strings.Fields(res["question_ids"])
	return nil
}

func (w *sagaWorld) checkRC() error {
	if w.rc != nil {
		return fmt.Errorf("command failed: %v: %s", w.rc, w.out)
	}
	return nil
}

// readEntry is the single entry of the answers file read.sh wrote.
func (w *sagaWorld) readEntry() (sagatest.Answer, error) {
	if err := w.checkRC(); err != nil {
		return sagatest.Answer{}, err
	}
	path, err := os.ReadFile(filepath.Join(w.dir, "kv", "answers_path"))
	if err != nil {
		return sagatest.Answer{}, err
	}
	data, err := os.ReadFile(filepath.Join(w.dir, string(path)))
	if err != nil {
		return sagatest.Answer{}, err
	}
	var entries []sagatest.Answer
	if err := json.Unmarshal(data, &entries); err != nil {
		return sagatest.Answer{}, err
	}
	if len(entries) != 1 {
		return sagatest.Answer{}, fmt.Errorf("want one entry, got %s", data)
	}
	return entries[0], nil
}

func initSagaQAScenarios(ctx *godog.ScenarioContext) {
	w := &sagaWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = sagaWorld{}
		return c, w.setup()
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		os.RemoveAll(w.dir)
		return c, nil
	})
	w.register(ctx)
	ctx.Step(`^I\ run\ "([^"]*)"\ on\ this\ repository$`, func(c string) error {
		if c != "cloche validate" {
			return fmt.Errorf("unsupported command %q", c)
		}
		cmd := exec.Command("go", "run", "./cmd/cloche", "validate")
		cmd.Dir = filepath.Join("..")
		// validate checks that each module's required binaries are on PATH; the
		// stubs satisfy that without needing bd or saga installed.
		if err := w.installStubBinaries("bd", "saga"); err != nil {
			return err
		}
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(w.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		w.out, w.rc = string(out), err
		return nil
	})
}

func (w *sagaWorld) register(ctx *godog.ScenarioContext) {
	ctx.Step(`^a\ project\ with\ "([^"]*)"\ and\ SAGA_PROJECT\ set\ in\ the\ bind\ settings$`, func(bind string) error {
		if bind != "bind qa = saga" {
			return fmt.Errorf("unexpected bind %q", bind)
		}
		return nil // SAGA_PROJECT=cloche is supplied via env(), as the bind's settings would
	})
	ctx.Step(`^a\ stub\ saga\ binary\ on\ PATH$`, w.installStub)
	ctx.Step(`^the\ saga\ scenario\ command\ exits\ 0$`, w.checkRC)
}

// staleReferenceScan lists tracked files under dir (a git checkout) that
// mention the retired saga keys. It scans tracked files only, so untracked
// .gitworktrees/ checkouts (holding old copies of the module) are ignored.
// docs/plans (dated design records of the migration) and the scenarios that
// name the keys are excluded. git grep exits 1 when nothing matches, which is
// the passing case.
func staleReferenceScan(dir string) (string, error) {
	pat := `saga_batch_id|saga_batch_file|saga_outcome|\breframe\b`
	cmd := exec.Command("git", "grep", "-lIE", pat, "--", ".",
		":!docs/plans", ":!**/saga_qa_backend.feature", ":!**/saga_qa_backend_test.go", ":!**/stale_reference_scan_test.go")
	cmd.Dir = dir
	out, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		return "", fmt.Errorf("git grep for stale references: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}
