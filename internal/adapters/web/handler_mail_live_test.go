package web

import (
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

var (
	cardsRe   = regexp.MustCompile(`(?s)<div id="mail-cards".*?</div>\s*</div>`)
	listRe    = regexp.MustCompile(`(?s)<nav id="mailbox-list".*?</nav>`)
	qaListRe  = regexp.MustCompile(`(?s)<nav id="qa-list".*?</nav>`)
	navFragRe = regexp.MustCompile(`(?s)<span id="mail-nav-count".*?</span></span>|<span id="mail-nav-count"[^>]*></span>`)
)

func liveFake() *fakeMail {
	mk := func(id, subject string, min int, read bool) domain.MailMessage {
		m := mailMsg(subject, min, read)
		m.ID = id
		return m
	}
	return &fakeMail{
		boxes: []domain.Mailbox{{Name: "alerts", Type: domain.MailboxGeneral, Addresses: []string{"@alerts"}}},
		msgs: map[string][]domain.MailMessage{"alerts": {
			mk("a1", "Suite red", 1, false), mk("a2", "Disk low", 2, true),
		}},
	}
}

func noReads(t *testing.T, calls []string) {
	t.Helper()
	for _, c := range calls {
		assert.NotContains(t, c, "read:", "a refresh must not mark anything read")
	}
}

func TestMailCards_FragmentEqualsPageAndFollowsTheSource(t *testing.T) {
	h, _ := setupHandler(t)
	f := liveFake()
	WithMailSource(f)(h)

	_, page := get(h, "/mail")
	code, frag := get(h, "/mail-live/cards")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, cardsRe.FindString(page), frag)
	assert.Contains(t, frag, `data-live="/mail-live/cards"`)
	assert.Contains(t, frag, `mail-count">1<`)

	f.msgs["alerts"] = append(f.msgs["alerts"], mailMsg("another", 3, false))
	f.boxes = append(f.boxes, domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops"}})
	_, frag = get(h, "/mail-live/cards")
	assert.Contains(t, frag, `mail-count">2<`)
	assert.Contains(t, frag, "@ops")

	f.boxes = f.boxes[1:]
	_, frag = get(h, "/mail-live/cards")
	assert.NotContains(t, frag, "@alerts")
	assert.Contains(t, frag, "@ops")

	get(h, "/mail-live/cards")
	noReads(t, f.calls)
}

func TestMailNavCount_FragmentMatchesHeader(t *testing.T) {
	h, _ := setupHandler(t)
	f := liveFake()
	WithMailSource(f)(h)

	_, page := get(h, "/mail")
	code, frag := get(h, "/mail-live/nav")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, navFragRe.FindString(page), frag)
	assert.Contains(t, frag, `mail-count">1<`)

	f.msgs["alerts"][0].ReadAt = time.Now()
	_, frag = get(h, "/mail-live/nav")
	assert.NotContains(t, frag, "mail-count")
	assert.Contains(t, frag, `id="mail-nav-count"`, "a stable element even when the count is zero")
	noReads(t, f.calls)
}

func TestMailLiveRoutes_NotShadowedByMailboxNames(t *testing.T) {
	h, _ := setupHandler(t)
	f := liveFake()
	f.boxes = append(f.boxes, domain.Mailbox{Name: "cards", Type: domain.MailboxGeneral, Addresses: []string{"@cards"}},
		domain.Mailbox{Name: "nav", Type: domain.MailboxGeneral, Addresses: []string{"@nav"}})
	WithMailSource(f)(h)
	_, frag := get(h, "/mail-live/cards")
	assert.Contains(t, frag, `id="mail-cards"`)
	_, frag = get(h, "/mail-live/nav")
	assert.Contains(t, frag, `id="mail-nav-count"`)
	_, frag = get(h, "/mail-live/cards/list")
	assert.Contains(t, frag, `id="mailbox-list"`)
}

func TestMailboxList_FragmentEqualsPageAndShowsRecordedChanges(t *testing.T) {
	h, _ := setupHandler(t)
	f := liveFake()
	WithMailSource(f)(h)

	_, page := get(h, "/mail/alerts?show=a2")
	code, frag := get(h, "/mail-live/alerts/list?open=a2")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, listRe.FindString(page), frag)
	assert.Contains(t, frag, `data-live="/mail-live/alerts/list"`)
	assert.Contains(t, frag, `data-open="a2"`)
	assert.Contains(t, frag, `aria-current="true"`)
	assert.Equal(t, 2, rowCount(frag))

	// A reply and a read recorded elsewhere.
	f.msgs["alerts"][0].ReadAt = time.Now()
	f.msgs["alerts"] = append(f.msgs["alerts"], mailMsg("new one", 5, false))
	_, frag = get(h, "/mail-live/alerts/list")
	assert.Contains(t, frag, "new one")
	assert.Equal(t, 3, rowCount(frag))

	get(h, "/mail-live/alerts/list")
	noReads(t, f.calls)

	code, _ = get(h, "/mail-live/nope/list")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestMailboxList_EmptyMailboxStillHasTheContainer(t *testing.T) {
	h, _ := setupHandler(t)
	f := liveFake()
	f.msgs["alerts"] = nil
	WithMailSource(f)(h)
	_, page := get(h, "/mail/alerts")
	assert.Contains(t, page, `id="mailbox-list"`)
	assert.Contains(t, page, "No mail in this mailbox yet.")
}

func TestQAList_FragmentEqualsPageAndShowsNewBatchAndAnswers(t *testing.T) {
	h, f := qaSetup(t, qaBatchMsg())

	_, page := get(h, qaBox)
	code, frag := get(h, "/mail-live/cloche%20questions/list")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, qaListRe.FindString(page), frag)
	assert.Contains(t, frag, "is-unread")
	assert.Contains(t, frag, `data-live="/mail-live/cloche%20questions/list"`)

	second := qaBatchMsg()
	second.ID, second.Subject = "m-2", "Second batch"
	second.SentAt = time.Now()
	f.msgs = append(f.msgs, second)
	_, frag = get(h, "/mail-live/cloche%20questions/list?open=m-1")
	assert.Contains(t, frag, "Second batch")
	assert.Contains(t, frag, `data-open="m-1"`)
	assert.Contains(t, frag, `aria-current="page"`)

	get(h, "/mail-live/cloche%20questions/list")
	assert.Empty(t, f.reads, "a refresh must not mark anything read")

	code, _ = get(h, "/mail-live/alerts/list")
	assert.Equal(t, http.StatusOK, code, "general mailboxes get the general list")
	code, _ = get(h, "/mail-live/nope/list")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestMailPages_LoadTheLiveScript(t *testing.T) {
	h, _ := setupHandler(t)
	WithMailSource(liveFake())(h)
	for path, id := range map[string]string{"/mail": `id="mail-cards"`, "/mail/alerts": `id="mailbox-list"`} {
		_, body := get(h, path)
		assert.Contains(t, body, id, path)
		assert.Contains(t, body, `<script src="/static/mail-live.js"></script>`, path)
	}
	h2, _ := qaSetup(t, qaBatchMsg())
	_, body := get(h2, qaBox)
	assert.Contains(t, body, `id="qa-list"`)
	assert.Contains(t, body, `<script src="/static/mail-live.js"></script>`)
	code, js := get(h, "/static/mail-live.js")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, js, "/mail-live")
	for _, p := range []string{"/mail/new", "/mail/new-mailbox"} {
		_, body := get(h, p)
		assert.NotContains(t, body, "mail-live.js", p)
	}
}
