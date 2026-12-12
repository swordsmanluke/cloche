package features_test

import (
	"context"
	"fmt"
	"os"
	"reflect"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initLogsLiveMergeDedupeScenarios) }

func initLogsLiveMergeDedupeScenarios(ctx *godog.ScenarioContext) {
	w := &lmWorld{}
	var childLines []string
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w, childLines = &lmWorld{}, nil
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.store != nil {
			w.store.Close()
			os.RemoveAll(w.dir)
		}
		return c, nil
	})
	contents := func() []string { return contentsOf(w.resp) }
	expectContents := func(want ...string) error {
		var got []string
		for _, l := range w.resp.Lines {
			if l.Type == "script" {
				got = append(got, l.Content)
			}
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("script contents = %v, want %v", got, want)
		}
		return nil
	}
	archiveRaw := func(typ string, cs ...string) error {
		for _, c := range cs {
			w.archive = append(w.archive, archLine(typ, c))
		}
		return w.flushArchive()
	}
	fetch := func() error {
		var err error
		w.resp, err = w.get("")
		return err
	}

	// Scenario 1
	ctx.Step(`^the shared full\.log archives 2 host lines and 3 child-run lines of step "([^"]*)"$`, func(step string) error {
		if err := w.setup(); err != nil {
			return err
		}
		if err := archiveRaw("script", append(seq("host", 2), seq("child", 3)...)...); err != nil {
			return err
		}
		childLines = seq("child", 3)
		w.step = step
		return nil
	})
	ctx.Step(`^the child run is still live and its broadcaster holds the same 3 lines$`, func() error {
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmChild)
		for _, c := range childLines {
			w.pub(lmChild, "script", w.step, c)
		}
		return nil
	})
	ctx.Step(`^the dedupe client fetches the attempt logs$`, fetch)
	ctx.Step(`^the response has 5 lines in total$`, func() error {
		if w.resp.Total != 5 {
			return fmt.Errorf("total = %d, want 5; got %v", w.resp.Total, contents())
		}
		return nil
	})
	ctx.Step(`^each child line appears exactly once$`, func() error {
		n := map[string]int{}
		for _, c := range contents() {
			n[c]++
		}
		for _, c := range childLines {
			if n[c] != 1 {
				return fmt.Errorf("%q appears %d times in %v", c, n[c], contents())
			}
		}
		return nil
	})

	// Scenario 2
	ctx.Step(`^a live step "([^"]*)" emitted the lines "ok", "done", "ok", "done"$`, func(step string) error {
		if err := w.setup(); err != nil {
			return err
		}
		w.live(lmHost)
		w.pubStep(lmHost, step, false, "ok", "done", "ok", "done")
		w.step = step
		return nil
	})
	ctx.Step(`^the shared full\.log has archived only the first 2 of those lines$`, func() error {
		if err := archiveRaw("status", "step_started: "+w.step); err != nil {
			return err
		}
		return archiveRaw("script", "ok", "done")
	})
	ctx.Step(`^the response contents are "([^"]*)", "([^"]*)", "([^"]*)", "([^"]*)"$`, func(a, b, c, d string) error {
		return expectContents(a, b, c, d)
	})

	// Scenario 3
	ctx.Step(`^the child run's live lines are "([^"]*)", "([^"]*)", "([^"]*)"$`, func(a, b, c string) error {
		if err := w.setup(); err != nil {
			return err
		}
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmChild)
		w.pubStep(lmChild, "poll", false, a, b, c)
		w.step = "poll"
		return nil
	})
	ctx.Step(`^the shared full\.log has archived "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		if err := archiveRaw("status", "step_started: "+w.step); err != nil {
			return err
		}
		return archiveRaw("script", a, b)
	})
	ctx.Step(`^the response contents are "([^"]*)", "([^"]*)", "([^"]*)"$`, func(a, b, c string) error {
		return expectContents(a, b, c)
	})

	// Scenario 4
	ctx.Step(`^the dedupe client fetched 4 lines of a live child run$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmChild)
		w.step = "build"
		w.pubStep(lmChild, "build", false, "c-1", "c-2", "c-3") // step_started + 3 = 4 lines
		if err := fetch(); err != nil {
			return err
		}
		w.first = w.resp
		if len(w.first.Lines) != 4 {
			return fmt.Errorf("first fetch has %d lines, want 4", len(w.first.Lines))
		}
		return nil
	})
	ctx.Step(`^2 of those lines are then archived into the shared full\.log$`, func() error {
		if err := archiveRaw("status", "step_started: build"); err != nil {
			return err
		}
		if err := archiveRaw("script", "c-1"); err != nil {
			return err
		}
		w.pub(lmChild, "script", "build", "c-4") // the run goes on
		return nil
	})
	ctx.Step(`^the dedupe client refetches with from set to 4$`, func() error {
		var err error
		w.resp, err = w.get("from=4")
		return err
	})
	ctx.Step(`^only lines not seen before are returned and none is repeated or missing$`, func() error {
		if err := expectContents("c-4"); err != nil {
			return err
		}
		all, err := w.get("")
		if err != nil {
			return err
		}
		joined := append(append([]string{}, contentsOf(w.first)...), contentsOf(w.resp)...)
		if !reflect.DeepEqual(joined, contentsOf(all)) {
			return fmt.Errorf("first+refetch %v != full fetch %v", joined, contentsOf(all))
		}
		if all.Total != 5 {
			return fmt.Errorf("total = %d, want 5 (%v)", all.Total, contentsOf(all))
		}
		return nil
	})
}

func contentsOf(r logsResp) []string {
	var out []string
	for _, l := range r.Lines {
		out = append(out, l.Content)
	}
	return out
}
