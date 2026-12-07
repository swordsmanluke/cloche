package docker

import (
	"context"
	"os"
	"strings"
	"sync"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// freshnessKey identifies one verified-fresh image state on one daemon. A
// changed Dockerfile or build args change dockerfileHash; a replaced base
// image changes baseImageID; a different source dir or tag is a different
// image. Any of them misses the cache and runs the full checks.
type freshnessKey struct {
	daemon         string
	image          string
	projectDir     string
	dockerfileHash string
	baseImageID    string
}

// freshnessCache remembers keys whose full freshness checks passed (or whose
// image was just built). Only successes are stored, so a stale result is never
// replayed. Entries live as long as the daemon process.
type freshnessCache struct {
	mu sync.Mutex
	ok map[freshnessKey]struct{}
}

var imageFreshness = &freshnessCache{ok: map[freshnessKey]struct{}{}}

func (c *freshnessCache) has(k freshnessKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.ok[k]
	return ok
}

func (c *freshnessCache) add(k freshnessKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ok[k] = struct{}{}
}

// daemonID names the Docker daemon the docker CLI talks to, so a cached result
// for one daemon is never used on another.
func daemonID() string {
	return os.Getenv("DOCKER_HOST") + "|" + os.Getenv("DOCKER_CONTEXT")
}

// freshnessKeyFor builds the cache key, costing one docker inspect of the base
// image. It reports false (don't use or fill the cache) when the base image
// can't be resolved locally: the full checks then decide, as before.
func freshnessKeyFor(ctx context.Context, projectDir string, spec ports.ImageSpec, dockerfileHash string, dockerfile []byte) (freshnessKey, bool) {
	k := freshnessKey{daemon: daemonID(), image: spec.Tag, projectDir: projectDir, dockerfileHash: dockerfileHash}
	if base := parseBaseImage(dockerfile); base != "" && !strings.EqualFold(base, "scratch") {
		id, err := baseImageID(ctx, base)
		if err != nil {
			return k, false
		}
		k.baseImageID = id
	}
	return k, true
}

// forget drops every cached result for an image tag.
func (c *freshnessCache) forget(image string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.ok {
		if k.image == image {
			delete(c.ok, k)
		}
	}
}
