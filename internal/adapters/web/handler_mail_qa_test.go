package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// qaFake is a mail source and answerer that records every write.
type qaFake struct {
	boxes    []domain.Mailbox
	msgs     []domain.MailMessage
	reads    []string
	unreads  []string
	answered map[string][]domain.Answer
	files    map[string]string
}

func (f *qaFake) ListMailboxes(context.Context) ([]domain.Mailbox, error) { return f.boxes, nil }
func (f *qaFake) ListMessages(context.Context, string) ([]domain.MailMessage, error) {
	return f.msgs, nil
}
func (f *qaFake) GetMessage(_ context.Context, id string) (domain.MailMessage, error) {
	for _, m := range f.msgs {
		if m.ID == id {
			return m, nil
		}
	}
	return domain.MailMessage{}, ports.ErrMailNotFound
}
func (f *qaFake) MarkRead(_ context.Context, id string) error {
	f.reads = append(f.reads, id)
	for i := range f.msgs {
		if f.msgs[i].ID == id && f.msgs[i].ReadAt.IsZero() {
			f.msgs[i].ReadAt = time.Now()
		}
	}
	return nil
}
func (f *qaFake) MarkUnread(_ context.Context, id string) error {
	f.unreads = append(f.unreads, id)
	return nil
}
func (f *qaFake) AnswerMessage(_ context.Context, id string, a []domain.Answer) (domain.MailMessage, error) {
	if f.answered == nil {
		f.answered = map[string][]domain.Answer{}
	}
	f.answered[id] = a
	for i := range f.msgs {
		if f.msgs[i].ID == id {
			f.msgs[i].Answers, f.msgs[i].AnsweredAt = a, time.Now()
			return f.msgs[i], nil
		}
	}
	return domain.MailMessage{}, ports.ErrMailNotFound
}

func qaBatchMsg() domain.MailMessage {
	b := domain.QuestionBatch{
		Title: "Agent mail 4: mail block syntax", Context: "The design leaves the *syntax* to this ticket.",
		Docs: []string{"docs/plans/design.md"},
		Questions: []domain.Question{
			{Prompt: "How is the block written?", Detail: "See the **design**.\n\n- one\n- two\n\n![shot](shot.png)", Attach: domain.QuestionAttachments{"mock.html"}, Options: []domain.QuestionOption{
				{Label: "A block", Description: "mail { send = [..] }", Recommended: true},
				{Label: "Two fields", Description: "mail_send and mail_read"},
			}},
			{Prompt: "What does send print?", Options: []domain.QuestionOption{{Label: "The id"}, {Label: "JSON"}}},
		},
	}.WithQuestionIDs("m-1")
	return domain.MailMessage{
		ID: "m-1", Subject: b.Title, SentAt: time.Now().Add(-12 * time.Minute),
		Sender:    domain.Sender{Project: "cloche", Task: "wrapped_cloche-9o2l", Run: "k3fd", Step: "plan"},
		Questions: &b,
		Attachments: []domain.MailAttachment{
			{Name: "shot.png", Ref: "a/shot.png"}, {Name: "mock.html", Ref: "b/mock.html"},
		},
	}
}

func qaSetup(t *testing.T, msgs ...domain.MailMessage) (*Handler, *qaFake) {
	t.Helper()
	f := &qaFake{
		boxes: []domain.Mailbox{
			{Name: "cloche questions", Type: domain.MailboxQA, Addresses: []string{"@cloche-questions"}},
			{Name: "alerts", Type: domain.MailboxGeneral, Addresses: []string{"@alerts"}},
		},
		msgs: msgs,
		files: map[string]string{
			"a/shot.png":  "PNGDATA",
			"b/mock.html": "<html><script>alert(1)</script><p>mock</p></html>",
		},
	}
	h, _ := setupHandler(t)
	WithMailSource(f)(h)
	WithMailAnswerer(f)(h)
	WithMailFiles(func(a domain.MailAttachment) (io.ReadSeekCloser, error) {
		return nopSeekCloser{strings.NewReader(f.files[a.Ref])}, nil
	})(h)
	return h, f
}

