package web

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// fakeMail is an in-memory mail source with real read, unread, reply and
// delete semantics. It records the mutating calls.
type fakeMail struct {
	boxes []domain.Mailbox
	msgs  map[string][]domain.MailMessage
	calls []string
	seq   int
	spy   *mailSpy // optional: records calls
}

func (f *fakeMail) ListMailboxes(context.Context) ([]domain.Mailbox, error) { return f.boxes, nil }
func (f *fakeMail) ListMessages(_ context.Context, name string) ([]domain.MailMessage, error) {
	if f.spy != nil {
		f.spy.listMessages++
	}
	return append([]domain.MailMessage(nil), f.msgs[name]...), nil
}

func (f *fakeMail) find(id string) (string, int) {
	for box, ms := range f.msgs {
		for i, m := range ms {
			if m.ID == id {
				return box, i
			}
		}
	}
	return "", -1
}

func (f *fakeMail) MarkRead(_ context.Context, id string) error {
	f.calls = append(f.calls, "read:"+id)
	box, i := f.find(id)
	if i < 0 {
		return ports.ErrMailNotFound
	}
	if f.msgs[box][i].ReadAt.IsZero() {
		f.msgs[box][i].ReadAt = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	}
	return nil
}

func (f *fakeMail) MarkUnread(_ context.Context, id string) error {
	f.calls = append(f.calls, "unread:"+id)
	box, i := f.find(id)
	if i < 0 {
		return ports.ErrMailNotFound
	}
	f.msgs[box][i].ReadAt = time.Time{}
	return nil
}

func (f *fakeMail) ReplyToMessage(_ context.Context, to string, sender domain.Sender, subject, body string, expects bool) (domain.MailMessage, error) {
	f.calls = append(f.calls, "reply:"+to+":"+subject+":"+body)
	box, i := f.find(to)
	if i < 0 {
		return domain.MailMessage{}, ports.ErrMailNotFound
	}
	if f.msgs[box][i].ReplyID != "" {
		return domain.MailMessage{}, fmt.Errorf("message %q: %w", to, ports.ErrMailAlreadyReplied)
	}
	f.seq++
	m := domain.MailMessage{ID: fmt.Sprintf("r%d", f.seq), Thread: f.msgs[box][i].Thread, Address: f.msgs[box][i].Address,
		Sender: sender, Subject: subject, Body: body, ExpectsReply: expects, SentAt: time.Date(2026, 12, 20, 11, 59, 0, 0, time.UTC)}
	f.msgs[box][i].ReplyID = m.ID
	f.msgs[box] = append(f.msgs[box], m)
	return m, nil
}

func (f *fakeMail) DeleteMailbox(_ context.Context, name string, force bool) (ports.DeletedMailbox, error) {
	f.calls = append(f.calls, "deletebox:"+name)
	var res ports.DeletedMailbox
	idx := -1
	for i, b := range f.boxes {
		if b.Name == name {
			idx = i
		}
	}
	if idx < 0 {
		return res, ports.ErrMailNotFound
	}
	msgs := f.msgs[name]
	if len(msgs) > 0 && !force {
		return res, &ports.MailboxNotEmptyError{Name: name, Messages: len(msgs)}
	}
	res.Messages = len(msgs)
	for _, m := range msgs {
		res.Attachments = append(res.Attachments, m.Attachments...)
	}
	delete(f.msgs, name)
	f.boxes = append(f.boxes[:idx:idx], f.boxes[idx+1:]...)
	return res, nil
}

func (f *fakeMail) DeleteMessage(_ context.Context, id string) error {
	f.calls = append(f.calls, "delete:"+id)
	box, i := f.find(id)
	if i < 0 {
		return ports.ErrMailNotFound
	}
	f.msgs[box] = append(f.msgs[box][:i], f.msgs[box][i+1:]...)
	for j := range f.msgs[box] {
		if f.msgs[box][j].ReplyID == id {
			f.msgs[box][j].ReplyID = ""
		}
	}
	return nil
}

// mailSpy records what the page asked of the source.
type mailSpy struct {
	listMessages int
	summaryCtxs  []context.Context
	summaryErr   error
}

func (f *fakeMail) MailboxSummaries(ctx context.Context) ([]MailboxSummary, error) {
	if f.spy != nil {
		f.spy.summaryCtxs = append(f.spy.summaryCtxs, ctx)
		if f.spy.summaryErr != nil {
			return nil, f.spy.summaryErr
		}
	}
	var out []MailboxSummary
	for _, mb := range f.boxes {
		s := MailboxSummary{Mailbox: mb.Name}
		var newest *domain.MailMessage
		msgs := f.msgs[mb.Name]
		for i := range msgs {
			if !msgs[i].Read() {
				s.Unread++
			}
			if newest == nil || !msgs[i].SentAt.Before(newest.SentAt) {
				newest = &msgs[i]
			}
		}
		if newest != nil {
			s.NewestSubject = newest.Subject
		}
		out = append(out, s)
	}
	return out, nil
}

