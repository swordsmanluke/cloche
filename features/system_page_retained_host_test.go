package features_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initSystemPageRetainedHostScenarios) }

// initSystemPageRetainedHostScenarios binds system_page_retained_host.feature.
// Steps run the real handler over HTTP on a real run store, with a stand-in
// Docker (systemtest.Docker) and the fake host source; clicks and
// confirmations run the real static/system.js in jsdom. With no browser, the
// width step checks the served stylesheet.
func initSystemPageRetainedHostScenarios(ctx *godog.ScenarioContext) {
	w := &retainedWorld{docker: systemtest.NewDocker()}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = retainedWorld{docker: systemtest.NewDocker()}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^(\d+) containers are retained, using (\d+) GB of writable layer$`, w.sampleRetained)
	ctx.Step(`^the operator looks over the System page at (\d+) pixels wide$`, w.openAt)
	ctx.Step(`^the retained containers header reads "([^"]*)"$`, w.headerReads)
	ctx.Step(`^the retained containers columns are "([^"]*)" followed by a delete action$`, w.columnsAre)
	ctx.Step(`^the (\d+) largest retained containers are listed, largest first$`, w.largestListed)
	ctx.Step(`^the page does not scroll sideways, only the retained containers table does$`, w.onlyTableScrolls)
	ctx.Step(`^the operator chooses "([^"]*)" under retained containers$`, w.chooses)
	ctx.Step(`^all (\d+) retained containers are listed, largest first$`, w.allListed)
	ctx.Step(`^these containers are retained:$`, w.theseRetained)
	ctx.Step(`^the operator asks to delete retained container "([^"]*)"$`, w.askDelete)
	ctx.Step(`^the delete confirmation names "([^"]*)"$`, w.confirmationNames)
	ctx.Step(`^the operator dismisses the confirmation$`, w.dismiss)
	ctx.Step(`^the retained containers are "([^"]*)"$`, w.retainedAre)
	ctx.Step(`^the operator accepts the confirmation$`, w.accept)
	ctx.Step(`^after a reload the retained containers are "([^"]*)"$`, w.afterReload)
	ctx.Step(`^there is a delete-all action for each of "([^"]*)"$`, w.deleteAllFor)
	ctx.Step(`^the operator asks to delete all retained containers for "([^"]*)"$`, w.askDeleteAll)
	ctx.Step(`^the host has (\d+) of (\d+) GB of disk used and a disk alert threshold of (\d+) percent$`, w.hostDisk)
	ctx.Step(`^the disk holds (\d+) GB of Docker images, (\d+) GB of retained containers, (\d+\.\d+) GB of run logs and a (\d+\.\d+) GB cloche\.db$`, w.diskHolds)
	ctx.Step(`^the host is at (\d+) percent CPU, (\d+\.\d+) of (\d+) GB memory and load averages (\d+\.\d+), (\d+\.\d+) and (\d+\.\d+)$`, w.hostLoad)
	ctx.Step(`^the operator looks over the System page$`, w.open)
	ctx.Step(`^the Host panel disk reads "([^"]*)" with the warning "([^"]*)"$`, w.diskReadsWithWarning)
	ctx.Step(`^the disk meter's text alternative is "([^"]*)"$`, w.meterAlt)
	ctx.Step(`^the Host panel breaks disk down as "([^"]*)"$`, w.breakdown)
	ctx.Step(`^the Host panel shows CPU "([^"]*)", Memory "([^"]*)" and Load average "([^"]*)"$`, w.hostShows)
	ctx.Step(`^the "([^"]*)" link opens the Host section of Trends$`, w.historyLink)
	ctx.Step(`^the Host panel disk reads "([^"]*)" with no warning$`, w.diskReadsNoWarning)
	ctx.Step(`^the disk meter's text alternative does not say it is above the alert threshold$`, w.meterNotAbove)
	ctx.Step(`^no containers are retained$`, w.noneRetained)
	ctx.Step(`^the retained containers section says none are retained and offers a next action$`, w.emptyState)
	ctx.Step(`^there is no delete-all action$`, w.noDeleteAll)
	ctx.Step(`^the host figures cannot be read$`, w.hostUnreadable)
	ctx.Step(`^the Host panel reports the problem and offers a next action$`, w.hostError)
	ctx.Step(`^the Projects and retained containers sections are still shown$`, w.otherSections)
	ctx.Step(`^the daemon has runs in two projects with these containers:$`, w.daemonRuns)
	ctx.Step(`^their "([^"]*)" values are "([^"]*)"$`, w.columnValues)
	ctx.Step(`^the daemon has kept containers "([^"]*)" and "([^"]*)" for "([^"]*)" and "([^"]*)" for "([^"]*)"$`, w.daemonKeptFor)
	ctx.Step(`^"([^"]*)" also has a parked run with container "([^"]*)"$`, w.parkedRun)
	ctx.Step(`^the operator deletes retained container "([^"]*)"$`, w.deleteContainer)
	ctx.Step(`^only container "([^"]*)" has been removed from Docker$`, w.removedFromDocker)
	ctx.Step(`^the operator deletes all retained containers for "([^"]*)"$`, w.deleteProject)
	ctx.Step(`^containers "([^"]*)" have been removed from Docker$`, w.removedFromDocker)
	ctx.Step(`^containers "([^"]*)" still exist$`, w.stillExist)
	ctx.Step(`^the daemon has a kept container "([^"]*)" that Docker refuses to remove$`, w.refusesRemoval)
	ctx.Step(`^an error about "([^"]*)" offers a next action$`, w.deleteErrorAbout)
	ctx.Step(`^the daemon has a kept container "([^"]*)" that was removed outside Cloche$`, w.removedOutside)
	ctx.Step(`^no delete error is shown$`, w.noDeleteError)
	ctx.Step(`^after a reload no containers are listed as retained$`, w.afterReloadNone)
	ctx.Step(`^the daemon has kept containers "([^"]*)" and "([^"]*)", and Docker cannot report the size of "([^"]*)"$`, w.unsizable)
	ctx.Step(`^the page loads with its Projects and Host sections$`, w.projectsAndHost)
	ctx.Step(`^the retained containers "([^"]*)" are both listed$`, w.retainedAre)
}

