package features_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initLiveMorphInFlightScenarios) }

// The live refresh is driven for real: project-tasks.js (the morph) and
// status.js (the click handlers that disable buttons) run in jsdom, from
// internal/adapters/web/node_modules.
const lmifDriver = `
const fs = require('fs'), path = require('path');
const web = process.argv[1];
const { JSDOM } = require(path.join(web, 'node_modules/jsdom'));
const spec = JSON.parse(fs.readFileSync(0, 'utf8'));
const dom = new JSDOM('<body><div id="r">' + spec.before + '</div></body>', { runScripts: 'outside-only' });
const w = dom.window;
w.confirm = () => true;
w.fetch = () => new Promise(() => {}); // the request never finishes: it is in flight
w.eval(fs.readFileSync(path.join(web, 'static/status.js'), 'utf8'));
const api = require(path.join(web, 'static/project-tasks.js'))(w);
const d = w.document;
const r = d.getElementById('r');
[...r.querySelectorAll('.row')].forEach((n, i) => { n.__orig = i; });
if (spec.click) d.querySelector(spec.click).click();
const next = new w.DOMParser().parseFromString('<body><div id="r">' + spec.after + '</div></body>', 'text/html');
api.morph(r, next.getElementById('r'));
const rows = [...r.querySelectorAll('.row')].map((n) => ({
  orig: n.__orig === undefined ? -1 : n.__orig,
  text: n.textContent.replace(/\s+/g, ' ').trim(),
  disabled: [...n.querySelectorAll('button')].map((b) => b.disabled),
}));
process.stdout.write(JSON.stringify({ rows }));
`

type lmifRow struct {
	Orig     int    `json:"orig"`
	Text     string `json:"text"`
	Disabled []bool `json:"disabled"`
}

type lmifState struct {
	before, after, click string
	rows                 []lmifRow
}

func (s *lmifState) run() error {
	web := filepath.Join(removalRepoRoot(), "internal", "adapters", "web")
	in, _ := json.Marshal(map[string]string{"before": s.before, "after": s.after, "click": s.click})
	cmd := exec.CommandContext(context.Background(), "node", "-e", lmifDriver, web)
	cmd.Stdin = bytes.NewReader(in)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("morph driver (needs node and jsdom: npm install in %s): %v\n%s", web, err, errb.String())
	}
	var res struct{ Rows []lmifRow }
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return fmt.Errorf("driver output %q: %v", out.String(), err)
	}
	s.rows = res.Rows
	return nil
}

func lmifRunning(target, href, step, attrs string) string {
	title := `<span class="status-title">T</span>`
	if href != "" {
		title = `<a class="status-title" href="` + href + `">T</a>`
	}
	return `<div class="row status-row"><span class="status-task">` + title + `</span><span class="mono">` + step +
		`</span><span><button type="button" class="btn" data-cancel-target="` + target + `" data-stop-url="/stop/` + target + `"` + attrs + `>Cancel</button></span></div>`
}

func lmifAttn(kind, title, reason, attrs string) string {
	return `<div class="row attn-row" data-kind="` + kind + `"><span class="attn-title">` + title + `</span><span class="why">` + reason +
		`</span><div class="attn-form" hidden></div><div class="attn-msg" hidden></div><div class="attn-actions"><button type="button" class="btn" data-do="Retry" data-act="post" data-url="/act"` + attrs + `>Retry</button></div></div>`
}

func (s *lmifState) expectRows(texts ...string) error {
	if len(s.rows) != len(texts) {
		return fmt.Errorf("want %d rows, got %d: %+v", len(texts), len(s.rows), s.rows)
	}
	for i, t := range texts {
		if !strings.Contains(s.rows[i].Text, t) {
			return fmt.Errorf("row %d = %q, want it to contain %q", i, s.rows[i].Text, t)
		}
	}
	return nil
}

func (s *lmifState) expectDisabled(want bool) error {
	if len(s.rows) != 1 || len(s.rows[0].Disabled) != 1 {
		return fmt.Errorf("want one row with one button, got %+v", s.rows)
	}
	if got := s.rows[0].Disabled[0]; got != want {
		return fmt.Errorf("button disabled = %v, want %v", got, want)
	}
	return nil
}

func (s *lmifState) expectPositional() error {
	for i, r := range s.rows {
		if r.Orig != i {
			return fmt.Errorf("row %d is the node that was at position %d: %+v", i, r.Orig, s.rows)
		}
	}
	return nil
}