func mailMsg(subject string, sentMin int, read bool) domain.MailMessage {
	m := domain.MailMessage{Subject: subject, SentAt: time.Date(2026, 12, 20, 10, sentMin, 0, 0, time.UTC)}
	if read {
		m.ReadAt = m.SentAt.Add(time.Second)
	}
	return m
}

func twoBoxes() *fakeMail {
	return &fakeMail{
		boxes: []domain.Mailbox{
			{Name: "alerts", Type: domain.MailboxGeneral, Addresses: []string{"@alerts", "@ops"}},
			{Name: "cloche questions", Type: domain.MailboxQA, Addresses: []string{"@cloche-questions"}},
			{Name: "empty", Type: domain.MailboxGeneral, Addresses: []string{"@empty"}},
		},
		msgs: map[string][]domain.MailMessage{
			"alerts":           {mailMsg("old", 1, false), mailMsg("Suite red", 2, true), mailMsg("unread one", 0, false)},
			"cloche questions": {mailMsg("Batch 4", 5, false), mailMsg("Batch 5", 6, false), mailMsg("Batch 3", 3, false)},
		},
	}
}

var navCount = regexp.MustCompile(`<a href="/mail"[^>]*>Mail<span id="mail-nav-count"[^>]*>(?: <span class="pill p-warn mail-count">(\d+)</span>)?</span></a>`)

func TestHeader_MailBetweenProjectsAndSystemOnEveryPage(t *testing.T) {
	h, store := setupHandler(t)
	seedRunWithProject(t, store, "m-1", "develop", domain.RunStateSucceeded, "/home/user/myproj")
	WithMailSource(twoBoxes())(h)
	for _, path := range []string{"/", "/trends", "/projects", "/system", "/myproj", "/myproj/workflows", "/mail"} {
		code, body := getPage(t, h, path)
		require.Equal(t, http.StatusOK, code, path)
		p, m, s := strings.Index(body, `href="/projects"`), strings.Index(body, `href="/mail"`), strings.Index(body, `href="/system"`)
		assert.True(t, p >= 0 && p < m && m < s, "Mail sits between Projects and System on %s", path)
		sub := navCount.FindStringSubmatch(body)
		require.NotNil(t, sub, path)
		assert.Equal(t, "5", sub[1], "unread count on %s", path)
	}
}

func TestHeader_MailCurrentPageAndNoCount(t *testing.T) {
	h, _ := setupHandler(t)
	_, body := getPage(t, h, "/mail")
	assert.Contains(t, body, `<a href="/mail" aria-current="page">Mail<span id="mail-nav-count" data-live="/mail-live/nav"></span></a>`)
	assert.NotContains(t, body, "mail-count")

	// all read
	WithMailSource(&fakeMail{
		boxes: []domain.Mailbox{{Name: "a", Type: domain.MailboxGeneral, Addresses: []string{"@a"}}},
		msgs:  map[string][]domain.MailMessage{"a": {mailMsg("x", 1, true)}},
	})(h)
	_, body = getPage(t, h, "/")
	assert.Contains(t, body, `href="/mail"`)
	assert.NotContains(t, body, "mail-count")
}

func TestMailCards(t *testing.T) {
	src := twoBoxes()
	cards, err := buildMailCards(context.Background(), src)
	require.NoError(t, err)
	require.Len(t, cards, 3)
	assert.Equal(t, mailCard{Name: "alerts", Href: "/mail/alerts", Addresses: "@alerts, @ops", Type: "General", Unread: 2, Subject: "Suite red"}, cards[0])
	assert.Equal(t, "Q&A", cards[1].Type)
	assert.Equal(t, "/mail/cloche%20questions", cards[1].Href)
	assert.Equal(t, 3, cards[1].Unread)
	assert.Equal(t, "Batch 5", cards[1].Subject)
	assert.Equal(t, 0, cards[2].Unread)
	assert.Equal(t, "", cards[2].Subject)
}

func TestMailPage_CardsLinksAndNewButtons(t *testing.T) {
	h, _ := setupHandler(t)
	WithMailSource(twoBoxes())(h)
	code, body := getPage(t, h, "/mail")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, 3, strings.Count(body, `class="mail-card"`))
	assert.Contains(t, body, `href="/mail/alerts"`)
	assert.Contains(t, body, `href="/mail/cloche%20questions"`)
	assert.Contains(t, body, "@alerts, @ops")
	assert.Contains(t, body, "General")
	assert.Contains(t, body, "Q&amp;A")
	assert.Contains(t, body, "Suite red")
	assert.Contains(t, body, "Batch 5")
	assert.Contains(t, body, `class="mail-card mail-new" href="/mail/new-mailbox"`)
	assert.Contains(t, body, `class="btn btn-primary" href="/mail/new"`)
	assert.NotContains(t, body, "No mailboxes")
}