func post(h *Handler, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const qaBox = "/mail/cloche%20questions"

func TestMailbox_QAListsOpenAndAnsweredBatches(t *testing.T) {
	open := qaBatchMsg()
	answered := qaBatchMsg()
	answered.ID, answered.Subject = "m-0", "Agent mail 8: missing mailbox"
	answered.SentAt = time.Now().Add(-26 * time.Hour)
	answered.AnsweredAt = time.Now()
	h, f := qaSetup(t, open, answered)
	code, body := getPage(t, h, qaBox)
	require.Equal(t, 200, code)
	assert.Contains(t, body, "Agent mail 4: mail block syntax")
	assert.Contains(t, body, "2 questions")
	assert.Contains(t, body, "Agent mail 8: missing mailbox")
	assert.Contains(t, body, `class="pill p-ok">answered`)
	assert.Contains(t, body, `class="pill p-warn">unread`)
	assert.Contains(t, body, "cloche · wrapped_cloche-9o2l · run k3fd · step plan")
	assert.Contains(t, body, `href="/mail/cloche%20questions/m-1"`)
	assert.NotContains(t, body, "<form", "the list shows no questions")
	assert.NotContains(t, body, "qa-card")
	assert.Contains(t, body, `class="qa-crumb"`)
	assert.Empty(t, f.reads, "listing opens nothing")
	assert.Empty(t, f.unreads)

	code, _ = getPage(t, h, "/mail/nope")
	assert.Equal(t, 404, code)
	code, _ = getPage(t, h, "/mail/alerts")
	assert.Equal(t, 200, code, "a general mailbox is served by the general mailbox page")
	code, _ = getPage(t, h, qaBox+"/nope")
	assert.Equal(t, 404, code)
}

func TestMailbox_OpenBatchShownWhole(t *testing.T) {
	other := qaBatchMsg()
	other.ID, other.Subject = "m-9", "A different batch title"
	h, f := qaSetup(t, qaBatchMsg(), other)
	code, body := getPage(t, h, qaBox+"/m-1")
	require.Equal(t, 200, code)
	assert.NotContains(t, body, "A different batch title")
	assert.Contains(t, body, `<h1 id="qa-title" class="qa-title">Agent mail 4: mail block syntax</h1>`)
	assert.Contains(t, body, `href="/cloche/tasks/wrapped_cloche-9o2l/runs/k3fd"`)
	assert.Contains(t, body, "cloche · wrapped_cloche-9o2l · run k3fd · step plan")
	assert.Contains(t, body, "<em>syntax</em>")
	assert.Contains(t, body, "docs/plans/design.md")
	for _, s := range []string{"How is the block written?", "What does send print?", "A block", "mail { send = [..] }", "Two fields", "The id", "JSON"} {
		assert.Contains(t, body, s)
	}
	assert.Contains(t, body, "<strong>design</strong>")
	assert.Contains(t, body, "<li>one</li>")
	assert.Equal(t, 1, strings.Count(body, `class="pill p-ok">recommended`), "only the recommended option is marked")
	assert.Equal(t, 2, strings.Count(body, `<textarea class="qa-other" rows="4" name="other-`), "one multiline other field per question")
	assert.NotContains(t, body, `id="qa-list"`, "no batch list beside the batch")
	assert.NotContains(t, body, "qa-layout")
	assert.NotContains(t, body, `<input class="qa-other"`)
	assert.Equal(t, 1, strings.Count(body, "Submit answers"))
	assert.Equal(t, 6, strings.Count(body, `type="radio"`), "two options and Other for each question")
	assert.Contains(t, body, `name="sel-m-1.1"`)
	assert.Empty(t, f.reads, "an unanswered batch stays unread when opened")
}

func TestMailbox_BatchBreadcrumbHeaderAndBar(t *testing.T) {
	h, _ := qaSetup(t, qaBatchMsg())
	_, body := getPage(t, h, qaBox+"/m-1")
	crumb := body[strings.Index(body, `class="qa-crumb"`):]
	crumb = crumb[:strings.Index(crumb, "</nav>")]
	assert.Contains(t, crumb, `href="/mail"`)
	assert.Contains(t, crumb, `href="/mail/cloche%20questions"`)
	assert.Contains(t, crumb, `class="pill p-info"`)
	assert.NotContains(t, crumb, `qa-crumb-end`, "no auto-margin element pushes the name away from Mail /")
	assert.Contains(t, crumb, `<span class="mail-addrs">@cloche-questions</span>`)
	assert.Contains(t, body, `<span id="qa-pill" class="pill p-warn">0 of 2 answered</span>`)
	assert.Contains(t, body, "2 questions")
	// Context, then batch docs, before the first card.
	ctx, docs, card := strings.Index(body, `class="qa-context md"`), strings.Index(body, "docs/plans/design.md"), strings.Index(body, `<section class="qa-card`)
	assert.True(t, ctx > 0 && docs > ctx && card > docs)
	// The bar.
	bar := body[strings.Index(body, `id="qa-bar"`):]
	assert.Contains(t, bar, `<span id="qa-count" aria-live="polite">0 of 2 answered</span>`)
	assert.Contains(t, bar, `<span id="qa-open">questions 1 and 2 are open</span>`)
	assert.Contains(t, bar, `<progress id="qa-progress" class="qa-track" max="2" value="0">`)
	assert.NotContains(t, bar, "Mark unread", "an unanswered batch is unread already")
	assert.Contains(t, bar, "Submit answers")
	assert.Contains(t, body, `<script src="/static/mail-qa-progress.js">`)
}

func TestMailbox_FormSubmitsWithoutScripts(t *testing.T) {
	h, _ := qaSetup(t, qaBatchMsg())
	_, body := getPage(t, h, qaBox+"/m-1")
	assert.Contains(t, body, `<form id="qa-form" class="qa-form" method="post" action="`+qaBox+`/m-1/answer">`)
	assert.Contains(t, body, `<button class="btn btn-primary" type="submit">Submit answers</button>`)
	assert.NotContains(t, body, "Mark unread")
	assert.NotContains(t, body, "required")
	assert.NotContains(t, body, "disabled")
}

func TestQABatchView_AnsweredCount(t *testing.T) {
	cases := []struct {
		name      string
		form      *qaForm
		done      int
		openText  string
		firstDone bool
	}{
		{"nothing", nil, 0, "questions 1 and 2 are open", false},
		{"option only", &qaForm{selected: map[string][]string{"m-1.1": {"A block"}}, other: map[string]string{}}, 1, "question 2 is open", true},
		{"note only", &qaForm{selected: map[string][]string{}, other: map[string]string{"m-1.2": "hi"}}, 1, "question 1 is open", false},
		{"both", &qaForm{selected: map[string][]string{"m-1.1": {"A block"}}, other: map[string]string{"m-1.2": "hi"}}, 2, "all answered", true},
		{"blank note", &qaForm{selected: map[string][]string{}, other: map[string]string{"m-1.1": " \n "}}, 0, "questions 1 and 2 are open", false},
	}
	for _, c := range cases {
		v := buildBatchView("box", qaBatchMsg(), c.form, time.Now())
		assert.Equal(t, c.done, v.DoneCount(), c.name)
		assert.Equal(t, c.openText, v.OpenText(), c.name)
		assert.Equal(t, c.firstDone, v.Questions[0].Done, c.name)
		assert.Equal(t, strings.Contains(c.openText, "all"), v.AllDone(), c.name)
	}
	m := qaBatchMsg()
	m.AnsweredAt = time.Now()
	ids := []string{m.Questions.Questions[0].ID, m.Questions.Questions[1].ID}
	opt := m.Questions.Questions[0].Options[0].Label
	for _, c := range []struct {
		name  string
		a     []domain.Answer
		count string
		done  [2]bool
	}{
		{"second skipped", []domain.Answer{{ID: ids[0], Selected: []string{opt}}, {ID: ids[1]}}, "1 of 2 answered", [2]bool{true, false}},
		{"note only", []domain.Answer{{ID: ids[0]}, {ID: ids[1], Other: "hi"}}, "1 of 2 answered", [2]bool{false, true}},
		{"both", []domain.Answer{{ID: ids[0], Selected: []string{opt}}, {ID: ids[1], Other: "hi"}}, "2 of 2 answered", [2]bool{true, true}},
		{"none stored", nil, "0 of 2 answered", [2]bool{false, false}},
	} {
		m.Answers = c.a
		v := buildBatchView("box", m, nil, time.Now())
		assert.Equal(t, c.count, v.CountText(), c.name)
		assert.Equal(t, c.done[0], v.Questions[0].Done, c.name)
		assert.Equal(t, c.done[1], v.Questions[1].Done, c.name)
	}
	assert.Equal(t, "3 of 3 answered", qaBatchView{Questions: make([]qaQuestion, 3), Answered: true}.withAllDone().CountText())
}

func (b qaBatchView) withAllDone() qaBatchView {
	for i := range b.Questions {
		b.Questions[i].Done = true
	}
	return b
}

func TestQAOpenText(t *testing.T) {
	assert.Equal(t, "all answered", qaOpenText(nil))
	assert.Equal(t, "question 3 is open", qaOpenText([]int{3}))
	assert.Equal(t, "questions 1, 2 and 4 are open", qaOpenText([]int{1, 2, 4}))
}

func TestMailbox_CardsPrefilledTickAndColumns(t *testing.T) {
	h, _ := qaSetup(t, qaBatchMsg())
	w := post(h, qaBox+"/m-1/answer", url.Values{"sel-m-1.1": {"A block"}})
	require.Equal(t, http.StatusUnprocessableEntity, w.Code)
	body := w.Body.String()
	assert.Equal(t, 2, strings.Count(body, `<section class="qa-card`))
	assert.Contains(t, body, `<span class="qa-num is-done" data-n="1">✓</span>`)
	assert.Contains(t, body, `<span class="qa-num" data-n="2">2</span>`)
	assert.Contains(t, body, `<h2 class="qa-prompt" id="qp-1">How is the block written?</h2>`)
	assert.Contains(t, body, `<div class="qa-detail md">`)
	assert.Contains(t, body, `<label class="qa-option is-selected">`)
	assert.Contains(t, body, `<label class="qa-lab" for="other-m-1.1">Other answer or notes</label>`)
	// Q1 has an HTML attachment: two columns; Q2 has none: one.
	assert.Contains(t, body, `<div class="qa-cols has-media">`)
	assert.Equal(t, 1, strings.Count(body, `has-media`))
	assert.Equal(t, 1, strings.Count(body, `class="qa-media"`))
	assert.Equal(t, 2, strings.Count(body, `<div class="qa-answer">`))
	assert.True(t, strings.Index(body, `class="qa-media"`) < strings.Index(body, `<div class="qa-answer">`), "media first")
}

func TestMockup_TwoPaneMailboxQAIsGone(t *testing.T) {
	out, err := exec.Command("git", "ls-files", "../../../docs/design/mockups/agent-mail").Output()
	require.NoError(t, err)
	files := string(out)
	assert.Contains(t, files, "qa-batch-layout-c.html")
	if strings.Contains(files, "mailbox-qa.html") {
		b, err := os.ReadFile("../../../docs/design/mockups/agent-mail/mailbox-qa.html")
		require.NoError(t, err)
		assert.NotContains(t, string(b), "qa-layout")
	}
}

func TestMailbox_MarkUnreadAndReadState(t *testing.T) {
	h, f := qaSetup(t, qaBatchMsg())
	w := post(h, qaBox+"/m-1/unread", nil)
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, qaBox, w.Header().Get("Location"))
	assert.Equal(t, []string{"m-1"}, f.unreads)
	assert.Empty(t, f.reads)
}

