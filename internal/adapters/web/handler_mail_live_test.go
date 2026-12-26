package web

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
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
	// every page carries the header's Mail count, so every page loads it, once
	for _, p := range []string{"/mail/new", "/mail/new-mailbox", "/", "/projects", "/mail", "/mail/alerts"} {
		_, body := get(h, p)
		assert.Equal(t, 1, strings.Count(body, `<script src="/static/mail-live.js"></script>`), p)
	}
}

// agentsFake has one ordinary mailbox with one unread message and the agents
// mailbox with two unread messages for a task.
func agentsFake() *fakeMail {
	task := "0d9c1f6e-3f0a-4c55-9d0e-7a3b1c2d4e5f"
	return &fakeMail{
		boxes: []domain.Mailbox{
			{Name: "agents", Type: domain.MailboxGeneral, Addresses: []string{"@agents"}},
			{Name: "alerts", Type: domain.MailboxGeneral, Addresses: []string{"@alerts"}},
		},
		msgs: map[string][]domain.MailMessage{
			"alerts": {{ID: "a1", Thread: "a1", Subject: "Suite red", SentAt: mailNow.Add(-time.Minute)}},
			"agents": {
				{ID: "g1", Thread: "g1", Address: task, Subject: "for the agent", Body: "go on", Sender: domain.Sender{Human: "lucas"}, SentAt: mailNow.Add(-2 * time.Minute)},
				{ID: "g2", Thread: "g2", Address: task, Subject: "also for the agent", Sender: domain.Sender{Human: "lucas"}, SentAt: mailNow.Add(-time.Minute)},
			},
		},
	}
}

// Mail in the agents mailbox is for steps, not for the person at the
// dashboard: it is never counted or marked as unread, and looking at it does
// not mark it read, which would take it from the step it is for.
func TestAgentMail_NeverUnreadAndNeverMarkedReadByTheDashboard(t *testing.T) {
	f := agentsFake()
	h := mailHandler(t, f)

	_, page := get(h, "/mail")
	assert.Equal(t, 2, strings.Count(page, `class="pill p-warn mail-count"`), "the header and the alerts card carry a count; the agents card does not")
	_, navFrag := get(h, "/mail-live/nav")
	assert.Contains(t, navFrag, `mail-count">1<`, "the header counts alerts only")
	_, cards := get(h, "/mail-live/cards")
	assert.Equal(t, 1, strings.Count(cards, "mail-count"), "the agents card has no unread count")
	assert.Contains(t, cards, "also for the agent", "its newest subject is still shown")

	for _, p := range []string{"/mail/agents", "/mail-live/agents/list"} {
		_, body := get(h, p)
		assert.Contains(t, body, "for the agent", p)
		assert.NotContains(t, listRe.FindString(body), "mail-unread", p)
		assert.NotContains(t, listRe.FindString(body), `title="Unread"`, p)
	}

	code, body := get(h, "/mail/agents/g1")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "go on", "the message is shown")
	assert.NotContains(t, body, "Mark unread", "its read state is not the person's to set")
	noReads(t, f.calls)
	for _, m := range f.msgs["agents"] {
		assert.False(t, m.Read(), "%s was marked read by the dashboard", m.ID)
	}
	// an ordinary mailbox still marks read on open
	get(h, "/mail/alerts/a1")
	assert.Contains(t, f.calls, "read:a1")

	// a reply written in the dashboard stays unread there: it is the step's mail
	w := doReq(h, "POST", "/mail/agents/g1/reply", url.Values{"body": {"more"}})
	require.Equal(t, http.StatusSeeOther, w.Code)
	for _, c := range f.calls {
		assert.False(t, strings.HasPrefix(c, "read:") && c != "read:a1", "agents mail marked read: %s", c)
	}
}

func TestMailThread_FragmentEqualsPageFollowsRepliesAndReadsNothing(t *testing.T) {
	f := inbox()
	h := mailHandler(t, f)
	threadRe := regexp.MustCompile(`(?s)<div id="mail-thread".*?</article>\s*</div>`)

	_, page := get(h, "/mail/alerts?show=m1")
	code, frag := get(h, "/mail-live/alerts/thread/m1")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, threadRe.FindString(page), frag)
	assert.Contains(t, frag, `data-live="/mail-live/alerts/thread/m1"`)
	assert.Contains(t, frag, `data-rev="m1 true"`)
	assert.Contains(t, frag, `data-reply-action="/mail/alerts/m1/reply"`)
	assert.Contains(t, frag, `data-expects="true"`)
	assert.NotContains(t, frag, "<form", "no reply box and no actions: they are never replaced")
	noReads(t, f.calls)

	// a reply arrives: the thread gains it, the rev changes, the box moves on
	require.Equal(t, http.StatusSeeOther, doReq(h, "POST", "/mail/alerts/m1/reply", url.Values{"body": {"On it"}}).Code)
	_, frag = get(h, "/mail-live/alerts/thread/m1")
	assert.Contains(t, frag, "On it")
	assert.Contains(t, frag, `data-rev="m1 r1 false"`)
	assert.Contains(t, frag, `data-reply-action="/mail/alerts/r1/reply"`)
	assert.Contains(t, frag, `data-expects="false"`)

	for _, p := range []string{"/mail-live/alerts/thread/nope", "/mail-live/nope/thread/m1"} {
		code, _ := get(h, p)
		assert.Equal(t, http.StatusNotFound, code, p)
	}
}

