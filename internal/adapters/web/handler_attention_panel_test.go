package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// attentionPage serves the Status page for two real projects (each has a run,
// so the store lists it) with the given items per directory.
func attentionPage(t *testing.T, items map[string][]attention.Item, query string) string {
	t.Helper()
	h, store := setupHandler(t)
	ctx := context.Background()
	for _, dir := range []string{"/work/alpha", "/work/beta"} {
		r := domain.NewRun("seed-"+strings.TrimPrefix(dir, "/work/"), "develop")
		r.ProjectDir = dir
		require.NoError(t, store.CreateRun(ctx, r))
	}
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "alpha-1", Title: "Fix the flaky test", ProjectDir: "/work/alpha", CreatedAt: time.Now()}))
	h.attentionProvider = &mockAttentionProvider{items: items}
	h.taskStore = store
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/"+query, nil))
	require.Equal(t, http.StatusOK, w.Code)
	return w.Body.String()
}

func panelRows(body string) []string {
	var out []string
	parts := strings.Split(body, `<div class="row attn-row"`)
	for _, p := range parts[1:] {
		if i := strings.Index(p, `</section>`); i >= 0 {
			p = p[:i]
		}
		out = append(out, p)
	}
	return out
}

func rowFor(t *testing.T, body, needle string) string {
	t.Helper()
	for _, r := range panelRows(body) {
		if strings.Contains(r, needle) {
			return r
		}
	}
	require.Failf(t, "row not found", "%q", needle)
	return ""
}

func actionLabels(row string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-do="([^"]+)"`).FindAllStringSubmatch(row, -1) {
		out = append(out, m[1])
	}
	return out
}

var now = time.Now

func TestStatusPage_RealAttentionFromAllProjects(t *testing.T) {
	body := attentionPage(t, map[string][]attention.Item{
		"/work/alpha": {{
			Kind: attention.KindRepeatFailure, ProjectDir: "/work/alpha", TaskID: "alpha-1", RunID: "r1",
			Reason: "3 consecutive failed attempts, task still open in tracker", Since: now().Add(-22 * time.Minute),
			Actions: []string{"release", "close", "run-once"}, Key: "repeat-failure:alpha-1",
		}},
		"/work/beta": {{
			Kind: attention.KindLongPoll, ProjectDir: "/work/beta", TaskID: "beta-9", RunID: "r2",
			Reason: `poll step "await-answer" waiting 432h0m0s (threshold 1h0m0s)`, Since: now().Add(-18 * 24 * time.Hour),
			Actions: []string{"logs", "cancel"},
		}},
	}, "")

	assert.Contains(t, body, `Needs attention <span class="sec-count">2</span>`)

	failed := rowFor(t, body, `data-kind="failed-repeat"`)
	assert.Contains(t, failed, ">Failed 3 times</span>")
	assert.Contains(t, failed, `<a class="attn-title" href="/alpha/tasks/alpha-1">Fix the flaky test</a>`)
	assert.Contains(t, failed, `alpha-1 · <a class="proj-link" href="/alpha">alpha</a> · 3 consecutive failed attempts`)
	assert.Contains(t, failed, `<span class="attn-age">22m ago</span>`)
	assert.Equal(t, []string{"Compare attempts", "Run once", "Release claim", "Close in tracker"}, actionLabels(failed))
	assert.Contains(t, failed, `data-url="/api/projects/alpha/tasks/alpha-1/release"`)
	assert.Contains(t, failed, `data-url="/api/projects/alpha/tasks/alpha-1/run-once"`)
	assert.Contains(t, failed, `data-url="/api/projects/alpha/tasks/alpha-1/close"`)

	waiting := rowFor(t, body, `data-kind="waiting"`)
	assert.Contains(t, waiting, ">Waiting for you</span>")
	assert.Contains(t, waiting, `<span class="attn-age">18 days</span>`)
	assert.Equal(t, []string{"Cancel run"}, actionLabels(waiting))
	assert.Contains(t, waiting, `data-url="/api/runs/r2/stop"`)

	// Longest-waiting first.
	assert.Less(t, strings.Index(body, `data-kind="waiting"`), strings.Index(body, `data-kind="failed-repeat"`))
}