// systemDriver loads the served System page in jsdom with its real script,
// answers any confirm() as told, clicks, and reports what happened.
const systemDriver = `
const { JSDOM } = require('jsdom');
const [base, click, answer] = process.argv.slice(1);
const get = async (p) => (await fetch(base + p)).text();
(async () => {
  const dom = new JSDOM(await get('/system'), { url: base + '/system', runScripts: 'outside-only' });
  const w = dom.window;
  const confirms = [], requests = [], pending = [];
  w.confirm = (m) => { confirms.push(m); return answer === 'accept'; };
  w.fetch = (u, o) => {
    requests.push((o.method || 'GET') + ' ' + u);
    const p = fetch(new URL(u, base), o);
    pending.push(p);
    return p;
  };
  w.eval(await get('/static/system.js'));
  w.document.querySelector(click).click();
  await Promise.all(pending);
  await new Promise((r) => setTimeout(r, 50));
  const error = w.document.getElementById('retained-error');
  console.log(JSON.stringify({
    confirms, requests,
    error: error && !error.hidden ? error.textContent : '',
    visible: [...w.document.querySelectorAll('.ret-row')].filter((r) => !r.hidden).map((r) => r.dataset.container),
  }));
})().catch((e) => { console.error(e.stack || e); process.exit(1); });
`

type systemClick struct {
	Confirms []string
	Requests []string
	Error    string
	Visible  []string
}

// retainedWorld is one scenario's System page.
type retainedWorld struct {
	list      []web.RetainedContainer
	host      web.HostResources
	hostErr   error
	diskAlert int

	docker  *systemtest.Docker
	deleted *http.Response // the last direct delete
	reply   string         // its body

	dir    string
	store  *sqlite.Store
	server *httptest.Server
	page   string
	asked  string // selector of the delete button last chosen
	click  systemClick
}

