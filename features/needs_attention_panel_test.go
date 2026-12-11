package features_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initNeedsAttentionScenarios) }

// Layer mapping: the steps run the real handler against fake daemon providers (attention snapshot, task
// actions, reply, stop, mute) with no browser, so size, scroll and focus steps check the served markup and
// stylesheet (rendered results are measured by internal/adapters/web/web-redesign-layout.test.js), and
// a "click" sends the request the page's script sends for that button (internal/adapters/web/status-attention.test.js
// runs the script itself).
func initNeedsAttentionScenarios(ctx *godog.ScenarioContext) {
	w := &needsAttentionWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = needsAttentionWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^the Status page has attention items of every kind$`, func() error { return w.items(allAttentionKinds...) })
	ctx.Step(`^the operator opens the Status page$`, w.openStatus)
	ctx.Step(`^the panel header reads "Needs attention" with the item count$`, w.headerWithCount)
	ctx.Step(`^each row shows a kind pill, a title, a one-line reason and an age$`, w.rowsShowParts)
	ctx.Step(`^the Status page has a "([^"]*)" attention item$`, func(kind string) error { return w.items(kind) })
	ctx.Step(`^that row shows the pill "([^"]*)"$`, w.rowShowsPill)
	ctx.Step(`^that row offers exactly the actions "([^"]*)"$`, w.rowOffersActions)
	ctx.Step(`^the Status page has a task item and a run item$`, func() error { return w.items("failed-repeat", "waiting") })
	ctx.Step(`^the task item's title links to its Task page$`, func() error { return w.titleLinks("failed-repeat", "/cloche/cloche-usjb") })
	ctx.Step(`^the run item's title links to its Run page$`, func() error { return w.titleLinks("waiting", "/runs/") })
	ctx.Step(`^there are no attention items$`, func() error { return w.items() })
	ctx.Step(`^the panel says nothing needs attention$`, w.saysNothingNeedsAttention)
	ctx.Step(`^no action buttons are shown in the panel$`, w.noActionButtons)
	ctx.Step(`^the operator views the Status page at 375px and at 1440px wide$`, w.openStatus)
	// "the page does not scroll horizontally" is shared with trends_page.feature; its binding
	// calls w.noHorizontalScroll when this world holds the page (see trendsWorld.noPageScroll).
	activeNeedsAttention = w
	ctx.Step(`^every action control is at least 44px tall and shows a focus ring when focused$`, w.controlsTallWithFocusRing)

	ctx.Step(`^the daemon reports attention items from two different projects$`, func() error { return w.items("failed-repeat", "waiting") })
	ctx.Step(`^rows from both projects appear with the correct kinds and ages$`, w.rowsFromBothProjects)
	ctx.Step(`^a "Failed 3 times" item is shown$`, func() error { return w.items("failed-repeat") })
	ctx.Step(`^the operator clicks "Run once"$`, func() error { return w.clickRunOnce() })
	ctx.Step(`^a single run of that task is requested$`, w.runRequested)
	ctx.Step(`^a "Failed 3 times" item and a "Waiting for you" item are shown$`, func() error { return w.items("failed-repeat", "waiting") })
	ctx.Step(`^the operator clicks "Release claim" on the first and "Cancel run" on the second$`, w.releaseAndCancel)
	ctx.Step(`^the task's claim is released and the run is cancelled$`, w.releasedAndCancelled)
	ctx.Step(`^a "Waiting for you" item and a "Repeat failure" item are shown$`, func() error { return w.items("waiting", "repeat-failure") })
	ctx.Step(`^the operator replies to the first and mutes the second$`, w.replyAndMute)
	ctx.Step(`^the reply is delivered to the waiting run$`, w.replyDelivered)
	ctx.Step(`^the muted item no longer appears in the panel$`, w.mutedGone)
	ctx.Step(`^a "Failed 3 times" item is shown and the backend answers 501 not available$`, func() error {
		w.runOnceStatus = http.StatusNotImplemented
		return w.items("failed-repeat")
	})
	ctx.Step(`^an inline message on that row says the action is not available$`, w.inlineNotAvailable)
	ctx.Step(`^the row and the rest of the page stay usable$`, w.pageStaysUsable)
	ctx.Step(`^an action has no backend endpoint$`, func() error { return w.items("failed-repeat", "system") })
	ctx.Step(`^that action button is disabled and carries an explanatory note$`, w.disabledWithNote)
}

