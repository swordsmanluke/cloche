package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/swordsmanluke/cloche/internal/config"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/module"
)

// The Workflows tab's built view is slow to make (parsing, reading every
// prompt and script, asking git for revisions), so it is built once per set of
// workflow files and kept. The key is a hash of those files' content, not their
// times: rewriting a file with the same text keeps the cache, changing a byte
// rebuilds. The first load does not wait for the build: the page appears with
// a "Building workflows..." spinner and static/project-workflows-building.js
// reloads it when /api/projects/{name}/workflows/status says the build is over.

const workflowBuildTimeout = 2 * time.Minute

type workflowBuildState int

const (
	workflowBuilding workflowBuildState = iota
	workflowBuilt
	workflowFailed
)

type workflowBuild struct {
	hash  string
	state workflowBuildState
	data  projectWorkflowData
	err   string
}

// workflowCache holds one build per project directory.
type workflowCache struct {
	mu     sync.Mutex
	builds map[string]*workflowBuild
}

// WithWorkflowBuildHook runs fn at the start of every Workflows tab build,
// before the files are read. A build fails with fn's error. Tests use it to
// hold, count and fail builds.
func WithWorkflowBuildHook(fn func(dir string) error) HandlerOption {
	return func(h *Handler) { h.workflowBuildHook = fn }
}

// walkFiles appends every regular file under root to files. A missing or
// unreadable directory just contributes no files; the callback swallows
// per-entry errors, so the walk's result is always nil.
func walkFiles(root string, files []string) []string {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	return files
}

// workflowFilesHash hashes the content of the project's .cloche/*.cloche files,
// the prompt and script files under .cloche/ that their steps show, and the
// module files the view also shows: .cloche/modules.lock, everything under
// .cloche/modules/ and the files of local-path module directories.
func workflowFilesHash(dir string) string {
	var files []string
	if paths, err := filepath.Glob(filepath.Join(dir, ".cloche", "*.cloche")); err == nil {
		files = append(files, paths...)
	}
	for _, sub := range []string{"prompts", "scripts", module.ModulesDir} {
		files = walkFiles(filepath.Join(dir, ".cloche", sub), files)
	}
	// The user's override directory mirrors .cloche and shows in the view.
	if userDir := config.UserDir(dir); userDir != "" {
		if paths, err := filepath.Glob(filepath.Join(userDir, "*.cloche")); err == nil {
			files = append(files, paths...)
		}
		for _, sub := range []string{"prompts", "scripts"} {
			files = walkFiles(filepath.Join(userDir, sub), files)
		}
	}
	files = append(files, filepath.Join(dir, ".cloche", module.LockFile))
	// An unreadable lock file contributes no local modules; its own content
	// is hashed above.
	if entries, err := module.ReadLock(dir); err == nil {
		for _, e := range entries {
			p, ok := e.LocalPath()
			if !ok {
				continue
			}
			if !filepath.IsAbs(p) {
				p = filepath.Join(dir, p)
			}
			files = walkFiles(filepath.Clean(p), files)
		}
	}
	sort.Strings(files)
	files = slices.Compact(files)
	sum := sha256.New()
	for _, path := range files {
		// Files outside the project (local-path modules) are keyed by path.
		rel, err := filepath.Rel(dir, path)
		if err != nil || !filepath.IsLocal(rel) {
			rel = path
		}
		data, err := os.ReadFile(path)
		fmt.Fprintf(sum, "%s\x00%d\x00", filepath.ToSlash(rel), len(data))
		if err != nil {
			fmt.Fprintf(sum, "unreadable\x00")
			continue
		}
		sum.Write(data)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// workflowView returns the Workflows tab's data for dir: the cached build when
// the files are unchanged, otherwise a Building placeholder while a build runs
// in the background (started here when none is running for these files). A
// failed build is reported once, and the next load tries again.
func (h *Handler) workflowView(dir, slug string) projectWorkflowData {
	hash := workflowFilesHash(dir)
	c := &h.workflowBuilds
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.builds[dir]
	if b != nil && b.hash == hash {
		switch b.state {
		case workflowBuilt:
			return b.data
		case workflowFailed:
			delete(c.builds, dir)
			return projectWorkflowData{Workflows: []projectWorkflow{}, Failed: b.err}
		default:
			return projectWorkflowData{Workflows: []projectWorkflow{}, Building: true}
		}
	}
	nb := &workflowBuild{hash: hash}
	if c.builds == nil {
		c.builds = map[string]*workflowBuild{}
	}
	c.builds[dir] = nb
	go h.buildWorkflows(nb, dir, slug)
	return projectWorkflowData{Workflows: []projectWorkflow{}, Building: true}
}

func (h *Handler) buildWorkflows(b *workflowBuild, dir, slug string) {
	var data projectWorkflowData
	var failure string
	func() {
		defer func() {
			if r := recover(); r != nil {
				failure = fmt.Sprint("internal error: ", r)
			}
		}()
		if h.workflowBuildHook != nil {
			if err := h.workflowBuildHook(dir); err != nil {
				failure = err.Error()
				return
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), workflowBuildTimeout)
		defer cancel()
		data = h.projectWorkflows(ctx, dir, slug)
	}()

	h.workflowBuilds.mu.Lock()
	defer h.workflowBuilds.mu.Unlock()
	if failure != "" {
		log.Printf("web: building workflows of %s: %s", dir, failure)
		b.state, b.err = workflowFailed, "The workflows could not be built: "+failure+". Fix that, then reload."
		return
	}
	b.state, b.data = workflowBuilt, data
}

// workflowBuildStatus is "building", "built" or "failed" for the project's
// current files; a project with no build of them yet is "building" too, since
// loading the page starts one.
func (h *Handler) workflowBuildStatus(dir string) string {
	hash := workflowFilesHash(dir)
	c := &h.workflowBuilds
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := c.builds[dir]; b != nil && b.hash == hash {
		return [...]string{"building", "built", "failed"}[b.state]
	}
	return "building"
}
