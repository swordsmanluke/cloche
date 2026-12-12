package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initSagaRelativeBinScenarios) }

// relStub logs the directory it ran in and the batch it was asked to post.
const relStub = `#!/usr/bin/env bash
set -euo pipefail
s="${SAGA_STUB_DIR:?}"; mkdir -p "$s"
pwd -P >> "$s/cwd"
case "$1" in
  ask)
    shift; file=""
    while [ $# -gt 0 ]; do case "$1" in --file) file="$2"; shift ;; esac; shift; done
    cp "$file" "$s/batch.json"
    jq -c '{batch:"B1",questions:[.questions | to_entries[] | "Q\(.key + 1)"]}' "$file" ;;
  *) exit 2 ;;
esac
`

func initSagaRelativeBinScenarios(ctx *godog.ScenarioContext) {
	w := &sagaWorld{}
	var start string
	var res map[string]string
	var qfile string

	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = sagaWorld{}
		start, qfile, res = "", "", nil
		if err := w.setup(); err != nil {
			return c, err
		}
		// The cloche kv stub only; saga is installed by each scenario.
		return c, os.WriteFile(filepath.Join(w.dir, "bin", "cloche"), []byte(sagaScenarioKV), 0o755)
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		os.RemoveAll(w.dir)
		if start != "" {
			os.RemoveAll(start)
		}
		return c, nil
	})

	newStart := func() error {
		d, err := os.MkdirTemp("", "relsaga-start-")
		if err != nil {
			return err
		}
		start, err = filepath.EvalSymlinks(d)
		return err
	}
	ctx.Step(`^a relsaga start directory holding the saga stub at "([^"]*)", distinct from the project directory$`, func(rel string) error {
		if err := newStart(); err != nil {
			return err
		}
		p := filepath.Join(start, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(relStub), 0o755)
	})
	ctx.Step(`^a relsaga stub on PATH as "([^"]*)", with the project directory distinct from the start directory$`, func(name string) error {
		if err := newStart(); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(w.dir, "bin", name), []byte(relStub), 0o755)
	})
	ctx.Step(`^a relsaga question file with title, context and questions only$`, func() error {
		var err error
		qfile, err = w.writeQuestions("cloche/relbin")
		return err
	})
	ctx.Step(`^a relsaga question file with a doc and an attachment that exist in the project$`, func() error {
		for _, p := range []string{"docs/batch.md", "attach/diagram.txt"} {
			full := filepath.Join(w.dir, p)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
				return err
			}
		}
		qfile = filepath.Join(w.runDir(), "questions.json")
		body := `{"title":"T","context":"C","docs":["docs/batch.md"],"backend":{"feature":"cloche/relbin"},` +
			`"questions":[{"prompt":"one","attach":"attach/diagram.txt"},{"prompt":"two"}]}`
		return os.WriteFile(qfile, []byte(body), 0o644)
	})
	ctx.Step(`^the relsaga step runs "([^"]*)" with SAGA_BIN set to "([^"]*)" from a directory other than the project$`, func(call, bin string) error {
		if call != "ask" {
			return fmt.Errorf("unknown call %q", call)
		}
		if start == "" || start == w.dir {
			return fmt.Errorf("start directory must differ from the project")
		}
		kv := filepath.Join(w.dir, "kv")
		os.RemoveAll(kv)
		if err := os.MkdirAll(kv, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(kv, "questions_file"), []byte(qfile), 0o644); err != nil {
			return err
		}
		cmd := exec.Command("bash", filepath.Join(w.mod(), "scripts", "ask.sh"))
		cmd.Dir = start
		cmd.Env = append(w.env(), "SAGA_BIN="+bin)
		out, err := cmd.CombinedOutput()
		w.out, w.rc = string(out), err
		res = map[string]string{}
		entries, err := os.ReadDir(kv)
		if err != nil {
			return err
		}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(kv, e.Name()))
			if err != nil {
				return err
			}
			res[e.Name()] = string(b)
		}
		return nil
	})
	ctx.Step(`^the relsaga call succeeds and sets "([^"]*)"$`, func(key string) error {
		if w.rc != nil {
			return fmt.Errorf("ask failed: %v: %s", w.rc, w.out)
		}
		if strings.TrimSpace(res[key]) == "" {
			return fmt.Errorf("%s not set: %s", key, w.out)
		}
		return nil
	})
	cwds := func() ([]string, error) {
		b, err := os.ReadFile(filepath.Join(w.dir, "state", "cwd"))
		if err != nil {
			return nil, fmt.Errorf("saga stub was not run: %v (output: %s)", err, w.out)
		}
		return strings.Fields(string(b)), nil
	}
	ctx.Step(`^the relsaga stub was run once$`, func() error {
		c, err := cwds()
		if err != nil {
			return err
		}
		if len(c) != 1 {
			return fmt.Errorf("stub ran %d times", len(c))
		}
		return nil
	})
	ctx.Step(`^the relsaga stub received the doc and the attachment$`, func() error {
		b, err := os.ReadFile(filepath.Join(w.dir, "state", "batch.json"))
		if err != nil {
			return fmt.Errorf("stub got no batch: %v (output: %s)", err, w.out)
		}
		s := string(b)
		if !strings.Contains(s, "docs/batch.md") || !strings.Contains(s, "attach/diagram.txt") {
			return fmt.Errorf("batch = %s", s)
		}
		return nil
	})
	wantCwd := func(label string, want func() string) error {
		c, err := cwds()
		if err != nil {
			return err
		}
		exp, err := filepath.EvalSymlinks(want())
		if err != nil {
			return err
		}
		if c[0] != exp {
			return fmt.Errorf("stub ran in %s, want %s %s", c[0], label, exp)
		}
		return nil
	}
	ctx.Step(`^the relsaga stub ran in the directory the step was started from$`, func() error {
		return wantCwd("the start directory", func() string { return start })
	})
	ctx.Step(`^the relsaga stub ran in the project directory$`, func() error {
		return wantCwd("the project directory", func() string { return w.dir })
	})
}
