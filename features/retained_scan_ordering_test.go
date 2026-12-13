package features_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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

// Step definitions for retained_scan_ordering.feature. The real web handler is
// served over HTTP; only the Docker scan is a stand-in, one whose scans can be
// held up, hung or failed. The last scenario drives a real cloched process.

func init() { registerScenarios(initRetainedScanOrderingScenarios) }

// orderedScan is a retained container source. Each scan takes its snapshot of
// the containers when it starts, then waits on the gate it was given, so a slow
// scan reports what existed before a later delete.
type orderedScan struct {
	mu       sync.Mutex
	list     []web.RetainedContainer
	gates    []chan struct{} // consumed by the next scans, in order; nil = no wait
	hang     bool            // next scan waits until its context ends
	failWith error           // next scan fails with this
	started  atomic.Int32
	finished atomic.Int32
}

func (s *orderedScan) RetainedContainers(ctx context.Context) ([]web.RetainedContainer, error) {
	s.mu.Lock()
	snap := append([]web.RetainedContainer(nil), s.list...)
	var gate chan struct{}
	if len(s.gates) > 0 {
		gate, s.gates = s.gates[0], s.gates[1:]
	}
	hang, fail := s.hang, s.failWith
	s.hang, s.failWith = false, nil
	s.mu.Unlock()
	s.started.Add(1)
	defer s.finished.Add(1)
	if hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return snap, fail
}

func (s *orderedScan) DeleteRetainedContainer(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.list[:0:0]
	for _, c := range s.list {
		if c.ContainerID != id {
			kept = append(kept, c)
		}
	}
	s.list = kept
	return nil
}
func (s *orderedScan) DeleteProjectContainers(context.Context, string) error { return nil }

func (s *orderedScan) gateNext() chan struct{} {
	g := make(chan struct{})
	s.mu.Lock()
	s.gates = append(s.gates, g)
	s.mu.Unlock()
	return g
}

type rsoWorld struct {
	src    *orderedScan
	dir    string
	store  *sqlite.Store
	h      *web.Handler
	server *httptest.Server
	page   string

	slow     chan struct{} // gate of the slow scan
	slowDone chan struct{} // closed when the slow background scan returned
	delDone  chan struct{} // closed when a delete request has been answered

	daemon    *daemonProc
	daemonWeb string
}

func (w *rsoWorld) reset() {
	if w.slow != nil {
		select {
		case <-w.slow:
		default:
			close(w.slow)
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
	}
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
	if w.daemon != nil && w.daemon.cmd != nil && w.daemon.cmd.Process != nil {
		_ = w.daemon.cmd.Process.Kill()
	}
	*w = rsoWorld{src: &orderedScan{}}
}

func (w *rsoWorld) serve(opts ...web.HandlerOption) error {
	var err error
	if w.dir, err = os.MkdirTemp("", "retained-order"); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(filepath.Join(w.dir, "cloche.db")); err != nil {
		return err
	}
	opts = append(opts, web.WithRetainedContainerSource(w.src))
	if w.h, err = web.NewHandler(w.store, w.store, opts...); err != nil {
		return err
	}
	w.server = httptest.NewServer(w.h)
	return nil
}

func (w *rsoWorld) waitFor(what string, cond func() bool) error {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for %s", what)
}

func container(name string) web.RetainedContainer {
	return web.RetainedContainer{ContainerID: "cont-" + name, Project: name, TaskID: "t-" + name, RunID: "r-" + name,
		KeptBecause: "failed", SizeBytes: 1 << 30}
}

func (w *rsoWorld) listsTwo(a, b string, opts ...web.HandlerOption) error {
	w.src.list = []web.RetainedContainer{container(a), container(b)}
	if err := w.serve(opts...); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return w.h.WaitForRetainedScan(ctx)
}

func (w *rsoWorld) givenTwo(a, b string) error { return w.listsTwo(a, b) }

func (w *rsoWorld) slowScanRunning(string, string) error {
	w.slow = w.src.gateNext()
	w.slowDone = make(chan struct{})
	before := w.src.started.Load()
	go func() { w.h.RescanRetained(context.Background()); close(w.slowDone) }()
	return w.waitFor("the slow scan to start", func() bool { return w.src.started.Load() > before })
}

func (w *rsoWorld) del(name string, ctx context.Context) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, w.server.URL+"/system/containers/cont-"+name, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

func (w *rsoWorld) deleteContainer(name string) error {
	resp, err := w.del(name, context.Background())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("DELETE: %s", resp.Status)
	}
	return nil
}

