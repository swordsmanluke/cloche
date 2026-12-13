package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
)

// Step definitions for system_retained_background.feature. They serve the real
// web handler over HTTP; only the Docker scan is a stand-in, one that can be
// held up and that counts how often it runs.

func init() { registerScenarios(initSystemRetainedBackgroundScenarios) }

// slowScan is a retained container source whose scans can be held up.
type slowScan struct {
	list []web.RetainedContainer

	mu      sync.Mutex
	block   chan struct{} // scans wait for this to close; nil = answer at once
	started atomic.Int32  // scans begun
}

func (s *slowScan) setBlock(b chan struct{}) { s.mu.Lock(); s.block = b; s.mu.Unlock() }

func (s *slowScan) RetainedContainers(ctx context.Context) ([]web.RetainedContainer, error) {
	s.started.Add(1)
	s.mu.Lock()
	b := s.block
	s.mu.Unlock()
	if b != nil {
		select {
		case <-b:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.list, nil
}
func (s *slowScan) DeleteRetainedContainer(context.Context, string) error { return nil }
func (s *slowScan) DeleteProjectContainers(context.Context, string) error { return nil }

type bgWorld struct {
	src     *slowScan
	release chan struct{}

	dir     string
	store   *sqlite.Store
	h       *web.Handler
	server  *httptest.Server
	page    string
	took    time.Duration
	scans   int32 // scans begun when the page was requested
	scansAt int32 // and when its response was complete
	docs    string
}

func (w *bgWorld) reset() {
	if w.release != nil {
		select {
		case <-w.release:
		default:
			close(w.release)
		}
	}
	if w.server != nil {
		w.server.Close()
	}
	if w.h != nil {
		w.h.Close()
	}
	if w.store != nil {
		w.store.Close()
		os.RemoveAll(w.dir)
	}
	*w = bgWorld{src: &slowScan{}, release: make(chan struct{})}
}

// serve builds the handler on first use.
func (w *bgWorld) serve() error {
	if w.server != nil {
		return nil
	}
	var err error
	if w.dir, err = os.MkdirTemp("", "retained-bg"); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(filepath.Join(w.dir, "cloche.db")); err != nil {
		return err
	}
	if w.h, err = web.NewHandler(w.store, w.store, web.WithRetainedContainerSource(w.src)); err != nil {
		return err
	}
	w.server = httptest.NewServer(w.h)
	return nil
}

func (w *bgWorld) twoContainers() {
	w.src.list = []web.RetainedContainer{
		{ContainerID: "cont-alpha-1", Project: "alpha", TaskID: "t-1", RunID: "r-1", KeptBecause: "failed", SizeBytes: 3 << 30},
		{ContainerID: "cont-beta-2", Project: "beta", TaskID: "t-2", RunID: "r-2", KeptBecause: "cancelled", SizeBytes: 1 << 30},
	}
}

// waitScan waits until n scans have begun.
func (w *bgWorld) waitStarted(n int32) error {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if w.src.started.Load() >= n {
			return nil
		}
	}
	return fmt.Errorf("the background scan never started")
}

func (w *bgWorld) scanTakesSeconds() error {
	w.src.setBlock(w.release)
	if err := w.serve(); err != nil {
		return err
	}
	return w.waitStarted(1)
}

func (w *bgWorld) foundTwo() error {
	w.twoContainers()
	if err := w.serve(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return w.h.WaitForRetainedScan(ctx)
}

func (w *bgWorld) finishedNone() error {
	w.src.list = nil
	if err := w.serve(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return w.h.WaitForRetainedScan(ctx)
}

// newScanSlow starts another scan that is held up, after the first finished.
func (w *bgWorld) newScanSlow() error {
	w.src.setBlock(w.release)
	before := w.src.started.Load()
	go w.h.RescanRetained(context.Background())
	return w.waitStarted(before + 1)
}

func (w *bgWorld) notReported() error {
	w.src.setBlock(w.release)
	if err := w.serve(); err != nil {
		return err
	}
	return w.waitStarted(1)
}

func (w *bgWorld) load() error {
	if err := w.serve(); err != nil {
		return err
	}
	client := http.Client{Timeout: 30 * time.Second}
	w.scans = w.src.started.Load()
	start := time.Now()
	resp, err := client.Get(w.server.URL + "/system")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	w.took, w.scansAt = time.Since(start), w.src.started.Load()
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("GET /system: %s", resp.Status)
	}
	w.page = string(b)
	return err
}

func (w *bgWorld) servedQuickly() error {
	// The scan is held up until the scenario ends, so a page that waited for
	// it would not have been served at all within the client's timeout.
	if w.took > 2*time.Second {
		return fmt.Errorf("the page took %s", w.took)
	}
	return nil
}

func (w *bgWorld) section() (string, error) {
	m := regexp.MustCompile(`(?s)<section class="panel" id="retained".*?</section>`).FindString(w.page)
	if m == "" {
		return "", fmt.Errorf("no Retained containers section")
	}
	return m, nil
}

func (w *bgWorld) spinner() error {
	s, err := w.section()
	if err != nil {
		return err
	}
	if !strings.Contains(text(s), "Loading...") {
		return fmt.Errorf("no Loading... spinner: %s", text(s))
	}
	return nil
}

func (w *bgWorld) noSpinner() error {
	s, err := w.section()
	if err != nil {
		return err
	}
	if strings.Contains(text(s), "Loading...") {
		return fmt.Errorf("section still shows Loading...")
	}
	return nil
}

func (w *bgWorld) listsBoth() error {
	s, err := w.section()
	if err != nil {
		return err
	}
	for _, c := range w.src.list {
		if !strings.Contains(s, `data-container="`+c.ContainerID+`"`) {
			return fmt.Errorf("container %s is not listed: %s", c.ContainerID, text(s))
		}
	}
	if len(w.src.list) != 2 {
		return fmt.Errorf("expected two containers, have %d", len(w.src.list))
	}
	return nil
}

func (w *bgWorld) emptyState() error {
	s, err := w.section()
	if err != nil {
		return err
	}
	if !strings.Contains(s, "No containers are retained.") {
		return fmt.Errorf("no empty state: %s", text(s))
	}
	return nil
}

func (w *bgWorld) noOwnScan() error {
	if w.scans != w.scansAt {
		return fmt.Errorf("rendering started %d Docker scan(s)", w.scansAt-w.scans)
	}
	if w.src.started.Load() != 1 {
		return fmt.Errorf("%d scans began, want the one background scan", w.src.started.Load())
	}
	return nil
}

var h2 = regexp.MustCompile(`(?m)^## `)

func (w *bgWorld) readDocs() error {
	b, err := os.ReadFile("../docs/web-dashboard.md")
	if err != nil {
		return err
	}
	doc := string(b)
	i := strings.Index(doc, "\n## System page")
	if i < 0 {
		return fmt.Errorf("docs/web-dashboard.md has no System page section")
	}
	rest := doc[i+1:]
	if loc := h2.FindAllStringIndex(rest, 2); len(loc) == 2 {
		rest = rest[:loc[1][0]]
	}
	w.docs = rest
	return nil
}

func (w *bgWorld) docsSay() error {
	d := strings.Join(strings.Fields(w.docs), " ")
	if !strings.Contains(strings.ToLower(d), "in the background") || !strings.Contains(d, `"Loading..."`) && !strings.Contains(d, "`Loading...`") && !strings.Contains(d, "**Loading...**") {
		return fmt.Errorf("the System page section does not describe background loading with a Loading... spinner:\n%s", w.docs)
	}
	return nil
}

// bgLoadStep is this world's "loads the System page" step.
var bgLoadStep func() error

func initSystemRetainedBackgroundScenarios(ctx *godog.ScenarioContext) {
	w := &bgWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.reset()
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.reset()
		return c, nil
	})

	ctx.Step(`^the retained container scan takes several seconds to finish$`, w.scanTakesSeconds)
	ctx.Step(`^the System page is served without waiting for the scan$`, w.servedQuickly)
	ctx.Step(`^the Retained containers section shows a "Loading\.\.\." spinner$`, w.spinner)
	ctx.Step(`^the background scan has found two retained containers$`, w.foundTwo)
	ctx.Step(`^the Retained containers section lists both containers$`, w.listsBoth)
	ctx.Step(`^the Retained containers section shows no "Loading\.\.\." spinner$`, w.noSpinner)
	ctx.Step(`^the background scan has finished and found no retained containers$`, w.finishedNone)
	ctx.Step(`^the Retained containers section shows its empty state$`, w.emptyState)
	ctx.Step(`^a new retained container scan is running slowly$`, w.newScanSlow)
	ctx.Step(`^the background scan has not reported yet$`, w.notReported)
	ctx.Step(`^rendering the page made no Docker scan of its own$`, w.noOwnScan)
	// "the user loads the System page" is registered once, by
	// initRetainedScanOrderingScenarios, which delegates here.
	bgLoadStep = w.load
	ctx.Step(`^the user reads the System page section of docs/web-dashboard\.md$`, w.readDocs)
	ctx.Step(`^it says retained containers load in the background with a "Loading\.\.\." spinner$`, w.docsSay)
}
