package web

import "sync"

// sizeKey names one measurement: a container as of its newest finished run. A
// later run that reuses the container gives a new key, so it is measured again.
type sizeKey struct{ containerID, newestRunID string }

// containerSizes remembers measured container sizes in memory, so Docker walks
// a kept container's writable layer once, not on every scan or page view.
type containerSizes struct {
	// measuring is held for a whole scan's measuring, so overlapping scans (the
	// runner's and a delete's rescan) never measure at once or twice.
	measuring sync.Mutex

	mu     sync.Mutex
	bySize map[sizeKey]int64
	latest map[string]sizeKey // container id -> its newest stored key
}

func newContainerSizes() *containerSizes {
	return &containerSizes{bySize: map[sizeKey]int64{}, latest: map[string]sizeKey{}}
}

// get is the size stored for exactly k.
func (c *containerSizes) get(k sizeKey) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.bySize[k]
	return n, ok
}

// forContainer is the size last stored for the container, for pages that only
// read it.
func (c *containerSizes) forContainer(id string) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k, ok := c.latest[id]
	if !ok {
		return 0, false
	}
	return c.bySize[k], true
}

func (c *containerSizes) put(k sizeKey, size int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.latest[k.containerID]; ok {
		delete(c.bySize, old)
	}
	c.bySize[k] = size
	c.latest[k.containerID] = k
}

// keepOnly drops what is stored for containers not in live.
func (c *containerSizes) keepOnly(live map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, k := range c.latest {
		if !live[id] {
			delete(c.bySize, k)
			delete(c.latest, id)
		}
	}
}
