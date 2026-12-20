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
			{Prompt: "How is the block written?", Detail: "See the **design**.\n\n- one\n- two\n\n![shot](shot.png)", Attach: "mock.html", Options: []domain.QuestionOption{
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
	WithMailFiles(func(a domain.MailAttachment) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(f.files[a.Ref])), nil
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
	assert.Contains(t, body, "answered")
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
	h, f := qaSetup(t, qaBatchMsg())
	code, body := getPage(t, h, qaBox+"/m-1")
	require.Equal(t, 200, code)
	assert.Contains(t, body, "Agent mail 4: mail block syntax")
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
	assert.Equal(t, 2, strings.Count(body, `type="text" name="other-`), "one other field per question")
	assert.Equal(t, 1, strings.Count(body, "Submit answers"))
	assert.Equal(t, 4, strings.Count(body, `type="radio"`))
	assert.Contains(t, body, `name="sel-m-1.1"`)
	assert.Equal(t, []string{"m-1"}, f.reads, "opening marks it read once")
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
	assert.NotContains(t, body, `type="text" name="other-`)
	assert.Contains(t, body, "A block; and a note")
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
	assert.Contains(t, w.Body.String(), `value="my note"`)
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
	assert.True(t, m.Read(), "opening marked it read")

	w := post(h, "/mail/qa/"+sent.ID+"/answer", url.Values{"sel-" + sent.ID + ".1": {"b"}, "other-" + sent.ID + ".2": {"free"}})
	require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
	m, err = store.GetMessage(ctx, sent.ID)
	require.NoError(t, err)
	require.True(t, m.Answered())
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
			if !f.msgs[i].Read() {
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