func (w *retainedWorld) close() {
	if w.server != nil {
		w.server.Close()
		w.server = nil
	}
	if w.store != nil {
		w.store.Close()
		w.store = nil
		os.RemoveAll(w.dir)
	}
}

func (w *retainedWorld) get(path string) (string, error) {
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return string(b), err
}

// start creates the run store, once.
func (w *retainedWorld) start() error {
	if w.store != nil {
		return nil
	}
	var err error
	if w.dir, err = os.MkdirTemp("", "retained"); err != nil {
		return err
	}
	w.store, err = sqlite.NewStore(filepath.Join(w.dir, "cloche.db"))
	return err
}

// open serves the page on first use and (re)loads it.
func (w *retainedWorld) open() error {
	if w.server == nil {
		if err := w.start(); err != nil {
			return err
		}
		h, err := web.NewHandler(w.store, w.store,
			web.WithContainerManager(w.docker),
			web.WithHostResourcesSource(web.NewFakeHostResources(w.host, w.hostErr)),
			web.WithEngineStatusConfig(web.EngineStatusConfig{DiskAlertPercent: w.diskAlert}))
		if err != nil {
			return err
		}
		h.RescanRetained(context.Background()) // the page reads the latest background scan
		w.server = httptest.NewServer(h)
	}
	var err error
	w.page, err = w.get("/system")
	return err
}

func (w *retainedWorld) openAt(int) error { return w.open() }

const gib = 1 << 30

// seed records samples as the daemon's kept containers.
func (w *retainedWorld) seed(samples ...systemtest.Sample) error {
	if err := w.start(); err != nil {
		return err
	}
	for _, c := range samples {
		w.list = append(w.list, web.RetainedContainer{ContainerID: c.Container, SizeBytes: c.SizeBytes})
	}
	return systemtest.SeedSamples(context.Background(), w.store, w.docker, samples)
}

func (w *retainedWorld) sampleRetained(count, totalGB int) error {
	samples := systemtest.Samples()
	var total int64
	for _, c := range samples {
		total += c.SizeBytes
	}
	if len(samples) != count || total != int64(totalGB)*gib {
		return fmt.Errorf("sample is %d containers, %d bytes", len(samples), total)
	}
	return w.seed(samples...)
}

var endStates = map[string]domain.RunState{
	"failed": domain.RunStateFailed, "cancelled": domain.RunStateCancelled, "parked": domain.RunStateParked,
	"succeeded, keep-container": domain.RunStateSucceeded, "succeeded, not kept": domain.RunStateSucceeded,
}

func parseGB(s string) (int64, error) {
	var gb int64
	_, err := fmt.Sscanf(s, "%d GB", &gb)
	return gb * gib, err
}

func (w *retainedWorld) theseRetained(table *godog.Table) error {
	for _, row := range table.Rows[1:] {
		cell := func(i int) string { return row.Cells[i].Value }
		size, err := parseGB(cell(5))
		if err != nil {
			return err
		}
		if err := w.seed(systemtest.Sample{Container: cell(0), Project: cell(1), Task: cell(2), Run: cell(3),
			State: endStates[cell(4)], SizeBytes: size}); err != nil {
			return err
		}
	}
	return nil
}

func (w *retainedWorld) noneRetained() error { w.list = nil; return nil }

// section is the markup of the page section with the given id.
func (w *retainedWorld) section(id string) (string, error) {
	m := regexp.MustCompile(`(?s)<section class="panel" id="` + id + `".*?</section>`).FindString(w.page)
	if m == "" {
		return "", fmt.Errorf("no %q section", id)
	}
	return m, nil
}

var htmlTags = regexp.MustCompile(`<[^>]*>`)

