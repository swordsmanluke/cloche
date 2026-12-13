package features_test

import (
	"context"
	"fmt"
	"html"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/web"
)

func init() { registerScenarios(initTrendsMarkerLabelsScenarios) }

const markersLayoutTest = "internal/adapters/web/trends-markers-layout.test.js"

// markerEvent is one edit on the graph, as the user sees its name.
type markerEvent struct {
	name string // the file, e.g. "implement.md"
	day  int    // days after the first day of the period
	hour int
}

func (e markerEvent) shown() string { return e.name + " edited" }

// markerTrends serves fixed Trends data: 30 days of pass rates and the
// scenario's edits.
type markerTrends struct{ events []markerEvent }

func (m markerTrends) Trends(_ context.Context, _ web.TrendsQuery) web.TrendsData {
	first := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -29)
	d := web.TrendsData{Projects: []string{"p"}, KPIs: web.TrendsKPIs{PassRate: 0.7, PassRatePrev: 0.6}}
	for i := 0; i < 30; i++ {
		d.Days = append(d.Days, web.TrendsDay{Date: first.AddDate(0, 0, i), PassRate: 0.5 + float64(i%5)/10})
	}
	for _, e := range m.events {
		d.Changes = append(d.Changes, web.TrendsChange{File: e.name, At: first.AddDate(0, 0, e.day).Add(time.Duration(e.hour) * time.Hour)})
	}
	return d
}

var (
	markerBadgeRe  = regexp.MustCompile(`<circle cx="([\d.]+)" cy="([\d.]+)" r="([\d.]+)"`)
	markerLegendRe = regexp.MustCompile(`<span class="marker-name">([^<]*)</span>`)
	viewBoxRe      = regexp.MustCompile(`<svg class="trends-svg" viewBox="0 0 (\d+) (\d+)"`)
)

