package features_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
)

func init() { registerScenarios(initSystemDeleteProgressScenarios) }

// deleteDriver loads the served System page in jsdom with the real
// static/system.js, clicks a Delete button, answers confirm() as told and, when
// asked to hold, keeps the DELETE request from being sent so the page stays in
// flight while it is inspected. Then it releases the request and inspects again.
const deleteDriver = `
const { JSDOM } = require('jsdom');
const [base, click, answer, hold] = process.argv.slice(1);
(async () => {
  const page = await (await fetch(base + '/system')).text();
  const dom = new JSDOM(page, { url: base + '/system', runScripts: 'outside-only' });
  const w = dom.window, d = w.document;
  const requests = [];
  let release;
  const gate = new Promise((r) => { release = r; });
  const pending = [];
  w.confirm = () => answer === 'accept';
  w.fetch = (u, o) => {
    requests.push(((o && o.method) || 'GET') + ' ' + u);
    const p = (hold === 'hold' ? gate : Promise.resolve()).then(() => fetch(new URL(u, base), o));
    pending.push(p);
    return p;
  };
  w.eval(await (await fetch(base + '/static/system.js')).text());
  const snap = () => {
    const err = d.getElementById('retained-error');
    return {
      spinners: d.querySelectorAll('.sys-spinner').length,
      error: err && !err.hidden ? err.textContent : '',
      rows: [...d.querySelectorAll('.ret-row')].map((r) => {
        const b = r.querySelector('button');
        return { id: r.dataset.container, spinner: !!r.querySelector('.sys-spinner'), text: r.textContent.replace(/\s+/g, ' ').trim(),
                 disabled: b.disabled, busy: b.getAttribute('aria-busy') };
      }),
    };
  };
  d.querySelector(click).click();
  await new Promise((r) => setTimeout(r, 50));
  const inflight = snap();
  release();
  await Promise.all(pending);
  await new Promise((r) => setTimeout(r, 100));
  console.log(JSON.stringify({ requests, inflight, after: snap() }));
})().catch((e) => { console.error(e.stack || e); process.exit(1); });
`

type deleteRow struct {
	ID       string
	Spinner  bool
	Text     string
	Disabled bool
	Busy     *string
}

type deleteSnap struct {
	Spinners int
	Error    string
	Rows     []deleteRow
}

func (s deleteSnap) row(id string) (deleteRow, error) {
	for _, r := range s.Rows {
		if r.ID == id {
			return r, nil
		}
	}
	return deleteRow{}, fmt.Errorf("container %s is not listed", id)
}

type deleteWorld struct {
	docker *systemtest.Docker
	ids    []string
	dir    string
	store  *sqlite.Store
	server *httptest.Server
	out    struct {
		Requests []string
		Inflight deleteSnap
		After    deleteSnap
	}
}

func (w *deleteWorld) close() {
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

func (w *deleteWorld) lists(n int) error {
	var err error
	if w.dir, err = os.MkdirTemp("", "delete-progress"); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(filepath.Join(w.dir, "cloche.db")); err != nil {
		return err
	}
	samples := systemtest.Samples()[:n]
	for _, s := range samples {
		w.ids = append(w.ids, s.Container)
	}
	if err := systemtest.SeedSamples(context.Background(), w.store, w.docker, samples); err != nil {
		return err
	}
	h, err := web.NewHandler(w.store, w.store, web.WithContainerManager(w.docker))
	if err != nil {
		return err
	}
	h.RescanRetained(context.Background())
	w.server = httptest.NewServer(h)
	return nil
}

func (w *deleteWorld) drive(id, answer, hold string) error {
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", deleteDriver, w.server.URL, `[data-delete="`+id+`"]`, answer, hold)
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, out)
	}
	return json.Unmarshal(out, &w.out)
}

func (w *deleteWorld) inflight() (deleteRow, error) { return w.out.Inflight.row(w.ids[0]) }

func (w *deleteWorld) clickAndHold() error { return w.drive(w.ids[0], "accept", "hold") }

func (w *deleteWorld) clickSucceeds() error { return w.drive(w.ids[0], "accept", "") }

func (w *deleteWorld) clickFails(msg string) error {
	w.docker.RemoveErr[w.ids[0]] = errors.New(msg)
	return w.drive(w.ids[0], "accept", "")
}

func (w *deleteWorld) decline() error { return w.drive(w.ids[0], "decline", "") }

func (w *deleteWorld) spinnerAndLabel() error {
	r, err := w.inflight()
	if err != nil {
		return err
	}
	if !r.Spinner || !strings.Contains(r.Text, "Deleting") {
		return fmt.Errorf("row while deleting: spinner=%v text=%q", r.Spinner, r.Text)
	}
	return nil
}

func (w *deleteWorld) disabled() error {
	r, err := w.inflight()
	if err != nil {
		return err
	}
	if !r.Disabled {
		return errors.New("the Delete button is enabled while the delete is in flight")
	}
	return nil
}