func initLiveMorphInFlightScenarios(ctx *godog.ScenarioContext) {
	s := &lmifState{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*s = lmifState{}
		return c, nil
	})

	ctx.Step(`^a Running row with a Cancel button the user has just clicked$`, func() error {
		s.before = lmifRunning("run-1", "/p/tasks/t1", "build", "")
		s.after = s.before
		s.click = "button[data-cancel-target]"
		return nil
	})
	ctx.Step(`^the live refresh applies server HTML in which the button has no disabled attribute$`, s.run)
	ctx.Step(`^the Cancel button is still disabled$`, func() error { return s.expectDisabled(true) })
	ctx.Step(`^a Needs\-attention row whose action button the user has just clicked$`, func() error {
		s.before = lmifAttn("failed", "Task one", "reason", "")
		s.after = s.before
		s.click = ".attn-actions button[data-act]"
		return nil
	})
	ctx.Step(`^the action button is still disabled$`, func() error { return s.expectDisabled(true) })
	ctx.Step(`^a Running row with a Cancel button that was not clicked$`, func() error {
		s.before = lmifRunning("run-1", "/p/tasks/t1", "build", "")
		s.after = lmifRunning("run-1", "/p/tasks/t1", "build", " disabled")
		return nil
	})
	ctx.Step(`^the live refresh applies server HTML in which the button is disabled$`, s.run)
	ctx.Step(`^the Cancel button is disabled$`, func() error { return s.expectDisabled(true) })

	ctx.Step(`^two Running rows without a task id that have different run ids$`, func() error {
		s.before = lmifRunning("run-1", "", "old one", "") + lmifRunning("run-2", "", "old two", "")
		return nil
	})
	ctx.Step(`^the live refresh applies server HTML with new step text for each row$`, func() error {
		s.after = lmifRunning("run-1", "", "new one", "") + lmifRunning("run-2", "", "new two", "")
		return s.run()
	})
	ctx.Step(`^each row shows its own new step text$`, func() error {
		if err := s.expectRows("new one", "new two"); err != nil {
			return err
		}
		return s.expectPositional()
	})
	ctx.Step(`^no row is duplicated or lost$`, func() error {
		if len(s.rows) != 2 || s.rows[0].Orig == s.rows[1].Orig {
			return fmt.Errorf("rows duplicated or lost: %+v", s.rows)
		}
		return nil
	})

	ctx.Step(`^two rows that link to the same task and two attention items with the same kind and title$`, func() error {
		s.before = lmifRunning("run-1", "/p/tasks/t1", "one", "") + lmifRunning("run-2", "/p/tasks/t1", "two", "") +
			lmifAttn("failed", "Same", "first", "") + lmifAttn("failed", "Same", "second", "")
		return nil
	})
	ctx.Step(`^the live refresh applies server HTML that changes each row separately$`, func() error {
		s.after = lmifRunning("run-1", "/p/tasks/t1", "ONE", "") + lmifRunning("run-2", "/p/tasks/t1", "TWO", "") +
			lmifAttn("failed", "Same", "FIRST", "") + lmifAttn("failed", "Same", "SECOND", "")
		return s.run()
	})
	ctx.Step(`^every row is updated with its own data and none is orphaned$`, func() error {
		if err := s.expectRows("ONE", "TWO", "FIRST", "SECOND"); err != nil {
			return err
		}
		return s.expectPositional()
	})

	ctx.Step(`^several rows whose keys are empty or identical$`, func() error {
		s.before = lmifRunning("", "", "a", "") + lmifRunning("", "", "b", "") +
			lmifRunning("x", "/p/tasks/t", "c", "") + lmifRunning("x", "/p/tasks/t", "d", "")
		s.after = s.before
		return nil
	})
	ctx.Step(`^the live refresh applies server HTML with the same rows in the same order$`, s.run)
	ctx.Step(`^each row is matched to the row at the same position$`, func() error {
		if err := s.expectRows("a", "b", "c", "d"); err != nil {
			return err
		}
		return s.expectPositional()
	})

	ctx.Step(`^the task list has two rows with the same task link$`, func() error {
		s.before = lmifRunning("run-1", "/p/tasks/t1", "alpha", "") + lmifRunning("run-2", "/p/tasks/t1", "beta", "")
		return nil
	})
	ctx.Step(`^the live refresh applies server HTML that changes only the second row$`, func() error {
		s.after = lmifRunning("run-1", "/p/tasks/t1", "alpha", "") + lmifRunning("run-2", "/p/tasks/t1", "gamma", "")
		return s.run()
	})
	ctx.Step(`^only the second row changes$`, func() error {
		if err := s.expectRows("alpha", "gamma"); err != nil {
			return err
		}
		return s.expectPositional()
	})
}
