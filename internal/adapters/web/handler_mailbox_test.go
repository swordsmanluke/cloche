package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

var mailNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// inbox is a general mailbox "alerts" with an unread message from a run, a read
// message from a human and a message that expects a reply, plus a Q&A box.
func inbox() *fakeMail {
	run := domain.Sender{Project: "cloche", Task: "wrapped_cloche-9o2l", Run: "k3fd", Step: "dev"}
	return &fakeMail{
		boxes: []domain.Mailbox{
			{Name: "alerts", Type: domain.MailboxGeneral, Addresses: []string{"@alerts"}},
			{Name: "qa box", Type: domain.MailboxQA, Addresses: []string{"@qa"}},
			{Name: "empty", Type: domain.MailboxGeneral, Addresses: []string{"@empty"}},
		},
		msgs: map[string][]domain.MailMessage{
			"alerts": {
				{ID: "m1", Thread: "m1", Subject: "Suite red", Body: "line one\nline two <script>x</script>", Sender: run,
					SentAt: mailNow.Add(-4 * time.Minute), ExpectsReply: true,
					Attachments: []domain.MailAttachment{{Name: "out.log", Size: 2048, Ref: "ab/out.log"}}},
				{ID: "m2", Thread: "m2", Subject: "FYI", Body: "just so you know", Sender: domain.Sender{Human: "lucas"},
					SentAt: mailNow.Add(-3 * time.Hour), ReadAt: mailNow.Add(-2 * time.Hour)},
				{ID: "m3", Thread: "m3", Subject: `Say "hi" <b>`, Body: "b", Sender: domain.Sender{Human: "lucas"},
					SentAt: mailNow.Add(-26 * time.Hour), ReadAt: mailNow.Add(-25 * time.Hour)},
			},
			"qa box": {{ID: "q1", Subject: "Batch", SentAt: mailNow.Add(-time.Hour), ReadAt: mailNow, Questions: &domain.QuestionBatch{Questions: []domain.Question{{ID: "a", Prompt: "Which?"}}}}},
		},
	}
}

func mailHandler(t *testing.T, f *fakeMail, opts ...HandlerOption) *Handler {
	t.Helper()
	h, _ := setupHandler(t)
	WithMailSource(f)(h)
	WithTrendsClock(func() time.Time { return mailNow })(h)
	for _, o := range opts {
		o(h)
	}
	return h
}

func doReq(h *Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

var rowRe = regexp.MustCompile(`<a class="mail-row[" ]`)

func rowCount(body string) int { return len(rowRe.FindAllString(body, -1)) }

func headerCount(t *testing.T, body string) string {
	sub := navCount.FindStringSubmatch(body)
	require.NotNil(t, sub)
	return sub[1]
}

func TestMailboxRoutesRegistered(t *testing.T) {
	h, _ := setupHandler(t)
	for _, p := range []string{"GET /mail/{name}", "GET /mail/{name}/{id}", "POST /mail/{name}/{id}/unread",
		"POST /mail/{name}/{id}/delete", "POST /mail/{name}/{id}/reply", "GET /mail/{name}/{id}/attachments/{n}"} {
		assert.Contains(t, h.patterns, p)
	}
}

func TestMailbox_ListRowsAndNoSelection(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	code, body := getPage(t, h, "/mail/alerts")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, 3, rowCount(body))
	assert.Equal(t, 1, strings.Count(body, "mail-unread"))
	assert.Contains(t, body, `href="/mail/alerts/m1"`)
	assert.Contains(t, body, "Suite red")
	assert.Contains(t, body, "cloche · wrapped_cloche-9o2l · run k3fd · step dev")
	assert.Contains(t, body, ">4m<")
	assert.Contains(t, body, ">3h<")
	assert.Contains(t, body, ">1d<")
	assert.Contains(t, body, "Select a message")
	assert.Empty(t, f.calls, "listing marks nothing")
	assert.Equal(t, "1", headerCount(t, body))
}

func TestMailbox_UnknownIs404AndNameRoundTrips(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	code, _ := getPage(t, h, "/mail/nope")
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = getPage(t, h, "/mail/alerts/zzz")
	assert.Equal(t, http.StatusNotFound, code)

	f.msgs["a b/c"] = []domain.MailMessage{{ID: "x1", Subject: "odd"}}
	f.boxes = append(f.boxes, domain.Mailbox{Name: "a b/c", Type: domain.MailboxGeneral, Addresses: []string{"@odd"}})
	code, body := getPage(t, h, mailboxHref("a b/c"))
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `href="/mail/a%20b%2Fc/x1"`)
}

