package features_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initLogsSSEReplayDedupeScenarios) }

// Step definitions for logs_sse_replay_dedupe.feature. They reuse the page
// driver of the follow tail scenarios: the real Run page and run-logs.js in
// jsdom, with a fake EventSource that replays the log's history on connect.
//
// The log has 150 lines: 50 earlier ones, then two identical lines sharing one
// timestamp, then 98 more. The page loads the last 100 (index 50 on), so the
// two identical lines are the window's first two.

// sharedReplayWorld is used by both replay dedupe features, whose identically
// worded steps are bound once, to the first registration.
var sharedReplayWorld = &followWorld{}

const (
	dedupeSame = "repeated output"
	dedupeDiff = "different output"
)

func initLogsSSEReplayDedupeScenarios(ctx *godog.ScenarioContext) {
	f := sharedReplayWorld
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		f.stop()
		return c, nil
	})
	count := func(s string) int {
		n := 0
		for _, c := range f.snap.Children {
			if c.Index != nil && strings.Contains(c.Text, s) {
				n++
			}
		}
		return n
	}
	want := func(s string, n int) error {
		if got := count(s); got != n {
			return fmt.Errorf("the Logs tab shows %q %d times, want %d", s, got, n)
		}
		return nil
	}
	// replay has the page open a new stream connection, which replays the
	// whole log from its start: the stream drops and the viewer reconnects.
	replay := func() error {
		if err := f.send(map[string]any{"drop": true}); err != nil {
			return err
		}
		return f.click("Reconnect")
	}
	emit := func(content string) error {
		if err := replay(); err != nil {
			return err
		}
		e := f.entry(len(f.lines), "script", content)
		if err := f.add(e); err != nil {
			return err
		}
		return f.send(map[string]any{"emit": []map[string]string{e}})
	}

	ctx.Step(`^a running attempt with earlier log lines before a window whose first two lines are identical and share the window's first timestamp$`, func() error {
		if err := f.seed(0, 0, ""); err != nil {
			return err
		}
		var es []map[string]string
		for i := 0; i < 50; i++ {
			es = append(es, f.entry(i, "script", f.text(i)))
		}
		es = append(es, f.entry(50, "script", dedupeSame), f.entry(50, "script", dedupeSame))
		for i := 52; i < 150; i++ {
			es = append(es, f.entry(i, "script", f.text(i)))
		}
		return f.add(es...)
	})
	ctx.Step(`^the viewer has the Logs tab open on that window, which does not start at the beginning of the log$`, func() error {
		if err := f.open(); err != nil {
			return err
		}
		idx, _ := f.lineIndexes()
		if len(idx) != 100 || idx[0] != 50 {
			return fmt.Errorf("the window should hold lines 50-149, it holds %d lines from %v", len(idx), idx)
		}
		return nil
	})
	ctx.Step(`^the stream replays the log from its start and then sends a new line identical to the window's first two lines$`, func() error { return emit(dedupeSame) })
	ctx.Step(`^the stream replays the log from its start and sends no new line$`, func() error {
		return replay()
	})
	ctx.Step(`^the stream replays the log from its start and then sends a new line with different content$`, func() error { return emit(dedupeDiff) })
	ctx.Step(`^the Logs tab shows that identical line three times$`, func() error { return want(dedupeSame, 3) })
	ctx.Step(`^the Logs tab shows that identical line twice$`, func() error { return want(dedupeSame, 2) })
	ctx.Step(`^the Logs tab shows the window's lines only once each$`, func() error {
		for i := 52; i < 150; i++ {
			if err := want(f.text(i), 1); err != nil {
				return err
			}
		}
		if len(f.snap.Children) > 0 {
			idx, _ := f.lineIndexes()
			if len(idx) != 100 {
				return fmt.Errorf("the Logs tab shows %d lines, want 100", len(idx))
			}
		}
		return nil
	})
	ctx.Step(`^the Logs tab shows the different line once$`, func() error { return want(dedupeDiff, 1) })
}