func TestMailPage_EmptyState(t *testing.T) {
	for name, src := range map[string]MailSource{"no mailboxes": &fakeMail{}, "no source": nil} {
		h, _ := setupHandler(t)
		if src != nil {
			WithMailSource(src)(h)
		}
		code, body := getPage(t, h, "/mail")
		require.Equal(t, http.StatusOK, code, name)
		assert.Contains(t, body, "No mailboxes", name)
		assert.NotContains(t, body, `class="mail-card"`, name)
		assert.Contains(t, body, `href="/mail/new-mailbox"`, name)
		assert.Contains(t, body, `href="/mail/new"`, name)
	}
}

// The mail routes sit on the same mux as every other page; the pages have no
// auth layer in this package, so there is none to bypass.
func TestMailRouteRegistered(t *testing.T) {
	h, _ := setupHandler(t)
	assert.Contains(t, h.patterns, "GET /mail")
}

func TestMailPage_UsesOnlySharedStyle(t *testing.T) {
	tpl, err := os.ReadFile("templates/mail.html")
	require.NoError(t, err)
	assert.NotContains(t, string(tpl), "<style")
	assert.NotContains(t, string(tpl), "style=")
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, string(tpl))
	css, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	i := strings.Index(string(css), "/* Mail page */")
	require.True(t, i >= 0, "mail CSS section")
	section := string(css)[i:]
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, section)
}

type ctxKey struct{}

func TestMailCards_NeverLoadMessages(t *testing.T) {
	src := twoBoxes()
	src.spy = &mailSpy{}
	_, err := buildMailCards(context.Background(), src)
	require.NoError(t, err)
	assert.Zero(t, src.spy.listMessages)
}

func TestHeader_CountUsesRequestContextAndNoMessages(t *testing.T) {
	h, _ := setupHandler(t)
	src := twoBoxes()
	src.spy = &mailSpy{}
	WithMailSource(src)(h)
	req := httptest.NewRequest(http.MethodGet, "/system", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxKey{}, "mine"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, src.spy.summaryCtxs, 1)
	assert.Equal(t, "mine", src.spy.summaryCtxs[0].Value(ctxKey{}))
	assert.Zero(t, src.spy.listMessages, "the header must not load messages")
}

func TestHeader_FailingSummariesGiveNoCount(t *testing.T) {
	h, _ := setupHandler(t)
	src := twoBoxes()
	src.spy = &mailSpy{summaryErr: errors.New("boom")}
	WithMailSource(src)(h)
	code, body := getPage(t, h, "/")
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, body, "mail-count")
}

// searchBoxes: two mailboxes with unread mail whose words only appear in a
// body, a reply, a question prompt and an answer.
func searchBoxes() *fakeMail {
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	return &fakeMail{
		boxes: []domain.Mailbox{
			{Name: "alerts", Type: domain.MailboxGeneral, Addresses: []string{"@alerts"}},
			{Name: "design review", Type: domain.MailboxGeneral, Addresses: []string{"@design-review"}},
			{Name: "cloche questions", Type: domain.MailboxQA, Addresses: []string{"@cloche-questions"}},
		},
		msgs: map[string][]domain.MailMessage{
			"alerts": {{ID: "a1", Subject: "Suite red", Body: "three flaky tests", SentAt: t0, Sender: domain.Sender{Project: "cloche", Task: "t-1"}}},
			"design review": {
				{ID: "d1", Subject: "Proposal", Body: "cards", SentAt: t0.Add(time.Minute), ReplyID: "d2", Sender: domain.Sender{Human: "lucas"}},
				{ID: "d2", Subject: "Re: Proposal", Body: "pelican approved", SentAt: t0.Add(2 * time.Minute), ReadAt: t0.Add(3 * time.Minute)},
			},
			"cloche questions": {
				{ID: "q1", Subject: "Batch about syntax", SentAt: t0.Add(time.Minute), Sender: domain.Sender{Project: "cloche"},
					Questions: &domain.QuestionBatch{Title: "Batch about syntax", Questions: []domain.Question{{ID: "x", Prompt: "Which zebra format?"}}}},
				{ID: "q2", Subject: "Batch about colours", SentAt: t0.Add(2 * time.Minute), Sender: domain.Sender{Project: "cloche"},
					Questions: &domain.QuestionBatch{Title: "Batch about colours", Questions: []domain.Question{{ID: "y", Prompt: "Pick one"}}},
					Answers:   []domain.Answer{{ID: "y", Text: "marmalade please"}}, AnsweredAt: t0.Add(5 * time.Minute)},
			},
		},
	}
}

