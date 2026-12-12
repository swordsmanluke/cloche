package features_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

func init() { registerScenarios(initLogsAPIStepStartsScenarios) }

type logsAPIResp struct {
	Lines []logstream.LogLine `json:"lines"`
	Total int                 `json:"total"`
	Start int                 `json:"start"`
	End   int                 `json:"end"`
	Steps []struct {
		Name  string `json:"name"`
		Index int    `json:"index"`
	} `json:"step_starts"`
}

type logsAPICtx struct {
	dir     string
	store   *sqlite.Store
	b       *logstream.Broadcaster
	srv     *httptest.Server
	runID   string
	archive []string // full.log lines as written
	nLive   int      // counter for distinct live line text

	resp      logsAPIResp
	before    logsAPIResp // snapshot before archiving (scenario 8)
	seenUpTo  int
	streamed  chan logstream.LogLine
	streamEnd func()
}

const (
	lapiTask    = "task-lapi"
	lapiAttempt = "lapi1"
)

func (c *logsAPICtx) setup(running bool) error {
	dir, err := os.MkdirTemp("", "logs-api-*")
	if err != nil {
		return err
	}
	c.dir = dir
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	c.store = store
	c.b = logstream.NewBroadcaster()
	h, err := web.NewHandler(store, store, web.WithLogBroadcaster(c.b))
	if err != nil {
		return err
	}
	c.srv = httptest.NewServer(h)
	c.runID = "main-" + lapiAttempt
	run := domain.NewRun(c.runID, "main")
	run.ProjectDir = dir
	run.TaskID = lapiTask
	run.AttemptID = lapiAttempt
	run.Start()
	if !running {
		run.Complete(domain.RunStateSucceeded)
	}
	if err := store.CreateRun(context.Background(), run); err != nil {
		return err
	}
	if running {
		c.b.Start(c.runID)
	}
	return nil
}

func (c *logsAPICtx) cleanup() {
	if c.streamEnd != nil {
		c.streamEnd()
	}
	if c.srv != nil {
		c.srv.Close()
	}
	if c.store != nil {
		c.store.Close()
	}
	if c.dir != "" {
		os.RemoveAll(c.dir)
	}
}

func (c *logsAPICtx) arch(typ, content string) {
	c.archive = append(c.archive, fmt.Sprintf("[2026-03-03T10:15:00Z] [%s] %s", typ, content))
}

func (c *logsAPICtx) flushArchive() error {
	d := filepath.Join(c.dir, ".cloche", "logs", lapiTask, lapiAttempt)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "full.log"), []byte(strings.Join(c.archive, "\n")+"\n"), 0o644)
}

func (c *logsAPICtx) live(typ, content, step string) {
	c.b.Publish(c.runID, logstream.LogLine{Timestamp: "2026-03-03T10:15:01Z", Type: typ, Content: content, StepName: step, RunID: c.runID})
}

func (c *logsAPICtx) fetch(query string) (logsAPIResp, error) {
	var out logsAPIResp
	resp, err := http.Get(c.srv.URL + "/api/attempts/" + lapiAttempt + "/logs" + query)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return out, fmt.Errorf("logs endpoint returned %d", resp.StatusCode)
	}
	return out, json.NewDecoder(resp.Body).Decode(&out)
}

func (c *logsAPICtx) request(query string) error {
	r, err := c.fetch(query)
	c.resp = r
	return err
}

func (c *logsAPICtx) stepIndex(name string) (int, bool) {
	for _, s := range c.resp.Steps {
		if s.Name == name {
			return s.Index, true
		}
	}
	return 0, false
}