func TestMailbox_OpenMarksReadAndCountFalls(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	_, before := getPage(t, h, "/mail")
	assert.Equal(t, "1", headerCount(t, before))
	assert.Empty(t, f.calls, "the Mail page marks nothing")

	code, body := getPage(t, h, "/mail/alerts/m1")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"read:m1"}, f.calls)
	assert.NotContains(t, body, "mail-unread", "row is read in the same response")
	assert.NotContains(t, body, "mail-count", "nav count is gone")
	assert.Contains(t, body, `class="mail-reply"`)

	getPage(t, h, "/mail/alerts/m1")
	assert.Equal(t, []string{"read:m1"}, f.calls, "already read: not marked again")
}

func TestMailbox_MarkUnreadRestoresAndDoesNotReread(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	getPage(t, h, "/mail/alerts/m1")

	w := doReq(h, "POST", "/mail/alerts/m1/unread", url.Values{})
	require.Equal(t, http.StatusSeeOther, w.Code)
	loc := w.Header().Get("Location")
	assert.Equal(t, "/mail/alerts?show=m1", loc)

	code, body := getPage(t, h, loc)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{"read:m1", "unread:m1"}, f.calls, "the page after mark unread does not read it again")
	assert.Equal(t, 1, strings.Count(body, "mail-unread"))
	assert.Equal(t, "1", headerCount(t, body))
	assert.Contains(t, body, "line one", "the message stays open")

	assert.NotEqual(t, http.StatusOK, doReq(h, "GET", "/mail/alerts/m1/unread", nil).Code)
	assert.Equal(t, []string{"read:m1", "unread:m1"}, f.calls, "GET changed nothing")
	assert.Equal(t, http.StatusNotFound, doReq(h, "POST", "/mail/alerts/q1/unread", url.Values{}).Code)
}

func TestMailbox_DeleteAsksNamingMessageAndPostDeletes(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	_, body := getPage(t, h, "/mail/alerts/m3")
	// html/template escapes the attribute; a quote or < cannot break out.
	assert.Contains(t, body, `data-confirm="Delete “Say &#34;hi&#34; &lt;b&gt;”?`)
	assert.NotContains(t, body, `<b>”`)

	assert.NotEqual(t, http.StatusOK, doReq(h, "GET", "/mail/alerts/m3/delete", nil).Code)
	assert.NotContains(t, strings.Join(f.calls, ","), "delete")

	w := doReq(h, "POST", "/mail/alerts/m3/delete", url.Values{})
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/mail/alerts", w.Header().Get("Location"))
	assert.Contains(t, f.calls, "delete:m3")
	_, body = getPage(t, h, "/mail/alerts")
	assert.NotContains(t, body, "Say")
}

func TestMailbox_DeleteRemovesStoredAttachments(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ab"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ab", "out.log"), []byte("x"), 0o600))
	h := mailHandler(t, inbox(), WithMailAttachmentDir(dir))
	require.Equal(t, http.StatusSeeOther, doReq(h, "POST", "/mail/alerts/m1/delete", url.Values{}).Code)
	_, err := os.Stat(filepath.Join(dir, "ab"))
	assert.True(t, os.IsNotExist(err))
}

func TestMailbox_SenderLinksAndBodyEscaped(t *testing.T) {
	h := mailHandler(t, inbox())
	_, body := getPage(t, h, "/mail/alerts/m1")
	assert.Contains(t, body, `<a href="/cloche/tasks/wrapped_cloche-9o2l">wrapped_cloche-9o2l</a>`)
	assert.Contains(t, body, `<a href="/cloche/tasks/wrapped_cloche-9o2l/runs/k3fd">run k3fd</a>`)
	assert.Contains(t, body, `<a href="/cloche/tasks/wrapped_cloche-9o2l/runs/k3fd?step=dev">step dev</a>`)
	assert.Contains(t, body, "line one\nline two &lt;script&gt;x&lt;/script&gt;")
	assert.NotContains(t, body, "<script>x")

	_, body = getPage(t, h, "/mail/alerts/m2")
	assert.Contains(t, body, "<span>lucas</span>")
}

