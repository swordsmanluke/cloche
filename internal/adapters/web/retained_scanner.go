package web

import (
	"context"
	"log"
	"sync"
	"time"
)

// retainedScanInterval is how often the background runner rescans for
// retained containers.
const retainedScanInterval = 30 * time.Second

// retainedScan is one finished scan.
type retainedScan struct {
	list []RetainedContainer
	err  error
}

// retainedScanner runs the retained container scan in the background and
// keeps the latest result, so the System page never waits for Docker.
type retainedScanner struct {
	src    RetainedContainerSource
	cancel context.CancelFunc

	mu     sync.Mutex
	latest *retainedScan // nil until the first scan has finished
	first  chan struct{} // closed when the first scan has finished
}

// startRetainedScanner scans once now, then every interval until Stop.
func startRetainedScanner(src RetainedContainerSource, interval time.Duration) *retainedScanner {
	ctx, cancel := context.WithCancel(context.Background())
	s := &retainedScanner{src: src, cancel: cancel, first: make(chan struct{})}
	go func() {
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

// Refresh scans now and stores the result as the latest one.
func (s *retainedScanner) Refresh(ctx context.Context) {
	list, err := s.src.RetainedContainers(ctx)
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest = &retainedScan{list: list, err: err}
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

// Stop ends the background runner.
func (s *retainedScanner) Stop() { s.cancel() }

// Close stops the handler's background work.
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
		return retainedView{Error: scan.err.Error()}
	}
	return newRetainedView(scan.list, showMore, time.Now())
}
