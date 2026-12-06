package docker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Tree-level steps of fetch-based extraction. They work on git trees in the
// scoped repo with plumbing only (ls-tree, cat-file, a temporary index): no
// file the container wrote is ever checked out on the host.

const (
	modeSymlink = "120000"
	modeGitlink = "160000"
	zeroSHA     = "0000000000000000000000000000000000000000"
)

// treeEntry is one line of `git ls-tree -r`.
type treeEntry struct {
	Mode, Type, SHA, Path string
}

// literalEnv makes git treat pathspecs as plain paths, so a file named "*.go"
// or ":(top)x" is itself rather than a pattern.
func literalEnv(env []string) []string {
	return append(append([]string{}, env...), "GIT_LITERAL_PATHSPECS=1")
}

// listTree returns the entries (recursively, blobs and gitlinks) of treeish. A
// non-nil paths restricts the listing to those exact paths, in chunks so the
// command line stays short.
func listTree(ctx context.Context, dir string, env []string, treeish string, paths []string) ([]treeEntry, error) {
	var out []treeEntry
	run := func(extra []string) error {
		args := append([]string{"ls-tree", "-r", "-z", treeish}, extra...)
		raw, err := gitRaw(ctx, dir, literalEnv(env), nil, args...)
		if err != nil {
			return err
		}
		for _, rec := range splitNUL(raw) {
			tab := strings.IndexByte(rec, '\t')
			f := strings.Fields(rec[:max(tab, 0)])
			if tab < 0 || len(f) != 3 {
				return fmt.Errorf("unexpected ls-tree line %q", rec)
			}
			out = append(out, treeEntry{Mode: f[0], Type: f[1], SHA: f[2], Path: rec[tab+1:]})
		}
		return nil
	}
	if paths == nil {
		return out, run(nil)
	}
	const chunk = 200
	for i := 0; i < len(paths); i += chunk {
		end := min(i+chunk, len(paths))
		if err := run(append([]string{"--"}, paths[i:end]...)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func entriesByPath(es []treeEntry) map[string]treeEntry {
	m := make(map[string]treeEntry, len(es))
	for _, e := range es {
		m[e.Path] = e
	}
	return m
}

// readBlobs returns the content of each blob sha through one cat-file process.
func readBlobs(ctx context.Context, dir string, env []string, shas []string) (map[string][]byte, error) {
	out := make(map[string][]byte, len(shas))
	if len(shas) == 0 {
		return out, nil
	}
	raw, err := gitRaw(ctx, dir, env, strings.NewReader(strings.Join(shas, "\n")+"\n"), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(bytes.NewReader(raw))
	for range shas {
		header, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("reading cat-file header: %w", err)
		}
		f := strings.Fields(header)
		if len(f) != 3 || f[1] != "blob" {
			return nil, fmt.Errorf("unexpected cat-file header %q", strings.TrimSpace(header))
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, err
		}
		body := make([]byte, size+1) // trailing newline
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, err
		}
		out[f[0]] = body[:size]
	}
	return out, nil
}

// symlinkStaysInside reports whether a relative link at rel resolves within
// the tree.
func symlinkStaysInside(rel, target string) bool {
	if path.IsAbs(target) || filepath.IsAbs(target) {
		return false
	}
	resolved := path.Join(path.Dir(rel), filepath.ToSlash(target))
	return resolved != ".." && !strings.HasPrefix(resolved, "../")
}

// indexChange sets path to the given mode and sha in a tree; Mode "0" removes it.
type indexChange struct {
	Path, Mode, SHA string
}

// baseChange is the change that puts e's path back to what the base has, or
// removes the path when the base has nothing there.
func baseChange(p string, base map[string]treeEntry) indexChange {
	if b, ok := base[p]; ok {
		return indexChange{Path: p, Mode: b.Mode, SHA: b.SHA}
	}
	return indexChange{Path: p, Mode: "0", SHA: zeroSHA}
}

// rewriteTree applies changes to tree and returns the new tree, using a
// temporary index file inside the scoped repo. No working tree is involved.
func rewriteTree(ctx context.Context, scoped string, env []string, tree string, changes []indexChange) (string, error) {
	if len(changes) == 0 {
		return tree, nil
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	idx := filepath.Join(scoped, "cloche-index-"+hex.EncodeToString(rnd[:]))
	defer os.Remove(idx)
	ienv := append(append([]string{}, env...), "GIT_INDEX_FILE="+idx)
	if _, err := gitOutput(ctx, scoped, ienv, "read-tree", tree); err != nil {
		return "", fmt.Errorf("reading tree into temporary index: %w", err)
	}
	var in strings.Builder
	for _, c := range changes {
		fmt.Fprintf(&in, "%s %s\t%s\x00", c.Mode, c.SHA, c.Path)
	}
	if _, err := gitRaw(ctx, scoped, ienv, strings.NewReader(in.String()), "update-index", "--replace", "-z", "--index-info"); err != nil {
		return "", fmt.Errorf("rewriting tree: %w", err)
	}
	out, err := gitOutput(ctx, scoped, ienv, "write-tree")
	if err != nil {
		return "", fmt.Errorf("writing tree: %w", err)
	}
	return out, nil
}

// validateTree drops, from the result tree, entries a container wrote that must
// not be published (req-a308): symlinks whose target is absolute or escapes
// the tree (a link to a host file would publish a pointer at it) and gitlink
// (submodule) entries. An entry identical to the one at baseSHA is the
// project's own and stays. A refused path goes back to what the base has there,
// or is removed when the base has nothing. Returns the new tree and the refused
// paths. Named pipes, sockets and devices cannot appear in a git tree.
func validateTree(ctx context.Context, scoped string, env []string, baseSHA, tree string) (string, []string, error) {
	entries, err := listTree(ctx, scoped, env, tree, nil)
	if err != nil {
		return "", nil, fmt.Errorf("listing result tree: %w", err)
	}
	var suspects []treeEntry
	var paths []string
	for _, e := range entries {
		if e.Mode == modeSymlink || e.Mode == modeGitlink {
			suspects = append(suspects, e)
			paths = append(paths, e.Path)
		}
	}
	if len(suspects) == 0 {
		return tree, nil, nil
	}
	base, err := listTree(ctx, scoped, env, baseSHA, paths)
	if err != nil {
		return "", nil, fmt.Errorf("listing base entries: %w", err)
	}
	baseByPath := entriesByPath(base)

	var changed []treeEntry // not identical at base
	var linkSHAs []string
	for _, e := range suspects {
		if b, ok := baseByPath[e.Path]; ok && b.Mode == e.Mode && b.SHA == e.SHA {
			continue
		}
		changed = append(changed, e)
		if e.Mode == modeSymlink {
			linkSHAs = append(linkSHAs, e.SHA)
		}
	}
	targets, err := readBlobs(ctx, scoped, env, linkSHAs)
	if err != nil {
		return "", nil, fmt.Errorf("reading symlink targets: %w", err)
	}
	var refused []string
	var changes []indexChange
	for _, e := range changed {
		if e.Mode == modeSymlink && symlinkStaysInside(e.Path, string(targets[e.SHA])) {
			continue
		}
		kind := "submodule entry"
		if e.Mode == modeSymlink {
			kind = "symlink"
		}
		log.Printf("extract: refused container-written %s %q (not a contained symlink or a base submodule)", kind, e.Path)
		refused = append(refused, e.Path)
		changes = append(changes, baseChange(e.Path, baseByPath))
	}
	if len(changes) == 0 {
		return tree, nil, nil
	}
	sort.Strings(refused)
	tree, err = rewriteTree(ctx, scoped, env, tree, changes)
	return tree, refused, err
}

// restoreUnseenPaths undoes, in the result tree, what the container's copy of
// the project could not carry as an intent:
//
//   - tracked paths .clocheignore kept out of the container: the agent never
//     saw them, so their absence is not a deletion. Restored from BaseSHA.
//   - files .cloche/overrides/ wrote that the agent left as written: overrides
//     shape the container's environment and are not part of the result. A file
//     that existed at BaseSHA is restored from it; one the override created is
//     removed. Edited files are kept. A container without a manifest (started
//     by an older cloche) is extracted as before, overrides included.
func restoreUnseenPaths(ctx context.Context, opts ExtractOptions, scoped string, env []string, tree string) (string, error) {
	changes := map[string]indexChange{}

	ignored, err := ignoredDeletions(ctx, opts, scoped, env, tree)
	if err != nil {
		return "", err
	}
	for _, c := range ignored {
		changes[c.Path] = c
	}
	if len(ignored) > 0 {
		var ps []string
		for _, c := range ignored {
			ps = append(ps, c.Path)
		}
		log.Printf("extract: run %s: restored %d tracked file(s) excluded from the container by .clocheignore (%s)",
			opts.RunID, len(ps), samplePaths(ps, 3))
	}

	overrides, err := untouchedOverrideChanges(ctx, opts, scoped, env, tree)
	if err != nil {
		return "", err
	}
	for _, c := range overrides {
		changes[c.Path] = c
	}

	var all []indexChange
	for _, c := range changes {
		all = append(all, c)
	}
	return rewriteTree(ctx, scoped, env, tree, all)
}

// ignoredDeletions lists the changes restoring tracked paths that .clocheignore
// kept out of the container and the result tree therefore lacks.
func ignoredDeletions(ctx context.Context, opts ExtractOptions, scoped string, env []string, tree string) ([]indexChange, error) {
	if opts.ProjectDir == "" {
		return nil, nil
	}
	patterns, perr := parseClocheignore(opts.ProjectDir)
	if perr != nil {
		log.Printf("extract: parsing .clocheignore for restore: %v", perr)
	}
	raw, err := gitRaw(ctx, scoped, env, nil, "diff-tree", "-r", "-z", "--no-renames", "--diff-filter=D", "--name-only", opts.BaseSHA, tree)
	if err != nil {
		return nil, fmt.Errorf("listing deletions: %w", err)
	}
	var ignored []string
	for _, p := range splitNUL(raw) {
		if excludedFromCopy(patterns, path.Join(strings.Trim(opts.ContainerSubPath, "/"), p)) {
			ignored = append(ignored, p)
		}
	}
	if len(ignored) == 0 {
		return nil, nil
	}
	base, err := listTree(ctx, scoped, env, opts.BaseSHA, ignored)
	if err != nil {
		return nil, fmt.Errorf("restoring %d .clocheignore'd tracked files: %w", len(ignored), err)
	}
	var out []indexChange
	for _, e := range base {
		out = append(out, indexChange{Path: e.Path, Mode: e.Mode, SHA: e.SHA})
	}
	return out, nil
}

// untouchedOverrideChanges lists the changes resetting override files the agent
// left as written.
func untouchedOverrideChanges(ctx context.Context, opts ExtractOptions, scoped string, env []string, tree string) ([]indexChange, error) {
	m, found, err := readOverridesManifest(ctx, opts.ContainerID)
	if err != nil {
		return nil, err
	}
	if !found {
		log.Printf("extract: run %s: container has no overrides manifest; override files are extracted as-is", opts.RunID)
		return nil, nil
	}
	paths, err := untouchedOverrides(ctx, scoped, env, tree, m, opts.ContainerSubPath)
	if err != nil {
		return nil, fmt.Errorf("checking override files: %w", err)
	}
	if len(paths) == 0 {
		return nil, nil
	}
	sort.Strings(paths)
	base, err := listTree(ctx, scoped, env, opts.BaseSHA, paths)
	if err != nil {
		return nil, fmt.Errorf("listing override files at base: %w", err)
	}
	baseByPath := entriesByPath(base)
	var out []indexChange
	restored := 0
	for _, p := range paths {
		out = append(out, baseChange(p, baseByPath))
		if _, ok := baseByPath[p]; ok {
			restored++
		}
	}
	log.Printf("extract: run %s: left %d override file(s) out of the result (%d restored, %d removed: %s)",
		opts.RunID, len(paths), restored, len(paths)-restored, samplePaths(paths, 3))
	return out, nil
}

// untouchedOverrides returns the manifest's paths under containerSubPath, as
// paths relative to it, whose blob in tree still holds exactly what the
// override wrote. Files the agent edited, deleted, or replaced with something
// that is not a regular file are omitted: edits are kept as deliberate, and
// deletions are the agent's.
func untouchedOverrides(ctx context.Context, scoped string, env []string, tree string, m overridesManifest, containerSubPath string) ([]string, error) {
	sub := strings.Trim(containerSubPath, "/")
	if sub == "." {
		sub = ""
	}
	want := map[string]string{} // path in the repo -> digest
	var rels []string
	for p, digest := range m.Files {
		rel := p
		if sub != "" {
			if !strings.HasPrefix(p, sub+"/") {
				continue
			}
			rel = strings.TrimPrefix(p, sub+"/")
		}
		want[rel] = digest
		rels = append(rels, rel)
	}
	if len(rels) == 0 {
		return nil, nil
	}
	sort.Strings(rels)
	entries, err := listTree(ctx, scoped, env, tree, rels)
	if err != nil {
		return nil, err
	}
	var regular []treeEntry
	var shas []string
	for _, e := range entries {
		if e.Mode == "100644" || e.Mode == "100755" {
			regular = append(regular, e)
			shas = append(shas, e.SHA)
		}
	}
	blobs, err := readBlobs(ctx, scoped, env, shas)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range regular {
		sum := sha256.Sum256(blobs[e.SHA])
		if "sha256:"+hex.EncodeToString(sum[:]) == want[e.Path] {
			out = append(out, e.Path)
		}
	}
	return out, nil
}

// commitWithThrowawayGitDir builds a commit of the container's /workspace
// (or sub path) when its own .git is missing or damaged. The git dir lives in
// the container's /tmp, outside /workspace, so nothing is written to the
// workspace and the agent's .git is not consulted. Returns the git dir to fetch
// from and a cleanup func (non-nil whenever a dir may have been created).
func commitWithThrowawayGitDir(ctx context.Context, opts ExtractOptions, workspace, name, email string) (string, func(), error) {
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", nil, err
	}
	dir := "/tmp/cloche-extract-" + hex.EncodeToString(rnd[:])
	exe := func(args ...string) ([]byte, error) {
		full := append([]string{"exec", "-u", "agent", opts.ContainerID}, args...)
		out, err := exec.CommandContext(ctx, "docker", full...).CombinedOutput()
		if err != nil {
			return out, fmt.Errorf("%s: %s: %w", strings.Join(args[:min(len(args), 6)], " "), bytes.TrimSpace(out), err)
		}
		return out, nil
	}
	cleanup := func() {
		// Best effort: the dir is in the container's /tmp and the container is
		// discarded after extraction, so a failed rm only leaves a stray dir.
		_, _ = exec.Command("docker", "exec", "-u", "agent", opts.ContainerID, "rm", "-rf", dir).CombinedOutput()
	}
	// --git-dir and --work-tree are separate arguments so the container path is
	// a whole argument.
	g := []string{"git", "-c", "safe.directory=*", "--git-dir", dir, "--work-tree", workspace}
	steps := [][]string{
		{"git", "init", "-q", "--bare", dir},
		append(append([]string{}, g...), "add", "-A"),
		append(append([]string{}, g...), "-c", "user.name="+name, "-c", "user.email="+email, "-c", "commit.gpgsign=false",
			"commit", "--no-verify", "--allow-empty", "-q", "-m", "cloche: extract run "+opts.RunID),
	}
	for _, s := range steps {
		if _, err := exe(s...); err != nil {
			return "", cleanup, err
		}
	}
	return dir, cleanup, nil
}

// gitRaw runs git in dir with optional stdin and returns stdout unmodified.
func gitRaw(ctx context.Context, dir string, env []string, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %s: %w", strings.Join(args[:min(len(args), 3)], " "), bytes.TrimSpace(stderr.Bytes()), err)
	}
	return out, nil
}