// text is markup as read: no tags, single spaces.
func text(markup string) string {
	return strings.Join(strings.Fields(html.UnescapeString(htmlTags.ReplaceAllString(markup, " "))), " ")
}

func (w *retainedWorld) headerReads(want string) error {
	s, err := w.section("retained")
	if err != nil {
		return err
	}
	got := text(regexp.MustCompile(`(?s)<h2.*?</h2>`).FindString(s))
	if got != want {
		return fmt.Errorf("header reads %q, want %q", got, want)
	}
	return nil
}

func (w *retainedWorld) columnsAre(want string) error {
	s, err := w.section("retained")
	if err != nil {
		return err
	}
	var got []string
	for _, m := range regexp.MustCompile(`role="columnheader"[^>]*>([^<]+)<`).FindAllStringSubmatch(s, -1) {
		got = append(got, m[1])
	}
	if strings.Join(got, ", ") != want || !strings.Contains(s, `role="columnheader" aria-label="Action"`) {
		return fmt.Errorf("columns are %q, want %q and an action", got, want)
	}
	if n := strings.Count(s, ">Delete…</button>"); n != len(w.list) {
		return fmt.Errorf("%d delete actions for %d containers", n, len(w.list))
	}
	return nil
}

var retainedRow = regexp.MustCompile(`data-container="([^"]+)"( hidden)?>`)

// listed is the container ids of the rows on the page, in order.
func (w *retainedWorld) listed(visibleOnly bool) []string {
	var ids []string
	for _, m := range retainedRow.FindAllStringSubmatch(w.page, -1) {
		if !visibleOnly || m[2] == "" {
			ids = append(ids, m[1])
		}
	}
	return ids
}

// bySize is the scenario's containers' ids, largest first.
func (w *retainedWorld) bySize() []string {
	list := slices.Clone(w.list)
	slices.SortStableFunc(list, func(a, b web.RetainedContainer) int { return int(b.SizeBytes - a.SizeBytes) })
	var ids []string
	for _, c := range list {
		ids = append(ids, c.ContainerID)
	}
	return ids
}

func sameIDs(got, want []string) error {
	if !slices.Equal(got, want) {
		return fmt.Errorf("listed %v, want %v", got, want)
	}
	return nil
}

func (w *retainedWorld) largestListed(n int) error { return sameIDs(w.listed(true), w.bySize()[:n]) }

func (w *retainedWorld) allListed(n int) error {
	if len(w.click.Visible) != n {
		return fmt.Errorf("%d rows visible, want %d", len(w.click.Visible), n)
	}
	return sameIDs(w.click.Visible, w.bySize())
}

func (w *retainedWorld) onlyTableScrolls() error {
	css, err := w.get("/static/style.css")
	if err != nil {
		return err
	}
	if _, err := w.section("retained"); err != nil {
		return err
	}
	for _, rule := range []string{
		`(?s)\.rd \.panel \{[^}]*overflow-x: auto`,      // the panel scrolls, not the page
		`\.rd \.ret-cols \{[^}]*--row-min: 760px`,       // the table is wider than 375px
		`\.rd \.sys-bar \{[^}]*flex-wrap: wrap`,         // the header and its buttons wrap
		`\.rd \.host-row \{[^}]*120px minmax\(0, 1fr\)`, // the Host panel shrinks
	} {
		if !regexp.MustCompile(rule).MatchString(css) {
			return fmt.Errorf("stylesheet lacks %s", rule)
		}
	}
	return nil
}

// drive runs one click on the page in jsdom.
func (w *retainedWorld) drive(selector, answer string) error {
	if w.server == nil {
		if err := w.open(); err != nil {
			return err
		}
	}
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", systemDriver, w.server.URL, selector, answer)
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, out)
	}
	w.click = systemClick{}
	if err := json.Unmarshal(out, &w.click); err != nil {
		return fmt.Errorf("page driver output %q: %w", out, err)
	}
	if w.click.Error != "" {
		return errors.New(w.click.Error)
	}
	return nil
}