func TestBuildSenderView(t *testing.T) {
	assert.Equal(t, senderView{Human: "lucas"}, buildSenderView(domain.Sender{Human: "lucas"}))
	assert.Empty(t, buildSenderView(domain.Sender{Human: "lucas"}).Links)
	v := buildSenderView(domain.Sender{Project: "my proj", Task: "t/1", Run: "r&1", Step: "s 1"})
	require.Len(t, v.Links, 3)
	assert.Equal(t, "/my%20proj/tasks/t%2F1", v.Links[0].Href)
	assert.Equal(t, "/my%20proj/tasks/t%2F1/runs/r&1", v.Links[1].Href)
	assert.Equal(t, "/my%20proj/tasks/t%2F1/runs/r&1?step=s+1", v.Links[2].Href)
	// A run with no task links to the task-less run page.
	v = buildSenderView(domain.Sender{Project: "p", Run: "r1", Step: "s"})
	require.Len(t, v.Links, 2)
	assert.Equal(t, "/p/runs/r1", v.Links[0].Href)
}

func TestMailAge(t *testing.T) {
	for d, want := range map[time.Duration]string{10 * time.Second: "now", 4 * time.Minute: "4m", 90 * time.Minute: "1h", 49 * time.Hour: "2d"} {
		assert.Equal(t, want, mailAge(mailNow, mailNow.Add(-d)))
	}
}

func TestMailThreads_OrderAndHeads(t *testing.T) {
	msgs := []domain.MailMessage{
		{ID: "a", ReplyID: "b"}, {ID: "b", ReplyID: "c"}, {ID: "c"}, {ID: "d"},
	}
	th := newMailThreads(msgs)
	assert.Equal(t, []string{"a", "d"}, th.heads)
	for _, id := range []string{"a", "b", "c"} {
		chain, ok := th.chain(id)
		require.True(t, ok)
		require.Len(t, chain, 3)
		assert.Equal(t, "a", chain[0].ID)
		assert.Equal(t, "c", chain[2].ID)
	}
	_, ok := th.chain("zz")
	assert.False(t, ok)
	// a cycle does not hang
	cyc := newMailThreads([]domain.MailMessage{{ID: "x", ReplyID: "y"}, {ID: "y", ReplyID: "x"}})
	cyc.chain("x")
}

func TestMailbox_ReplyStoredAndShown(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	getPage(t, h, "/mail/alerts/m1")
	_, body := getPage(t, h, "/mail/alerts/m1")
	assert.Contains(t, body, `action="/mail/alerts/m1/reply"`)
	assert.Contains(t, body, "expects a reply")

	w := doReq(h, "POST", "/mail/alerts/m1/reply", url.Values{"body": {"On it"}})
	require.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/mail/alerts?show=m1", w.Header().Get("Location"))
	assert.Contains(t, f.calls, "reply:m1:Re: Suite red:On it")

	code, body := getPage(t, h, w.Header().Get("Location"))
	require.Equal(t, http.StatusOK, code)
	assert.Less(t, strings.Index(body, "line one"), strings.Index(body, "On it"), "the reply follows the original")
	assert.NotContains(t, body, "expects a reply", "answered")
	assert.Contains(t, body, `action="/mail/alerts/r1/reply"`, "the box now answers the newest message")
	assert.Equal(t, 3, rowCount(body), "a reply is part of its thread, not a new row")
	assert.NotContains(t, body, "mail-count", "the human's own reply is not unread mail")
}

func TestMailbox_ReplyRefusedForQAMailbox(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	w := doReq(h, "POST", "/mail/qa%20box/q1/reply", url.Values{"body": {"sneaky"}})
	assert.Equal(t, http.StatusConflict, w.Code)
	for _, c := range f.calls {
		assert.NotContains(t, c, "reply:")
	}
}

func TestMailbox_ReplyRefusals(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	w := doReq(h, "POST", "/mail/alerts/m1/reply", url.Values{"body": {"  \n "}})
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Contains(t, w.Body.String(), "Write a reply before sending.")
	for _, c := range f.calls {
		assert.NotContains(t, c, "reply:")
	}

	// the same message answered twice: the store's refusal is shown, not a 500
	require.Equal(t, http.StatusSeeOther, doReq(h, "POST", "/mail/alerts/m1/reply", url.Values{"body": {"one"}}).Code)
	w = doReq(h, "POST", "/mail/alerts/m1/reply", url.Values{"body": {"two <b>"}})
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "already has a reply")
	assert.Contains(t, w.Body.String(), "two &lt;b&gt;", "the text typed is kept")
}

