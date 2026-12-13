package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initSagaDocsAttachScenarios) }

// docsStub is the saga stub of these scenarios: it keeps the batch file it was
// asked to post (state/batch.json) and logs every call.
const docsStub = `#!/usr/bin/env bash
set -euo pipefail
s="${SAGA_STUB_DIR:?}"; mkdir -p "$s"
echo "$@" >> "$s/log"
case "$1" in
  ask)
    shift; file=""
    while [ $# -gt 0 ]; do case "$1" in --file) file="$2"; shift ;; esac; shift; done
    cp "$file" "$s/batch.json"
    jq -c '{batch:"B1",questions:[.questions | to_entries[] | "Q\(.key + 1)"]}' "$file" ;;
  *) exit 2 ;;
esac
`

// docsWorld builds a question file as a map, so each scenario changes only the
// part it is about.
type docsWorld struct {
	sagaWorld
	file map[string]any
	res  map[string]string
}

const (
	docsBatchDoc = "docs/batch.md"
	docsQDoc     = "docs/design.md"
	docsAttach   = "attach/diagram.txt"
)

func (w *docsWorld) questions() []any       { return w.file["questions"].([]any) }
func (w *docsWorld) q(i int) map[string]any { return w.questions()[i].(map[string]any) }

func (w *docsWorld) fresh() error {
	if err := w.installStub(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.dir, "bin", "saga"), []byte(docsStub), 0o755); err != nil {
		return err
	}
	w.file = map[string]any{"title": "T", "context": "C", "backend": map[string]any{"feature": "cloche/docsq"}, "questions": []any{
		map[string]any{"prompt": "one"}, map[string]any{"prompt": "two"}}}
	return nil
}

// put sets key on the batch (onQuestion false) or on the first question.
func (w *docsWorld) put(key string, v any, onQuestion bool) {
	if onQuestion {
		w.q(0)[key] = v
	} else {
		w.file[key] = v
	}
}

// valueFor is what each key holds in a well-formed file.
func valueFor(key string, path string) any {
	if key == "docs" {
		return []any{path}
	}
	return path
}

func (w *docsWorld) createFiles(paths ...string) error {
	for _, p := range paths {
		full := filepath.Join(w.dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte("content of "+p), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (w *docsWorld) call(script string) error {
	body, err := json.Marshal(w.file)
	if err != nil {
		return err
	}
	f := filepath.Join(w.runDir(), "questions.json")
	if err := os.WriteFile(f, body, 0o644); err != nil {
		return err
	}
	w.res, err = w.phase("ask.sh", map[string]string{"questions_file": f})
	return err
}

func (w *docsWorld) batch() (map[string]any, error) {
	b, err := os.ReadFile(filepath.Join(w.dir, "state", "batch.json"))
	if err != nil {
		return nil, fmt.Errorf("saga ask was not given a batch: %v", err)
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

func (w *docsWorld) failsWith(want string) error {
	if w.rc == nil {
		return fmt.Errorf("call succeeded, want an error naming %q: %s", want, w.out)
	}
	if !strings.Contains(w.out, want) {
		return fmt.Errorf("error %q does not name %q", w.out, want)
	}
	return nil
}

func initSagaDocsAttachScenarios(ctx *godog.ScenarioContext) {
	w := &docsWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = docsWorld{}
		if err := w.setup(); err != nil {
			return c, err
		}
		return c, w.fresh()
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		os.RemoveAll(w.dir)
		return c, nil
	})

	ctx.Step(`^a docsq question file with "([^"]*)" on the batch and on a question and "([^"]*)" on a question$`,
		func(docs, attach string) error {
			w.put(docs, valueFor(docs, docsBatchDoc), false)
			w.q(0)[docs] = valueFor(docs, docsQDoc)
			w.q(0)[attach] = valueFor(attach, docsAttach)
			return nil
		})
	ctx.Step(`^a docsq question file with "([^"]*)" on the batch and "([^"]*)" on a question$`,
		func(docs, attach string) error {
			w.put(docs, valueFor(docs, docsBatchDoc), false)
			w.q(0)[attach] = valueFor(attach, docsAttach)
			return nil
		})

	ctx.Step(`^the docsq saga stub received the batch docs, the question docs and the attachment in the batch it was asked to post$`,
		func() error {
			if err := w.checkRC(); err != nil {
				return err
			}
			b, err := w.batch()
			if err != nil {
				return err
			}
			q := b["questions"].([]any)[0].(map[string]any)
			if fmt.Sprint(b["docs"]) != fmt.Sprint([]any{docsBatchDoc}) ||
				fmt.Sprint(q["docs"]) != fmt.Sprint([]any{docsQDoc}) || q["attach"] != docsAttach {
				return fmt.Errorf("batch = %v", b)
			}
			return nil
		})
	ctx.Step(`^the docsq saga stub received the docs and the attachment in the batch it was asked to post$`,
		func() error {
			if err := w.checkRC(); err != nil {
				return err
			}
			b, err := w.batch()
			if err != nil {
				return err
			}
			q := b["questions"].([]any)[0].(map[string]any)
			if fmt.Sprint(b["docs"]) != fmt.Sprint([]any{docsBatchDoc}) || q["attach"] != docsAttach {
				return fmt.Errorf("batch = %v", b)
			}
			return nil
		})

	const relMsg = "paths must be relative to the project"

}