// activeNeedsAttention is the world of the scenario set up by initNeedsAttentionScenarios.
var activeNeedsAttention *needsAttentionWorld

var allAttentionKinds = []string{"system", "failed-repeat", "waiting", "repeat-failure"}

// fakeAttentionDaemon stands in for the daemon objects behind the handler's
// providers; it records what the page's actions asked for.
type fakeAttentionDaemon struct {
	items    map[string][]attention.Item
	released []string
	runOnce  []string
	stopped  []string
	replies  []string
	muted    []string
}

func (d *fakeAttentionDaemon) AttentionSnapshot(dir string) attention.Snapshot {
	return attention.Snapshot{Items: d.items[dir]}
}
func (d *fakeAttentionDaemon) GetLoopTasks(string) []web.TaskEntry             { return nil }
func (d *fakeAttentionDaemon) CloseTask(context.Context, string, string) error { return nil }
func (d *fakeAttentionDaemon) ReleaseTask(_ context.Context, _, taskID string) error {
	d.released = append(d.released, taskID)
	return nil
}
func (d *fakeAttentionDaemon) RunOnce(_ context.Context, _, taskID, wf, _ string) (string, error) {
	d.runOnce = append(d.runOnce, taskID+":"+wf)
	return "run-new", nil
}
func (d *fakeAttentionDaemon) MuteAttentionItem(_ context.Context, dir, key string) error {
	d.muted = append(d.muted, key)
	for i, it := range d.items[dir] {
		if it.Key == key {
			d.items[dir] = slices.Delete(d.items[dir], i, i+1)
			break
		}
	}
	return nil
}

// needsAttentionWorld is one scenario's dashboard, fed fake attention items.
type needsAttentionWorld struct {
	store         *sqlite.Store
	server        *httptest.Server
	daemon        *fakeAttentionDaemon
	kinds         []string
	page          string
	css           string
	rules         webRedesignWorld
	runOnceStatus int // when set, the backend answers run-once with this status
	lastStatus    int
	lastBody      string
}

func (w *needsAttentionWorld) close() {
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
}

func (w *needsAttentionWorld) items(kinds ...string) error {
	w.kinds = kinds
	return nil
}

// attentionItemFor is the real attention item behind a panel row kind.
func attentionItemFor(kind string) (dir string, it attention.Item) {
	switch kind {
	case "system":
		return "/work/cloche", attention.Item{Kind: attention.KindBudget, Reason: "daily usage cap exceeded", Since: time.Now().Add(-2 * time.Hour)}
	case "failed-repeat":
		return "/work/cloche", attention.Item{Kind: attention.KindRepeatFailure, TaskID: "cloche-usjb", RunID: "run-usjb",
			Reason: "3 consecutive failed attempts, task still open in tracker", Since: time.Now().Add(-22 * time.Minute),
			Actions: []string{"release", "run-once"}, Key: "repeat-failure:cloche-usjb"}
	case "waiting":
		return "/work/weave", attention.Item{Kind: attention.KindParked, RunID: "weaver-pd2-run",
			Reason: `run parked awaiting a reply to "q"`, Since: time.Now().Add(-18 * 24 * time.Hour),
			Actions: []string{"reply", "resume"}, Key: "parked:weaver-pd2-run"}
	default:
		return "/work/cloche", attention.Item{Kind: attention.KindBuiltinFailures, RunID: "run-scan",
			Reason: `8 failed "intent-scan" runs in the last 24h0m0s`, Since: time.Now().Add(-41 * time.Minute),
			Actions: []string{"retry", "logs", "mute"}, Key: "builtin-failures:intent-scan"}
	}
}

func (w *needsAttentionWorld) get(path string) (string, error) {
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	return string(body), nil
}