func TestStatusPage_AttentionRowLinksLogsOfLatestAttempt(t *testing.T) {
	h, store := setupHandler(t)
	run := domain.NewRun("run-31", "develop")
	run.ProjectDir, run.TaskID, run.State, run.StartedAt = "/work/alpha", "alpha-3", domain.RunStateFailed, now().Add(-time.Hour)
	require.NoError(t, store.CreateRun(context.Background(), run))
	h.taskStore = store
	h.attentionProvider = &mockAttentionProvider{items: map[string][]attention.Item{"/work/alpha": {{
		Kind: attention.KindRepeatFailure, ProjectDir: "/work/alpha", TaskID: "alpha-3", RunID: "run-31",
		Reason: "3 consecutive failed attempts", Since: now().Add(-20 * time.Minute), Actions: []string{"release"}, Key: "repeat-failure:alpha-3",
	}}}}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, http.StatusOK, w.Code)

	assert.Contains(t, rowFor(t, w.Body.String(), `data-kind="failed-repeat"`), `href="/alpha/tasks/alpha-3/runs/run-31?tab=logs"`)
}

func TestStatusPage_AttentionLinkActionsAreDisabledWithNote(t *testing.T) {
	body := attentionPage(t, map[string][]attention.Item{
		"/work/alpha": {{Kind: attention.KindBuiltinFailures, ProjectDir: "/work/alpha", RunID: "r3",
			Reason: `4 failed "handle-notification" runs in the last 24h0m0s`, Since: now().Add(-time.Hour),
			Actions: []string{"retry", "logs", "mute"}, Key: "builtin-failures:handle-notification"}},
	}, "")
	row := rowFor(t, body, `data-kind="repeat-failure"`)
	assert.Contains(t, row, ">Repeat failure</span>")
	assert.Contains(t, row, "handle-notification keeps failing")
	assert.Equal(t, []string{"Open latest", "Mute"}, actionLabels(row))
	assert.Regexp(t, `<button[^>]*data-do="Open latest"[^>]* disabled [^>]*title="[^"]+"`, row)
	assert.NotRegexp(t, `<button[^>]*data-do="Mute"[^>]* disabled`, row)
	assert.Contains(t, row, `data-act="mute" data-url="/api/projects/alpha/attention/mute" data-key="builtin-failures:handle-notification"`)
}

func TestStatusPage_EachAttentionKindOffersTheActionsThatFitIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		item    attention.Item
		pill    string
		actions []string
	}{
		{"system", attention.Item{Kind: attention.KindBudget, Reason: "daily usage cap exceeded"},
			"System", []string{"Review containers"}},
		{"failed-repeat", attention.Item{Kind: attention.KindRepeatFailure, TaskID: "alpha-1", RunID: "r1", Reason: "3 consecutive failed attempts, task still open in tracker",
			Actions: []string{"release", "run-once"}, Key: "repeat-failure:alpha-1"},
			"Failed 3 times", []string{"Compare attempts", "Run once", "Release claim"}},
		{"waiting", attention.Item{Kind: attention.KindLongPoll, RunID: "r2", Reason: `poll step "await-answer" waiting 432h0m0s (threshold 1h0m0s)`,
			Actions: []string{"logs", "cancel"}},
			"Waiting for you", []string{"Cancel run"}},
		{"repeat-failure", attention.Item{Kind: attention.KindBuiltinFailures, RunID: "r3", Reason: `8 failed "handle-notification" runs in the last 24h0m0s`,
			Actions: []string{"retry", "logs", "mute"}, Key: "builtin-failures:handle-notification"},
			"Repeat failure", []string{"Open latest", "Mute"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.item.ProjectDir, tc.item.Since = "/work/alpha", now().Add(-time.Hour)
			body := attentionPage(t, map[string][]attention.Item{"/work/alpha": {tc.item}}, "")
			rows := panelRows(body)
			require.Len(t, rows, 1)
			assert.Contains(t, rows[0], ">"+tc.pill+"</span>")
			assert.Equal(t, tc.actions, actionLabels(rows[0]))
		})
	}
}

func TestStatusPage_AttentionKindsWithoutDesignRowReuseNearestPill(t *testing.T) {
	body := attentionPage(t, map[string][]attention.Item{
		"/work/alpha": {
			{Kind: attention.KindStaleClaim, TaskID: "alpha-1", Reason: "no run is claiming it", Since: now().Add(-3 * time.Hour), Actions: []string{"release", "close", "run-once"}},
			{Kind: attention.KindLongPoll, TaskID: "alpha-2", RunID: "r4", Reason: "poll waiting", Since: now().Add(-2 * time.Hour), Actions: []string{"logs", "cancel"}},
			{Kind: attention.KindBudget, Reason: "daily cap exceeded", Since: now().Add(-time.Hour)},
		},
	}, "")
	assert.Equal(t, 3, len(panelRows(body)))
	assert.Contains(t, rowFor(t, body, "no run is claiming it"), ">Repeat failure</span>")
	assert.Equal(t, []string{"Cancel run"}, actionLabels(rowFor(t, body, "poll waiting")))
	budget := rowFor(t, body, "daily cap exceeded")
	assert.Contains(t, budget, ">System</span>")
	assert.Equal(t, []string{"Review containers"}, actionLabels(budget))
	assert.Contains(t, budget, "Daily usage cap exceeded")
}

