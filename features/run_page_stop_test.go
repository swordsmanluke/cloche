package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initRunPageStopScenarios) }

// stopDriver opens the Run page markup in jsdom at its real URL, runs the
// page's static/run-page.js, clicks Stop (answering the confirmation as told)
// and lets the page's own requests go to the real server. It reports what the
// page then shows and what it sent.
const stopDriver = `
const { JSDOM, VirtualConsole } = require('jsdom');
const fs = require('fs');
const [htmlPath, jsPath, pageURL, answer, click] = process.argv.slice(1);
const confirms = [], requests = [], reloads = [];
let inflight = 0;
const vc = new VirtualConsole();
vc.on('jsdomError', (e) => { if (/navigation/i.test(e.message)) reloads.push(e.message); });
const dom = new JSDOM(fs.readFileSync(htmlPath, 'utf8'), { url: pageURL, runScripts: 'outside-only', virtualConsole: vc });
const w = dom.window;
w.confirm = (t) => { confirms.push(t); return answer === 'accept'; };
w.fetch = (u, o) => {
  const url = new URL(u, pageURL).toString();
  requests.push({ url: new URL(url).pathname, method: (o && o.method) || 'GET' });
  inflight++;
  return fetch(url, o).finally(() => { inflight--; });
};
w.eval(fs.readFileSync(jsPath, 'utf8'));
w.document.body.setAttribute('data-marker', 'same-document');
const text = (el) => el ? el.textContent.replace(/\s+/g, ' ').trim() : '';
const stopBtn = () => [...w.document.querySelectorAll('.page-head .task-actions button')].find((b) => text(b) === 'Stop');
(async () => {
  if (click === 'click') stopBtn().click();
  for (let i = 0; i < 40; i++) { await new Promise((r) => setTimeout(r, 50)); if (inflight === 0 && i > 3) break; }
  const status = w.document.getElementById('run-action-status');
  console.log(JSON.stringify({
    confirms, requests, reloads: reloads.length,
    marker: w.document.body.getAttribute('data-marker'),
    hasStop: !!stopBtn(), stopDisabled: !!(stopBtn() && stopBtn().disabled),
    banner: text(w.document.querySelector('.task-banner[role="status"]')),
    errorShown: !!status && !status.hidden, errorText: status ? text(status) : '',
    attemptPill: text(w.document.querySelector('.run-att.row-sel .pill')),
  }));
})();
`

type stopPageState struct {
	Confirms     []string
	Requests     []struct{ URL, Method string }
	Reloads      int
	Marker       string
	HasStop      bool
	StopDisabled bool
	Banner       string
	ErrorShown   bool
	ErrorText    string
	AttemptPill  string
}

type noopRuntime struct{ ports.ContainerRuntime }

func (noopRuntime) Stop(context.Context, string) error { return nil }