// start builds the dashboard once per scenario; the page is fetched by refresh.
func (w *needsAttentionWorld) start() error {
	if w.server != nil {
		return nil
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	ctx := context.Background()
	for _, dir := range []string{"/work/cloche", "/work/weave"} {
		r := domain.NewRun("seed-"+dir[len("/work/"):], "develop")
		r.ProjectDir = dir
		if err := store.CreateRun(ctx, r); err != nil {
			return err
		}
	}
	// The waiting run: parked on a help thread, owned by a task the daemon can stop.
	parked := domain.NewRun("weaver-pd2-run", "develop")
	parked.ProjectDir, parked.TaskID, parked.State, parked.ParkedThreadID = "/work/weave", "weave-task", domain.RunStateParked, "thread-1"
	if err := store.CreateRun(ctx, parked); err != nil {
		return err
	}

	w.daemon = &fakeAttentionDaemon{items: map[string][]attention.Item{}}
	for _, k := range w.kinds {
		dir, it := attentionItemFor(k)
		it.ProjectDir = dir
		w.daemon.items[dir] = append(w.daemon.items[dir], it)
	}
	h, err := web.NewHandler(store, store, web.WithTaskStore(store),
		web.WithAttentionProvider(w.daemon), web.WithAttentionMuter(w.daemon), web.WithTaskProvider(w.daemon),
		web.WithStopRunFunc(func(_ context.Context, taskID string) error {
			w.daemon.stopped = append(w.daemon.stopped, taskID)
			return nil
		}),
		web.WithReplyThreadFunc(func(_ context.Context, address, body string) error {
			w.daemon.replies = append(w.daemon.replies, address+":"+body)
			return nil
		}))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if w.runOnceStatus != 0 && strings.HasSuffix(r.URL.Path, "/run-once") {
			rw.WriteHeader(w.runOnceStatus)
			rw.Write([]byte(`{"error":"not available"}`))
			return
		}
		h.ServeHTTP(rw, r)
	}))
	return nil
}

func (w *needsAttentionWorld) openStatus() error {
	if err := w.start(); err != nil {
		return err
	}
	var err error
	if w.page, err = w.get("/"); err != nil {
		return err
	}
	if w.css, err = w.get("/static/style.css"); err != nil {
		return err
	}
	w.rules.css = w.css
	return nil
}

// click sends what the page's script sends for the row's button: its endpoint,
// with the body its behaviour calls for.
func (w *needsAttentionWorld) click(kind, label string, payload map[string]string) error {
	row := w.rows()[kind]
	m := regexp.MustCompile(`<button[^>]*data-do="` + regexp.QuoteMeta(label) + `"[^>]*>`).FindString(row)
	if m == "" {
		return fmt.Errorf("%s row has no %q button", kind, label)
	}
	if strings.Contains(m, " disabled") {
		return fmt.Errorf("%q is disabled", label)
	}
	url := regexp.MustCompile(`data-url="([^"]+)"`).FindStringSubmatch(m)
	if url == nil {
		return fmt.Errorf("%q has no endpoint", label)
	}
	if key := regexp.MustCompile(`data-key="([^"]+)"`).FindStringSubmatch(m); key != nil {
		payload = map[string]string{"key": key[1]}
	}
	var body io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = bytes.NewReader(b)
	}
	resp, err := http.Post(w.server.URL+url[1], "application/json", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	w.lastStatus, w.lastBody = resp.StatusCode, string(b)
	return nil
}

func (w *needsAttentionWorld) mustSucceed() error {
	if w.lastStatus/100 != 2 {
		return fmt.Errorf("action answered %d: %s", w.lastStatus, w.lastBody)
	}
	return nil
}

func (w *needsAttentionWorld) clickRunOnce() error {
	if err := w.openStatus(); err != nil {
		return err
	}
	return w.click("failed-repeat", "Run once", map[string]string{"workflow": "develop"})
}

func (w *needsAttentionWorld) runRequested() error {
	if err := w.mustSucceed(); err != nil {
		return err
	}
	if !slices.Equal(w.daemon.runOnce, []string{"cloche-usjb:develop"}) {
		return fmt.Errorf("run-once requests: %v", w.daemon.runOnce)
	}
	return nil
}

func (w *needsAttentionWorld) releaseAndCancel() error {
	if err := w.openStatus(); err != nil {
		return err
	}
	if err := w.click("failed-repeat", "Release claim", nil); err != nil {
		return err
	}
	if err := w.mustSucceed(); err != nil {
		return err
	}
	if err := w.click("waiting", "Cancel run", nil); err != nil {
		return err
	}
	return w.mustSucceed()
}