func (w *retainedWorld) chooses(label string) error {
	if !strings.Contains(w.page, ">"+label+"</button>") {
		return fmt.Errorf("no %q button", label)
	}
	return w.drive("#retained-toggle", "dismiss")
}

// ask chooses a delete button and dismisses its confirmation, which changes
// nothing; accept repeats the click and accepts.
func (w *retainedWorld) ask(selector string) error {
	w.asked = selector
	return w.drive(selector, "dismiss")
}

func (w *retainedWorld) askDelete(id string) error { return w.ask(`[data-delete="` + id + `"]`) }

func (w *retainedWorld) askDeleteAll(project string) error {
	return w.ask(`[data-delete-all="` + project + `"]`)
}

func (w *retainedWorld) confirmationNames(name string) error {
	if len(w.click.Confirms) != 1 || !regexp.MustCompile(` `+regexp.QuoteMeta(name)+`\?`).MatchString(w.click.Confirms[0]) {
		return fmt.Errorf("confirmations %q do not name %q", w.click.Confirms, name)
	}
	return nil
}

func (w *retainedWorld) dismiss() error {
	if len(w.click.Requests) != 0 {
		return fmt.Errorf("a dismissed confirmation sent %v", w.click.Requests)
	}
	return w.open()
}

func (w *retainedWorld) accept() error {
	if err := w.drive(w.asked, "accept"); err != nil {
		return err
	}
	if len(w.click.Requests) != 1 || !strings.HasPrefix(w.click.Requests[0], "DELETE ") {
		return fmt.Errorf("accepting sent %v, want one DELETE", w.click.Requests)
	}
	return nil
}

func (w *retainedWorld) retainedAre(want string) error {
	return sameIDs(w.listed(false), strings.Split(want, ", "))
}

func (w *retainedWorld) afterReload(want string) error {
	if err := w.open(); err != nil {
		return err
	}
	return w.retainedAre(want)
}

func (w *retainedWorld) deleteAllFor(want string) error {
	if w.server == nil {
		if err := w.open(); err != nil {
			return err
		}
	}
	var got []string
	for _, m := range regexp.MustCompile(`data-delete-all="([^"]+)"`).FindAllStringSubmatch(w.page, -1) {
		got = append(got, m[1])
	}
	return sameIDs(got, strings.Split(want, ", "))
}

func (w *retainedWorld) noDeleteAll() error {
	if strings.Contains(w.page, "data-delete-all") || strings.Contains(w.page, "Delete all for") {
		return fmt.Errorf("page offers delete-all")
	}
	return nil
}

func (w *retainedWorld) emptyState() error {
	s, err := w.section("retained")
	if err != nil {
		return err
	}
	if !strings.Contains(s, "No containers are retained.") || !strings.Contains(s, `<a href="/">Check recent runs on Status</a>`) {
		return fmt.Errorf("no empty state with a next action: %s", text(s))
	}
	return nil
}

func (w *retainedWorld) hostDisk(used, total, alert int) error {
	w.host.DiskUsedBytes, w.host.DiskTotalBytes = int64(used)*gib, int64(total)*gib
	w.host.DiskPercent = (used*100 + total/2) / total
	w.diskAlert = alert
	return nil
}

func (w *retainedWorld) diskHolds(images, containers int, logs, db float64) error {
	w.host.ImagesBytes, w.host.ContainersBytes = int64(images)*gib, int64(containers)*gib
	w.host.RunLogsBytes, w.host.DatabaseBytes = int64(logs*gib), int64(db*gib)
	return nil
}

func (w *retainedWorld) hostLoad(cpu int, used float64, total int, l1, l5, l15 float64) error {
	w.host.CPUPercent = cpu
	w.host.MemoryUsedBytes, w.host.MemoryTotalBytes = int64(used*gib), int64(total)*gib
	w.host.Load1, w.host.Load5, w.host.Load15 = l1, l5, l15
	return nil
}

func (w *retainedWorld) hostUnreadable() error {
	w.hostErr = errors.New("statfs: permission denied")
	return nil
}