func TestMailbox_SubmitStoresAnswersInFileShape(t *testing.T) {
	h, f := qaSetup(t, qaBatchMsg())
	w := post(h, qaBox+"/m-1/answer", url.Values{
		"sel-m-1.1": {"A block"}, "other-m-1.1": {"  and a note "}, "sel-m-1.2": {"JSON"},
	})
	require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
	got := f.answered["m-1"]
	require.Len(t, got, 2)
	data, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `[
	 {"id":"m-1.1","prompt":"How is the block written?","selected":["A block"],"other":"and a note","text":"","author":"human"},
	 {"id":"m-1.2","prompt":"What does send print?","selected":["JSON"],"other":"","text":"","author":"human"}]`, string(data))
	back, err := domain.ParseAnswers(data)
	require.NoError(t, err)
	assert.Equal(t, got, back)

	// Once answered, the page is read-only and a second post is refused.
	_, body := getPage(t, h, qaBox+"/m-1")
	assert.NotContains(t, body, "<form method=\"post\" action=\""+qaBox+"/m-1/answer")
	assert.NotContains(t, body, "Submit answers")
	assert.NotContains(t, body, `type="radio"`)
	assert.NotContains(t, body, `name="other-`)
	assert.Contains(t, body, `<div class="qa-option is-selected">`)
	assert.Equal(t, 2, strings.Count(body, `qa-option is-selected`), "the chosen option of each question is highlighted")
	assert.Contains(t, body, "A block")
	assert.Contains(t, body, "and a note")
	assert.Contains(t, body, "JSON")
	assert.Contains(t, body, "How is the block written?")
	w = post(h, qaBox+"/m-1/answer", url.Values{"sel-m-1.1": {"Two fields"}})
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "A block", f.answered["m-1"][0].Selected[0])
}