func TestStatusPage_AttentionHonoursProjectPicker(t *testing.T) {
	items := map[string][]attention.Item{
		"/work/alpha": {{Kind: attention.KindStaleClaim, TaskID: "a-1", Reason: "alpha item", Since: now()}},
		"/work/beta":  {{Kind: attention.KindStaleClaim, TaskID: "b-1", Reason: "beta item", Since: now()}},
	}
	body := attentionPage(t, items, "?project=beta")
	assert.Contains(t, body, `<span class="sec-count">1</span>`)
	assert.Contains(t, body, "beta item")
	assert.NotContains(t, body, "alpha item")
}

func TestStatusPage_NothingNeedsAttention(t *testing.T) {
	body := attentionPage(t, nil, "")
	assert.Contains(t, body, "Nothing needs attention.")
	assert.Contains(t, body, `Needs attention <span class="sec-count">0</span>`)
	assert.NotContains(t, body, "data-do=")
}

func TestStatusPage_NoAttentionProvider(t *testing.T) {
	body := getStatus(t)
	assert.Contains(t, body, "Nothing needs attention.")
}

func TestFormatAge(t *testing.T) {
	n := time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)
	for since, want := range map[time.Duration]string{
		10 * time.Second: "just now", 22 * time.Minute: "22m ago", 5 * time.Hour: "5h ago",
		30 * time.Hour: "1 day", 18 * 24 * time.Hour: "18 days",
	} {
		assert.Equal(t, want, formatAge(n.Add(-since), n))
	}
	assert.Equal(t, "", formatAge(time.Time{}, n))
}

func mailBoxes() []mailboxMessages {
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	batch := &domain.QuestionBatch{Title: "b", Questions: []domain.Question{{Prompt: "a"}, {Prompt: "b"}}}
	return []mailboxMessages{
		{domain.Mailbox{Name: "cloche-questions", Type: domain.MailboxQA}, []domain.MailMessage{
			{ID: "q1", Subject: "Mail block syntax", SentAt: t0.Add(-12 * time.Minute), Questions: batch},
			{ID: "q2", Subject: "Done", SentAt: t0.Add(-time.Hour), Questions: batch, AnsweredAt: t0},
		}},
		{domain.Mailbox{Name: "alerts", Type: domain.MailboxGeneral}, []domain.MailMessage{
			{ID: "m1", Subject: "Suite red", SentAt: t0.Add(-4 * time.Minute), ExpectsReply: true},
			{ID: "m2", Subject: "FYI", SentAt: t0.Add(-time.Hour)},
			{ID: "m3", Subject: "Replied", SentAt: t0.Add(-2 * time.Hour), ExpectsReply: true, ReplyID: "m4"},
			{ID: "m4", Subject: "Re: Replied", SentAt: t0.Add(-time.Hour)},
		}},
	}
}

func TestBuildMailAttentionRows(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	rows := buildMailAttentionRows(mailBoxes(), now)
	require.Len(t, rows, 2)
	assert.Equal(t, "Mail block syntax", rows[0].Title)
	assert.Equal(t, "@cloche-questions · 2 questions waiting", rows[0].Reason)
	assert.Equal(t, "12m ago", rows[0].Age)
	assert.Equal(t, &attentionLink{"answer", "/mail/cloche-questions/q1"}, rows[0].Link)
	assert.Equal(t, "Suite red", rows[1].Title)
	assert.Equal(t, "@alerts · expects a reply", rows[1].Reason)
	assert.Equal(t, "4m ago", rows[1].Age)
	assert.Equal(t, &attentionLink{"open", "/mail/alerts/m1"}, rows[1].Link)
}

func mailStatusPage(t *testing.T, f *qaFake, items map[string][]attention.Item) string {
	t.Helper()
	h, store := setupHandler(t)
	r := domain.NewRun("seed", "develop")
	r.ProjectDir = "/work/alpha"
	require.NoError(t, store.CreateRun(context.Background(), r))
	h.attentionProvider = &mockAttentionProvider{items: items}
	h.mail = f
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, http.StatusOK, w.Code)
	return w.Body.String()
}