func initTrendsMarkerLabelsScenarios(ctx *godog.ScenarioContext) {
	var events []markerEvent
	var layoutLaidOut bool

	// The Trends world of trends_page_test.go holds the server and the page, so
	// the shared step "the page does not scroll horizontally" checks this page.
	world := func() (*trendsWorld, error) {
		if activeTrends == nil {
			return nil, fmt.Errorf("no Trends world")
		}
		return activeTrends, nil
	}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		events, layoutLaidOut = nil, false
		return c, nil
	})
	given := func(es ...markerEvent) error { events = es; return nil }
	text := func() (string, error) {
		w, err := world()
		if err != nil {
			return "", err
		}
		if w.rd.page == "" {
			return "", fmt.Errorf("the Trends page was not rendered")
		}
		return html.UnescapeString(w.rd.page), nil
	}
	// chart is the pass-rate graph's markup: from its svg to the end of the legend.
	chart := func() (string, error) {
		p, err := text()
		if err != nil {
			return "", err
		}
		i := strings.Index(p, `<svg class="trends-svg"`)
		if i < 0 {
			return "", fmt.Errorf("no pass-rate graph in the page")
		}
		return p[i : i+strings.Index(p[i:], "</section>")], nil
	}
	render := func() error {
		w, err := world()
		if err != nil {
			return err
		}
		w.rd.opts = append(w.rd.opts, web.WithTrendsProvider(markerTrends{events}))
		if _, err := w.rd.openStore(); err != nil {
			return err
		}
		if err := w.rd.startServer(); err != nil {
			return err
		}
		return w.rd.open("/trends")
	}
	names := func() []string {
		var out []string
		for _, e := range events {
			out = append(out, e.shown())
		}
		return out
	}
	// badges: no two overlap, and each lies inside the graph.
	noBadgeOverlap := func() error {
		c, err := chart()
		if err != nil {
			return err
		}
		bs := markerBadgeRe.FindAllStringSubmatch(c, -1)
		if len(bs) != len(events) {
			return fmt.Errorf("%d event labels on the graph for %d events", len(bs), len(events))
		}
		var xs, ys, rs []float64
		for _, b := range bs {
			var v [3]float64
			for k := range v {
				if v[k], err = strconv.ParseFloat(b[k+1], 64); err != nil {
					return fmt.Errorf("bad badge coordinate %q: %w", b[k+1], err)
				}
			}
			xs, ys, rs = append(xs, v[0]), append(ys, v[1]), append(rs, v[2])
		}
		vb := viewBoxRe.FindStringSubmatch(c)
		if vb == nil {
			return fmt.Errorf("the graph has no viewBox")
		}
		vw, err := strconv.ParseFloat(vb[1], 64)
		if err != nil {
			return err
		}
		vh, err := strconv.ParseFloat(vb[2], 64)
		if err != nil {
			return err
		}
		for i := range xs {
			if xs[i]-rs[i] < 0 || xs[i]+rs[i] > vw || ys[i]-rs[i] < 0 || ys[i]+rs[i] > vh {
				return fmt.Errorf("label %d is cut off by the graph edge", i+1)
			}
			for j := i + 1; j < len(xs); j++ {
				if math.Hypot(xs[i]-xs[j], ys[i]-ys[j]) < rs[i]+rs[j] {
					return fmt.Errorf("labels %d and %d overlap on the graph", i+1, j+1)
				}
			}
		}
		return nil
	}
	// legendHasAll: every event name is a legend entry (or a text of the graph).
	allNamed := func() error {
		c, err := chart()
		if err != nil {
			return err
		}
		have := map[string]int{}
		for _, m := range markerLegendRe.FindAllStringSubmatch(c, -1) {
			have[m[1]]++
		}
		for _, n := range names() {
			if have[n] == 0 && !strings.Contains(c, ">"+n+"</text>") {
				return fmt.Errorf("the event %q is not named on the graph or in its legend", n)
			}
		}
		return nil
	}

	week := func() error {
		return given(markerEvent{"implement.md", 5, 12}, markerEvent{"develop.cloche", 12, 12}, markerEvent{"test.sh", 19, 12})
	}
	ctx.Step(`^a\ project\ with\ three\ events\ a\ week\ apart\ on\ the\ pass\-rate\ graph$`, week)
	ctx.Step(`^the\ Trends\ page\ is\ rendered$`, render)
	ctx.Step(`^every\ event\ name\ is\ shown\ on\ the\ graph\ or\ in\ its\ legend$`, allNamed)
	ctx.Step(`^no\ two\ event\ names\ occupy\ the\ same\ space$`, func() error {
		if err := noBadgeOverlap(); err != nil {
			return err
		}
		c, err := chart()
		if err != nil {
			return err
		}
		// Legend entries are separate list items, one name each.
		if got := len(markerLegendRe.FindAllString(c, -1)); got != len(events) {
			return fmt.Errorf("%d legend entries for %d events", got, len(events))
		}
		return nil
	})
	ctx.Step(`^a\ project\ with\ twelve\ events\ on\ consecutive\ days\ on\ the\ pass\-rate\ graph$`, func() error {
		var es []markerEvent
		for i := 0; i < 12; i++ {
			es = append(es, markerEvent{fmt.Sprintf("prompt-%02d.md", i), 8 + i, 12})
		}
		return given(es...)
	})
	ctx.Step(`^no\ two\ event\ labels\ on\ the\ graph\ overlap$`, noBadgeOverlap)
	ctx.Step(`^a\ project\ with\ four\ events\ on\ the\ same\ day\ on\ the\ pass\-rate\ graph$`, func() error {
		return given(markerEvent{"a.md", 15, 9}, markerEvent{"b.md", 15, 11}, markerEvent{"c.sh", 15, 14}, markerEvent{"d.cloche", 15, 18})
	})
	ctx.Step(`^all\ four\ event\ names\ appear\ in\ the\ page$`, func() error {
		p, err := text()
		if err != nil {
			return err
		}
		for _, n := range names() {
			if !strings.Contains(p, n) {
				return fmt.Errorf("%q does not appear in the page", n)
			}
		}
		return allNamed()
	})

	// Layout steps bind to the node layout test, a deliverable of this task: they
	// check it covers the case and run it (it skips without a browser).
	ctx.Step(`^the\ Trends\ page\ is\ laid\ out\ at\ a\ 375px\ wide\ viewport$`, func() error {
		if err := render(); err != nil {
			return err
		}
		src, err := layoutRead(markersLayoutTest)
		if err != nil {
			return err
		}
		m := regexp.MustCompile(`WIDTHS = \[([^\]]*)\]`).FindStringSubmatch(src)
		if m == nil || !regexp.MustCompile(`\b375\b`).MatchString(m[1]) {
			return fmt.Errorf("the layout test does not cover 375px")
		}
		layoutLaidOut = true
		return nil
	})
	ctx.Step(`^no\ event\ label\ overlaps\ another\ or\ is\ cut\ off\ by\ the\ graph\ edge$`, func() error {
		if !layoutLaidOut {
			return fmt.Errorf("the page was not laid out")
		}
		if err := noBadgeOverlap(); err != nil {
			return err
		}
		src, err := layoutRead(markersLayoutTest)
		if err != nil {
			return err
		}
		for _, want := range []string{"overlap(m.badges[i], m.badges[j])", "cut off by the graph edge"} {
			if !strings.Contains(src, want) {
				return fmt.Errorf("the layout test never checks %q", want)
			}
		}
		if node, err := exec.LookPath("node"); err == nil {
			cmd := exec.Command(node, "--test", "trends-markers-layout.test.js")
			cmd.Dir = removalRepoRoot() + "/internal/adapters/web"
			cmd.Env = os.Environ()
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "# fail 0") {
				return fmt.Errorf("the markers layout test failed: %v\n%s", err, out)
			}
		}
		return nil
	})
	// "the page does not scroll horizontally" is the shared step of trends_page_test.go.

	ctx.Step(`^a\ project\ with\ two\ events\ a\ day\ apart,\ one\ with\ a\ 60\ character\ name$`, func() error {
		long := strings.Repeat("very-long-", 6)[:60-len(".md")] + ".md"
		if len(long) != 60 {
			return fmt.Errorf("test name is %d characters", len(long))
		}
		return given(markerEvent{"short.md", 12, 12}, markerEvent{long, 13, 12})
	})
	ctx.Step(`^both\ event\ names\ remain\ readable\ and\ do\ not\ overlap$`, func() error {
		if err := allNamed(); err != nil {
			return err
		}
		if err := noBadgeOverlap(); err != nil {
			return err
		}
		c, err := chart()
		if err != nil {
			return err
		}
		w, err := world()
		if err != nil {
			return err
		}
		// The long name wraps in the legend instead of being clipped.
		for _, rule := range [][3]string{{".rd .marker-name", "overflow-wrap", "anywhere"}, {".rd .marker-legend", "flex-wrap", "wrap"}} {
			if err := w.rd.wantDeclared(rule[0], rule[1], rule[2]); err != nil {
				return err
			}
		}
		if strings.Contains(c, "text-overflow") || strings.Contains(c, "…") {
			return fmt.Errorf("an event name is truncated")
		}
		return nil
	})
	ctx.Step(`^the\ graph\ has\ a\ pass\-rate\ line\ and\ one\ dashed\ marker\ per\ event$`, func() error {
		c, err := chart()
		if err != nil {
			return err
		}
		if !strings.Contains(c, `<polyline class="line"`) {
			return fmt.Errorf("no pass-rate line")
		}
		n := len(regexp.MustCompile(`<line class="marker"[^>]*stroke-dasharray="[^"]+"`).FindAllString(c, -1))
		if n != len(events) {
			return fmt.Errorf("%d dashed markers for %d events", n, len(events))
		}
		return nil
	})
	ctx.Step(`^the\ Trends\ marker\ layout\ test\ file$`, func() error {
		_, err := layoutRead(markersLayoutTest)
		return err
	})
	ctx.Step(`^it\ exists,\ renders\ at\ 1280px\ and\ 375px,\ and\ uses\ at\ least\ ten\ close\ events$`, func() error {
		src, err := layoutRead(markersLayoutTest)
		if err != nil {
			return err
		}
		m := regexp.MustCompile(`WIDTHS = \[([^\]]*)\]`).FindStringSubmatch(src)
		if m == nil || !regexp.MustCompile(`\b1280\b`).MatchString(m[1]) || !regexp.MustCompile(`\b375\b`).MatchString(m[1]) {
			return fmt.Errorf("the layout test does not cover 1280px and 375px")
		}
		e := regexp.MustCompile(`EVENTS = (\d+)\b`).FindStringSubmatch(src)
		if e == nil {
			return fmt.Errorf("the layout test does not say how many events it renders")
		}
		if n, err := strconv.Atoi(e[1]); err != nil || n < 10 {
			return fmt.Errorf("the layout test renders only %d events", n)
		}
		if !strings.Contains(src, "overlap(") {
			return fmt.Errorf("the layout test never asserts that labels do not overlap")
		}
		return nil
	})
	ctx.Step(`^the web dashboard documentation page for Trends$`, func() error {
		b, err := os.ReadFile(removalRepoRoot() + "/docs/web-dashboard.md")
		trendsDoc = string(b)
		return err
	})
	ctx.Step(`^its\ Trends\ section\ describes\ the\ legend\ or\ staggered\ labels\ for\ event\ names$`, func() error {
		i := strings.Index(trendsDoc, "### Trends pass-rate graph")
		if i < 0 {
			return fmt.Errorf("docs/web-dashboard.md has no Trends pass-rate graph section")
		}
		sec := trendsDoc[i+4:]
		if j := strings.Index(sec, "\n#"); j >= 0 {
			sec = sec[:j]
		}
		low := strings.ToLower(sec)
		if !strings.Contains(low, "legend") || !strings.Contains(low, "event") || !strings.Contains(low, "row") {
			return fmt.Errorf("the Trends section does not describe the legend and staggered badge rows for event names:\n%s", sec)
		}
		return nil
	})
}

var trendsDoc string