func TestMailbox_SubmitRefusals(t *testing.T) {
	h, f := qaSetup(t, qaBatchMsg())
	w := post(h, qaBox+"/m-1/answer", url.Values{"sel-m-1.1": {"Not an option"}})
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Contains(t, w.Body.String(), "is not one of its options")
	w = post(h, qaBox+"/m-1/answer", url.Values{})
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Contains(t, w.Body.String(), "is not answered")
	assert.Empty(t, f.answered, "nothing stored")
	// A partial submit is refused and names the unanswered question.
	w = post(h, qaBox+"/m-1/answer", url.Values{"sel-m-1.1": {"A block"}})
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Contains(t, w.Body.String(), `question &#34;What does send print?&#34; is not answered`)
	assert.Empty(t, f.answered, "nothing stored")
	// Whitespace-only other text is not an answer.
	w = post(h, qaBox+"/m-1/answer", url.Values{"sel-m-1.1": {"A block"}, "other-m-1.2": {"   "}})
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Contains(t, w.Body.String(), "is not answered")
	assert.Empty(t, f.answered, "nothing stored")
	// The page keeps what was typed.
	w = post(h, qaBox+"/m-1/answer", url.Values{"other-m-1.2": {"my note"}, "sel-m-1.1": {"bogus"}})
	assert.Contains(t, w.Body.String(), `>my note</textarea>`)
}

func TestMailbox_MarkdownIsSafeAndImagesResolve(t *testing.T) {
	m := qaBatchMsg()
	m.Questions.Questions[0].Detail = "<script>alert(1)</script> ![shot](shot.png)"
	h, _ := qaSetup(t, m)
	_, body := getPage(t, h, qaBox+"/m-1")
	assert.NotContains(t, body, "<script>alert")
	assert.Contains(t, body, `<img src="/mail-files/m-1/shot.png"`)
}

func TestMailbox_HTMLAttachmentIsFramedWithNoScriptsOrNetwork(t *testing.T) {
	h, _ := qaSetup(t, qaBatchMsg())
	_, body := getPage(t, h, qaBox+"/m-1")
	assert.Regexp(t, regexp.MustCompile(`<iframe class="qa-frame" sandbox="" src="/mail-files/m-1/mock.html"`), body)
	assert.NotContains(t, body, "allow-scripts")

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/mail-files/m-1/mock.html", nil))
	require.Equal(t, 200, w.Code)
	assert.Equal(t, "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox; form-action 'none'; frame-ancestors 'self'", w.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/mail-files/m-1/shot.png", nil))
	assert.Equal(t, "PNGDATA", w.Body.String())
	assert.Equal(t, "image/png", w.Header().Get("Content-Type"))

	for _, p := range []string{"/mail-files/m-1/none.png", "/mail-files/zz/shot.png", "/mail-files/m-1/..%2Fx"} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		assert.Equal(t, 404, w.Code, p)
	}
}

func TestMailFileHeaders_OtherTypesNeverRun(t *testing.T) {
	for _, name := range []string{"x.svg", "x.js", "x.txt", "x"} {
		h := mailFileHeaders(name)
		assert.Contains(t, h.Get("Content-Type"), "text/plain", name)
		assert.Contains(t, h.Get("Content-Security-Policy"), "sandbox", name)
		assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
	}
}

func TestMailboxTemplate_NoInlineStyleOrColours(t *testing.T) {
	tpl, err := os.ReadFile("templates/mail_qa.html")
	require.NoError(t, err)
	assert.NotContains(t, string(tpl), "<style")
	assert.NotContains(t, string(tpl), "style=")
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, string(tpl))
	css, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	i := strings.Index(string(css), "/* Mail: Q&A mailbox page */")
	require.True(t, i >= 0)
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, string(css)[i:])
}

// The submitted answers are what the real store keeps, in the shape
// read-answer hands back.
func TestMailbox_AnswersRoundTripThroughTheRealStore(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	require.NoError(t, store.CreateMailbox(ctx, domain.Mailbox{Name: "qa", Type: domain.MailboxQA, Addresses: []string{"@qa"}}))
	batch := domain.QuestionBatch{Title: "T", Questions: []domain.Question{
		{Prompt: "One?", Options: []domain.QuestionOption{{Label: "a"}, {Label: "b"}}},
		{Prompt: "Two?"},
	}}
	sent, err := store.SendMessage(ctx, "@qa", domain.Sender{Human: "ann"}, "T", "", false, &batch)
	require.NoError(t, err)

	h, err := NewHandler(store, store, WithMailSource(store), WithMailAnswerer(store))
	require.NoError(t, err)
	code, _ := getPage(t, h, "/mail/qa/"+sent.ID)
	require.Equal(t, 200, code)
	m, _ := store.GetMessage(ctx, sent.ID)
	assert.False(t, m.Read(), "an unanswered batch stays unread when opened")

	w := post(h, "/mail/qa/"+sent.ID+"/answer", url.Values{"sel-" + sent.ID + ".1": {"b"}, "other-" + sent.ID + ".2": {"free"}})
	require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
	m, err = store.GetMessage(ctx, sent.ID)
	require.NoError(t, err)
	require.True(t, m.Answered())
	assert.True(t, m.Read(), "answering reads it")
	data, _ := json.Marshal(m.Answers)
	assert.JSONEq(t, `[{"id":"`+sent.ID+`.1","prompt":"One?","selected":["b"],"other":"","text":"","author":"human"},
		{"id":"`+sent.ID+`.2","prompt":"Two?","selected":[],"other":"free","text":"","author":"human"}]`, string(data))

	post(h, "/mail/qa/"+sent.ID+"/unread", nil)
	m, _ = store.GetMessage(ctx, sent.ID)
	assert.False(t, m.Read())
}

