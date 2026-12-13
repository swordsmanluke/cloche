package features_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initLogsSSEReplayIndexDedupeTailScenarios) }

// Step definitions for logs_sse_replay_index_dedupe_tail.feature. They reuse
// the page driver of the follow tail scenarios: the real Run page and
// run-logs.js in jsdom, with a fake EventSource. Here the fake replays the
// log tail-limited, announced by a meta event, as the real stream does for a
// long log, and can send a reset event.

func initLogsSSEReplayIndexDedupeTailScenarios(ctx *godog.ScenarioContext) {
	f := &followWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		f.stop()
		return c, nil
	})
	var newLines []string
	var reconnected []string // lines logged while the stream was down
	// row reports how many rows of the Logs tab show exactly the line text.
	count := func(text string) int {
		n := 0
		for _, c := range f.snap.Children {
			if c.Index != nil && strings.HasSuffix(c.Text, text) {
				n++
			}
		}
		return n
	}
	once := func(text string) error {
		if n := count(text); n != 1 {
			return fmt.Errorf("the Logs tab shows %q %d times, want once", text, n)
		}
		return nil
	}
	// replay has the page open a new stream connection, which replays the
	// log from line skip on, after announcing the skip.
	replay := func(skip int) error {
		if err := f.send(map[string]any{"skip": skip, "drop": true}); err != nil {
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
		return f.send(map[string]any{"emit": es})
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
	lastN := func(n int) error {
		idx, _ := f.lineIndexes()
		total := len(f.lines)
		if len(idx) != n || idx[0] != total-n {
			return fmt.Errorf("the Logs tab holds %d lines from %v, want the last %d", len(idx), idx, n)
		}
		return nil
	}

	ctx.Step(`^a running attempt with (\d+) log lines$`, func(n int) error { return f.seed(0, n, "") })
	ctx.Step(`^the viewer has the Logs tab open on its last (\d+) lines$`, func(n int) error {
		if err := f.open(); err != nil {
			return err
		}
		return lastN(n)
	})
	ctx.Step(`^a running attempt with (\d+) log lines and the Logs tab open on all of them$`, func(n int) error {
		if err := f.seed(0, n, ""); err != nil {
			return err
		}
		if err := f.open(); err != nil {
			return err
		}
		return lastN(n)
	})
	ctx.Step(`^the stream announces it skipped (\d+) lines, replays the last (\d+) lines, and then sends a new line$`, func(skip, last int) error {
		if len(f.lines)-skip != last {
			return fmt.Errorf("skipping %d of %d lines leaves %d, not %d", skip, len(f.lines), len(f.lines)-skip, last)
		}
		if err := replay(skip); err != nil {
			return err
		}
		return emit(1)
	})
	ctx.Step(`^the stream announces it skipped (\d+) lines, replays all (\d+) lines, and then sends a new line$`, func(skip, all int) error {
		if err := replay(skip); err != nil {
			return err
		}
		return emit(1)
	})
	ctx.Step(`^the stream announces it skipped (\d+) lines, replays the last (\d+) lines, and sends no new line$`, func(skip, last int) error {
		if len(f.lines)-skip != last {
			return fmt.Errorf("skipping %d of %d lines leaves %d, not %d", skip, len(f.lines), len(f.lines)-skip, last)
		}
		return replay(skip)
	})
	ctx.Step(`^the stream announces it skipped (\d+) lines, replays the last (\d+) lines, and then sends (\d+) new lines$`, func(skip, last, n int) error {
		if err := replay(skip); err != nil {
			return err
		}
		return emit(n)
	})
	ctx.Step(`^the stream replays with (\d+) lines skipped, drops, and reconnects with (\d+) lines skipped after (\d+) more lines were logged$`, func(s1, s2, more int) error {
		if err := replay(s1); err != nil {
			return err
		}
		if err := f.send(map[string]any{"drop": true}); err != nil {
			return err
		}
		reconnected = nil
		var es []map[string]string
		for i := 0; i < more; i++ {
			e := f.entry(len(f.lines), "script", fmt.Sprintf("while down %d", i))
			es = append(es, e)
			reconnected = append(reconnected, e["content"])
		}
		if err := f.add(es...); err != nil {
			return err
		}
		return f.send(map[string]any{"skip": s2, "click": map[string]string{"text": "Reconnect"}, "wait": 250})
	})
	ctx.Step(`^the stream covers fewer lines than the logs API reports$`, func() error {
		return f.send(map[string]any{"cover": 300})
	})
	ctx.Step(`^the stream sends a reset event and then a new line$`, func() error {
		newLines = nil
		e := f.entry(len(f.lines), "script", "after reset")
		if err := f.add(e); err != nil {
			return err
		}
		newLines = append(newLines, e["content"])
		// the fake's history is the stream's narrower window, plus this line
		return f.send(map[string]any{"reset": true, "emit": []map[string]string{e}, "wait": 250})
	})

	ctx.Step(`^the Logs tab shows the new line exactly once$`, func() error { return once(newLines[0]) })
	ctx.Step(`^the Logs tab shows no line twice$`, noneTwice)
	ctx.Step(`^the Logs tab shows each of the last (\d+) lines exactly once$`, func(n int) error {
		if err := lastN(n); err != nil {
			return err
		}
		for i := len(f.lines) - n; i < len(f.lines); i++ {
			if err := once(f.text(i)); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the Logs tab shows each of the (\d+) lines exactly once$`, func(n int) error {
		// the log may have grown since: these are its first n lines
		idx, _ := f.lineIndexes()
		if len(idx) < n || idx[0] != 0 {
			return fmt.Errorf("the Logs tab holds %d lines from %v, want the first %d", len(idx), idx, n)
		}
		for i := 0; i < n; i++ {
			if err := once(f.text(i)); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the Logs tab shows the (\d+) new lines exactly once each, in order, after the last old line$`, func(n int) error {
		idx, texts := f.lineIndexes()
		if len(newLines) != n || len(idx) < n+1 {
			return fmt.Errorf("%d new lines sent, %d rows shown", len(newLines), len(idx))
		}
		old := len(f.lines) - n - 1
		for j := range idx {
			if idx[j] != len(f.lines)-len(idx)+j {
				return fmt.Errorf("row %d has index %d: lines are not consecutive", j, idx[j])
			}
		}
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
	ctx.Step(`^the Logs tab shows each of those (\d+) lines exactly once$`, func(n int) error {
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
	ctx.Step(`^the Logs tab fetches the lines from the end of the loaded window onward from the logs API$`, func() error {
		want := fmt.Sprintf("/api/attempts/%s/logs?from=%d", f.run.AttemptID, len(f.lines)-1)
		for _, r := range f.snap.Reqs {
			if r == want || strings.HasPrefix(r, want+"&") {
				return nil
			}
		}
		return fmt.Errorf("no request for %s: %v", want, f.snap.Reqs)
	})
}
