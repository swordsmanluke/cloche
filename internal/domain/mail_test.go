package domain

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestMailboxType_Parse(t *testing.T) {
	for _, ok := range []string{"general", "qa"} {
		if got, err := ParseMailboxType(ok); err != nil || string(got) != ok {
			t.Errorf("ParseMailboxType(%q) = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", "General", "QA", "other", " qa"} {
		if _, err := ParseMailboxType(bad); err == nil {
			t.Errorf("ParseMailboxType(%q) accepted", bad)
		}
	}
}

func TestSender_Validate(t *testing.T) {
	good := []Sender{
		{Human: "lucas"},
		{Project: "p", Task: "t", Run: "r", Step: "s"},
		{Project: "p", Run: "r", Step: "s"},
	}
	for _, s := range good {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v refused: %v", s, err)
		}
	}
	bad := []Sender{
		{},
		{Human: "lucas", Project: "p", Task: "t", Run: "r", Step: "s"},
		{Human: "lucas", Step: "s"},
		{Project: "p", Run: "r"},
	}
	for _, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v accepted", s)
		}
	}
}

func fullBatch() QuestionBatch {
	return QuestionBatch{
		Title: "T", Context: "ctx", Docs: []string{"d1"},
		Questions: []Question{
			{ID: "m.1", Prompt: "A?", Detail: "det", Options: []QuestionOption{{Label: "x", Description: "dx", Recommended: true}}, Docs: []string{"qd"}, Attach: QuestionAttachments{"f.txt"}},
			{ID: "m.2", Prompt: "B?"},
		},
	}
}

func TestQuestionBatch_ValidateAndRoundTrip(t *testing.T) {
	b := fullBatch()
	if err := b.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var back QuestionBatch
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(b, back) {
		t.Fatalf("round trip: %v\n%+v\n%+v", err, b, back)
	}
	bad := []QuestionBatch{
		{Title: "T"},
		{Questions: []Question{{Prompt: "p"}}},
		{Title: "T", Questions: []Question{{}}},
		{Title: "T", Questions: []Question{{Prompt: "p", Options: []QuestionOption{{}}}}},
	}
	for i, x := range bad {
		if x.Validate() == nil {
			t.Errorf("bad batch %d accepted", i)
		}
	}
}

