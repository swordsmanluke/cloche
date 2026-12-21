package web

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

type sentMail struct {
	Address string
	Sender  domain.Sender
	Subject string
	Body    string
	Files   []MailUpload
}

type fakeSender struct {
	sent []sentMail
	err  error
}

func (f *fakeSender) SendMail(_ context.Context, address string, s domain.Sender, subject, body string, files []MailUpload) (domain.MailMessage, error) {
	if f.err != nil {
		return domain.MailMessage{}, f.err
	}
	f.sent = append(f.sent, sentMail{address, s, subject, body, files})
	return domain.MailMessage{}, nil
}

type fakeReaders map[string][]string

func (f fakeReaders) MailReaders(context.Context) map[string][]string { return f }

func newMailHandler(t *testing.T, snd MailSender) *Handler {
	t.Helper()
	h, _ := setupHandler(t)
	WithMailSource(&fakeMail{boxes: []domain.Mailbox{
		{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops", "@oncall"}},
		{Name: "qa box", Type: domain.MailboxQA, Addresses: []string{"@qa"}},
		{Name: "notes", Type: domain.MailboxGeneral, Addresses: []string{"@notes"}},
	}})(h)
	WithMailSender(snd)(h)
	WithMailReaders(fakeReaders{"ops": {"cloche", "wrapped"}})(h)
	return h
}

type formFile struct{ name, data string }

func postMailNewForm(t *testing.T, h *Handler, fields map[string]string, files ...formFile) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		require.NoError(t, mw.WriteField(k, v))
	}
	for _, f := range files {
		w, err := mw.CreateFormFile("files", f.name)
		require.NoError(t, err)
		_, _ = w.Write([]byte(f.data))
	}
	require.NoError(t, mw.Close())
	req := httptest.NewRequest("POST", "/mail/new", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMailNew_PageHasFormAndLinkBack(t *testing.T) {
	h := newMailHandler(t, &fakeSender{})
	code, body := getPage(t, h, "/mail/new")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<a class="lnk" href="/mail">← Mail</a>`)
	assert.Contains(t, body, `method="post" action="/mail/new" enctype="multipart/form-data"`)
	for _, f := range []string{`name="mailbox"`, `name="subject"`, `name="body"`, `name="files"`} {
		assert.Contains(t, body, f)
	}
	assert.Contains(t, body, `type="submit">Send</button>`)
	assert.Contains(t, body, `<a class="btn" href="/mail">Cancel</a>`)
}

func TestMailNew_OnlyGeneralMailboxesAreOffered(t *testing.T) {
	h := newMailHandler(t, &fakeSender{})
	_, body := getPage(t, h, "/mail/new")
	assert.Contains(t, body, `value="ops"`)
	assert.Contains(t, body, `value="notes"`)
	assert.NotContains(t, body, "qa box")
}

func TestMailNew_QAMailboxRefused(t *testing.T) {
	snd := &fakeSender{}
	h := newMailHandler(t, snd)
	rec := postMailNewForm(t, h, map[string]string{"mailbox": "qa box", "subject": "s", "body": "b"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `role="alert"`)
	assert.Contains(t, rec.Body.String(), "not a mailbox you can write to")
	assert.Empty(t, snd.sent)
}

func TestMailNew_Preselect(t *testing.T) {
	h := newMailHandler(t, &fakeSender{})
	_, body := getPage(t, h, "/mail/new?mailbox=ops")
	assert.Regexp(t, `<option value="ops" selected>`, body)
	for _, q := range []string{"?mailbox=nope", "?mailbox=qa+box"} {
		code, body := getPage(t, h, "/mail/new"+q)
		assert.Equal(t, http.StatusOK, code)
		assert.NotContains(t, body, " selected")
	}
}

func TestReadersLabel(t *testing.T) {
	r := map[string][]string{"ops": {"a", "b"}, "empty": nil}
	assert.Equal(t, "agents in a, b read it", readersLabel("ops", r))
	assert.Equal(t, "", readersLabel("empty", r))
	assert.Equal(t, "", readersLabel("none", r))
	assert.Equal(t, "", readersLabel("ops", nil))

	h := newMailHandler(t, &fakeSender{})
	_, body := getPage(t, h, "/mail/new")
	assert.Contains(t, body, `>ops — agents in cloche, wrapped read it</option>`)
	assert.Contains(t, body, `>notes</option>`)
}

func TestHumanMailSender(t *testing.T) {
	s := humanMailSender("lucas")
	assert.NoError(t, s.Validate())
	assert.Equal(t, domain.Sender{Human: "lucas"}, s)
	assert.NoError(t, humanMailSender("").Validate())
}

func TestMailNew_SendCarriesEverything(t *testing.T) {
	snd := &fakeSender{}
	h := newMailHandler(t, snd)
	rec := postMailNewForm(t, h, map[string]string{"mailbox": "ops", "subject": "Hello", "body": "Line 1\nLine 2"},
		formFile{"a.txt", "alpha"}, formFile{"b.bin", "\x00\x01"})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Len(t, snd.sent, 1)
	m := snd.sent[0]
	assert.Equal(t, "@ops", m.Address)
	assert.NotEmpty(t, m.Sender.Human)
	assert.NoError(t, m.Sender.Validate())
	assert.Empty(t, m.Sender.Project+m.Sender.Task+m.Sender.Run+m.Sender.Step)
	assert.Equal(t, "Hello", m.Subject)
	assert.Equal(t, "Line 1\nLine 2", m.Body)
	assert.Equal(t, []MailUpload{{"a.txt", []byte("alpha")}, {"b.bin", []byte("\x00\x01")}}, m.Files)
}

func TestMailNew_RedirectsToMailboxPage(t *testing.T) {
	snd := &fakeSender{}
	h := newMailHandler(t, snd)
	rec := postMailNewForm(t, h, map[string]string{"mailbox": "ops", "subject": "s", "body": "b"})
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, "/mail/ops", rec.Header().Get("Location"))
	assert.Equal(t, "/mail/"+url.PathEscape("a b"), mailboxHref("a b"))
}

func TestMailNew_ErrorsKeepWhatWasTyped(t *testing.T) {
	typed := `<b>"Hi" & bye</b>`
	cases := map[string]struct {
		fields map[string]string
		err    error
		status int
		hint   string
	}{
		"send fails":      {map[string]string{"mailbox": "ops", "subject": typed, "body": typed + " body"}, errors.New("daemon down"), 500, "Send again"},
		"no subject":      {map[string]string{"mailbox": "ops", "subject": " ", "body": typed + " body"}, nil, 400, "Add a subject"},
		"no message":      {map[string]string{"mailbox": "ops", "subject": typed, "body": ""}, nil, 400, "Write a message"},
		"no mailbox":      {map[string]string{"mailbox": "", "subject": typed, "body": typed + " body"}, nil, 400, "Choose a mailbox"},
		"unknown mailbox": {map[string]string{"mailbox": "zzz", "subject": typed, "body": typed + " body"}, nil, 400, "general mailboxes"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			snd := &fakeSender{err: c.err}
			h := newMailHandler(t, snd)
			rec := postMailNewForm(t, h, c.fields)
			body := rec.Body.String()
			assert.Equal(t, c.status, rec.Code)
			assert.Contains(t, body, c.hint)
			assert.Contains(t, body, `role="alert"`)
			esc := `&lt;b&gt;&#34;Hi&#34; &amp; bye&lt;/b&gt;`
			if c.fields["subject"] != " " {
				assert.Contains(t, body, `value="`+esc+`"`)
			}
			if c.fields["body"] != "" {
				assert.Contains(t, body, ">"+esc+" body</textarea>")
			}
			if c.fields["mailbox"] == "ops" {
				assert.Contains(t, body, `<option value="ops" selected>`)
			}
			assert.Empty(t, snd.sent)
		})
	}
}