func (w *rsoWorld) slowFinishes() error {
	close(w.slow)
	select {
	case <-w.slowDone:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("the slow scan never finished")
	}
}

// deleteAndDisconnect sends the delete with a rescan that is held up, and
// drops the connection while the rescan is running.
func (w *rsoWorld) deleteAndDisconnect(name string) error {
	w.slow = w.src.gateNext()
	before := w.src.started.Load()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		resp, err := w.del(name, ctx)
		if err == nil {
			resp.Body.Close()
		}
		errc <- err
	}()
	if err := w.waitFor("the delete's rescan to start", func() bool { return w.src.started.Load() > before }); err != nil {
		cancel()
		return err
	}
	cancel() // the browser goes away mid-rescan
	<-errc
	time.Sleep(50 * time.Millisecond) // let the server see the disconnect
	close(w.slow)
	return w.waitFor("the rescan to finish", func() bool { return w.src.finished.Load() > before })
}

func (w *rsoWorld) load() error {
	resp, err := http.Get(w.server.URL + "/system")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	w.page = string(b)
	return err
}

var rsoSection = regexp.MustCompile(`(?s)<section class="panel" id="retained".*?</section>`)

func (w *rsoWorld) section() (string, error) {
	m := rsoSection.FindString(w.page)
	if m == "" {
		return "", errors.New("no Retained containers section")
	}
	return m, nil
}

func (w *rsoWorld) listed(name string) (bool, error) {
	s, err := w.section()
	return strings.Contains(s, `data-container="cont-`+name+`"`), err
}

func (w *rsoWorld) listsNotThat(has, not string) error {
	if y, err := w.listed(has); err != nil || !y {
		return fmt.Errorf("%s is not listed (%v)", has, err)
	}
	if y, _ := w.listed(not); y {
		return fmt.Errorf("%s is listed but was deleted", not)
	}
	return nil
}

func (w *rsoWorld) stillLists(a, b string) error {
	for _, n := range []string{a, b} {
		if y, err := w.listed(n); err != nil || !y {
			return fmt.Errorf("%s is not listed (%v)", n, err)
		}
	}
	return nil
}

// hangingScan makes the next scan wait until it is cancelled, and starts it.
func (w *rsoWorld) hangingScan() error {
	w.src.mu.Lock()
	w.src.hang = true
	w.src.mu.Unlock()
	before := w.src.started.Load()
	go w.h.RescanRetained(context.Background())
	return w.waitFor("the hanging scan to start", func() bool { return w.src.started.Load() > before })
}

func (w *rsoWorld) timeoutPasses() error {
	return w.waitFor("the scan to be given up on", func() bool {
		if w.load() != nil {
			return false
		}
		s, _ := w.section()
		return strings.Contains(s, "timed out")
	})
}

func (w *rsoWorld) showsScanError() error {
	s, err := w.section()
	if err != nil {
		return err
	}
	if !strings.Contains(s, "Could not") {
		return fmt.Errorf("no scan error in the section: %s", text(s))
	}
	return nil
}

func (w *rsoWorld) nextScanFails(msg string) error {
	w.src.mu.Lock()
	w.src.failWith = errors.New(msg)
	w.src.mu.Unlock()
	w.h.RescanRetained(context.Background())
	return nil
}

