package features_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initLogsSSEShortStreamScenarios) }

// Step definitions for logs_sse_replay_index_dedupe_tail_short.feature. They
// use the follow page driver (the real Run page and run-logs.js in jsdom, with
// a fake EventSource). The fake's "cover" setting makes the stream replay only
// the last N lines of the history, with no meta and no reset event.
func initLogsSSEShortStreamScenarios(ctx *godog.ScenarioContext) {
	f := &followWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		f.stop()
		return c, nil
	})
	var newLines []string
	once := func(text string) error {
		n := 0
		for _, c := range f.snap.Children {
			if c.Index != nil && strings.HasSuffix(c.Text, text) {
				n++
			}
		}
		if n != 1 {
			return fmt.Errorf("the Logs tab shows %q %d times, want once", text, n)
		}
		return nil
	}
	short := func(cover int) error {
		if err := f.send(map[string]any{"cover": cover, "drop": true}); err != nil {
			return err
		}
		return f.click("Reconnect")
	}
	emit := func(n int) error {
		newLines = nil
		var es []map[string]string
		for i := 0; i < n; i++ {
			e := f.entry(len(f.lines), "script", fmt.Sprintf("fresh line %d", i))
			if err := f.add(e); err != nil {
				return err
			}
			es = append(es, e)
			newLines = append(newLines, e["content"])
		}
		return f.send(map[string]any{"emit": es, "wait": 250})
	}
	openLast100 := func() error {
		if err := f.open(); err != nil {
			return err
		}
		idx, _ := f.lineIndexes()
		if len(idx) != 100 || idx[0] != len(f.lines)-100 {
			return fmt.Errorf("the Logs tab holds %d lines from %v, want the last 100", len(idx), idx)
		}
		return nil
	}

	ctx.Step(`^a running attempt whose logs API reports 1200 lines$`, func() error { return f.seed(0, 1200, "") })
	ctx.Step(`^the viewer opens the short-stream Logs tab on its last 100 lines$`, openLast100)
	ctx.Step(`^the stream replays only 900 lines without a skip announcement or reset, and then sends a new line$`, func() error {
		if err := short(900); err != nil {
			return err
		}
		return emit(1)
	})
	ctx.Step(`^the short-stream tab shows the new line exactly once$`, func() error { return once(newLines[0]) })
	ctx.Step(`^the short-stream tab fetches the lines from the end of the loaded window onward from the logs API$`, func() error {
		want := fmt.Sprintf("/api/attempts/%s/logs?from=%d", f.run.AttemptID, len(f.lines)-1)
		for _, r := range f.snap.Reqs {
			if r == want || strings.HasPrefix(r, want+"&") {
				return nil
			}
		}
		return fmt.Errorf("no request for %s: %v", want, f.snap.Reqs)
	})
}