func (w *retainedWorld) hostContains(parts ...string) error {
	s, err := w.section("host")
	if err != nil {
		return err
	}
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return fmt.Errorf("Host panel lacks %q: %s", p, text(s))
		}
	}
	return nil
}

func (w *retainedWorld) diskReadsWithWarning(reading, warning string) error {
	return w.hostContains(">"+reading+"</span>", `<span class="pill p-warn">`+warning+"</span>")
}

func (w *retainedWorld) diskReadsNoWarning(reading string) error {
	if strings.Contains(w.page, "p-warn\">above") {
		return fmt.Errorf("disk carries a warning")
	}
	return w.hostContains(">" + reading + "</span>")
}

func (w *retainedWorld) meterAlt(alt string) error {
	return w.hostContains(`role="img" aria-label="` + alt + `"`)
}

func (w *retainedWorld) meterNotAbove() error {
	m := regexp.MustCompile(`class="host-meter[^"]*" role="img" aria-label="([^"]+)"`).FindStringSubmatch(w.page)
	if m == nil || strings.Contains(m[1], "above the alert threshold") {
		return fmt.Errorf("disk meter text alternative: %v", m)
	}
	return nil
}

func (w *retainedWorld) breakdown(want string) error {
	return w.hostContains(`<div class="host-breakdown">` + want + "</div>")
}

func (w *retainedWorld) hostShows(cpu, memory, load string) error {
	return w.hostContains(">"+cpu+"</dd>", ">"+memory+"</dd>", ">"+load+"</span>")
}

func (w *retainedWorld) historyLink(label string) error {
	if err := w.hostContains(`href="/trends#host">` + label + "</a>"); err != nil {
		return err
	}
	// A new daemon has no run history, so Trends shows sample data.
	trends, err := w.get("/trends")
	if err == nil && !strings.Contains(trends, `<section id="host"`) {
		err = fmt.Errorf("Trends has no #host section")
	}
	return err
}

func (w *retainedWorld) hostError() error {
	return w.hostContains("Could not read the host figures", "<code>cloche doctor</code>", ">reload this page</a>")
}

func (w *retainedWorld) otherSections() error {
	if !strings.Contains(w.page, `id="sys-projects-h"`) {
		return fmt.Errorf("no Projects section")
	}
	return w.retainedAreShown()
}

func (w *retainedWorld) retainedAreShown() error {
	s, err := w.section("retained")
	if err == nil && strings.Contains(s, "Could not read") {
		err = fmt.Errorf("retained containers section reports an error")
	}
	return err
}

// run records one run whose container Docker still has.
func (w *retainedWorld) run(container, project string, state domain.RunState, kept bool, size int64) error {
	if err := w.start(); err != nil {
		return err
	}
	w.docker.Add(container, size)
	return systemtest.SeedRun(context.Background(), w.store, systemtest.Run{ID: "run-" + container,
		ProjectDir: "/work/" + project, TaskID: "task-" + container, Container: container,
		State: state, Kept: kept, Ended: time.Now().Add(-time.Hour)})
}

func (w *retainedWorld) daemonRuns(table *godog.Table) error {
	for _, row := range table.Rows[1:] {
		cell := func(i int) string { return row.Cells[i].Value }
		state, ok := endStates[cell(2)]
		if !ok {
			return fmt.Errorf("unknown run end %q", cell(2))
		}
		size, err := parseGB(cell(3))
		if err != nil {
			return err
		}
		// A parked run is flagged kept too, the worst case for leaving it out.
		if err := w.run(cell(0), cell(1), state, cell(2) != "succeeded, not kept", size); err != nil {
			return err
		}
	}
	return nil
}

func (w *retainedWorld) columnValues(column, want string) error {
	if column != "Kept because" {
		return fmt.Errorf("unknown column %q", column)
	}
	var got []string
	for _, m := range regexp.MustCompile(`class="mono">[^<]*</span>\s*<span role="cell">([^<]*)</span>`).FindAllStringSubmatch(w.page, -1) {
		got = append(got, m[1])
	}
	return sameIDs(got, strings.Split(want, ", "))
}