func (w *rsoWorld) showsError(msg string) error {
	s, err := w.section()
	if err != nil {
		return err
	}
	if !strings.Contains(s, msg) {
		return fmt.Errorf("section does not show %q: %s", msg, text(s))
	}
	return nil
}

// --- daemon shutdown

func (w *rsoWorld) daemonRunning() error {
	d, err := startDaemonProcWith(func(p *daemonProc) error {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		addr := ln.Addr().String()
		ln.Close()
		cfgDir := filepath.Join(p.home, ".config", "cloche")
		if err := os.MkdirAll(cfgDir, 0o755); err != nil {
			return err
		}
		w.daemonWeb = addr
		return os.WriteFile(filepath.Join(cfgDir, "config"), []byte("[daemon]\nhttp = \""+addr+"\"\n"), 0o644)
	})
	w.daemon = d
	if err != nil {
		return err
	}
	// The dashboard is up, so its handler (and its scanner) exists.
	return w.waitFor("the dashboard to answer", func() bool {
		resp, err := http.Get("http://" + w.daemonWeb + "/system")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
}

func (w *rsoWorld) daemonShutsDown() error {
	_, stderr, code, err := w.daemon.shutdown()
	if err != nil || code != 0 {
		return fmt.Errorf("cloche shutdown: %v (exit %d) %s", err, code, stderr)
	}
	return w.daemon.waitExit()
}

func (w *rsoWorld) handlerClosed() error {
	if err := w.daemon.exitedCleanly(); err != nil {
		return err
	}
	if !strings.Contains(w.daemon.log.String(), "shutdown: web handler closed") {
		return fmt.Errorf("the daemon never closed the web handler; log:\n%s", w.daemon.log.String())
	}
	return nil
}

func initRetainedScanOrderingScenarios(ctx *godog.ScenarioContext) {
	w := &rsoWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) { w.reset(); return c, nil })
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) { w.reset(); return c, nil })

	ctx.Step(`^the System page lists retained containers "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		// The timeout scenario needs a short scan timeout; it is harmless for
		// the others, whose scans end at once or by their own gates.
		return w.listsTwo(a, b, web.WithRetainedScanTimeout(500*time.Millisecond))
	})
	ctx.Step(`^a background scan that still lists "([^"]*)" and "([^"]*)" is running slowly$`, w.slowScanRunning)
	ctx.Step(`^the user deletes the retained container "([^"]*)"$`, w.deleteContainer)
	ctx.Step(`^the slow scan finishes after the delete's rescan$`, w.slowFinishes)
	ctx.Step(`^the user loads the System page$`, func() error {
		if w.server == nil && bgLoadStep != nil {
			return bgLoadStep()
		}
		return w.load()
	})
	ctx.Step(`^the Retained containers section lists "([^"]*)" but not "([^"]*)"$`, w.listsNotThat)
	ctx.Step(`^the user deletes the retained container "([^"]*)" and the browser disconnects before the rescan finishes$`, w.deleteAndDisconnect)
	ctx.Step(`^the next retained container scan never finishes$`, w.hangingScan)
	ctx.Step(`^the scan timeout passes$`, w.timeoutPasses)
	ctx.Step(`^the Retained containers section shows a scan error$`, w.showsScanError)
	ctx.Step(`^the Retained containers section still lists "([^"]*)" and "([^"]*)"$`, w.stillLists)
	ctx.Step(`^the next retained container scan fails with "([^"]*)"$`, w.nextScanFails)
	ctx.Step(`^the Retained containers section shows the error "([^"]*)"$`, w.showsError)
	ctx.Step(`^the daemon is running with the web dashboard and a scan in progress$`, w.daemonRunning)
	ctx.Step(`^the daemon shuts down$`, w.daemonShutsDown)
	ctx.Step(`^the web handler has been closed and no scan is left running$`, w.handlerClosed)
}
