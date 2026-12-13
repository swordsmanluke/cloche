package features_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initLogsSSEReplayIndexDedupeScenarios) }

// Step definitions for logs_sse_replay_index_dedupe.feature. They reuse the
// page driver of the follow tail scenarios: the real Run page and run-logs.js
// in jsdom, with a fake EventSource that replays the log's history on connect.
//
// The log has 150 lines: 49 earlier ones, then two identical lines sharing one
// timestamp (the last earlier line and the window's first), then 99 more. The
// page loads the last 100 (index 50 on).

const (
	indexDedupeSame = "repeated output"
	indexDedupeDiff = "different output"
)

func initLogsSSEReplayIndexDedupeScenarios(ctx *godog.ScenarioContext) {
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
	replay := func() error {
		if err := f.send(map[string]any{"drop": true}); err != nil {
			return err
		}
		return f.click("Reconnect")
	}
	emit := func(content string, replays int) error {
		for i := 0; i < replays; i++ {
			if err := replay(); err != nil {
				return err
			}
		}
		e := f.entry(len(f.lines), "script", content)
		if err := f.add(e); err != nil {
			return err
		}
		return f.send(map[string]any{"emit": []map[string]string{e}})
	}

	ctx.Step(`^a running attempt whose last earlier line, before the loaded window, is identical to the window's first line and has the same timestamp$`, func() error {
		if err := f.seed(0, 0, ""); err != nil {
			return err
		}
		var es []map[string]string
		for i := 0; i < 49; i++ {
			es = append(es, f.entry(i, "script", f.text(i)))
		}
		es = append(es, f.entry(50, "script", indexDedupeSame), f.entry(50, "script", indexDedupeSame))
		for i := 51; i < 150; i++ {
			es = append(es, f.entry(i, "script", f.text(i)))
		}
		return f.add(es...)
	})
	ctx.Step(`^the viewer has the Logs tab open on that window$`, func() error {
		if err := f.open(); err != nil {
			return err
		}
		idx, _ := f.lineIndexes()
		if len(idx) != 100 || idx[0] != 50 {
			return fmt.Errorf("the window should hold lines 50-149, it holds %d lines from %v", len(idx), idx)
		}
		return nil
	})
	// "sends no new line" and "sends a new line with different content" are
	// bound in logs_sse_replay_dedupe_test.go, on the same shared world.
	ctx.Step(`^the stream replays the log from its start twice and sends no new line$`, func() error {
		if err := replay(); err != nil {
			return err
		}
		return replay()
	})
	ctx.Step(`^the stream replays the log from its start and then sends a new line identical to the repeated line$`, func() error { return emit(indexDedupeSame, 1) })
	ctx.Step(`^the Logs tab shows the repeated line exactly once$`, func() error { return want(indexDedupeSame, 1) })
	ctx.Step(`^the Logs tab shows the repeated line exactly twice$`, func() error { return want(indexDedupeSame, 2) })
	ctx.Step(`^the Logs tab shows the different line exactly once$`, func() error { return want(indexDedupeDiff, 1) })
	ctx.Step(`^the Logs tab shows each other window line exactly once$`, func() error {
		for i := 51; i < 150; i++ {
			if err := want(f.text(i), 1); err != nil {
				return err
			}
		}
		idx, _ := f.lineIndexes()
		if len(idx) != 100 {
			return fmt.Errorf("the Logs tab shows %d lines, want 100", len(idx))
		}
		return nil
	})
}
