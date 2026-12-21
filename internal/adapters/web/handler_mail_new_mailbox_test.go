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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// memMail is an in-memory mailbox store: it is both the read side and the
// creator, so a mailbox made through the page shows on the Mail page.
type memMail struct {
	boxes   []domain.Mailbox
	created int
}

func (m *memMail) ListMailboxes(context.Context) ([]domain.Mailbox, error)    { return m.boxes, nil }
func (m *memMail) MailboxSummaries(context.Context) ([]MailboxSummary, error) { return nil, nil }
func (m *memMail) ListMessages(context.Context, string) ([]domain.MailMessage, error) {
	return nil, nil
}
func (m *memMail) CreateMailbox(_ context.Context, mb domain.Mailbox) error {
	if err := mb.Validate(); err != nil {
		return err
	}
	for _, b := range m.boxes {
		if b.Name == mb.Name {
			return fmt.Errorf("mailbox %q: %w", mb.Name, ports.ErrMailExists)
		}
		for _, a := range b.Addresses {
			for _, n := range mb.Addresses {
				if a == n {
					return fmt.Errorf("address %q: %w", a, ports.ErrMailExists)
				}
			}
		}
	}
	m.boxes = append(m.boxes, mb)
	m.created++
	return nil
}

func newMailboxHandler(t *testing.T, boxes ...domain.Mailbox) (*Handler, *memMail) {
	t.Helper()
	h, _ := setupHandler(t)
	m := &memMail{boxes: boxes}
	WithMailSource(m)(h)
	WithMailboxCreator(m)(h)
	return h, m
}