func initLogsAPIStepStartsScenarios(sc *godog.ScenarioContext) {
	c := &logsAPICtx{}
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		c.cleanup()
		*c = logsAPICtx{}
		return ctx, nil
	})

	completedStep := func(name string, lines int) {
		c.arch("status", "step_started: "+name)
		for i := 0; i < lines; i++ {
			c.arch("script", fmt.Sprintf("%s output %d", name, i))
		}
		c.arch("status", "step_completed: "+name+" -> success")
	}

	sc.Step(`^a finished attempt that ran the steps "([^"]*)", "([^"]*)" and "([^"]*)"$`, func(a, b, d string) error {
		if err := c.setup(false); err != nil {
			return err
		}
		for _, s := range []string{a, b, d} {
			completedStep(s, 2)
		}
		return c.flushArchive()
	})
	sc.Step(`^the client requests the logs of that attempt$`, func() error { return c.request("") })
	sc.Step(`^the response has step_starts for "([^"]*)", "([^"]*)" and "([^"]*)" in that order$`, func(a, b, d string) error {
		want := []string{a, b, d}
		if len(c.resp.Steps) != len(want) {
			return fmt.Errorf("step_starts = %+v, want %v", c.resp.Steps, want)
		}
		for i, w := range want {
			if c.resp.Steps[i].Name != w {
				return fmt.Errorf("step_starts[%d] = %q, want %q", i, c.resp.Steps[i].Name, w)
			}
		}
		return nil
	})
	sc.Step(`^each step start gives the index of that step's first line in the log$`, func() error {
		for _, s := range c.resp.Steps {
			if s.Index < 0 || s.Index >= len(c.resp.Lines) {
				return fmt.Errorf("index %d of %q out of range", s.Index, s.Name)
			}
			l := c.resp.Lines[s.Index]
			if l.Content != "step_started: "+s.Name {
				return fmt.Errorf("line %d is %q, not the start of %q", s.Index, l.Content, s.Name)
			}
		}
		return nil
	})

	sc.Step(`^a running attempt that has started "([^"]*)" and "([^"]*)" and has not reached "([^"]*)"$`, func(a, b, _ string) error {
		if err := c.setup(true); err != nil {
			return err
		}
		completedStep(a, 2)
		c.arch("status", "step_started: "+b)
		c.arch("script", b+" running")
		return c.flushArchive()
	})
	sc.Step(`^the response has step_starts for "([^"]*)" and "([^"]*)" only$`, func(a, b string) error {
		if len(c.resp.Steps) != 2 || c.resp.Steps[0].Name != a || c.resp.Steps[1].Name != b {
			return fmt.Errorf("step_starts = %+v, want only %s, %s", c.resp.Steps, a, b)
		}
		return nil
	})

	sc.Step(`^a finished attempt with (\d+) log lines whose step "([^"]*)" starts at line (\d+)$`, func(total int, step string, at int) error {
		if err := c.setup(false); err != nil {
			return err
		}
		for len(c.archive) < at-1 {
			c.arch("script", fmt.Sprintf("line %d", len(c.archive)))
		}
		c.arch("status", "step_completed: implement -> success")
		c.arch("status", "step_started: "+step)
		for len(c.archive) < total {
			c.arch("script", fmt.Sprintf("line %d", len(c.archive)))
		}
		return c.flushArchive()
	})
	sc.Step(`^the client requests the logs of that attempt with limit (\d+)$`, func(n int) error {
		return c.request(fmt.Sprintf("?limit=%d", n))
	})
	sc.Step(`^the response holds the last (\d+) lines$`, func(n int) error {
		if len(c.resp.Lines) != n || c.resp.End != c.resp.Total || c.resp.Start != c.resp.Total-n {
			return fmt.Errorf("got %d lines [%d,%d) of %d, want the last %d", len(c.resp.Lines), c.resp.Start, c.resp.End, c.resp.Total, n)
		}
		want := fmt.Sprintf("line %d", c.resp.Total-1)
		if last := c.resp.Lines[n-1].Content; last != want {
			return fmt.Errorf("last line is %q, want %q", last, want)
		}
		return nil
	})
	sc.Step(`^the step_starts still include "([^"]*)" at index (\d+)$`, func(name string, idx int) error {
		got, ok := c.stepIndex(name)
		if !ok || got != idx {
			return fmt.Errorf("step_starts = %+v, want %q at %d", c.resp.Steps, name, idx)
		}
		return nil
	})

	sc.Step(`^a running attempt whose step "([^"]*)" has printed "([^"]*)" and "([^"]*)" and not yet finished$`, func(step, a, b string) error {
		if err := c.setup(true); err != nil {
			return err
		}
		c.live("status", "step_started: "+step, step)
		c.live("script", a, step)
		c.live("script", b, step)
		return nil
	})
	sc.Step(`^the lines include "([^"]*)" and "([^"]*)" under the step "([^"]*)"$`, func(a, b, step string) error {
		for _, want := range []string{a, b} {
			found := false
			for _, l := range c.resp.Lines {
				if l.Content == want && l.StepName == step {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("no line %q under step %q in %+v", want, step, c.resp.Lines)
			}
		}
		return nil
	})
	sc.Step(`^the total counts those lines$`, func() error {
		// started + two output lines
		if c.resp.Total != 3 || len(c.resp.Lines) != 3 {
			return fmt.Errorf("total = %d with %d lines, want 3", c.resp.Total, len(c.resp.Lines))
		}
		return nil
	})

	sc.Step(`^a running attempt whose step "([^"]*)" has not printed anything yet$`, func(step string) error {
		if err := c.setup(true); err != nil {
			return err
		}
		c.live("status", "step_started: "+step, step)
		return nil
	})
	sc.Step(`^the client is connected to the stream of that attempt$`, func() error {
		resp, err := http.Get(c.srv.URL + "/api/attempts/" + lapiAttempt + "/stream")
		if err != nil {
			return err
		}
		c.streamed = make(chan logstream.LogLine, 64)
		c.streamEnd = func() { resp.Body.Close() }
		go func() {
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
					var l logstream.LogLine
					if json.Unmarshal([]byte(data), &l) == nil {
						c.streamed <- l
					}
				}
			}
		}()
		return nil
	})
	sc.Step(`^the step "([^"]*)" prints "([^"]*)"$`, func(step, text string) error {
		c.live("script", text, step)
		return nil
	})
	sc.Step(`^the stream delivers a line "([^"]*)" for the step "([^"]*)"$`, func(text, step string) error {
		timeout := time.After(5 * time.Second)
		for {
			select {
			case l := <-c.streamed:
				if l.Content == text {
					if l.StepName != step {
						return fmt.Errorf("line %q carries step %q, want %q", text, l.StepName, step)
					}
					return nil
				}
			case <-timeout:
				return fmt.Errorf("stream never delivered %q", text)
			}
		}
	})

	sc.Step(`^a running attempt with (\d+) lines of which the last (\d+) are live output of the step "([^"]*)"$`, func(total, live int, step string) error {
		if err := c.setup(true); err != nil {
			return err
		}
		for len(c.archive) < total-live-1 {
			c.arch("script", fmt.Sprintf("line %d", len(c.archive)))
		}
		c.arch("status", "step_completed: implement -> success")
		if err := c.flushArchive(); err != nil {
			return err
		}
		c.live("status", "step_started: "+step, step)
		for i := total - live + 1; i < total; i++ {
			c.live("script", fmt.Sprintf("line %d", i), step)
		}
		return nil
	})
	sc.Step(`^the response holds the last (\d+) lines in order$`, func(n int) error {
		if len(c.resp.Lines) != n || c.resp.Total != 150 || c.resp.Start != c.resp.Total-n {
			return fmt.Errorf("got %d lines starting %d of %d", len(c.resp.Lines), c.resp.Start, c.resp.Total)
		}
		for i, l := range c.resp.Lines {
			idx := c.resp.Start + i
			if l.Type == "script" && l.Content != fmt.Sprintf("line %d", idx) {
				return fmt.Errorf("position %d holds %q", idx, l.Content)
			}
		}
		return nil
	})
	sc.Step(`^the live lines are among them$`, func() error {
		n := 0
		for _, l := range c.resp.Lines {
			if l.StepName == "test" {
				n++
			}
		}
		if n != 30 {
			return fmt.Errorf("%d live lines in the page, want 30", n)
		}
		return nil
	})

	sc.Step(`^a running attempt and a client that has seen lines up to index (\d+)$`, func(n int) error {
		if err := c.setup(true); err != nil {
			return err
		}
		for len(c.archive) < n-2 {
			c.arch("script", fmt.Sprintf("old %d", len(c.archive)))
		}
		c.arch("status", "step_completed: implement -> success")
		c.arch("status", "step_started: test")
		if err := c.flushArchive(); err != nil {
			return err
		}
		c.live("status", "step_started: test", "test")
		c.seenUpTo = n
		r, err := c.fetch("")
		if err != nil {
			return err
		}
		if r.Total != n {
			return fmt.Errorf("client should have seen %d lines, log has %d", n, r.Total)
		}
		return nil
	})
	sc.Step(`^the step "([^"]*)" prints (\d+) more lines$`, func(step string, n int) error {
		for i := 0; i < n; i++ {
			c.live("script", fmt.Sprintf("new %d", i), step)
		}
		return nil
	})
	sc.Step(`^the client requests the logs of that attempt from the last seen index$`, func() error {
		return c.request(fmt.Sprintf("?from=%d", c.seenUpTo))
	})
	sc.Step(`^the response holds exactly the (\d+) new lines$`, func(n int) error {
		if len(c.resp.Lines) != n {
			return fmt.Errorf("got %d lines, want %d", len(c.resp.Lines), n)
		}
		for i, l := range c.resp.Lines {
			if l.Content != fmt.Sprintf("new %d", i) {
				return fmt.Errorf("line %d is %q", i, l.Content)
			}
		}
		return nil
	})
	sc.Step(`^none of the lines the client already has are repeated$`, func() error {
		for _, l := range c.resp.Lines {
			if strings.HasPrefix(l.Content, "old ") || strings.HasPrefix(l.Content, "step_") {
				return fmt.Errorf("already-seen line repeated: %q", l.Content)
			}
		}
		if c.resp.Start != c.seenUpTo || c.resp.Total != c.seenUpTo+len(c.resp.Lines) {
			return fmt.Errorf("window [%d,%d) of %d does not continue from %d", c.resp.Start, c.resp.End, c.resp.Total, c.seenUpTo)
		}
		return nil
	})

	sc.Step(`^a running attempt whose step "([^"]*)" has printed (\d+) live lines$`, func(step string, n int) error {
		if err := c.setup(true); err != nil {
			return err
		}
		c.live("status", "step_started: "+step, step)
		for i := 0; i < n; i++ {
			c.live("script", fmt.Sprintf("live %d", i), step)
		}
		before, err := c.fetch("")
		c.before = before
		return err
	})
	sc.Step(`^the step "([^"]*)" finishes and its output is archived$`, func(step string) error {
		c.live("status", "step_completed: "+step+" -> success", step)
		c.arch("status", "step_started: "+step)
		for i := 0; i < 4; i++ {
			c.arch("script", fmt.Sprintf("live %d", i))
		}
		c.arch("status", "step_completed: "+step+" -> success")
		return c.flushArchive()
	})
	sc.Step(`^each of the (\d+) lines appears exactly once$`, func(n int) error {
		for i := 0; i < n; i++ {
			want := fmt.Sprintf("live %d", i)
			count := 0
			for _, l := range c.resp.Lines {
				if l.Content == want {
					count++
				}
			}
			if count != 1 {
				return fmt.Errorf("%q appears %d times", want, count)
			}
		}
		if c.resp.Total != n+2 {
			return fmt.Errorf("total = %d, want %d (4 lines + start + completion)", c.resp.Total, n+2)
		}
		return nil
	})
	sc.Step(`^the step_starts index for "([^"]*)" is unchanged$`, func(name string) error {
		var was int = -1
		for _, s := range c.before.Steps {
			if s.Name == name {
				was = s.Index
			}
		}
		got, ok := c.stepIndex(name)
		if was < 0 || !ok || got != was {
			return fmt.Errorf("index of %q was %d, now %d (found=%v)", name, was, got, ok)
		}
		return nil
	})
}
