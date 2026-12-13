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
	var newLines, reconnected []string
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
	noneTwice := func() error {
		seen := map[string]bool{}
		for _, c := range f.snap.Children {
			if c.Index == nil {
				continue
			}
			if seen[c.Text] {
				return fmt.Errorf("the Logs tab shows %q twice", c.Text)
			}
			seen[c.Text] = true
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
	ctx.Step(`^a running attempt whose stream covers exactly the lines the logs API reports$`, func() error { return nil })
	ctx.Step(`^the stream replays only 900 lines without a skip announcement or reset, and then sends a new line$`, func() error {
		if err := short(900); err != nil {
			return err
		}
		return emit(1)
	})
	ctx.Step(`^the stream replays only 900 lines without a skip announcement or reset, and then sends (\d+) new lines$`, func(n int) error {
		if err := short(900); err != nil {
			return err
		}
		return emit(n)
	})
	ctx.Step(`^the stream replays only 900 lines without a skip announcement or reset, and sends no new line$`, func() error { return short(900) })
	ctx.Step(`^the stream replays only 900 lines, drops, and reconnects with (\d+) more lines logged and still no skip announcement or reset$`, func(n int) error {
		if err := short(900); err != nil {
			return err
		}
		if err := f.send(map[string]any{"drop": true}); err != nil {
			return err
		}
		reconnected = nil
		var es []map[string]string
		for i := 0; i < n; i++ {
			e := f.entry(len(f.lines)+i, "script", fmt.Sprintf("while down %d", i))
			es = append(es, e)
			reconnected = append(reconnected, e["content"])
		}
		if err := f.add(es...); err != nil {
			return err
		}
		return f.send(map[string]any{"click": map[string]string{"text": "Reconnect"}, "wait": 250})
	})
	ctx.Step(`^the stream replays all of them without a skip announcement, and then sends a new line$`, func() error {
		if err := f.send(map[string]any{"drop": true}); err != nil {
			return err
		}
		if err := f.click("Reconnect"); err != nil {
			return err
		}
		return emit(1)
	})
	ctx.Step(`^the short-stream tab shows the new line exactly once$`, func() error { return once(newLines[0]) })
	ctx.Step(`^the short-stream tab shows no line twice$`, noneTwice)
	ctx.Step(`^the short-stream tab shows each of the last 100 lines exactly once$`, func() error {
		idx, _ := f.lineIndexes()
		if len(idx) != 100 || idx[0] != len(f.lines)-100 {
			return fmt.Errorf("the Logs tab holds %d lines from %v, want the last 100", len(idx), idx)
		}
		for i := len(f.lines) - 100; i < len(f.lines); i++ {
			if err := once(f.text(i)); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the short-stream tab shows the (\d+) new lines exactly once each, in order, after the last old line$`, func(n int) error {
		idx, texts := f.lineIndexes()
		if len(newLines) != n || len(idx) < n+1 {
			return fmt.Errorf("%d new lines sent, %d rows shown", len(newLines), len(idx))
		}
		for j := range idx {
			if idx[j] != len(f.lines)-len(idx)+j {
				return fmt.Errorf("row %d has index %d: lines are not consecutive", j, idx[j])
			}
		}
		old := len(f.lines) - n - 1
		if !strings.HasSuffix(texts[len(texts)-n-1], f.text(old)) {
			return fmt.Errorf("the last old line reads %q, want %q", texts[len(texts)-n-1], f.text(old))
		}
		for i, nl := range newLines {
			if !strings.HasSuffix(texts[len(texts)-n+i], nl) {
				return fmt.Errorf("new line %d reads %q, want %q", i, texts[len(texts)-n+i], nl)
			}
			if err := once(nl); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the short-stream tab shows each of those (\d+) lines exactly once$`, func(n int) error {
		if len(reconnected) != n {
			return fmt.Errorf("%d lines were logged, want %d", len(reconnected), n)
		}
		for _, t := range reconnected {
			if err := once(t); err != nil {
				return err
			}
		}
		return nil
	})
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
