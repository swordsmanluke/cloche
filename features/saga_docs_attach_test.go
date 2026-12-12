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
	var readme string
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = docsWorld{}
		readme = ""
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
	ctx.Step(`^the files they name exist in the project$`, func() error {
		return w.createFiles(docsBatchDoc, docsQDoc, docsAttach)
	})
	ctx.Step(`^a docsq question file with only title, context and questions$`, func() error { return nil })
	ctx.Step(`^a docsq step calls "([^"]*)"$`, func(call string) error {
		if call != "ask" && call != "ask-async" {
			return fmt.Errorf("unknown call %q", call)
		}
		return w.call(call)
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
	ctx.Step(`^the docsq call posts the questions$`, func() error {
		if err := w.checkRC(); err != nil {
			return err
		}
		if !strings.Contains(w.res["question_ids"], "Q2") {
			return fmt.Errorf("question_ids = %q, want an id per question", w.res["question_ids"])
		}
		return nil
	})
	ctx.Step(`^the docsq call succeeds with "([^"]*)"$`, func(key string) error {
		if err := w.checkRC(); err != nil {
			return err
		}
		if strings.TrimSpace(w.res[key]) == "" {
			return fmt.Errorf("%s not set: %s", key, w.out)
		}
		return nil
	})
	ctx.Step(`^the docsq saga stub received no docs and no attachments$`, func() error {
		b, err := w.batch()
		if err != nil {
			return err
		}
		if _, ok := b["docs"]; ok {
			return fmt.Errorf("batch has docs: %v", b)
		}
		for _, q := range b["questions"].([]any) {
			for _, k := range []string{"docs", "attach"} {
				if _, ok := q.(map[string]any)[k]; ok {
					return fmt.Errorf("question has %s: %v", k, q)
				}
			}
		}
		return nil
	})

	ctx.Step(`^a docsq question file whose batch "([^"]*)" holds a number$`, func(key string) error {
		w.file[key] = 5
		return nil
	})
	ctx.Step(`^a docsq question file whose question "([^"]*)" is a list$`, func(key string) error {
		w.q(0)[key] = []any{docsAttach}
		return w.createFiles(docsAttach)
	})
	ctx.Step(`^the docsq call fails with an error naming "([^"]*)"$`, func(key string) error { return w.failsWith(key) })
	ctx.Step(`^nothing is posted to saga$`, func() error {
		log, err := os.ReadFile(filepath.Join(w.dir, "state", "log"))
		if err == nil && strings.Contains(string(log), "ask") {
			return fmt.Errorf("saga was called: %s", log)
		}
		return nil
	})

	ctx.Step(`^a docsq question file naming a doc and an attachment that are not in the project$`, func() error {
		w.file["docs"] = []any{"docs/gone-doc.md"}
		w.q(0)["attach"] = "attach/gone-attachment.txt"
		return nil
	})
	ctx.Step(`^the docsq call fails with an error naming the missing file$`, func() error {
		return w.failsWith("gone-doc.md")
	})

	ctx.Step(`^a docsq question file whose "([^"]*)" is an absolute path to an existing file$`, func(key string) error {
		if err := w.createFiles("abs.txt"); err != nil {
			return err
		}
		w.q(0)[key] = filepath.Join(w.dir, "abs.txt")
		return nil
	})
	const relMsg = "paths must be relative to the project"
	ctx.Step(`^the docsq call fails with an error saying paths must be relative to the project$`, func() error {
		return w.failsWith(relMsg)
	})
	ctx.Step(`^the same docsq file names "([^"]*)" as a doc$`, func(path string) error {
		delete(w.q(0), "attach")
		w.file["docs"] = []any{path}
		if err := os.WriteFile(filepath.Join(filepath.Dir(w.dir), "outside.md"), []byte("x"), 0o644); err != nil {
			return err
		}
		return w.call("ask")
	})

	ctx.Step(`^a docsq question file whose "([^"]*)" names a symlink to a file outside the project$`, func(key string) error {
		outside, err := os.MkdirTemp("", "docsq-outside-")
		if err != nil {
			return err
		}
		target := filepath.Join(outside, "secret.md")
		if err := os.WriteFile(target, []byte("secret"), 0o644); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(w.dir, "docs"), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(target, filepath.Join(w.dir, "docs", "link.md")); err != nil {
			return err
		}
		w.put(key, valueFor(key, "docs/link.md"), false)
		return nil
	})
	ctx.Step(`^the docsq call fails with an error saying the file must be a regular file$`, func() error {
		return w.failsWith("must be a regular file")
	})

	ctx.Step(`^a person reads the saga module README section "([^"]*)"$`, func(section string) error {
		b, err := os.ReadFile(filepath.Join(w.mod(), "README.md"))
		if err != nil {
			return err
		}
		text := string(b)
		i := strings.Index(text, "\n## "+section+"\n")
		if i < 0 {
			return fmt.Errorf("README has no section %q", section)
		}
		text = text[i+1:]
		if j := strings.Index(text[3:], "\n## "); j >= 0 {
			text = text[:j+3]
		}
		readme = text
		return nil
	})
	ctx.Step(`^it lists "([^"]*)" on the batch and on a question and "([^"]*)" on a question$`, func(docs, attach string) error {
		for _, want := range []string{"`" + docs + "`", "`" + attach + "`", "batch", "question"} {
			if !strings.Contains(readme, want) {
				return fmt.Errorf("section lacks %s", want)
			}
		}
		if !strings.Contains(readme, "docs, questions: [{prompt, detail, options, docs, attach}]") {
			return fmt.Errorf("section's shape does not list docs on the batch and on a question and attach on a question")
		}
		return nil
	})
	ctx.Step(`^it says they are strings, paths relative to the project, and the files must exist$`, func() error {
		for _, want := range []string{"strings", "relative to the project", "must exist"} {
			if !strings.Contains(readme, want) {
				return fmt.Errorf("section lacks %q", want)
			}
		}
		return nil
	})
}