func TestMailNew_NoSenderSaysSo(t *testing.T) {
	h := newMailHandler(t, nil)
	h.mailSender = nil
	rec := postMailNewForm(t, h, map[string]string{"mailbox": "ops", "subject": "s", "body": "b"})
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "cloche mail send")
}

// The page writes through StoreMailSender onto the same ports.MailStore that
// the check command reads (the daemon's ReadMailbox), so this reads the
// mailbox with ReadMailbox, as `cloche mail check` does.
func TestMailNew_SentMailIsFoundByCheck(t *testing.T) {
	h, store := setupHandler(t)
	require.NoError(t, store.CreateMailbox(context.Background(), domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops"}}))
	dir := t.TempDir()
	WithMailSource(store)(h)
	WithMailSender(StoreMailSender{Store: store, AttachDir: dir})(h)

	rec := postMailNewForm(t, h, map[string]string{"mailbox": "ops", "subject": "Deploy", "body": "Freeze Friday"},
		formFile{"plan.txt", "the plan"})
	require.Equal(t, http.StatusSeeOther, rec.Code)

	msgs, err := store.ReadMailbox(context.Background(), "ops")
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Equal(t, "Deploy", msgs[0].Subject)
	assert.Equal(t, "Freeze Friday", msgs[0].Body)
	assert.NotEmpty(t, msgs[0].Sender.Human)
	assert.NoError(t, msgs[0].Sender.Validate())
	require.Len(t, msgs[0].Attachments, 1)
	assert.Equal(t, "plan.txt", msgs[0].Attachments[0].Name)
	data, err := os.ReadFile(dir + "/" + msgs[0].Attachments[0].Ref)
	require.NoError(t, err)
	assert.Equal(t, "the plan", string(data))
}

func TestMailNew_UsesOnlySharedStyle(t *testing.T) {
	tpl, err := os.ReadFile("templates/mail_new.html")
	require.NoError(t, err)
	assert.NotContains(t, string(tpl), "<style")
	assert.NotContains(t, string(tpl), "style=")
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, string(tpl))
	css, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	for _, m := range regexp.MustCompile(`class="([^"]+)"`).FindAllStringSubmatch(string(tpl), -1) {
		for _, c := range strings.Fields(m[1]) {
			assert.Contains(t, string(css), "."+c, "class %s", c)
		}
	}
}

type fakeTasks struct {
	tasks []domain.MailTask
}

func (f fakeTasks) ResolveMailTask(_ context.Context, in string) (domain.MailTask, bool, error) {
	return domain.ResolveMailTask(in, f.tasks)
}

func newTaskMailHandler(t *testing.T, snd MailSender) *Handler {
	h := newMailHandler(t, snd)
	WithMailTaskResolver(fakeTasks{[]domain.MailTask{
		{Address: "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d", ProjectDir: "/p1", TaskID: "t-1", LatestAttempt: "6gom"},
		{Address: "ffffffff-4e5f-4a1b-8c2d-3e4f5a6b7c8d", ProjectDir: "/p2", TaskID: "t-2", LatestAttempt: "abcd"},
		{Address: "11111111-4e5f-4a1b-8c2d-3e4f5a6b7c8d", ProjectDir: "/p3", TaskID: "t-2", LatestAttempt: "wxyz"},
	}})(h)
	return h
}

func TestMailNew_AddressATaskByAliasOrTaskID(t *testing.T) {
	for _, in := range []string{"@t-1 (6gom)", "t-1"} {
		snd := &fakeSender{}
		h := newTaskMailHandler(t, snd)
		rec := postMailNewForm(t, h, map[string]string{"task": in, "subject": "s", "body": "b"})
		require.Equal(t, http.StatusSeeOther, rec.Code, in+": "+rec.Body.String())
		require.Len(t, snd.sent, 1)
		assert.Equal(t, "0a1b2c3d-4e5f-4a1b-8c2d-3e4f5a6b7c8d", snd.sent[0].Address)
		assert.Equal(t, "", snd.sent[0].Sender.Address)
	}
}

func TestMailNew_AmbiguousTaskIsRefusedWithCandidates(t *testing.T) {
	snd := &fakeSender{}
	h := newTaskMailHandler(t, snd)
	rec := postMailNewForm(t, h, map[string]string{"task": "t-2", "subject": "s", "body": "b"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "@t-2 (abcd)")
	assert.Contains(t, rec.Body.String(), "@t-2 (wxyz)")
	assert.Contains(t, rec.Body.String(), `value="t-2"`) // the form is kept
	assert.Empty(t, snd.sent)
}

func TestMailNew_UnknownTaskAndAgentsMailboxAreRefused(t *testing.T) {
	snd := &fakeSender{}
	h := newTaskMailHandler(t, snd)
	rec := postMailNewForm(t, h, map[string]string{"task": "nope", "subject": "s", "body": "b"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "No task matches")
	// agents is never a choice: the page writes to a task, not to that mailbox
	WithMailSource(&fakeMail{boxes: []domain.Mailbox{{Name: "agents", Type: domain.MailboxGeneral}}})(h)
	_, body := getPage(t, h, "/mail/new")
	assert.NotContains(t, body, `value="agents"`)
	rec = postMailNewForm(t, h, map[string]string{"mailbox": "agents", "subject": "s", "body": "b"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, snd.sent)
}
