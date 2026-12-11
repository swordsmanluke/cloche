// Package qaconformance is the shared conformance suite for qa backend
// modules (docs/modules.md §Questions). A module author points Run at a
// Backend that drives the module's ask / ask-async / await-answer /
// read-answer workflows (embed a Runner) and a way to answer questions through
// the module's own tool.
package qaconformance

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Answer is one entry of the JSON answers file.
type Answer struct {
	ID       string   `json:"id"`
	Prompt   string   `json:"prompt"`
	Selected []string `json:"selected"`
	Other    string   `json:"other"`
	Text     string   `json:"text"`
	Author   string   `json:"author"`
}

// Backend is the module under test.
type Backend interface {
	// Ask runs ask with kv questions_file = file and blocks until it returns,
	// giving out question_ids and the entries of the file at out answers_path.
	// It calls waiting once, with the posted ids, while the ask waits.
	Ask(file string, waiting func(ids []string) error) (ids []string, answers []Answer, err error)
	// AskAsync runs ask-async and returns out question_ids. It must not wait.
	AskAsync(file string) (ids []string, err error)
	// Open runs await-answer with kv question_ids = ids and returns out
	// questions_open. It must not block.
	Open(ids []string) (open []string, err error)
	// Read runs read-answer with kv question_ids = ids and returns the entries
	// of the file at out answers_path. It returns an error when any question
	// has no answer.
	Read(ids []string) ([]Answer, error)
	// Answer records an answer through the backend's own tool, as a human
	// or as a judge (who is "human" or "judge").
	Answer(id, who, text string) error
}

// Check is one named conformance check run against a fresh Backend.
type Check struct {
	Name string
	Fn   func(b Backend, questionsFile string) error
}

// QuestionsFileBody is the question file every check asks with: two questions.
const QuestionsFileBody = `{"title":"T","context":"C","questions":[{"prompt":"one"},{"prompt":"two"}]}`

func equal(what string, got, want []string) error {
	if strings.Join(got, ",") != strings.Join(want, ",") {
		return fmt.Errorf("%s = %v, want %v", what, got, want)
	}
	return nil
}

// sameAnswers checks the entries against one expected text per id, in order.
func sameAnswers(got []Answer, ids, texts []string) error {
	if len(got) != len(ids) {
		return fmt.Errorf("answers file has %d entries, want %d: %+v", len(got), len(ids), got)
	}
	prompts := []string{"one", "two"} // QuestionsFileBody's
	for i, a := range got {
		switch {
		case a.ID != ids[i] || a.Prompt != prompts[i]:
			return fmt.Errorf("entry %d is %q %q, want %q %q", i, a.ID, a.Prompt, ids[i], prompts[i])
		case a.Text != texts[i]:
			return fmt.Errorf("entry %d text = %q, want %q", i, a.Text, texts[i])
		case a.Selected == nil || a.Author == "":
			return fmt.Errorf("entry %d needs a selected list and an author: %+v", i, a)
		}
	}
	return nil
}

// Checks lists the contract: post, open, answer, none open, read, a human
// answer returned beside a judge answer, and the blocking ask.
func Checks() []Check {
	ask := func(b Backend, f string) ([]string, error) {
		ids, err := b.AskAsync(f)
		if err != nil {
			return nil, fmt.Errorf("ask-async: %w", err)
		}
		if len(ids) != 2 {
			return nil, fmt.Errorf("ask-async returned %d ids %v, want one per question (2)", len(ids), ids)
		}
		return ids, nil
	}
	return []Check{
		{"ask-async", func(b Backend, f string) error { _, err := ask(b, f); return err }},
		{"open", func(b Backend, f string) error {
			ids, err := ask(b, f)
			if err != nil {
				return err
			}
			open, err := b.Open(ids)
			if err != nil {
				return err
			}
			return equal("open before any answer", open, ids)
		}},
		{"answer", func(b Backend, f string) error {
			ids, err := ask(b, f)
			if err != nil {
				return err
			}
			if err := b.Answer(ids[0], "human", "yes"); err != nil {
				return err
			}
			open, err := b.Open(ids)
			if err != nil {
				return err
			}
			return equal("open after answering the first", open, ids[1:])
		}},
		{"none-open", func(b Backend, f string) error {
			ids, err := ask(b, f)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if err := b.Answer(id, "human", "yes"); err != nil {
					return err
				}
			}
			open, err := b.Open(ids)
			if err != nil {
				return err
			}
			return equal("open after answering all", open, nil)
		}},
		{"read", func(b Backend, f string) error {
			ids, err := ask(b, f)
			if err != nil {
				return err
			}
			if _, err := b.Read(ids); err == nil {
				return fmt.Errorf("read of unanswered questions must fail")
			}
			if err := b.Answer(ids[0], "human", "use postgres"); err != nil {
				return err
			}
			if _, err := b.Read(ids); err == nil {
				return fmt.Errorf("read must fail while any question is unanswered")
			}
			if err := b.Answer(ids[1], "human", "use go"); err != nil {
				return err
			}
			got, err := b.Read(ids)
			if err != nil {
				return err
			}
			return sameAnswers(got, ids, []string{"use postgres", "use go"})
		}},
		{"human-beside-judge", func(b Backend, f string) error {
			ids, err := ask(b, f)
			if err != nil {
				return err
			}
			// Judge first and human first both: the human answer must win either way.
			for i, order := range [][]string{{"judge", "human"}, {"human", "judge"}} {
				for _, who := range order {
					if err := b.Answer(ids[i], who, who+" says"); err != nil {
						return err
					}
				}
			}
			got, err := b.Read(ids)
			if err != nil {
				return err
			}
			return sameAnswers(got, ids, []string{"human says", "human says"})
		}},
		{"blocking-ask", func(b Backend, f string) error {
			var posted []string
			ids, got, err := b.Ask(f, func(waiting []string) error {
				posted = waiting
				for i, id := range waiting {
					if err := b.Answer(id, "human", fmt.Sprintf("answer %d", i)); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return fmt.Errorf("ask: %w", err)
			}
			if err := equal("question_ids", ids, posted); err != nil {
				return err
			}
			if len(ids) != 2 {
				return fmt.Errorf("ask posted %v, want one per question (2)", ids)
			}
			return sameAnswers(got, ids, []string{"answer 0", "answer 1"})
		}},
	}
}

// RunAll runs every check against a fresh backend from newBackend and returns
// the failures keyed by check name. For callers without a *testing.T.
func RunAll(newBackend func() (Backend, error)) map[string]error {
	fails := map[string]error{}
	dir, err := os.MkdirTemp("", "qa-conformance-")
	if err != nil {
		return map[string]error{"setup": err}
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "questions.json")
	if err := os.WriteFile(file, []byte(QuestionsFileBody), 0o644); err != nil {
		return map[string]error{"setup": err}
	}
	for _, c := range Checks() {
		b, err := newBackend()
		if err == nil {
			err = c.Fn(b, file)
		}
		if cl, ok := b.(interface{ Close() }); ok {
			cl.Close()
		}
		if err != nil {
			fails[c.Name] = err
		}
	}
	return fails
}

// Run is RunAll as subtests.
func Run(t *testing.T, newBackend func(t *testing.T) Backend) {
	t.Helper()
	for _, c := range Checks() {
		t.Run(c.Name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "questions.json")
			if err := os.WriteFile(file, []byte(QuestionsFileBody), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := c.Fn(newBackend(t), file); err != nil {
				t.Fatal(err)
			}
		})
	}
}