func TestParseQuestionBatch(t *testing.T) {
	good := `{"title":"T","backend":{"x":1},"questions":[{"prompt":"p","options":[{"label":"a"}],"attach":"f"}]}`
	b, err := ParseQuestionBatch([]byte(good))
	if err != nil || b.Title != "T" || len(b.Questions) != 1 || len(b.Questions[0].Attach) != 1 || b.Questions[0].Attach[0] != "f" {
		t.Fatalf("got %+v, %v", b, err)
	}
	for _, bad := range []string{
		``, `[]`, `{"title":"T"}`, `{"title":"T","questions":[{"prompt":"p","bogus":1}]}`,
		`{"title":"T","questions":[{"id":"x","prompt":"p"}]}`, `{"title":"T","questions":[{"prompt":"p"}]} {}`,
	} {
		if _, err := ParseQuestionBatch([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestWithQuestionIDs(t *testing.T) {
	b := QuestionBatch{Title: "T", Questions: []Question{{Prompt: "a"}, {Prompt: "b"}}}
	got := b.WithQuestionIDs("msg-1")
	if got.Questions[0].ID != "msg-1.1" || got.Questions[1].ID != "msg-1.2" || b.Questions[0].ID != "" {
		t.Fatalf("ids %+v, original %+v", got, b)
	}
}

func TestAnswer_JSONShape(t *testing.T) {
	raw, err := json.Marshal(Answer{ID: "i", Prompt: "p", Text: "t", Author: "a"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(raw, &m)
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"author", "id", "other", "prompt", "selected", "text"}) {
		t.Fatalf("keys %v", keys)
	}
	if s, ok := m["selected"].([]any); !ok || len(s) != 0 {
		t.Fatalf("selected = %v, want []", m["selected"])
	}
}

func TestValidateAnswers(t *testing.T) {
	b := fullBatch()
	good := []Answer{{ID: "m.2", Prompt: "B?", Text: "t", Author: "h"}, {ID: "m.1", Selected: []string{"x"}}}
	got, err := ValidateAnswers(b, good)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ID != "m.1" || got[1].ID != "m.2" || got[0].Prompt != "A?" || got[1].Selected == nil {
		t.Fatalf("got %+v", got)
	}
	bad := map[string][]Answer{
		"unknown":   {{ID: "m.1"}, {ID: "m.2"}, {ID: "zz"}},
		"duplicate": {{ID: "m.1"}, {ID: "m.1"}, {ID: "m.2"}},
		"prompt":    {{ID: "m.1", Prompt: "other?"}, {ID: "m.2"}},
		"missing":   {{ID: "m.1"}},
	}
	for name, as := range bad {
		if _, err := ValidateAnswers(b, as); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestCheckMessageForMailbox(t *testing.T) {
	b := fullBatch()
	if CheckMessageForMailbox(MailboxQA, nil) == nil {
		t.Error("qa with no batch accepted")
	}
	if CheckMessageForMailbox(MailboxGeneral, &b) == nil {
		t.Error("general with batch accepted")
	}
	if CheckMessageForMailbox(MailboxQA, &b) != nil || CheckMessageForMailbox(MailboxGeneral, nil) != nil {
		t.Error("valid pair refused")
	}
}

func TestMailAccess(t *testing.T) {
	cfg := MailConfig{Send: []string{"@alerts", "@other-project"}, Read: []string{"dev-notes"}}
	cases := []struct {
		name   string
		cfg    MailConfig
		action MailAction
		target string
		ok     bool
	}{
		{"read project mailbox, empty block", MailConfig{}, MailRead, "proj", true},
		{"read listed", cfg, MailRead, "dev-notes", true},
		{"read unlisted", cfg, MailRead, "secret", false},
		{"send-only address not readable", cfg, MailRead, "@alerts", false},
		{"send listed", cfg, MailSend, "@alerts", true},
		{"send to another project's mailbox when listed", cfg, MailSend, "@other-project", true},
		{"send unlisted", cfg, MailSend, "@nope", false},
		{"own mailbox not sendable unless listed", cfg, MailSend, "@proj", false},
		{"read-only address not sendable", cfg, MailSend, "dev-notes", false},
		{"@ is optional on both sides", MailConfig{Send: []string{"alerts"}, Read: []string{"@dev-notes"}}, MailSend, "@alerts", true},
		{"@ is optional on read", MailConfig{Read: []string{"@dev-notes"}}, MailRead, "dev-notes", true},
		{"project mailbox by address", MailConfig{}, MailRead, "@proj", true},
		{"unknown action", cfg, MailAction(0), "proj", false},
	}
	for _, c := range cases {
		err := MailAccess("dev", c.cfg, "proj", c.action, c.target)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
	for _, a := range []MailAction{MailSend, MailRead} {
		err := MailAccess("dev", cfg, "proj", a, "zzz")
		if err == nil || !strings.Contains(err.Error(), `"dev"`) || !strings.Contains(err.Error(), "mail block") || !strings.Contains(err.Error(), "zzz") {
			t.Errorf("%v refusal = %v", a, err)
		}
	}
}

func TestSearchMailMatchesSubjectAndBodyCaseInsensitively(t *testing.T) {
	msgs := []MailMessage{
		{ID: "a", Subject: "Deploy window", Body: "Friday evening"},
		{ID: "b", Subject: "Lunch", Body: "pizza"},
	}
	if hits := SearchMail(msgs, "FRIDAY"); len(hits) != 1 || hits[0].Message.ID != "a" {
		t.Fatalf("body search = %+v", hits)
	}
	if hits := SearchMail(msgs, "deploy"); len(hits) != 1 {
		t.Fatalf("subject search = %+v", hits)
	}
	if hits := SearchMail(msgs, ""); len(hits) != 0 {
		t.Fatalf("empty query = %+v", hits)
	}
}

func TestSearchMailIgnoresAttachmentContents(t *testing.T) {
	// Attach names a file; only the prompt is text. The file's contents are not
	// available to the matcher, and the file name is not searched either.
	msgs := []MailMessage{{ID: "a", Subject: "s", Questions: &QuestionBatch{Title: "t",
		Questions: []Question{{ID: "q1", Prompt: "which?", Attach: QuestionAttachments{"diagram.png"}}}}}}
	if hits := SearchMail(msgs, "diagram"); len(hits) != 0 {
		t.Fatalf("attachment matched: %+v", hits)
	}
}

func TestSearchMailFindsThreadByReplyText(t *testing.T) {
	msgs := []MailMessage{
		{ID: "a", Thread: "a", Subject: "Question", Body: "ok?", ReplyID: "b"},
		{ID: "b", Thread: "a", Subject: "Re: Question", Body: "approved by ops"},
		{ID: "c", Thread: "c", Subject: "Other"},
	}
	hits := SearchMail(msgs, "approved")
	if len(hits) != 1 || hits[0].Message.ID != "a" || len(hits[0].Replies) != 1 || hits[0].Replies[0].ID != "b" {
		t.Fatalf("hits = %+v", hits)
	}
}

func TestSearchMailMatchesQuestionAndAnswerText(t *testing.T) {
	msgs := []MailMessage{{ID: "a", Subject: "s",
		Questions: &QuestionBatch{Title: "t", Questions: []Question{{ID: "q1", Prompt: "Which database?"}}},
		Answers:   []Answer{{ID: "q1", Selected: []string{"postgres"}, Text: "because of jsonb"}}}}
	for _, q := range []string{"database", "jsonb", "postgres", "database jsonb"} {
		hits := SearchMail(msgs, q)
		if len(hits) != 1 || len(hits[0].Message.Answers) != 1 {
			t.Errorf("query %q: hits = %+v", q, hits)
		}
	}
	if hits := SearchMail(msgs, "mysql"); len(hits) != 0 {
		t.Errorf("unexpected hit %+v", hits)
	}
}

func TestReadableMailboxesAgreeWithMailAccess(t *testing.T) {
	cfg := MailConfig{Read: []string{"@notes", "proj", "other"}, Declared: true}
	got := ReadableMailboxes(cfg, "@proj")
	want := []string{"proj", "notes", "other"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i, n := range want {
		if got[i] != n {
			t.Fatalf("got %v want %v", got, want)
		}
		if err := MailAccess("wf", cfg, "@proj", MailRead, n); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

func TestMailbox_Validate_ReservedNames(t *testing.T) {
	for _, name := range []string{"new", "new-mailbox"} {
		err := Mailbox{Name: name, Type: MailboxGeneral, Addresses: []string{"@x"}}.Validate()
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("%q: want a reserved-name error naming it, got %v", name, err)
		}
	}
	for _, name := range []string{"news", "new-mail", "inbox"} {
		if err := (Mailbox{Name: name, Type: MailboxGeneral, Addresses: []string{"@x"}}).Validate(); err != nil {
			t.Errorf("%q: unexpected error %v", name, err)
		}
	}
}

func TestMailMessage_AwaitingReply(t *testing.T) {
	qa := &QuestionBatch{}
	answered := time.Now()
	tests := []struct {
		name string
		m    MailMessage
		want bool
	}{
		{"general expects, no reply", MailMessage{ExpectsReply: true}, true},
		{"general expects, replied", MailMessage{ExpectsReply: true, ReplyID: "m-2"}, false},
		{"qa expects, unanswered", MailMessage{ExpectsReply: true, Questions: qa}, true},
		{"qa expects, answered", MailMessage{ExpectsReply: true, Questions: qa, AnsweredAt: answered}, false},
		{"not expecting", MailMessage{}, false},
		{"qa not expecting, unanswered", MailMessage{Questions: qa}, false},
	}
	for _, tc := range tests {
		if got := tc.m.AwaitingReply(); got != tc.want {
			t.Errorf("%s: AwaitingReply = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A question's "attach" is one string or a list of strings; one file is
// written back as a string, so a batch stored before lists existed reads and
// writes unchanged.
func TestQuestionAttachmentsJSON(t *testing.T) {
	for in, want := range map[string]string{
		`{"prompt":"p","attach":"a.png"}`:           `{"prompt":"p","attach":"a.png"}`,
		`{"prompt":"p","attach":["a.png"]}`:         `{"prompt":"p","attach":"a.png"}`,
		`{"prompt":"p","attach":["a.png","b.mp4"]}`: `{"prompt":"p","attach":["a.png","b.mp4"]}`,
		`{"prompt":"p","attach":[]}`:                `{"prompt":"p"}`,
		`{"prompt":"p","attach":""}`:                `{"prompt":"p"}`,
		`{"prompt":"p","attach":null}`:              `{"prompt":"p"}`,
		`{"prompt":"p"}`:                            `{"prompt":"p"}`,
	} {
		var q Question
		if err := json.Unmarshal([]byte(in), &q); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		out, err := json.Marshal(q)
		if err != nil || string(out) != want {
			t.Errorf("%s: wrote %s, %v; want %s", in, out, err, want)
		}
	}
	b, err := ParseQuestionBatch([]byte(`{"title":"T","questions":[{"prompt":"p","attach":["a.png","b.mp4"]}]}`))
	if err != nil || len(b.Questions[0].Attach) != 2 || b.Questions[0].Attach[1] != "b.mp4" {
		t.Fatalf("got %+v, %v", b, err)
	}
	for _, bad := range []string{
		`{"title":"T","questions":[{"prompt":"p","attach":3}]}`,
		`{"title":"T","questions":[{"prompt":"p","attach":["a",3]}]}`,
		`{"title":"T","questions":[{"prompt":"p","attach":{"a":1}}]}`,
		`{"title":"T","questions":[{"prompt":"p","attach":["a",""]}]}`,
	} {
		if _, err := ParseQuestionBatch([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