func (w *retainedWorld) daemonKeptFor(a, b, project, c, other string) error {
	for i, id := range []string{a, b, c} {
		in := project
		if id == c {
			in = other
		}
		if err := w.run(id, in, domain.RunStateFailed, true, int64(3-i)*gib); err != nil {
			return err
		}
	}
	return nil
}

func (w *retainedWorld) parkedRun(project, container string) error {
	return w.run(container, project, domain.RunStateParked, true, 9*gib)
}

// delete sends the request the page's delete buttons send.
func (w *retainedWorld) delete(path string) error {
	if w.server == nil {
		if err := w.open(); err != nil {
			return err
		}
	}
	req, err := http.NewRequest(http.MethodDelete, w.server.URL+path, nil)
	if err != nil {
		return err
	}
	if w.deleted, err = http.DefaultClient.Do(req); err != nil {
		return err
	}
	defer w.deleted.Body.Close()
	body, err := io.ReadAll(w.deleted.Body)
	w.reply = string(body)
	return err
}

func (w *retainedWorld) deleteContainer(id string) error {
	return w.delete("/system/containers/" + id)
}

func (w *retainedWorld) deleteProject(project string) error {
	return w.delete("/system/projects/" + project + "/containers")
}

func (w *retainedWorld) removedFromDocker(want string) error {
	return sameIDs(w.docker.Removed(), strings.Split(want, ", "))
}

func (w *retainedWorld) stillExist(want string) error {
	for _, id := range strings.Split(want, ", ") {
		if !w.docker.Exists(id) {
			return fmt.Errorf("container %s is gone", id)
		}
	}
	return nil
}

func (w *retainedWorld) refusesRemoval(id string) error {
	w.docker.RemoveErr[id] = errors.New("removing container: device or resource busy")
	return w.run(id, "cloche", domain.RunStateFailed, true, gib)
}

func (w *retainedWorld) deleteErrorAbout(id string) error {
	var body struct{ Error string }
	if err := json.Unmarshal([]byte(w.reply), &body); err != nil {
		return fmt.Errorf("reply %q: %w", w.reply, err)
	}
	for _, part := range []string{"Could not delete container " + id, "cloche doctor", "try again"} {
		if !strings.Contains(body.Error, part) {
			return fmt.Errorf("error %q lacks %q", body.Error, part)
		}
	}
	return nil
}

func (w *retainedWorld) removedOutside(id string) error {
	if err := w.run(id, "cloche", domain.RunStateFailed, true, gib); err != nil {
		return err
	}
	return w.docker.Remove(context.Background(), id)
}

func (w *retainedWorld) noDeleteError() error {
	if w.deleted.StatusCode != http.StatusOK {
		return fmt.Errorf("delete replied %s: %s", w.deleted.Status, w.reply)
	}
	return nil
}

func (w *retainedWorld) afterReloadNone() error {
	if err := w.open(); err != nil {
		return err
	}
	// The row is gone because the run is no longer flagged, not only hidden.
	run, err := w.store.GetRun(context.Background(), "run-vanished")
	if err != nil {
		return err
	}
	if run.ContainerKept {
		return errors.New("the run is still flagged as keeping its container")
	}
	return w.emptyState()
}

func (w *retainedWorld) unsizable(a, b, unsized string) error {
	w.docker.SizeErr[unsized] = errors.New("inspecting container size: timeout")
	for _, id := range []string{a, b} {
		if err := w.run(id, "cloche", domain.RunStateFailed, true, gib); err != nil {
			return err
		}
	}
	return nil
}

func (w *retainedWorld) projectsAndHost() error {
	if !strings.Contains(w.page, `id="sys-projects-h"`) {
		return errors.New("no Projects section")
	}
	_, err := w.section("host")
	return err
}