func initRunPageStopScenarios(ctx *godog.ScenarioContext) {
	w := &runPageWorld{}
	var (
		pages                []string
		failStop             bool
		onPage               int // 1-based attempt the user is on
		last                 *stopPageState
		stopCalls            int
		taskConfirm, taskURL string // what the Task page's Stop has before the click
	)
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		pages, failStop, onPage, last, stopCalls, taskConfirm, taskURL = nil, false, 0, nil, 0, "", ""
		return c, nil
	})

	// setup wires the handler to the real daemon StopRun (as the Task page's
	// Stop test does) and a tracker that lists the task.
	setup := func() error {
		if err := w.init(); err != nil {
			return err
		}
		if w.opts != nil {
			return nil
		}
		srv := adaptgrpc.NewClocheServerWithCaptures(w.store, w.store, noopRuntime{}, "")
		w.opts = []web.HandlerOption{
			web.WithTaskProvider(&fakeTaskTracker{tasks: []web.TaskEntry{{ID: "ck-42", Title: "Add retry budget", Status: "in-progress", Assigned: true}}}),
			web.WithStopRunFunc(func(c context.Context, taskID string) error {
				stopCalls++
				if failStop {
					return fmt.Errorf("daemon refused to stop %s", taskID)
				}
				_, err := srv.StopRun(c, &pb.StopRunRequest{TaskId: taskID})
				return err
			}),
		}
		return nil
	}
	seed := func(state domain.RunState) error {
		if err := setup(); err != nil {
			return err
		}
		r, err := w.seed(state, false)
		if err != nil {
			return err
		}
		res := domain.AttemptResultRunning
		switch state {
		case domain.RunStateSucceeded:
			res = domain.AttemptResultSucceeded
		case domain.RunStateCancelled:
			res = domain.AttemptResultCancelled
		}
		return w.store.SaveAttempt(context.Background(), &domain.Attempt{ID: r.AttemptID, TaskID: r.TaskID, StartedAt: r.StartedAt, Result: res})
	}
	slug := func() string { return filepath.Base(w.dir) }

	hasStopButton := func(page string) bool {
		return regexp.MustCompile(`(?s)<div class="task-actions">.*?</div>`).FindString(page) != "" &&
			regexp.MustCompile(`<button[^>]*data-action="stop"[^>]*>Stop</button>`).MatchString(page)
	}
	// drive runs the page in jsdom against the live server.
	drive := func(n int, answer, click string) (*stopPageState, error) {
		if _, err := w.get("/"); err != nil && w.server == nil { // starts the server
			return nil, err
		}
		path := "/" + slug() + "/tasks/ck-42/runs/" + w.runIDs[n-1]
		resp, err := http.Get(w.server.URL + path)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp("", "runstop")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		htmlPath := filepath.Join(dir, "page.html")
		if err := os.WriteFile(htmlPath, b, 0o644); err != nil {
			return nil, err
		}
		abs, err := filepath.Abs(webDir)
		if err != nil {
			return nil, err
		}
		cmd := exec.Command("node", "-e", stopDriver, htmlPath, filepath.Join(abs, "static/run-page.js"), w.server.URL+path, answer, click)
		cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("page driver: %v\n%s", err, out)
		}
		st := &stopPageState{}
		if err := json.Unmarshal(out, st); err != nil {
			return nil, fmt.Errorf("%v: %s", err, out)
		}
		return st, nil
	}
	runState := func() (domain.RunState, domain.AttemptResult, error) {
		r, err := w.store.GetRun(context.Background(), w.runIDs[0])
		if err != nil {
			return "", "", err
		}
		a, err := w.store.GetAttempt(context.Background(), r.AttemptID)
		if err != nil {
			return "", "", err
		}
		return r.State, a.Result, nil
	}
	taskPageStop := func() (confirm, url string, err error) {
		resp, err := http.Get(w.server.URL + "/" + slug() + "/tasks/ck-42")
		if err != nil {
			return "", "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", "", err
		}
		btn := regexp.MustCompile(`<button[^>]*data-action="stop"[^>]*>`).FindString(string(b))
		if btn == "" {
			return "", "", fmt.Errorf("Task page has no Stop button (status %d)", resp.StatusCode)
		}
		c := regexp.MustCompile(`data-confirm="([^"]*)"`).FindStringSubmatch(btn)
		u := regexp.MustCompile(`data-stop-url="([^"]*)"`).FindStringSubmatch(btn)
		if c == nil || u == nil {
			return "", "", fmt.Errorf("Task page Stop lacks confirm or endpoint: %s", btn)
		}
		return strings.NewReplacer("&#39;", "'", "&amp;", "&").Replace(c[1]), u[1], nil
	}

	ctx.Step(`^a task whose attempt is running$`, func() error { return seed(domain.RunStateRunning) })
	ctx.Step(`^a task whose attempt is waiting$`, func() error { return seed(domain.RunStateWaiting) })
	ctx.Step(`^a task whose attempt has finished$`, func() error { return seed(domain.RunStateSucceeded) })
	ctx.Step(`^a task whose attempt was cancelled$`, func() error { return seed(domain.RunStateCancelled) })
	ctx.Step(`^the user opens the Run page of that attempt$`, func() error {
		if err := w.openAttempt(len(w.runIDs)); err != nil {
			return err
		}
		pages = []string{w.page}
		return nil
	})
	ctx.Step(`^the user opens the Run page of each of those attempts$`, func() error {
		pages = nil
		for i := range w.runIDs {
			if err := w.openAttempt(i + 1); err != nil {
				return err
			}
			pages = append(pages, w.page)
		}
		return nil
	})
	ctx.Step(`^the page header has a "Stop" button$`, func() error {
		if len(pages) != 1 {
			return fmt.Errorf("%d pages open", len(pages))
		}
		// The button must sit in the page header's actions, not elsewhere.
		head := regexp.MustCompile(`(?s)<div class="page-head">.*?</div>\s*</div>`).FindString(pages[0])
		if !strings.Contains(head, `data-action="stop"`) || !hasStopButton(pages[0]) {
			return fmt.Errorf("page header has no Stop button:\n%s", head)
		}
		return nil
	})
	ctx.Step(`^neither page has a "Stop" button$`, func() error {
		if len(pages) != 2 {
			return fmt.Errorf("%d pages open, want 2", len(pages))
		}
		for i, p := range pages {
			if strings.Contains(p, `>Stop</button>`) || strings.Contains(p, `data-action="stop"`) {
				return fmt.Errorf("page %d has a Stop button", i+1)
			}
		}
		return nil
	})

	ctx.Step(`^the user is on the Run page of that attempt$`, func() error {
		if err := w.openAttempt(len(w.runIDs)); err != nil {
			return err
		}
		onPage = len(w.runIDs)
		return nil
	})
	ctx.Step(`^the stop request will fail with an error$`, func() error { failStop = true; return nil })
	ctx.Step(`^the user clicks "Stop" and declines the confirmation$`, func() error {
		var err error
		if taskConfirm, taskURL, err = taskPageStop(); err != nil {
			return err
		}
		last, err = drive(onPage, "decline", "click")
		return err
	})
	ctx.Step(`^the user clicks "Stop" and accepts the confirmation$`, func() error {
		var err error
		if taskConfirm, taskURL, err = taskPageStop(); err != nil {
			return err
		}
		last, err = drive(onPage, "accept", "click")
		return err
	})
	ctx.Step(`^the confirmation text is the one the Task page's Stop asks$`, func() error {
		want := taskConfirm
		if len(last.Confirms) != 1 || !strings.HasPrefix(last.Confirms[0], want) {
			return fmt.Errorf("confirmation %q, Task page asks %q", last.Confirms, want)
		}
		return nil
	})
	ctx.Step(`^no stop request is sent$`, func() error {
		for _, r := range last.Requests {
			if r.Method == "POST" {
				return fmt.Errorf("page sent %s %s", r.Method, r.URL)
			}
		}
		if stopCalls != 0 {
			return fmt.Errorf("daemon was asked to stop %d times", stopCalls)
		}
		return nil
	})
	ctx.Step(`^the attempt is still running$`, func() error {
		st, res, err := runState()
		if err != nil {
			return err
		}
		if st != domain.RunStateRunning || res != domain.AttemptResultRunning {
			return fmt.Errorf("run is %s, attempt %s; want running", st, res)
		}
		return nil
	})
	ctx.Step(`^a stop request is sent to the same endpoint the Task page's Stop uses for that run$`, func() error {
		want := taskURL
		if want != "/api/runs/"+w.runIDs[0]+"/stop" {
			return fmt.Errorf("Task page Stop endpoint %q is not for run %s", want, w.runIDs[0])
		}
		for _, r := range last.Requests {
			if r.Method == "POST" && r.URL == want {
				return nil
			}
		}
		return fmt.Errorf("page sent %v, want POST %s", last.Requests, want)
	})
	ctx.Step(`^the daemon marks the attempt cancelled$`, func() error {
		st, res, err := runState()
		if err != nil {
			return err
		}
		if st != domain.RunStateCancelled || res != domain.AttemptResultCancelled {
			return fmt.Errorf("run is %s, attempt %s; want cancelled", st, res)
		}
		return nil
	})
	ctx.Step(`^the page shows the attempt as cancelled without a reload$`, func() error {
		if last.Reloads != 0 || last.Marker != "same-document" {
			return fmt.Errorf("page reloaded (navigations %d, marker %q)", last.Reloads, last.Marker)
		}
		if !strings.EqualFold(last.AttemptPill, "Cancelled") || !strings.Contains(strings.ToLower(last.Banner), "cancelled") {
			return fmt.Errorf("attempt pill %q, banner %q; want cancelled", last.AttemptPill, last.Banner)
		}
		return nil
	})
	ctx.Step(`^the "Stop" button is gone$`, func() error {
		if last.HasStop {
			return fmt.Errorf("Stop button is still on the page")
		}
		return nil
	})
	ctx.Step(`^the error is shown in the banner under the header$`, func() error {
		if !last.ErrorShown || !strings.Contains(last.ErrorText, "daemon refused to stop ck-42") {
			return fmt.Errorf("banner shown=%v text=%q", last.ErrorShown, last.ErrorText)
		}
		return nil
	})
	ctx.Step(`^the "Stop" button is still shown$`, func() error {
		if !last.HasStop || last.StopDisabled {
			return fmt.Errorf("Stop shown=%v disabled=%v", last.HasStop, last.StopDisabled)
		}
		return nil
	})

	ctx.Step(`^the tracked docs are searched for the Run page Stop$`, func() error { return nil })
	ctx.Step(`^web\-dashboard\.md describes the Run page Stop, when it is shown and how it relates to the Task page Stop$`, func() error {
		out, err := exec.Command("git", "ls-files", "--", "../docs/web-dashboard.md").Output()
		if err != nil || len(out) == 0 {
			return fmt.Errorf("docs/web-dashboard.md is not tracked")
		}
		b, err := os.ReadFile("../docs/web-dashboard.md")
		if err != nil {
			return err
		}
		sec := regexp.MustCompile(`(?s)### Run page: Stop\n(.*?)(\n### |\n## |$)`).FindStringSubmatch(string(b))
		if sec == nil {
			return fmt.Errorf("web-dashboard.md has no \"Run page: Stop\" section")
		}
		low := strings.ToLower(sec[1])
		for _, want := range []string{"running", "waiting", "same endpoint", "task page", "post /api/runs/{id}/stop", "confirm", "banner", "without a reload"} {
			if !strings.Contains(low, want) {
				return fmt.Errorf("Run page Stop section lacks %q", want)
			}
		}
		return nil
	})
}