func (w *needsAttentionWorld) releasedAndCancelled() error {
	if !slices.Equal(w.daemon.released, []string{"cloche-usjb"}) || !slices.Equal(w.daemon.stopped, []string{"weave-task"}) {
		return fmt.Errorf("released %v, stopped %v", w.daemon.released, w.daemon.stopped)
	}
	return nil
}

func (w *needsAttentionWorld) replyAndMute() error {
	if err := w.openStatus(); err != nil {
		return err
	}
	if err := w.click("waiting", "Reply", map[string]string{"body": "go ahead"}); err != nil {
		return err
	}
	if err := w.mustSucceed(); err != nil {
		return err
	}
	if err := w.click("repeat-failure", "Mute", nil); err != nil {
		return err
	}
	return w.mustSucceed()
}

func (w *needsAttentionWorld) replyDelivered() error {
	if !slices.Equal(w.daemon.replies, []string{"thread-1:go ahead"}) {
		return fmt.Errorf("replies: %v", w.daemon.replies)
	}
	return nil
}

func (w *needsAttentionWorld) mutedGone() error {
	if !slices.Equal(w.daemon.muted, []string{"builtin-failures:intent-scan"}) {
		return fmt.Errorf("muted: %v", w.daemon.muted)
	}
	page, err := w.get("/")
	if err != nil {
		return err
	}
	if strings.Contains(page, `data-kind="repeat-failure"`) {
		return fmt.Errorf("muted item still in the panel")
	}
	return nil
}

func (w *needsAttentionWorld) inlineNotAvailable() error {
	if err := w.clickRunOnce(); err != nil {
		return err
	}
	if w.lastStatus != http.StatusNotImplemented {
		return fmt.Errorf("backend answered %d, want 501", w.lastStatus)
	}
	row := w.rows()["failed-repeat"]
	if !strings.Contains(row, `class="attn-msg" role="status" aria-live="polite"`) {
		return fmt.Errorf("row has no message region for the script to fill")
	}
	js, err := w.get("/static/status.js")
	if err != nil {
		return err
	}
	if !strings.Contains(js, "res.status === 501") || !strings.Contains(js, "'Not available: '") {
		return fmt.Errorf("script does not word a 501 as not available")
	}
	return nil
}

func (w *needsAttentionWorld) pageStaysUsable() error {
	page, err := w.get("/")
	if err != nil {
		return err
	}
	if !strings.Contains(page, `data-do="Run once"`) {
		return fmt.Errorf("row gone after the failed action")
	}
	return nil
}

func (w *needsAttentionWorld) disabledWithNote() error {
	for _, label := range []string{"Compare attempts", "Review containers"} {
		m := regexp.MustCompile(`<button[^>]*data-do="` + label + `"[^>]*>`).FindString(w.page)
		if !strings.Contains(m, " disabled") || !regexp.MustCompile(`title="[^"]{10,}"`).MatchString(m) {
			return fmt.Errorf("%q is not disabled with a note: %s", label, m)
		}
	}
	return nil
}

func (w *needsAttentionWorld) rowsFromBothProjects() error {
	rows := w.rows()
	for kind, age := range map[string]string{"failed-repeat": "22m ago", "waiting": "18 days"} {
		row := rows[kind]
		if !strings.Contains(row, `<span class="attn-age">`+age+`</span>`) {
			return fmt.Errorf("%s row lacks age %q", kind, age)
		}
	}
	if !strings.Contains(rows["failed-repeat"], `cloche-usjb · <a class="proj-link" href="/cloche">cloche</a> ·`) {
		return fmt.Errorf("task row does not name its project")
	}
	return nil
}

var attnRowRe = regexp.MustCompile(`(?s)<div class="row attn-row" data-kind="([^"]+)">(.*?)\n                </div>\n`)

// rows returns the panel's rows keyed by kind.
func (w *needsAttentionWorld) rows() map[string]string {
	out := map[string]string{}
	for _, m := range attnRowRe.FindAllStringSubmatch(w.page, -1) {
		out[m[1]] = m[2]
	}
	return out
}

