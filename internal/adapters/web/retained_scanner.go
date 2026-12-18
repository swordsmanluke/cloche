package web

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

// retainedScanInterval is how often the background runner rescans for
// retained containers. Each scan runs a docker inspect per container; the
// System page's Refresh button scans in between.
const retainedScanInterval = time.Hour

// defaultRetainedScanTimeout is how long one scan may run before it is given
// up on.
const defaultRetainedScanTimeout = 60 * time.Second

// errRetainedScanTimeout is what a scan that ran out of time reports.
var errRetainedScanTimeout = errors.New("the scan timed out")

// retainedScan is one finished scan. list is the last good result: when err is
// set, the list is from an earlier scan that worked (nil if none did).
type retainedScan struct {
	list []RetainedContainer
	err  error
}

// retainedScanner runs the retained container scan in the background and
// keeps the latest result, so the System page never waits for Docker.
//
// Scans may overlap (the runner's and a delete's rescan). Each is numbered when
// it starts; a result is stored only if no scan that started later has already
// stored one, so an older, slower scan never replaces newer data.
type retainedScanner struct {
	src     RetainedContainerSource
	timeout time.Duration
	ctx     context.Context // ends on Stop; scans run under it, not a request's
	cancel  context.CancelFunc
	wg      sync.WaitGroup // the runner and every scan in flight

	mu      sync.Mutex
	seq     uint64        // scans started
	applied uint64        // start number of the scan whose result is stored
	latest  *retainedScan // nil until the first scan has finished
	first   chan struct{} // closed when the first scan has finished
}

// startRetainedScanner scans once now, then every interval until Stop. A scan
// that takes longer than timeout (0: the default) is abandoned as an error.
func startRetainedScanner(src RetainedContainerSource, interval, timeout time.Duration) *retainedScanner {
	if timeout <= 0 {
		timeout = defaultRetainedScanTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &retainedScanner{src: src, timeout: timeout, ctx: ctx, cancel: cancel, first: make(chan struct{})}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			s.Refresh(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return s
}

// Refresh scans now and stores the result unless a newer scan has stored one.
// It waits for the scan, or for ctx to end; the scan itself runs under the
// scanner's own context and timeout, so a caller whose request ends early
// still gets its result stored.
func (s *retainedScanner) Refresh(ctx context.Context) {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.seq++
	n := s.seq
	s.wg.Add(1)
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer s.wg.Done()
		defer close(done)
		s.scan(n)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// scan runs scan number n and stores its result.
func (s *retainedScanner) scan(n uint64) {
	sctx, cancel := context.WithTimeout(s.ctx, s.timeout)
	defer cancel()
	type result struct {
		list []RetainedContainer
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		list, err := s.src.RetainedContainers(sctx)
		ch <- result{list, err}
	}()
	var res result
	select {
	case res = <-ch:
	case <-sctx.Done():
		// A source that ignores its context must not hold the scanner up.
		res = result{err: sctx.Err()}
	}
	if s.ctx.Err() != nil {
		return // stopped
	}
	if errors.Is(res.err, context.DeadlineExceeded) {
		res.err = errRetainedScanTimeout
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if n < s.applied {
		return // a scan that started later has already stored its result
	}
	s.applied = n
	if res.err != nil {
		var last []RetainedContainer
		if s.latest != nil {
			last = s.latest.list
		}
		s.latest = &retainedScan{list: last, err: res.err}
	} else {
		s.latest = &retainedScan{list: res.list}
	}
	select {
	case <-s.first:
	default:
		close(s.first)
	}
}

// Latest is the most recent finished scan, or nil if none has finished.
func (s *retainedScanner) Latest() *retainedScan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest
}

// Stop ends the background runner and any scan in flight, and waits for them.
func (s *retainedScanner) Stop() {
	s.mu.Lock()
	s.cancel() // under mu: a Refresh either started before this or sees it
	s.mu.Unlock()
	s.wg.Wait()
}

// Close stops the handler's background work and waits for it to end.
func (h *Handler) Close() {
	if h.scanner != nil {
		h.scanner.Stop()
	}
}

// WaitForRetainedScan blocks until the first background scan has finished or
// ctx ends. Pages never wait for it; tests and callers that need data do.
func (h *Handler) WaitForRetainedScan(ctx context.Context) error {
	select {
	case <-h.scanner.first:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RescanRetained scans now, waiting for the result. Pages never call it; code
// that has just changed what is retained (and tests) do.
func (h *Handler) RescanRetained(ctx context.Context) { h.scanner.Refresh(ctx) }

// retainedSection is the section as of the latest scan; it never scans. Until
// the first scan has finished it is the Loading view.
func (h *Handler) retainedSection(showMore bool) retainedView {
	scan := h.scanner.Latest()
	if scan == nil {
		return retainedView{Loading: true}
	}
	if scan.err != nil {
		log.Printf("web: system page: listing retained containers: %v", scan.err)
		if len(scan.list) == 0 {
			return retainedView{Error: scan.err.Error()}
		}
		v := newRetainedView(scan.list, showMore, time.Now())
		v.ScanError = scan.err.Error()
		return v
	}
	return newRetainedView(scan.list, showMore, time.Now())
}