func postForm(h *Handler, path string, v url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestParseNewMailbox(t *testing.T) {
	tests := []struct {
		name    string
		in      url.Values
		want    domain.Mailbox
		wantErr string
	}{
		{"all fields", url.Values{"name": {"ops"}, "type": {"qa"}, "address": {"@ops", "@oncall"}},
			domain.Mailbox{Name: "ops", Type: domain.MailboxQA, Addresses: []string{"@ops", "@oncall"}}, ""},
		{"no address defaults to @name", url.Values{"name": {"ops"}, "type": {"general"}},
			domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops"}}, ""},
		{"blank addresses are dropped, then default", url.Values{"name": {" ops "}, "type": {"general"}, "address": {"", "  "}},
			domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops"}}, ""},
		{"own name not forced", url.Values{"name": {"ops"}, "type": {"general"}, "address": {"@pager"}},
			domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@pager"}}, ""},
		{"repeated address once", url.Values{"name": {"ops"}, "type": {"general"}, "address": {"@a", " @a "}},
			domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@a"}}, ""},
		{"bad type", url.Values{"name": {"ops"}, "type": {"fax"}}, domain.Mailbox{}, "invalid mailbox type"},
		{"missing type", url.Values{"name": {"ops"}}, domain.Mailbox{}, "invalid mailbox type"},
		{"empty name", url.Values{"name": {"  "}, "type": {"general"}}, domain.Mailbox{}, "name is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseNewMailbox(tt.in)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNewMailboxPage_Markup(t *testing.T) {
	h, _ := newMailboxHandler(t)
	assert.Contains(t, h.patterns, "GET /mail/new-mailbox")
	assert.Contains(t, h.patterns, "POST /mail/new-mailbox")
	code, body := getPage(t, h, "/mail/new-mailbox")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `class="mail-back" href="/mail"`)
	assert.Contains(t, body, `<form method="post"`)
	assert.Contains(t, body, `<a href="/mail" aria-current="page">Mail<span id="mail-nav-count" data-live="/mail-live/nav"></span></a>`)

	// two type cards, real radios in one group, General preselected
	assert.Equal(t, 2, strings.Count(body, `type="radio" name="type"`))
	assert.Regexp(t, `<label class="mail-type[^"]*">\s*<input type="radio" name="type" value="general" checked>`, body)
	assert.Regexp(t, `<label class="mail-type[^"]*">\s*<input type="radio" name="type" value="qa">`, body)
	assert.Equal(t, 2, strings.Count(body, `class="mail-sketch"`))
	assert.Contains(t, body, "cannot be changed after")

	// one address field with a chip list; remove buttons are real buttons
	assert.Equal(t, 1, strings.Count(body, `id="mail-addr-input"`))
	assert.Contains(t, body, `id="mail-chips"`)
	assert.Contains(t, body, `<script src="/static/mail-new-mailbox.js">`)
	assert.Contains(t, body, `name="name"`)
	assert.Contains(t, body, `<button class="btn btn-primary" type="submit">Create mailbox</button>`)
}

func TestNewMailboxPage_NotAMailboxNamedNewMailbox(t *testing.T) {
	h, _ := newMailboxHandler(t)
	_, body := getPage(t, h, "/mail/new-mailbox")
	assert.Contains(t, body, "New mailbox")
	assert.NotContains(t, body, "No such mailbox")
}

func TestNewMailboxPage_ScriptHandlesKeys(t *testing.T) {
	js, err := os.ReadFile("static/mail-new-mailbox.js")
	require.NoError(t, err)
	for _, want := range []string{`"Enter"`, `","`, `"Backspace"`, "preventDefault", `type = "button"`, "aria-label"} {
		assert.Contains(t, string(js), want)
	}
}

func TestNewMailbox_CreatesAndRedirects(t *testing.T) {
	h, m := newMailboxHandler(t)
	w := postForm(h, "/mail/new-mailbox", url.Values{"name": {"ops"}, "type": {"qa"}, "address": {"@ops", "@oncall"}})
	require.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/mail/ops", w.Header().Get("Location"))
	require.Len(t, m.boxes, 1)
	assert.Equal(t, domain.Mailbox{Name: "ops", Type: domain.MailboxQA, Addresses: []string{"@ops", "@oncall"}}, m.boxes[0])

	w = postForm(h, "/mail/new-mailbox", url.Values{"name": {"on call"}, "type": {"general"}})
	assert.Equal(t, "/mail/on%20call", w.Header().Get("Location"))
	assert.Equal(t, []string{"@on call"}, m.boxes[1].Addresses)
}

func TestNewMailbox_AppearsOnMailPage(t *testing.T) {
	h, _ := newMailboxHandler(t)
	postForm(h, "/mail/new-mailbox", url.Values{"name": {"ops"}, "type": {"qa"}, "address": {"@ops", "@oncall"}})
	_, body := getPage(t, h, "/mail")
	assert.Equal(t, 1, strings.Count(body, `class="mail-card"`))
	assert.Contains(t, body, "@ops, @oncall")
	assert.Contains(t, body, "Q&amp;A")
}

func TestNewMailbox_BadInputIs400AndCreatesNothing(t *testing.T) {
	h, m := newMailboxHandler(t)
	for name, v := range map[string]url.Values{
		"bad type":   {"name": {"ops"}, "type": {"fax"}},
		"empty name": {"name": {""}, "type": {"general"}},
	} {
		w := postForm(h, "/mail/new-mailbox", v)
		assert.Equal(t, http.StatusBadRequest, w.Code, name)
		assert.Contains(t, w.Body.String(), `role="alert"`, name)
	}
	assert.Zero(t, m.created)
}

func TestNewMailbox_TakenIsRefusedNamingIt_KeepsForm(t *testing.T) {
	taken := domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops"}}
	h, m := newMailboxHandler(t, taken)

	// taken address
	w := postForm(h, "/mail/new-mailbox", url.Values{"name": {"new<b>"}, "type": {"qa"}, "address": {"@fresh", "@ops"}})
	require.Equal(t, http.StatusConflict, w.Code)
	body := w.Body.String()
	assert.Regexp(t, `role="alert"[^>]*>[^<]*address[^<]*@ops`, body)
	assert.Contains(t, body, `value="new&lt;b&gt;"`)
	assert.NotContains(t, body, "new<b>")
	assert.Regexp(t, `value="qa" checked`, body)
	assert.NotRegexp(t, `value="general" checked`, body)
	assert.Contains(t, body, `name="address" value="@fresh"`)
	assert.Contains(t, body, `name="address" value="@ops"`)

	// taken name
	w = postForm(h, "/mail/new-mailbox", url.Values{"name": {"ops"}, "type": {"general"}, "address": {"@other"}})
	require.Equal(t, http.StatusConflict, w.Code)
	assert.Regexp(t, `role="alert"[^>]*>[^<]*mailbox[^<]*ops`, w.Body.String())
	assert.Contains(t, w.Body.String(), `name="address" value="@other"`)
	assert.Equal(t, 1, len(m.boxes))
}

func TestNewMailbox_WithoutCreatorIsUnavailable(t *testing.T) {
	h, _ := setupHandler(t)
	w := postForm(h, "/mail/new-mailbox", url.Values{"name": {"ops"}, "type": {"general"}})
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestNewMailboxPage_UsesOnlySharedStyle(t *testing.T) {
	tpl, err := os.ReadFile("templates/mail_new_mailbox.html")
	require.NoError(t, err)
	assert.NotContains(t, string(tpl), "<style")
	assert.NotContains(t, string(tpl), "style=")
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, string(tpl))
	css, err := os.ReadFile("static/style.css")
	require.NoError(t, err)
	i := strings.Index(string(css), "/* New mailbox page */")
	require.True(t, i >= 0, "new mailbox CSS section")
	section := string(css)[i:]
	assert.NotRegexp(t, `#[0-9a-fA-F]{3,6}\b`, section)
	assert.Regexp(t, regexp.MustCompile(`flex-wrap:\s*wrap`), section)
	assert.Contains(t, section, "min-width: 0")
}

func (m *memMail) MarkRead(context.Context, string) error   { return nil }
func (m *memMail) MarkUnread(context.Context, string) error { return nil }
func (m *memMail) ReplyToMessage(context.Context, string, domain.Sender, string, string, bool) (domain.MailMessage, error) {
	return domain.MailMessage{}, nil
}
func (m *memMail) DeleteMailbox(context.Context, string, bool) (ports.DeletedMailbox, error) {
	return ports.DeletedMailbox{}, errors.New("not used")
}
func (m *memMail) DeleteMessage(context.Context, string) error { return nil }

func TestNewMailbox_ReservedNameIs400_KeepsForm(t *testing.T) {
	for _, name := range []string{"new", "new-mailbox", "agents"} {
		h, m := newMailboxHandler(t)
		w := postForm(h, "/mail/new-mailbox", url.Values{"name": {name}, "type": {"qa"}, "address": {"@keep"}})
		require.Equal(t, http.StatusBadRequest, w.Code, name)
		body := w.Body.String()
		assert.Regexp(t, `role="alert"[^>]*>[^<]*reserved`, body)
		assert.Contains(t, body, `value="`+name+`"`)
		assert.Regexp(t, `value="qa" checked`, body)
		assert.Contains(t, body, `name="address" value="@keep"`)
		assert.Zero(t, m.created)
	}
}
