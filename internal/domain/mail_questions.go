package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// QuestionOption is one choice offered with a question.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// QuestionAttachments is the files a question attaches, in order. In JSON it
// is one string or a list of strings: one file is written as a string, as it
// was when a question took a single attachment, and several as a list.
type QuestionAttachments []string

// MarshalJSON writes one file as a string and several as a list.
func (a QuestionAttachments) MarshalJSON() ([]byte, error) {
	if len(a) == 1 {
		return json.Marshal(a[0])
	}
	return json.Marshal([]string(a))
}

// UnmarshalJSON reads a string or a list of strings.
func (a *QuestionAttachments) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*a = nil
		return nil
	}
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*a = nil
		if one != "" {
			*a = QuestionAttachments{one}
		}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return fmt.Errorf("attach must be a string or a list of strings")
	}
	*a = many
	return nil
}

// Question is one question of a batch. ID is empty in a question file and is
// assigned when the batch is stored.
type Question struct {
	ID      string              `json:"id,omitempty"`
	Prompt  string              `json:"prompt"`
	Detail  string              `json:"detail,omitempty"`
	Options []QuestionOption    `json:"options,omitempty"`
	Docs    []string            `json:"docs,omitempty"`
	Attach  QuestionAttachments `json:"attach,omitempty"`
}

// QuestionBatch is the batch the qa interface defines (docs/modules.md,
// "Asking questions"). Attachments and docs are carried as data only.
type QuestionBatch struct {
	Title     string     `json:"title"`
	Context   string     `json:"context,omitempty"`
	Docs      []string   `json:"docs,omitempty"`
	Questions []Question `json:"questions"`
}

// Answer has the shape of an entry in the answers file.
type Answer struct {
	ID       string   `json:"id"`
	Prompt   string   `json:"prompt"`
	Selected []string `json:"selected"`
	Other    string   `json:"other"`
	Text     string   `json:"text"`
	Author   string   `json:"author"`
}

// MarshalJSON writes "selected" as [] rather than null when unused.
func (a Answer) MarshalJSON() ([]byte, error) {
	type plain Answer
	if a.Selected == nil {
		a.Selected = []string{}
	}
	return json.Marshal(plain(a))
}

// Validate checks the batch is one a backend would accept: a title, at least
// one question, a prompt in each, a label on every option and no empty
// attachment name.
func (b QuestionBatch) Validate() error {
	if b.Title == "" {
		return fmt.Errorf("question batch needs a title")
	}
	if len(b.Questions) == 0 {
		return fmt.Errorf("question batch needs at least one question")
	}
	for i, q := range b.Questions {
		if q.Prompt == "" {
			return fmt.Errorf("question %d needs a prompt", i+1)
		}
		for j, o := range q.Options {
			if o.Label == "" {
				return fmt.Errorf("question %d option %d needs a label", i+1, j+1)
			}
		}
		for _, a := range q.Attach {
			if a == "" {
				return fmt.Errorf("question %d has an empty attach entry", i+1)
			}
		}
	}
	return nil
}

// ParseQuestionBatch reads the question-file format: JSON with no keys other
// than the documented ones. "backend" is opaque to cloche and dropped.
func ParseQuestionBatch(data []byte) (QuestionBatch, error) {
	var file struct {
		QuestionBatch
		Backend json.RawMessage `json:"backend"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return QuestionBatch{}, fmt.Errorf("question file: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return QuestionBatch{}, fmt.Errorf("question file: unexpected data after the JSON object")
	}
	b := file.QuestionBatch
	for i, q := range b.Questions {
		if q.ID != "" {
			return QuestionBatch{}, fmt.Errorf("question %d: ids are assigned by the daemon", i+1)
		}
	}
	if err := b.Validate(); err != nil {
		return QuestionBatch{}, err
	}
	return b, nil
}

// ParseAnswers reads an answers file: a JSON list of answers.
func ParseAnswers(data []byte) ([]Answer, error) {
	var as []Answer
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&as); err != nil {
		return nil, fmt.Errorf("answers file: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("answers file: unexpected data after the JSON list")
	}
	return as, nil
}

// WithQuestionIDs returns a copy of the batch whose questions are numbered
// "<messageID>.<n>", n from 1, in order.
func (b QuestionBatch) WithQuestionIDs(messageID string) QuestionBatch {
	out := b
	out.Questions = make([]Question, len(b.Questions))
	for i, q := range b.Questions {
		q.ID = fmt.Sprintf("%s.%d", messageID, i+1)
		out.Questions[i] = q
	}
	return out
}

// ValidateAnswers checks the answers against the batch: every question is
// answered exactly once, by a known id, with a prompt that matches (an empty
// prompt is filled in). It returns them in question (id) order.
func ValidateAnswers(b QuestionBatch, answers []Answer) ([]Answer, error) {
	pos := make(map[string]int, len(b.Questions))
	for i, q := range b.Questions {
		pos[q.ID] = i
	}
	out := make([]Answer, 0, len(answers))
	seen := map[string]bool{}
	for _, a := range answers {
		i, ok := pos[a.ID]
		if !ok {
			return nil, fmt.Errorf("answer for unknown question id %q", a.ID)
		}
		if seen[a.ID] {
			return nil, fmt.Errorf("question %q is answered twice", a.ID)
		}
		seen[a.ID] = true
		want := b.Questions[i].Prompt
		if a.Prompt == "" {
			a.Prompt = want
		} else if a.Prompt != want {
			return nil, fmt.Errorf("answer %q: prompt does not match the question", a.ID)
		}
		if a.Selected == nil {
			a.Selected = []string{}
		}
		out = append(out, a)
	}
	for _, q := range b.Questions {
		if !seen[q.ID] {
			return nil, fmt.Errorf("question %q has no answer", q.ID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return pos[out[i].ID] < pos[out[j].ID] })
	return out, nil
}

// CheckMessageForMailbox enforces strict types: a qa mailbox needs a question
// batch and a general mailbox refuses one.
func CheckMessageForMailbox(t MailboxType, b *QuestionBatch) error {
	switch {
	case t == MailboxQA && b == nil:
		return fmt.Errorf("a qa mailbox needs a question batch")
	case t == MailboxGeneral && b != nil:
		return fmt.Errorf("a general mailbox does not take a question batch")
	}
	return nil
}

// AnswerDelivery is the subject and body of the message that carries a
// question batch's answers back to the task that asked. The answers
// themselves travel in structured form (the answers-file format) on the
// delivered message; the body is a readable summary.
func AnswerDelivery(q MailMessage) (subject, body string) {
	subject = "Answers: " + q.Subject
	var sb strings.Builder
	for _, a := range q.Answers {
		fmt.Fprintf(&sb, "%s\n", a.Prompt)
		if len(a.Selected) > 0 {
			fmt.Fprintf(&sb, "  selected: %s\n", strings.Join(a.Selected, ", "))
		}
		if a.Other != "" {
			fmt.Fprintf(&sb, "  other: %s\n", a.Other)
		}
		if a.Text != "" {
			fmt.Fprintf(&sb, "  text: %s\n", a.Text)
		}
	}
	return subject, sb.String()
}