func TestQAState_SaysWhenAnOpenBatchWasAnsweredElsewhere(t *testing.T) {
	h, f := qaSetup(t, qaBatchMsg())
	id := f.msgs[0].ID
	stateRe := regexp.MustCompile(`(?s)<p id="qa-live-state".*?</p>`)

	_, page := get(h, qaBox+"/"+id)
	code, frag := get(h, "/mail-live/cloche%20questions/state/"+id)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, stateRe.FindString(page), frag)
	assert.Contains(t, frag, `data-rev="open"`)
	assert.Contains(t, frag, " hidden")

	f.msgs[0].AnsweredAt = mailNow
	_, frag = get(h, "/mail-live/cloche%20questions/state/"+id)
	assert.Contains(t, frag, `data-rev="answered"`)
	assert.Contains(t, frag, "has been answered")
	assert.Contains(t, frag, `href="`+qaBox+"/"+id+`"`)
	assert.NotContains(t, frag, " hidden")

	// an answered batch's page shows the answers, not the state line
	_, page = get(h, qaBox+"/"+id)
	assert.NotContains(t, page, "qa-live-state")
	code, _ = get(h, "/mail-live/cloche%20questions/state/nope")
	assert.Equal(t, http.StatusNotFound, code)
}

// watchedMail is a fakeMail that can say when mail changed.
type watchedMail struct {
	*fakeMail
	changes   chan struct{}
	cancelled chan struct{}
}

func (w *watchedMail) SubscribeMail() (<-chan struct{}, func()) {
	return w.changes, func() { close(w.cancelled) }
}

func TestMailEvents_PushesOneEventPerChangeAndReadsNothing(t *testing.T) {
	old := mailEventsHeartbeat
	mailEventsHeartbeat = 20 * time.Millisecond
	t.Cleanup(func() { mailEventsHeartbeat = old })

	h, _ := setupHandler(t)
	f := &watchedMail{fakeMail: liveFake(), changes: make(chan struct{}, 1), cancelled: make(chan struct{})}
	WithMailSource(f)(h)
	srv := httptest.NewServer(h)
	defer srv.Close()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/mail-live/events", nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	// next returns the next line that starts with prefix, skipping the rest.
	next := func(prefix string) string {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				require.True(t, ok, "stream ended waiting for %q", prefix)
				if strings.HasPrefix(l, prefix) {
					return l
				}
			case <-deadline:
				t.Fatalf("no %q line", prefix)
			}
		}
	}
	// "ready" comes first, after the subscription exists.
	assert.Equal(t, "event: ready", next("event:"))
	f.changes <- struct{}{}
	assert.Equal(t, "event: mail", next("event:"))
	f.changes <- struct{}{}
	assert.Equal(t, "event: mail", next("event:"))
	// an idle stream is kept alive with comments
	assert.Equal(t, ": keep-alive", next(":"))
	noReads(t, f.calls)

	// a client that goes away ends the subscription
	stop()
	select {
	case <-f.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("subscription not cancelled when the client left")
	}
}

// A mail source that cannot say when it changes gets no stream: the page
// falls back to polling.
func TestMailEvents_WithoutAWatcherIsNotImplemented(t *testing.T) {
	h, _ := setupHandler(t)
	WithMailSource(liveFake())(h)
	code, _ := get(h, "/mail-live/events")
	assert.Equal(t, http.StatusNotImplemented, code)
}

// The daemon's own store is a watcher: mail sent through it reaches an open
// stream without any polling.
func TestMailEvents_RealStorePushesOnSend(t *testing.T) {
	h, store := setupHandler(t)
	WithMailSource(store)(h)
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/mail-live/events", nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	events := make(chan string, 16)
	go func() {
		defer close(events)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "event: ") {
				events <- strings.TrimPrefix(sc.Text(), "event: ")
			}
		}
	}()
	want := func(name string) {
		t.Helper()
		select {
		case got := <-events:
			require.Equal(t, name, got)
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q event", name)
		}
	}
	want("ready")
	require.NoError(t, store.CreateMailbox(ctx, domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops"}}))
	want("mail")
	_, err = store.SendMessage(ctx, "@ops", domain.Sender{Human: "ann"}, "hello", "body", false, nil)
	require.NoError(t, err)
	want("mail")
	_, frag := get(h, "/mail-live/cards")
	assert.Contains(t, frag, "hello")
}