func (w *needsAttentionWorld) row() (string, string, error) {
	rows := w.rows()
	if len(w.kinds) != 1 || rows[w.kinds[0]] == "" {
		return "", "", fmt.Errorf("want one %v row, got %d rows", w.kinds, len(rows))
	}
	return w.kinds[0], rows[w.kinds[0]], nil
}

func (w *needsAttentionWorld) headerWithCount() error {
	want := fmt.Sprintf(`Needs attention <span class="sec-count">%d</span>`, len(w.kinds))
	if !strings.Contains(w.page, want) {
		return fmt.Errorf("panel header %q not found", want)
	}
	return nil
}

func (w *needsAttentionWorld) rowsShowParts() error {
	rows := w.rows()
	if len(rows) != len(w.kinds) {
		return fmt.Errorf("got %d rows, want %d", len(rows), len(w.kinds))
	}
	for kind, row := range rows {
		for _, part := range []string{`class="pill p-`, `class="attn-title"`, `class="attn-reason"`, `class="attn-age"`} {
			if !strings.Contains(row, part) {
				return fmt.Errorf("%s row has no %s", kind, part)
			}
		}
	}
	return nil
}

func (w *needsAttentionWorld) rowShowsPill(pill string) error {
	_, row, err := w.row()
	if err != nil {
		return err
	}
	if !strings.Contains(row, ">"+pill+"</span>") {
		return fmt.Errorf("row has no pill %q", pill)
	}
	return nil
}

func (w *needsAttentionWorld) rowOffersActions(actions string) error {
	_, row, err := w.row()
	if err != nil {
		return err
	}
	var got []string
	for _, m := range regexp.MustCompile(`data-do="([^"]+)"`).FindAllStringSubmatch(row, -1) {
		got = append(got, m[1])
	}
	if want := strings.Split(actions, ", "); !slices.Equal(got, want) {
		return fmt.Errorf("actions are %v, want %v", got, want)
	}
	return nil
}

func (w *needsAttentionWorld) titleLinks(kind, prefix string) error {
	row := w.rows()[kind]
	m := regexp.MustCompile(`<a class="attn-title" href="([^"]+)"`).FindStringSubmatch(row)
	if m == nil || !strings.HasPrefix(m[1], prefix) {
		return fmt.Errorf("%s title link is %v, want prefix %q", kind, m, prefix)
	}
	return nil
}

func (w *needsAttentionWorld) saysNothingNeedsAttention() error {
	if !strings.Contains(w.page, "Nothing needs attention.") {
		return fmt.Errorf("no empty-state message")
	}
	return nil
}

func (w *needsAttentionWorld) noActionButtons() error {
	if strings.Contains(w.page, "data-do=") {
		return fmt.Errorf("action buttons shown in the empty panel")
	}
	return nil
}

func (w *needsAttentionWorld) noHorizontalScroll() error {
	if !strings.Contains(w.page, `content="width=device-width, initial-scale=1"`) {
		return fmt.Errorf("no device-width viewport")
	}
	// The row sets its own columns and must not force a minimum width, and the
	// panel scrolls inside itself.
	if err := w.rules.wantDeclared(".rd .attn-row", "--row-min", "0"); err != nil {
		return err
	}
	return w.rules.wantDeclared(".rd .panel", "overflow-x", "auto")
}

func (w *needsAttentionWorld) controlsTallWithFocusRing() error {
	if err := w.rules.wantDeclared(".rd .btn", "min-height", "44px"); err != nil {
		return err
	}
	if err := w.rules.wantDeclared(".rd .lnk", "min-height", "44px"); err != nil {
		return err
	}
	// Only the panel's own controls (the page header has others).
	panel := w.page
	if i := strings.Index(panel, `id="attention"`); i >= 0 {
		panel = panel[i:]
	}
	if i := strings.Index(panel, "</section>"); i >= 0 {
		panel = panel[:i]
	}
	buttons := strings.Count(panel, "<button")
	shared := len(regexp.MustCompile(`<button type="button" class="(btn|lnk)"`).FindAllString(panel, -1))
	if buttons != shared {
		return fmt.Errorf("%d of %d actions are not a shared .btn or .lnk", buttons-shared, buttons)
	}
	return w.rules.wantDeclared(".rd :focus-visible", "outline", "2px solid var(--ac)")
}