func (f *qaFake) ReplyToMessage(context.Context, string, domain.Sender, string, string, bool) (domain.MailMessage, error) {
	return domain.MailMessage{}, errors.New("not used")
}
func (f *qaFake) DeleteMailbox(context.Context, string, bool) (ports.DeletedMailbox, error) {
	return ports.DeletedMailbox{}, errors.New("not used")
}
func (f *qaFake) DeleteMessage(context.Context, string) error { return errors.New("not used") }

func (f *qaFake) MailboxSummaries(context.Context) ([]MailboxSummary, error) {
	var out []MailboxSummary
	for _, mb := range f.boxes {
		s := MailboxSummary{Mailbox: mb.Name}
		var newest *domain.MailMessage
		for i := range f.msgs {
			if m := f.msgs[i]; !m.Read() || (m.Questions != nil && !m.Answered()) {
				s.Unread++
			}
			if newest == nil || !f.msgs[i].SentAt.Before(newest.SentAt) {
				newest = &f.msgs[i]
			}
		}
		if newest != nil {
			s.NewestSubject = newest.Subject
		}
		out = append(out, s)
	}
	return out, nil
}

func TestMailFileHeaders_HTMLCSP(t *testing.T) {
	csp := mailFileHeaders("x.html").Get("Content-Security-Policy")
	for _, d := range []string{"default-src 'none'", "style-src 'unsafe-inline'", "img-src data:", "sandbox", "form-action 'none'", "frame-ancestors 'self'"} {
		assert.Contains(t, csp, d)
	}
}

type nopSeekCloser struct{ io.ReadSeeker }

func (nopSeekCloser) Close() error { return nil }

func TestAttachmentKindOf(t *testing.T) {
	for name, want := range map[string]attachmentKind{
		"a.png": kindImage, "a.jpg": kindImage, "A.JPG": kindImage,
		"a.mp4": kindVideo, "a.webm": kindVideo, "a.mp3": kindAudio, "a.WAV": kindAudio,
		"a.html": kindHTML, "a.htm": kindHTML,
		"a.pdf": kindOther, "a.zip": kindOther, "a.svg": kindOther, "a.js": kindOther, "noext": kindOther,
	} {
		assert.Equal(t, want, attachmentKindOf(name), name)
	}
}

// qaMediaMsg is a batch whose question 1 and batch-level files cover every kind.
func qaMediaMsg(answered bool) (domain.MailMessage, map[string]string) {
	m := qaBatchMsg()
	m.Questions.Questions[0].Attach = domain.QuestionAttachments{"clip.mp4"}
	m.Questions.Questions = append(m.Questions.Questions, domain.Question{ID: "m-1.3", Prompt: "Anything else?"})
	m.Attachments = []domain.MailAttachment{
		{Name: "clip.mp4", Ref: "c", Size: 5}, {Name: "pic.jpg", Ref: "p", Size: 5}, {Name: "talk.mp3", Ref: "t", Size: 5},
		{Name: "page.html", Ref: "h", Size: 5}, {Name: "notes.pdf", Ref: "n", Size: 2048}, {Name: "x.svg", Ref: "s", Size: 5},
	}
	if answered {
		m.AnsweredAt = time.Now()
		m.Answers = []domain.Answer{{ID: "m-1.1", Selected: []string{"A block"}, Other: "line one\nline <b>two</b>"}}
	}
	return m, map[string]string{"c": "x", "p": "x", "t": "x", "h": "x", "n": "x", "s": "x"}
}

func TestMailbox_QAAttachmentsRenderByKind(t *testing.T) {
	for _, answered := range []bool{false, true} {
		m, _ := qaMediaMsg(answered)
		h, _ := qaSetup(t, m)
		_, body := getPage(t, h, qaBox+"/m-1")
		assert.Contains(t, body, `<video class="mail-video" controls preload="metadata" src="/mail-files/m-1/clip.mp4">`, answered)
		assert.Contains(t, body, `<img class="mail-img" src="/mail-files/m-1/pic.jpg"`)
		assert.Contains(t, body, `<audio class="mail-audio" controls preload="metadata" src="/mail-files/m-1/talk.mp3">`)
		assert.Contains(t, body, `<iframe class="qa-frame" sandbox="" src="/mail-files/m-1/page.html"`)
		assert.Contains(t, body, `href="/mail-files/m-1/page.html" target="_blank"`)
		assert.Contains(t, body, "Open full size")
		assert.Contains(t, body, `<a class="btn" href="/mail-files/m-1/notes.pdf" download>notes.pdf · 2 KB</a>`)
		assert.Contains(t, body, `<a class="btn" href="/mail-files/m-1/x.svg" download>`, "svg is a download, not an image")
		assert.NotContains(t, body, "allow-scripts")
		assert.NotContains(t, body, "allow-same-origin")
		// Batch files sit in the context panel, before the first question panel.
		ctx, first := strings.Index(body, `qa-context`), strings.Index(body, `<section class="qa-card`)
		require.True(t, ctx >= 0 && first > ctx)
		assert.True(t, strings.Index(body, "talk.mp3") < first, "batch attachments are in the panel above the questions")
		assert.Equal(t, 3, strings.Count(body, `<section class="qa-card`))
		assert.Contains(t, body, `<h2 class="qa-prompt" id="qp-3">Anything else?</h2>`)
		assert.Equal(t, 1, strings.Count(body, `class="qa-media"`), "only the question with a file has a media column")
		assert.Equal(t, 1, strings.Count(body, "Open full size"), "Open full size is only for html")
	}
}