func TestStatusPage_MailRowsCountedAndGoneWhenHandled(t *testing.T) {
	now := time.Now()
	batch := &domain.QuestionBatch{Title: "b", Questions: []domain.Question{{Prompt: "a"}}}
	f := &qaFake{
		boxes: []domain.Mailbox{{Name: "qa", Type: domain.MailboxQA}},
		msgs:  []domain.MailMessage{{ID: "q1", Subject: "Pick one", SentAt: now.Add(-30 * time.Minute), Questions: batch}},
	}
	other := map[string][]attention.Item{"/work/alpha": {{
		Kind: attention.KindLongPoll, ProjectDir: "/work/alpha", Reason: "waiting", Since: now.Add(-time.Hour),
	}}}

	body := mailStatusPage(t, f, other)
	assert.Contains(t, body, `Needs attention <span class="sec-count">2</span>`)
	row := rowFor(t, body, "Pick one")
	assert.Contains(t, row, `data-kind="mail"`)
	assert.Contains(t, row, "@qa")
	assert.Contains(t, row, `<span class="attn-age">30m ago</span>`)
	assert.Contains(t, row, `<a class="lnk" href="/mail/qa/q1"`)

	// A general mailbox's message, then both handled.
	f.boxes = []domain.Mailbox{{Name: "alerts", Type: domain.MailboxGeneral}}
	f.msgs = []domain.MailMessage{{ID: "m1", Subject: "Suite red", SentAt: now.Add(-4 * time.Minute), ExpectsReply: true}}
	body = mailStatusPage(t, f, nil)
	assert.Contains(t, body, `Needs attention <span class="sec-count">1</span>`)
	assert.Contains(t, rowFor(t, body, "Suite red"), `href="/mail/alerts/m1"`)

	f.msgs[0].ReplyID = "m2"
	f.msgs = append(f.msgs, domain.MailMessage{ID: "m2", Subject: "Re", SentAt: now})
	body = mailStatusPage(t, f, nil)
	assert.Contains(t, body, `Needs attention <span class="sec-count">0</span>`)
	assert.Contains(t, body, "Nothing needs attention.")
}

func TestStatusPage_MailRowsAbsentWhenProjectPicked(t *testing.T) {
	h, store := setupHandler(t)
	r := domain.NewRun("seed", "develop")
	r.ProjectDir = "/work/alpha"
	require.NoError(t, store.CreateRun(context.Background(), r))
	h.attentionProvider = &mockAttentionProvider{}
	h.mail = &qaFake{
		boxes: []domain.Mailbox{{Name: "alerts", Type: domain.MailboxGeneral}},
		msgs:  []domain.MailMessage{{ID: "m1", Subject: "Suite red", SentAt: time.Now(), ExpectsReply: true}},
	}
	for _, q := range []string{"/", "/?project=alpha"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", q, nil))
		require.Equal(t, http.StatusOK, w.Code)
		if q == "/" {
			assert.Contains(t, w.Body.String(), "Suite red")
		} else {
			assert.NotContains(t, w.Body.String(), "Suite red")
			assert.NotContains(t, w.Body.String(), `data-kind="mail"`)
		}
	}
}

type failingMail struct {
	qaFake
	boxesErr, msgsErr error
}

func (f *failingMail) ListMailboxes(ctx context.Context) ([]domain.Mailbox, error) {
	if f.boxesErr != nil {
		return nil, f.boxesErr
	}
	return f.qaFake.ListMailboxes(ctx)
}

func (f *failingMail) ListMessages(ctx context.Context, b string) ([]domain.MailMessage, error) {
	if f.msgsErr != nil {
		return nil, f.msgsErr
	}
	return f.qaFake.ListMessages(ctx, b)
}

func TestStatusPage_MailFailureLeavesPanelWithoutMailRows(t *testing.T) {
	now := time.Now()
	items := map[string][]attention.Item{"/work/alpha": {{
		Kind: attention.KindLongPoll, ProjectDir: "/work/alpha", Reason: "waiting", Since: now.Add(-time.Hour),
	}}}
	base := qaFake{
		boxes: []domain.Mailbox{{Name: "alerts", Type: domain.MailboxGeneral}},
		msgs:  []domain.MailMessage{{ID: "m1", Subject: "Suite red", SentAt: now, ExpectsReply: true}},
	}
	for name, f := range map[string]*failingMail{
		"ListMailboxes": {qaFake: base, boxesErr: errors.New("boom")},
		"ListMessages":  {qaFake: base, msgsErr: errors.New("boom")},
	} {
		t.Run(name, func(t *testing.T) {
			h, store := setupHandler(t)
			r := domain.NewRun("seed", "develop")
			r.ProjectDir = "/work/alpha"
			require.NoError(t, store.CreateRun(context.Background(), r))
			h.attentionProvider = &mockAttentionProvider{items: items}
			h.mail = f
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
			require.Equal(t, http.StatusOK, w.Code)
			assert.Contains(t, w.Body.String(), `Needs attention <span class="sec-count">1</span>`)
			assert.NotContains(t, w.Body.String(), "Suite red")
			assert.NotContains(t, w.Body.String(), `data-kind="mail"`)
		})
	}
}
