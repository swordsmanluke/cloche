package features_test

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initLogsMergeRunAwareScenarios) }

func initLogsMergeRunAwareScenarios(ctx *godog.ScenarioContext) {
	w := &lmWorld{}
	var emitted []string // every distinct line emitted, with multiplicity
	var dupText string
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w, emitted, dupText = &lmWorld{}, nil, ""
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.store != nil {
			w.store.Close()
			os.RemoveAll(w.dir)
		}
		return c, nil
	})
	count := func(r logsResp, typ, content, runID string) int {
		n := 0
		for _, l := range r.Lines {
			if l.Type == typ && l.Content == content && (runID == "" || l.RunID == runID) {
				n++
			}
		}
		return n
	}

	// Scenario 1
	ctx.Step(`^an attempt whose full\.log archive holds the host line "([^"]*)" of type "([^"]*)"$`, func(c, typ string) error {
		if err := w.setup(); err != nil {
			return err
		}
		w.archive = append(w.archive, archLine(typ, c))
		return w.flushArchive()
	})
	ctx.Step(`^the host run has live lines and a child run has a new live line "([^"]*)" of type "([^"]*)"$`, func(c, typ string) error {
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmHost)
		w.live(lmChild)
		w.pub(lmHost, typ, "", c) // the host's archived line, still in its live window
		w.pub(lmHost, "script", "", "host-more")
		w.pub(lmChild, typ, "", c)
		return nil
	})
	ctx.Step(`^a client fetches the attempt logs$`, func() error {
		var err error
		w.resp, err = w.get("")
		return err
	})
	ctx.Step(`^the child's "([^"]*)" line appears in the response$`, func(c string) error {
		if n := count(w.resp, "status", c, lmChild); n != 1 {
			return fmt.Errorf("child line %q appears %d times, want 1: %v", c, n, contentsOf(w.resp))
		}
		return nil
	})
	ctx.Step(`^the host's archived "([^"]*)" line also appears in the response$`, func(c string) error {
		if n := count(w.resp, "status", c, ""); n != 2 {
			return fmt.Errorf("%q appears %d times in total, want 2 (host + child): %v", c, n, contentsOf(w.resp))
		}
		if w.resp.Lines[0].Content != c || w.resp.Lines[0].RunID != "" {
			return fmt.Errorf("archived host line is not first: %+v", w.resp.Lines)
		}
		return nil
	})

	// Scenario 2
	ctx.Step(`^a child run whose lines are archived in full\.log while the host run still has live lines$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmHost)
		w.live(lmChild)
		for _, c := range []string{"h1", "h2"} {
			w.pub(lmHost, "script", "", c)
		}
		for _, c := range []string{"c1", "c2"} {
			w.pub(lmChild, "script", "", c)
		}
		emitted = []string{"h1", "h2", "c1", "c2"}
		var err error
		w.first, err = w.get("")
		if err != nil {
			return err
		}
		// the child's lines move into the archive and the child ends; the host goes on
		w.archive = append(w.archive, archLine("script", "c1"), archLine("script", "c2"))
		if err := w.flushArchive(); err != nil {
			return err
		}
		w.bc.Finish(lmChild)
		w.pub(lmHost, "script", "", "h3")
		emitted = append(emitted, "h3")
		return nil
	})
	ctx.Step(`^a client fetches the attempt logs and then again with from set to the returned next index$`, func() error {
		// w.first was fetched before the child was archived; w.first.End is its next index.
		var err error
		w.resp, err = w.get(fmt.Sprintf("from=%d", w.first.End))
		return err
	})
	ctx.Step(`^the second response contains only lines after the first response$`, func() error {
		all, err := w.get("")
		if err != nil {
			return err
		}
		if all.Total != len(emitted) {
			return fmt.Errorf("total = %d, want %d: %v", all.Total, len(emitted), contentsOf(all))
		}
		want := contentsOf(all)[w.first.End:]
		if got := contentsOf(w.resp); !reflect.DeepEqual(got, want) {
			return fmt.Errorf("from=%d returned %v, want %v", w.first.End, got, want)
		}
		return nil
	})
	ctx.Step(`^no line is duplicated or skipped across the two responses$`, func() error {
		got := append(append([]string{}, contentsOf(w.first)...), contentsOf(w.resp)...)
		want := append([]string{}, emitted...)
		sort.Strings(got)
		sort.Strings(want)
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("first+second = %v, emitted %v", got, want)
		}
		return nil
	})

	// Scenario 3
	ctx.Step(`^a child live line whose text equals a later archived host line$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		dupText = "dup"
		w.archive = append(w.archive, archLine("script", "h1"), archLine("script", dupText))
		if err := w.flushArchive(); err != nil {
			return err
		}
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmHost)
		w.live(lmChild)
		w.pub(lmHost, "script", "", "h1")
		w.pub(lmHost, "script", "", dupText)
		w.pub(lmChild, "script", "", dupText)
		w.pub(lmChild, "script", "", "c2")
		emitted = []string{"h1", dupText, dupText, "c2"}
		return nil
	})
	ctx.Step(`^a client fetches the attempt logs with from set to an earlier index$`, func() error {
		var err error
		w.resp, err = w.get("from=1")
		return err
	})
	ctx.Step(`^the child live line is present exactly once$`, func() error {
		if n := count(w.resp, "script", dupText, lmChild); n != 1 {
			return fmt.Errorf("child %q appears %d times: %+v", dupText, n, w.resp.Lines)
		}
		return nil
	})
	ctx.Step(`^the line count matches the number of distinct lines emitted$`, func() error {
		all, err := w.get("")
		if err != nil {
			return err
		}
		if all.Total != len(emitted) || len(w.resp.Lines) != len(emitted)-1 {
			return fmt.Errorf("total = %d (want %d), from=1 returned %d lines (want %d): %v",
				all.Total, len(emitted), len(w.resp.Lines), len(emitted)-1, contentsOf(all))
		}
		return nil
	})

	// Scenario 4
	// "the web dashboard documentation" is defined in unused_json_apis_docs_test.go;
	// the lookup step below reads the file itself.
	var para string
	ctx.Step(`^a reader looks up the from parameter of the logs API$`, func() error {
		b, err := os.ReadFile("../docs/web-dashboard.md")
		if err != nil {
			return err
		}
		doc := string(b)
		i := strings.Index(doc, "`GET /api/attempts/{id}/stream`")
		j := strings.Index(doc, "`GET /api/projects/{name}/workflows`")
		if i < 0 || j < i {
			return fmt.Errorf("logs API entry not found in docs")
		}
		para = strings.Join(strings.Fields(doc[i:j]), " ")
		return nil
	})
	ctx.Step(`^the documented guarantee holds for runs whose live lines collide with archived host lines$`, func() error {
		for _, want := range []string{"run-aware", "claims the archived lines it matches", "equals an archived host line is therefore kept", "neither repeats nor skips"} {
			if !strings.Contains(para, want) {
				return fmt.Errorf("docs do not say %q", want)
			}
		}
		if strings.Contains(para, "stay stable as lines move") {
			return fmt.Errorf("docs still carry the unconditional stability claim")
		}
		return nil
	})
}