func TestMailbox_QAEveryQuestionHasANotesBox(t *testing.T) {
	m, _ := qaMediaMsg(false)
	h, _ := qaSetup(t, m)
	_, body := getPage(t, h, qaBox+"/m-1")
	assert.Contains(t, body, `<textarea class="qa-other" rows="4" name="other-m-1.3"`, "a question with no options has one too")
	assert.Equal(t, 3, strings.Count(body, "<textarea"))
	assert.Equal(t, 3, strings.Count(body, "Other answer or notes</label>"))
	assert.Contains(t, body, `<label class="qa-lab" for="other-m-1.3">`)
}

func TestMailbox_MultilineNoteIsStoredAndShown(t *testing.T) {
	m, _ := qaMediaMsg(false)
	h, f := qaSetup(t, m)
	w := post(h, qaBox+"/m-1/answer", url.Values{
		"sel-m-1.1": {"A block"}, "other-m-1.1": {"\r\n line one\r\nline two\r\n"}, "other-m-1.2": {"x"}, "other-m-1.3": {"y"}})
	require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
	assert.Equal(t, "line one\nline two", f.answered["m-1"][0].Other)

	m2, _ := qaMediaMsg(true)
	h2, _ := qaSetup(t, m2)
	_, body := getPage(t, h2, qaBox+"/m-1")
	assert.Contains(t, body, `<p class="qa-note">line one
line &lt;b&gt;two&lt;/b&gt;</p>`)
}

func TestMailFile_RangeRequestsSeek(t *testing.T) {
	m := qaBatchMsg()
	m.Attachments = []domain.MailAttachment{{Name: "a.mp4", Ref: "k"}, {Name: "a.webm", Ref: "k"}, {Name: "a.mp3", Ref: "k"}, {Name: "a.wav", Ref: "k"}}
	h, f := qaSetup(t, m)
	f.files["k"] = "0123456789"
	for name, ct := range map[string]string{"a.mp4": "video/mp4", "a.webm": "video/webm", "a.mp3": "audio/mpeg", "a.wav": "audio/wav"} {
		r := httptest.NewRequest("GET", "/mail-files/m-1/"+name, nil)
		r.Header.Set("Range", "bytes=2-5")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, http.StatusPartialContent, w.Code, name)
		assert.Equal(t, "2345", w.Body.String(), name)
		assert.Equal(t, "bytes 2-5/10", w.Header().Get("Content-Range"))
		assert.Equal(t, "bytes", w.Header().Get("Accept-Ranges"))
		assert.Equal(t, ct, w.Header().Get("Content-Type"))
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	}
}

func TestMailFileHeaders_EveryKindIsLockedDown(t *testing.T) {
	for _, name := range []string{"a.png", "a.mp4", "a.webm", "a.mp3", "a.wav", "a.html", "a.svg", "a.bin"} {
		h := mailFileHeaders(name)
		assert.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), name)
		assert.Contains(t, h.Get("Content-Security-Policy"), "default-src 'none'", name)
		if name != "a.html" {
			assert.NotContains(t, h.Get("Content-Type"), "html", name)
		}
	}
	assert.Contains(t, mailFileHeaders("a.mp4").Get("Content-Security-Policy"), "sandbox")
}

// The Q&A rules (including .qa-other's width: 100%) were once swallowed by an
// unclosed @media block, so on desktop widths the notes box fell back to the
// textarea default of 20 columns. Braces must balance and every .qa-other rule
// must sit at the top level of the stylesheet.
func TestStyleCSS_BracesBalancedAndQAOtherTopLevel(t *testing.T) {
	css, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	depth, found := 0, false
	for n, line := range strings.Split(string(css), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ".rd .qa-other") {
			found = true
			assert.Equal(t, 0, depth, "line %d: .qa-other rule nested inside an open block (unclosed @media?)", n+1)
			assert.Contains(t, line, "width: 100%")
		}
		depth += strings.Count(line, "{") - strings.Count(line, "}")
		require.GreaterOrEqual(t, depth, 0, "line %d: unmatched }", n+1)
	}
	assert.True(t, found)
	assert.Equal(t, 0, depth, "unbalanced braces in style.css")
}

// Question prose is sans-serif; ids, files and addresses stay monospace; the
// context line length is capped.
func TestStyleCSS_QAFontsAndProseWidth(t *testing.T) {
	css, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	rule := func(sel string) string {
		for _, line := range strings.Split(string(css), "\n") {
			if strings.HasPrefix(line, ".rd "+sel+" {") {
				return line
			}
		}
		t.Fatalf("no rule for %s", sel)
		return ""
	}
	for _, sel := range []string{".qa-prompt", ".qa-detail", ".qa-option-body", ".qa-other", ".qa-note", ".qa-context"} {
		assert.Contains(t, rule(sel), "var(--font-sans)", sel)
	}
	for _, sel := range []string{".qa-sender", ".mail-addrs"} {
		assert.Contains(t, rule(sel), "var(--font)", sel)
	}
	assert.Contains(t, rule(".qa-context"), "max-width: 70ch")
	assert.Contains(t, rule(".qa-bar"), "position: fixed")
}