func TestMailbox_ExpectsReplyNotice(t *testing.T) {
	h := mailHandler(t, inbox())
	_, body := getPage(t, h, "/mail/alerts/m2")
	detail := body[strings.Index(body, "mail-detail"):]
	assert.NotContains(t, detail, "expects a reply", "m2 does not expect one")
	_, body = getPage(t, h, "/mail/alerts")
	assert.Equal(t, 1, strings.Count(body, "expects a reply"), "list marks the one waiting")
}

func TestMailbox_EmptyState(t *testing.T) {
	h := mailHandler(t, inbox())
	code, body := getPage(t, h, "/mail/empty")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "No mail in this mailbox yet.")
	assert.Equal(t, 0, rowCount(body))
	assert.NotContains(t, body, "mail-reply")
}

func TestMailbox_QAMailboxHasNoReplyBox(t *testing.T) {
	h := mailHandler(t, inbox())
	code, body := getPage(t, h, "/mail/qa%20box/q1")
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, body, "mail-reply")
}

func TestMailbox_AttachmentDownload(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ab"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ab", "out.log"), []byte("FAIL here"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("secret"), 0o600))
	f := inbox()
	f.msgs["alerts"][1].Attachments = []domain.MailAttachment{{Name: "../secret.txt", Size: 6, Ref: "../secret.txt"}}
	h := mailHandler(t, f, WithMailAttachmentDir(dir))

	_, body := getPage(t, h, "/mail/alerts/m1")
	assert.Contains(t, body, `href="/mail/alerts/m1/attachments/0"`)
	assert.Contains(t, body, "out.log")

	w := doReq(h, "GET", "/mail/alerts/m1/attachments/0", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "FAIL here", w.Body.String())
	assert.Equal(t, `attachment; filename=out.log`, w.Header().Get("Content-Disposition"))
	assert.Equal(t, "application/octet-stream", w.Header().Get("Content-Type"))

	for _, p := range []string{"/mail/alerts/m1/attachments/1", "/mail/alerts/m1/attachments/-1", "/mail/alerts/m1/attachments/x",
		"/mail/alerts/m1/attachments/..%2F..%2Fsecret.txt", "/mail/alerts/q1/attachments/0", "/mail/other/m1/attachments/0",
		"/mail/alerts/m2/attachments/0"} {
		assert.Equal(t, http.StatusNotFound, doReq(h, "GET", p, nil).Code, p)
	}
	// without a store configured nothing is served
	h2 := mailHandler(t, f)
	assert.Equal(t, http.StatusNotFound, doReq(h2, "GET", "/mail/alerts/m1/attachments/0", nil).Code)
}

func TestMailbox_UsesOnlySharedStyle(t *testing.T) {
	tpl, err := os.ReadFile("templates/mailbox.html")
	require.NoError(t, err)
	assert.NotContains(t, string(tpl), "<style")
	assert.NotContains(t, string(tpl), "style=")
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, string(tpl))
	css, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	i := strings.Index(string(css), "/* Mailbox page")
	require.True(t, i >= 0, "mailbox CSS section")
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, string(css)[i:])
}

// The docs are tracked files; git grep looks at those only.
func TestMailboxDocsMentionThePage(t *testing.T) {
	for _, doc := range []string{"docs/design/ui-pages.md", "docs/web-dashboard.md"} {
		cmd := exec.Command("git", "grep", "-q", "-F", "/mail/{name}", "--", doc)
		cmd.Dir = "../../.."
		assert.NoError(t, cmd.Run(), "%s mentions the /mail/{name} mailbox page", doc)
	}
}

func TestMailbox_PageHasDeleteMailboxControlOnItsOwnPage(t *testing.T) {
	h := mailHandler(t, inbox())
	for _, p := range []string{"/mail/alerts", "/mail/empty", "/mail/qa%20box"} {
		_, body := getPage(t, h, p)
		assert.Contains(t, body, "Delete mailbox", p)
		assert.Contains(t, body, `href="`+strings.TrimSuffix(p, "")+`/delete"`, p)
	}
	_, grid := getPage(t, h, "/mail")
	assert.NotContains(t, grid, "Delete mailbox")
	assert.NotContains(t, grid, "/delete")
}