var resultRows = regexp.MustCompile(`<a class="mail-row[" ]`)

func searchPage(t *testing.T, src *fakeMail, q string) string {
	t.Helper()
	h, _ := setupHandler(t)
	WithMailSource(src)(h)
	h.clock = func() time.Time { return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC) }
	code, body := getPage(t, h, "/mail?q="+url.QueryEscape(q))
	require.Equal(t, http.StatusOK, code)
	return body
}

func TestMailSearch_FindsByBodyReplyQuestionAndAnswer(t *testing.T) {
	cases := []struct{ q, want, hrefWant string }{
		{"flaky", "Suite red", `href="/mail/alerts/a1"`},
		{"pelican", "Proposal", `href="/mail/design%20review/d1"`},
		{"zebra", "Batch about syntax", `href="/mail/cloche%20questions/q1"`},
		{"marmalade", "Batch about colours", `href="/mail/cloche%20questions/q2"`},
	}
	for _, c := range cases {
		body := searchPage(t, searchBoxes(), c.q)
		assert.Contains(t, body, c.want, c.q)
		assert.Contains(t, body, c.hrefWant, c.q)
		assert.Equal(t, 1, len(resultRows.FindAllString(body, -1)), c.q)
		assert.NotContains(t, body, `class="mail-card"`, c.q)
	}
}

func TestMailSearch_AcrossMailboxesShowsMailboxSenderAge(t *testing.T) {
	src := searchBoxes()
	src.msgs["alerts"][0].Body = "shared word"
	src.msgs["design review"][0].Body = "shared word"
	body := searchPage(t, src, "shared")
	assert.Equal(t, 2, len(resultRows.FindAllString(body, -1)))
	assert.Contains(t, body, "@alerts")
	assert.Contains(t, body, "@design-review")
	assert.Contains(t, body, "lucas")
	assert.Contains(t, body, "2h") // 10:00 -> 12:00
}

func TestMailSearch_LeavesUnreadUnread(t *testing.T) {
	src := searchBoxes()
	body := searchPage(t, src, "flaky")
	assert.Contains(t, body, "mail-unread")
	for _, c := range src.calls {
		assert.False(t, strings.HasPrefix(c, "read:"), c)
	}
	assert.Empty(t, src.calls)
	assert.True(t, src.msgs["alerts"][0].ReadAt.IsZero())
}

func TestMailSearch_ResultLinkOpensInMailbox(t *testing.T) {
	for _, href := range []string{"/mail/alerts/a1", "/mail/cloche%20questions/q1"} {
		h, _ := setupHandler(t)
		WithMailSource(searchBoxes())(h)
		code, _ := getPage(t, h, href)
		assert.Equal(t, http.StatusOK, code, href)
	}
}

func TestMailSearch_EmptyStateShowsEscapedQuery(t *testing.T) {
	body := searchPage(t, searchBoxes(), "<b>nothing</b>")
	assert.Contains(t, body, "No mail matches")
	assert.Contains(t, body, "&lt;b&gt;nothing&lt;/b&gt;")
	assert.NotContains(t, body, "<b>nothing")
	assert.Empty(t, resultRows.FindAllString(body, -1))
}

func TestMailPage_HasSearchBox(t *testing.T) {
	h, _ := setupHandler(t)
	WithMailSource(twoBoxes())(h)
	_, body := getPage(t, h, "/mail")
	assert.Regexp(t, `<form[^>]*method="get"[^>]*action="/mail"|<form[^>]*action="/mail"[^>]*method="get"`, body)
	assert.Regexp(t, `<input[^>]*name="q"`, body)
	assert.Contains(t, body, `placeholder="Search all mail…"`)
}

func TestBuildMailResults(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	t0 := now.Add(-3 * time.Hour)
	box := domain.Mailbox{Name: "a b", Type: domain.MailboxGeneral, Addresses: []string{"@a", "@b"}}
	hit := domain.MailHit{Message: domain.MailMessage{ID: "m1", Subject: "S", SentAt: t0, Sender: domain.Sender{Human: "lucas"}}}
	got := buildMailResults([]mailboxHits{{Box: box, Hits: []domain.MailHit{hit}}}, now)
	require.Len(t, got, 1)
	assert.Equal(t, mailResult{Href: "/mail/a%20b/m1", Subject: "S", Mailbox: "@a, @b", Sender: "lucas", Age: "3h", Unread: true}, got[0])
}