func (w *deleteWorld) busy() error {
	r, err := w.inflight()
	if err != nil {
		return err
	}
	if r.Busy == nil || *r.Busy != "true" {
		return fmt.Errorf("aria-busy is %v, want true", r.Busy)
	}
	return nil
}

func (w *deleteWorld) otherRowIdle() error {
	r, err := w.out.Inflight.row(w.ids[1])
	if err != nil {
		return err
	}
	if r.Spinner || strings.Contains(r.Text, "Deleting") {
		return fmt.Errorf("the other row shows busy state: %q", r.Text)
	}
	return nil
}

func (w *deleteWorld) noSpinner() error {
	if w.out.After.Spinners != 0 {
		return fmt.Errorf("%d spinners left", w.out.After.Spinners)
	}
	return nil
}

func (w *deleteWorld) gone() error {
	if _, err := w.out.After.row(w.ids[0]); err == nil {
		return errors.New("the container is still listed")
	}
	if !w.docker.Exists(w.ids[0]) {
		return nil
	}
	return errors.New("the container still exists in Docker")
}

func (w *deleteWorld) stillListed() error {
	if _, err := w.out.After.row(w.ids[0]); err != nil {
		return err
	}
	return nil
}

func (w *deleteWorld) showsError(msg string) error {
	if !strings.Contains(w.out.After.Error, msg) {
		return fmt.Errorf("error shown is %q, want it to contain %q", w.out.After.Error, msg)
	}
	return nil
}

func (w *deleteWorld) enabledAgain() error {
	r, err := w.out.After.row(w.ids[0])
	if err != nil {
		return err
	}
	if r.Disabled || r.Busy != nil || strings.Contains(r.Text, "Deleting") {
		return fmt.Errorf("button not restored: disabled=%v busy=%v text=%q", r.Disabled, r.Busy, r.Text)
	}
	return nil
}

func (w *deleteWorld) noRequest() error {
	for _, r := range w.out.Requests {
		if strings.HasPrefix(r, "DELETE ") {
			return fmt.Errorf("a declined confirmation sent %v", w.out.Requests)
		}
	}
	return nil
}

func (w *deleteWorld) declinedNoSpinner() error {
	if w.out.Inflight.Spinners != 0 || w.out.After.Spinners != 0 {
		return errors.New("a spinner is shown though the delete was declined")
	}
	return nil
}

func initSystemDeleteProgressScenarios(ctx *godog.ScenarioContext) {
	w := &deleteWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = deleteWorld{docker: systemtest.NewDocker()}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^the System page lists a retained container$`, func() error { return w.lists(1) })
	ctx.Step(`^the System page lists two retained containers$`, func() error { return w.lists(2) })
	ctx.Step(`^the user confirms deleting (?:that|the first) container and the delete has not finished$`, w.clickAndHold)
	ctx.Step(`^the user confirms deleting that container and the delete succeeds$`, w.clickSucceeds)
	ctx.Step(`^the user confirms deleting that container and the delete fails with "([^"]*)"$`, w.clickFails)
	ctx.Step(`^the user declines the delete confirmation$`, w.decline)
	ctx.Step(`^the row shows a spinner and the Delete button says it is deleting$`, w.spinnerAndLabel)
	ctx.Step(`^the Delete button of that row is disabled$`, w.disabled)
	ctx.Step(`^the button is marked busy for assistive technology$`, w.busy)
	ctx.Step(`^the second container's row shows no spinner and no "Deleting" label$`, w.otherRowIdle)
	ctx.Step(`^no spinner is left on the page$`, w.noSpinner)
	ctx.Step(`^the container is no longer listed$`, w.gone)
	ctx.Step(`^the page shows the error "([^"]*)"$`, w.showsError)
	ctx.Step(`^the spinner is gone$`, w.noSpinner)
	ctx.Step(`^the Delete button of that row is enabled again$`, w.enabledAgain)
	ctx.Step(`^the container is still listed$`, w.stillListed)
	ctx.Step(`^no delete request is sent$`, w.noRequest)
	ctx.Step(`^the row shows no spinner$`, w.declinedNoSpinner)

	var doc string
	ctx.Step(`^the dashboard documentation docs/web-dashboard.md$`, func() error {
		b, err := os.ReadFile("../docs/web-dashboard.md")
		doc = string(b)
		return err
	})
	ctx.Step(`^the System page section is read$`, func() error {
		m := regexp.MustCompile(`(?s)\n## System page\n(.*?)\n---`).FindStringSubmatch(doc)
		if m == nil {
			return errors.New("no System page section")
		}
		doc = m[1]
		return nil
	})
	ctx.Step(`^it describes the busy state, the disabled control and the error shown on failure$`, func() error {
		for _, want := range []string{"spinner", "Deleting", "aria-busy", "disabled", "error is shown", "enabled again"} {
			if !strings.Contains(doc, want) {
				return fmt.Errorf("System page section does not mention %q", want)
			}
		}
		return nil
	})
}