func TestMailbox_DeleteConfirmationNamesMailboxAndCount(t *testing.T) {
	h := mailHandler(t, inbox())
	code, body := getPage(t, h, "/mail/alerts/delete")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "<strong>alerts</strong>")
	assert.Contains(t, body, "<strong>3</strong> messages")
	assert.Contains(t, body, `name="with_messages"`)
	assert.Contains(t, body, `action="/mail/alerts/delete"`)

	code, body = getPage(t, h, "/mail/empty/delete")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "<strong>empty</strong>")
	assert.NotContains(t, body, "with_messages")

	code, _ = getPage(t, h, "/mail/nope/delete")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestMailbox_DeleteEmptyRedirectsToMailWithoutCard(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	w := doReq(h, "POST", "/mail/empty/delete", url.Values{})
	require.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/mail", w.Header().Get("Location"))
	_, grid := getPage(t, h, "/mail")
	assert.NotContains(t, grid, `href="/mail/empty"`)
	assert.Contains(t, grid, `href="/mail/alerts"`)
}

func TestMailbox_DeleteNonEmptyNeedsTheExplicitChoice(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ab"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ab", "out.log"), []byte("x"), 0o600))
	f := inbox()
	h := mailHandler(t, f, WithMailAttachmentDir(dir))

	w := doReq(h, "POST", "/mail/alerts/delete", url.Values{})
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "holds 3 message")
	assert.Len(t, f.msgs["alerts"], 3, "nothing deleted")
	_, err := os.Stat(filepath.Join(dir, "ab"))
	assert.NoError(t, err, "files kept")

	w = doReq(h, "POST", "/mail/alerts/delete", url.Values{"with_messages": {"1"}})
	require.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/mail", w.Header().Get("Location"))
	_, grid := getPage(t, h, "/mail")
	assert.NotContains(t, grid, `href="/mail/alerts"`)
	_, err = os.Stat(filepath.Join(dir, "ab"))
	assert.True(t, os.IsNotExist(err), "attachment files removed")

	assert.Equal(t, http.StatusNotFound, doReq(h, "POST", "/mail/nope/delete", url.Values{}).Code)
}

func TestAwaitingReply_AnsweredQAMessageCountsAsReplied(t *testing.T) {
	qa := &domain.QuestionBatch{}
	chain := func(m domain.MailMessage) []domain.MailMessage { return []domain.MailMessage{m} }
	if !awaitingReply(chain(domain.MailMessage{ExpectsReply: true})) {
		t.Error("unreplied general message should await a reply")
	}
	if !awaitingReply(chain(domain.MailMessage{ExpectsReply: true, Questions: qa})) {
		t.Error("unanswered qa message should await a reply")
	}
	if awaitingReply(chain(domain.MailMessage{ExpectsReply: true, Questions: qa, AnsweredAt: time.Now()})) {
		t.Error("answered qa message should not await a reply")
	}
}

func TestMailbox_AttachmentsRenderByKind(t *testing.T) {
	f := inbox()
	f.msgs["alerts"][0].Attachments = []domain.MailAttachment{
		{Name: "shot.png", Size: 10, Ref: "a"}, {Name: "clip.mp4", Size: 10, Ref: "b"}, {Name: "talk.mp3", Size: 10, Ref: "c"},
		{Name: "page.html", Size: 10, Ref: "d"}, {Name: "out.txt", Size: 2048, Ref: "e"}}
	h := mailHandler(t, f)
	_, body := getPage(t, h, "/mail/alerts/m1")
	assert.Contains(t, body, `<img class="mail-img" src="/mail-files/m1/shot.png"`)
	assert.Contains(t, body, `<video class="mail-video" controls preload="metadata" src="/mail-files/m1/clip.mp4">`)
	assert.Contains(t, body, `<audio class="mail-audio" controls preload="metadata" src="/mail-files/m1/talk.mp3">`)
	assert.Contains(t, body, `<div class="qa-frame-box"><iframe class="qa-frame" sandbox="" src="/mail-files/m1/page.html"`)
	assert.Contains(t, body, `<script src="/static/mail-frame-scale.js"></script>`)
	assert.NotContains(t, body, "allow-scripts")
	assert.Contains(t, body, `<a class="btn" href="/mail/alerts/m1/attachments/4" download>out.txt · 2 KB</a>`)
}
