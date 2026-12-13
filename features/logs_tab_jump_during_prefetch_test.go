package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initLogsTabJumpDuringPrefetchScenarios) }

// Step definitions for logs_tab_jump_during_prefetch.feature. They reuse the
// pagination feature's jsdom page driver: the real Run page and scripts, the
// real logs API, with the page request for earlier lines held or failed.

// seedSteps writes the attempt: n lines and a step_started line for each step.
func (p *pagWorld) seedSteps(n int, steps map[string]int) error {
	p.stop()
	p.l = &logsTabWorld{w: &runPageWorld{}}
	p.total, p.anchor = n, -1
	r, err := p.l.createRun(domain.RunStateSucceeded)
	if err != nil {
		return err
	}
	at := map[int]string{}
	for name, i := range steps {
		at[i] = name
	}
	var out []string
	for i := 0; i < n; i++ {
		ts := logsTabStart.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		if name, ok := at[i]; ok {
			out = append(out, fmt.Sprintf("[%s] [status] step_started: %s", ts, name))
		} else {
			out = append(out, fmt.Sprintf("[%s] [script] %s", ts, p.lineText(i)))
		}
	}
	for name, i := range steps {
		done := domain.StepExecution{StepName: name, Result: "success",
			StartedAt: logsTabStart.Add(time.Duration(i) * time.Second), CompletedAt: logsTabStart.Add(time.Duration(n) * time.Second)}
		if err := p.l.w.store.SaveCapture(context.Background(), r.ID, &done); err != nil {
			return err
		}
	}
	path, err := p.l.logPath(r)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.Join(out, "\n")+"\n"), 0o644)
}

func initLogsTabJumpDuringPrefetchScenarios(ctx *godog.ScenarioContext) {
	p := &pagWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		p.stop()
		return c, nil
	})
	divider := func(name string) (*pagChild, error) {
		for i := range p.snap.Children {
			c := &p.snap.Children[i]
			if strings.Contains(c.Cls, "log-divider") && strings.HasPrefix(c.Text, name+" ") {
				return c, nil
			}
		}
		return nil, fmt.Errorf("no divider row for %q; the well reads %s", name, p.wellText())
	}

	ctx.Step(`^a finished attempt with 450 log lines whose step "([^"]*)" starts at line (\d+) for the jump feature$`, func(step string, at int) error {
		return p.seedSteps(450, map[string]int{step: at})
	})
	ctx.Step(`^a finished attempt with 450 log lines whose step "([^"]*)" starts at line (\d+) and step "([^"]*)" starts at line (\d+) for the jump feature$`, func(s1 string, a1 int, s2 string, a2 int) error {
		return p.seedSteps(450, map[string]int{s1: a1, s2: a2})
	})
	ctx.Step(`^the viewer has the Logs tab open on lines 350 to 449 for the jump feature$`, func() error { return p.open(350, 449) })
	ctx.Step(`^the page request for the lines before line 350 is held in flight$`, func() error {
		if err := p.send(map[string]any{"silentScroll": 1000}); err != nil {
			return err
		}
		if err := p.userAction(map[string]any{"scroll": 150}); err != nil {
			return err
		}
		for _, r := range p.newReqs() {
			if r.End == "350" {
				return nil
			}
		}
		return fmt.Errorf("no request for the lines before 350 is in flight: %+v", p.newReqs())
	})
	ctx.Step(`^the viewer clicks the "([^"]*)" step in the sidebar during the prefetch$`, func(name string) error {
		return p.send(map[string]any{"click": map[string]string{"side": name}})
	})
	ctx.Step(`^the viewer sees no "is not in the loaded lines" message$`, func() error {
		if strings.Contains(p.snap.Note, "is not in the loaded lines") {
			return fmt.Errorf("the page says %q", p.snap.Note)
		}
		return nil
	})
	ctx.Step(`^the held page request is answered$`, p.settle)
	ctx.Step(`^the held page request fails$`, func() error {
		if err := p.send(map[string]any{"fail": true}); err != nil {
			return err
		}
		return p.settle()
	})
	ctx.Step(`^the log pages from line 40 up to line 350 are loaded$`, func() error {
		idx := p.lineIndexes()
		if len(idx) == 0 || idx[0] > 40 {
			return fmt.Errorf("the well starts at %s, want line 40 loaded", span(idx))
		}
		for i := 1; i < len(idx); i++ {
			if idx[i] != idx[i-1]+1 {
				return fmt.Errorf("lines are not contiguous at %d", idx[i])
			}
		}
		return nil
	})
	ctx.Step(`^the jump lands the viewport on the divider row for "([^"]*)"$`, func(name string) error {
		if err := p.settle(); err != nil {
			return err
		}
		c, err := divider(name)
		if err != nil {
			return err
		}
		if c.Off != p.snap.Top {
			return fmt.Errorf("the %q divider is %dpx from the top of the viewport", name, c.Off-p.snap.Top)
		}
		return nil
	})
	ctx.Step(`^the "([^"]*)" sidebar item is marked current after the jump$`, func(name string) error {
		for _, s := range p.snap.Side {
			if s.Name == name {
				if s.Current == nil || *s.Current != "true" {
					return fmt.Errorf("the %q item is not marked current", name)
				}
				return nil
			}
		}
		return fmt.Errorf("no sidebar item %q", name)
	})
	ctx.Step(`^no divider for "([^"]*)" sits above line 250$`, func(name string) error {
		// The wrong divider is the one on the first loaded line (350, or 250
		// after the prefetch): it must not exist for a step that began at 40.
		for i, c := range p.snap.Children {
			if strings.Contains(c.Cls, "log-divider") && strings.HasPrefix(c.Text, name+" ") {
				for _, n := range p.snap.Children[i+1:] {
					if n.Index != nil {
						v, err := strconv.Atoi(*n.Index)
						if err != nil {
							return fmt.Errorf("line index %q is not a number: %w", *n.Index, err)
						}
						if v >= 250 {
							return fmt.Errorf("the %q divider sits above line %d", name, v)
						}
						break
					}
				}
			}
		}
		return nil
	})
	ctx.Step(`^the divider row for "([^"]*)" sits directly above line 40$`, func(name string) error {
		for i, c := range p.snap.Children {
			if strings.Contains(c.Cls, "log-divider") && strings.HasPrefix(c.Text, name+" ") {
				if i+1 < len(p.snap.Children) && p.snap.Children[i+1].Index != nil && *p.snap.Children[i+1].Index == "40" {
					return nil
				}
				return fmt.Errorf("the %q divider is not directly above line 40", name)
			}
		}
		return fmt.Errorf("no divider row for %q; the well reads %s", name, p.wellText())
	})
	ctx.Step(`^an inline row with a "Retry" button is shown$`, func() error {
		for _, c := range p.snap.Children {
			for _, b := range c.Buttons {
				if b == "Retry" && c.Index == nil {
					return nil
				}
			}
		}
		return fmt.Errorf("no inline row with a Retry button; the well reads %s", p.wellText())
	})
	ctx.Step(`^docs/web-dashboard.md says a step jump during a prefetch waits for the page in flight$`, func() error {
		out, _ := exec.Command("git", "grep", "-c", "-F", "waits for the page in flight", "--", "../docs/web-dashboard.md").Output()
		if len(out) == 0 {
			return fmt.Errorf("web-dashboard.md does not say a jump during a prefetch waits for the page in flight")
		}
		return nil
	})
}