func TestQASentText(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		5 * time.Second: "just now", 0: "just now", 3 * time.Minute: "3m ago", 5 * time.Hour: "5h ago", 72 * time.Hour: "3d ago",
	} {
		assert.Equal(t, want, qaSentText(now, now.Add(-d)))
	}
	m := qaBatchMsg()
	m.SentAt = now.Add(-5 * time.Second)
	v := buildBatchView("box", m, nil, now)
	assert.Equal(t, "just now · 2 questions", v.Sent)
	assert.NotContains(t, v.Sent, "now ago")
}

func TestStyleCSS_QAFrameHeightAndNarrowBar(t *testing.T) {
	b, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	css := string(b)
	i := strings.Index(css, ".rd .qa-frame {")
	require.True(t, i >= 0)
	rule := css[i : i+strings.Index(css[i:], "}")]
	assert.NotContains(t, rule, "70vh")
	assert.Contains(t, rule, "height: 360px")
	assert.Contains(t, rule, "max-height: 50vh")
	assert.Contains(t, css, ".rd .qa-prog { flex: 1 1 100%; }")
	j := strings.Index(css, ".rd .qa-frame-box.is-scaled {")
	require.True(t, j >= 0, "scaled mode is keyed on a class the script adds")
	box := css[j : j+strings.Index(css[j:], "}")]
	assert.Contains(t, box, "height: 360px")
	assert.Contains(t, box, "max-height: 50vh")
}

func TestMailMedia_HTMLFrameHasScaleHookOnEveryPage(t *testing.T) {
	hook := `<div class="qa-frame-box"><iframe class="qa-frame" sandbox="" src="/mail-files/`
	script := `<script src="/static/mail-frame-scale.js"></script>`
	m, _ := qaMediaMsg(false)
	h, _ := qaSetup(t, m)
	_, body := getPage(t, h, qaBox+"/m-1")
	assert.Contains(t, body, hook+"m-1/page.html", "batch-level file")
	h1, _ := qaSetup(t, qaBatchMsg())
	_, qbody := getPage(t, h1, qaBox+"/m-1")
	assert.Contains(t, qbody, hook+"m-1/mock.html", "question attachment")
	assert.Contains(t, body, script)
	assert.NotContains(t, body, "is-scaled", "scaled mode is switched on by the script only")
	code, js := get(h, "/static/mail-frame-scale.js")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, js, "is-scaled")
}

// qaHeadParts returns the title row and the meta line of a batch page's header.
func qaHeadParts(t *testing.T, body string) (row, sub string) {
	t.Helper()
	m := regexp.MustCompile(`(?s)<header class="qa-head">(.*?)</header>`).FindStringSubmatch(body)
	require.NotNil(t, m, "header present")
	r := regexp.MustCompile(`(?s)<div class="qa-title-row">(.*?)</div>\s*<div class="qa-sub">(.*?)</div>`).FindStringSubmatch(m[1])
	require.NotNil(t, r, "title row followed by meta line")
	return r[1], r[2]
}

func TestMailbox_AnsweredBatchMarkUnreadInTitleRow(t *testing.T) {
	answered := qaBatchMsg()
	answered.AnsweredAt = time.Now()
	h, _ := qaSetup(t, answered)
	_, body := getPage(t, h, qaBox+"/m-1")
	row, sub := qaHeadParts(t, body)
	h1, form := strings.Index(row, `<h1 id="qa-title"`), strings.Index(row, "<form")
	assert.True(t, h1 >= 0 && form > h1, "title left, Mark unread after it")
	assert.Contains(t, row, `method="post" action="`+qaBox+`/m-1/unread"`)
	assert.Contains(t, row, `<button class="btn" type="submit">Mark unread</button>`)
	assert.NotContains(t, sub, "<form")
	assert.NotContains(t, sub, "<button")
	assert.Contains(t, sub, `id="qa-pill"`)
	assert.Contains(t, sub, "from")

	// Unanswered: no button at all (it is unread until answered); same meta line shape.
	open := qaBatchMsg()
	h2, _ := qaSetup(t, open)
	_, body2 := getPage(t, h2, qaBox+"/m-1")
	row2, sub2 := qaHeadParts(t, body2)
	assert.NotContains(t, row2, "Mark unread")
	assert.NotContains(t, body2, "Mark unread")
	tags := regexp.MustCompile(`<(span|a|form|button)\b`)
	assert.Equal(t, tags.FindAllString(sub2, -1), tags.FindAllString(sub, -1), "meta line has the same elements either way")
}

func TestStyle_QATitleRowKeepsButtonRight(t *testing.T) {
	b, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	css := string(b)
	css = css[strings.Index(css, "/* Mail: Q&A mailbox page */"):]
	rule := func(sel string) string {
		m := regexp.MustCompile(`(?m)^\.rd ` + regexp.QuoteMeta(sel) + ` \{([^}]*)\}`).FindStringSubmatch(css)
		require.NotNil(t, m, sel)
		return m[1]
	}
	row := rule(".qa-title-row")
	assert.Contains(t, row, "display: flex")
	assert.Contains(t, row, "justify-content: space-between")
	assert.Contains(t, row, "align-items: flex-start")
	assert.NotContains(t, row, "align-items: center")
	assert.NotContains(t, row, "flex-wrap")
	assert.Contains(t, rule(".qa-title"), "min-width: 0")
	assert.Contains(t, rule(".qa-title"), "flex: 1 1 auto")
	assert.Contains(t, rule(".qa-unread-form"), "flex: none")
	assert.Contains(t, rule(".qa-unread-form"), "margin: -8px 0 0")
	assert.NotRegexp(t, `margin: [1-9]\d*px`, rule(".qa-unread-form"))
}

