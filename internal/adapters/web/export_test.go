package web

import (
	"context"
	"time"
)

// SetRetainedSizeTimeout shortens the per-call size timeout; it returns a restore func.
func SetRetainedSizeTimeout(d time.Duration) func() {
	old := retainedSizeTimeout
	retainedSizeTimeout = d
	return func() { retainedSizeTimeout = old }
}

// MeasureRetained runs one retained-container measurement on h.
func MeasureRetained(ctx context.Context, h *Handler) ([]RetainedContainer, error) {
	return storeRetainedContainers{h: h}.RetainedContainers(ctx)
}
