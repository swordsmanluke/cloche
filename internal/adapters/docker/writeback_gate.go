package docker

import (
	"context"
	"errors"
	"sync"
)

// ErrWriteBackClosed is returned by a copy-out whose WriteBackGate was closed:
// the files were not written back to the host.
var ErrWriteBackClosed = errors.New("write-back to the host was abandoned")

// WriteBackGate guards the host write of a locked container's writable paths
// (a DRA's notes.md) during teardown. Once Close returns, no write-back that
// carries the gate touches the host: one already writing finishes first,
// any later one is skipped. A DRA wake-up whose teardown hangs past its
// bounded wait closes the gate before the DRA may wake again, so the old
// container's late copy-out cannot overwrite the newer wake-up's notes.
type WriteBackGate struct {
	mu     sync.Mutex
	closed bool
}

// Close shuts the gate, waiting for a write in progress to finish.
func (g *WriteBackGate) Close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}

func (g *WriteBackGate) isClosed() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}

// do runs write unless the gate is closed; Close waits for it.
func (g *WriteBackGate) do(write func() error) error {
	if g == nil {
		return write()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return ErrWriteBackClosed
	}
	return write()
}

type writeBackGateKey struct{}

// WithWriteBackGate returns ctx carrying g: a ContainerPool.CleanupAttempt
// called with it copies writable paths out only while g is open.
func WithWriteBackGate(ctx context.Context, g *WriteBackGate) context.Context {
	return context.WithValue(ctx, writeBackGateKey{}, g)
}

func writeBackGateFrom(ctx context.Context) *WriteBackGate {
	g, _ := ctx.Value(writeBackGateKey{}).(*WriteBackGate)
	return g
}