func TestMailbox_UnansweredBatchesStayUnreadAndSortFirst(t *testing.T) {
	now := time.Now()
	mk := func(id string, age time.Duration, read, answered bool) domain.MailMessage {
		m := qaBatchMsg()
		m.ID, m.Subject, m.SentAt = id, "batch "+id, now.Add(-age)
		if read {
			m.ReadAt = now
		}
		if answered {
			m.AnsweredAt = now
		}
		return m
	}
	// Newest is answered; the two unanswered ones are older, one already read.
	msgs := []domain.MailMessage{
		mk("old-open", 3*time.Hour, true, false),
		mk("new-done", time.Minute, true, true),
		mk("mid-open", time.Hour, false, false),
		mk("mid-done", 2*time.Hour, false, true),
	}
	rows := buildQARows("qa", msgs, "", now)
	var order []string
	for _, r := range rows {
		order = append(order, r.Title)
	}
	assert.Equal(t, []string{"batch mid-open", "batch old-open", "batch new-done", "batch mid-done"}, order,
		"unanswered first, newest first within each group")
	assert.True(t, rows[0].Unread)
	assert.True(t, rows[1].Unread, "read but unanswered still shows as unread")
	assert.False(t, rows[2].Unread)
	assert.True(t, rows[3].Unread, "answered elsewhere and never opened")

	// Opening an answered, unread batch does mark it read.
	h, f := qaSetup(t, mk("m-1", time.Hour, false, true))
	code, _ := getPage(t, h, qaBox+"/m-1")
	require.Equal(t, 200, code)
	assert.Equal(t, []string{"m-1"}, f.reads)
}

func TestMailbox_QAQuestionShowsEveryAttachmentItNames(t *testing.T) {
	for _, answered := range []bool{false, true} {
		m, _ := qaMediaMsg(answered)
		// Question 1 names three files, one of them twice; question 2 names one.
		m.Questions.Questions[0].Attach = domain.QuestionAttachments{"shots/pic.jpg", "clip.mp4", "pic.jpg", "page.html"}
		m.Questions.Questions[1].Attach = domain.QuestionAttachments{"talk.mp3"}
		h, _ := qaSetup(t, m)
		_, body := getPage(t, h, qaBox+"/m-1")
		cards := strings.Split(body, `<section class="qa-card`)
		require.Len(t, cards, 4, answered)
		one, two := cards[1], cards[2]
		assert.Equal(t, 1, strings.Count(one, `class="qa-media"`), "one media column holds them all")
		pic, clip, page := strings.Index(one, "/mail-files/m-1/pic.jpg"), strings.Index(one, `src="/mail-files/m-1/clip.mp4"`), strings.Index(one, `src="/mail-files/m-1/page.html"`)
		assert.True(t, pic >= 0 && clip > pic && page > clip, "in the order the question names them")
		assert.Equal(t, 1, strings.Count(one, `<img class="mail-img" src="/mail-files/m-1/pic.jpg"`), "a file named twice is shown once")
		assert.Contains(t, two, `src="/mail-files/m-1/talk.mp3"`)
		assert.NotContains(t, two, "clip.mp4")
		// Only the files no question names are left for the context panel.
		assert.Less(t, strings.Index(body, "notes.pdf"), strings.Index(body, `<section class="qa-card`))
		assert.NotContains(t, cards[0], "talk.mp3")
	}
}

func TestMailbox_OtherIsASelectableChoice(t *testing.T) {
	h, _ := qaSetup(t, qaBatchMsg())
	_, body := getPage(t, h, qaBox+"/m-1")
	// One Other radio per question with options, in the same group, last.
	assert.Equal(t, 2, strings.Count(body, `data-qa-other`))
	assert.Contains(t, body, `<input type="radio" name="sel-m-1.1" value="" data-qa-other>`)
	assert.Less(t, strings.Index(body, `value="Two fields"`), strings.Index(body, `name="sel-m-1.1" value="" data-qa-other`))
	assert.NotContains(t, body, `data-qa-other checked`)

	b := *qaBatchMsg().Questions
	// Other with text: no option is selected, the text is the answer.
	as, err := parseAnswers(b, url.Values{
		"sel-m-1.1": {""}, "other-m-1.1": {"neither, use a table"},
		"sel-m-1.2": {"JSON"},
	})
	require.NoError(t, err)
	assert.Empty(t, as[0].Selected)
	assert.Equal(t, "neither, use a table", as[0].Other)
	assert.Equal(t, []string{"JSON"}, as[1].Selected)

	// Other without text is refused, and the form comes back with Other still picked.
	_, err = parseAnswers(b, url.Values{"sel-m-1.1": {""}, "sel-m-1.2": {"JSON"}})
	require.ErrorContains(t, err, "Other is selected")
	w := post(h, qaBox+"/m-1/answer", url.Values{"sel-m-1.1": {""}, "sel-m-1.2": {"JSON"}})
	require.Equal(t, http.StatusUnprocessableEntity, w.Code)
	again := w.Body.String()
	assert.Contains(t, again, "Other is selected")
	assert.Contains(t, again, `<input type="radio" name="sel-m-1.1" value="" data-qa-other checked>`)
	assert.Contains(t, again, `<input type="radio" name="sel-m-1.2" value="JSON" checked>`)
	assert.Contains(t, again, `1 of 2 answered`, "Other without text does not count as answered")
}

func TestMailbox_QuestionWithoutOptionsHasNoOtherChoice(t *testing.T) {
	m := qaBatchMsg()
	m.Questions.Questions = []domain.Question{{ID: "m-1.1", Prompt: "Free text?"}}
	h, _ := qaSetup(t, m)
	_, body := getPage(t, h, qaBox+"/m-1")
	assert.NotContains(t, body, "data-qa-other")
	assert.Contains(t, body, `name="other-m-1.1"`)
}
