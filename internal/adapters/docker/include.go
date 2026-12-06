package docker

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// IncludeFileName is the project-root file that names untracked or ignored
// files to copy into the container (design: 2026-12-06-git-transport-design.md §2.7).
const IncludeFileName = ".clocheinclude"

// IncludeResolver returns the project-relative files .clocheinclude selects:
// regular files that git does not track (untracked or ignored). This is the
// narrow seam between the user-facing surface (L1) and the copy-in (L2).
type IncludeResolver interface {
	ResolveIncludes(projectDir string, repoPaths []string) ([]string, error)
}

// IncludeCopier delivers resolved include files into a container workspace.
//
// TODO(L2 wrapped_cloche-d84): the real copier streams a tar of the files into
// /workspace and chowns them to the agent user. Replace fakeIncludeCopier.
type IncludeCopier interface {
	CopyIn(projectDir, containerID string, files []string) error
}

// fakeIncludeCopier records the files it was asked to copy and copies nothing.
// TODO(L2 wrapped_cloche-d84): replace with the tar-streaming IncludeCopier.
type fakeIncludeCopier struct {
	Calls [][]string
}

func (f *fakeIncludeCopier) CopyIn(projectDir, containerID string, files []string) error {
	f.Calls = append(f.Calls, append([]string(nil), files...))
	return nil
}

// IncludeReport is the result of analyzing a .clocheinclude against the
// project's git state.
type IncludeReport struct {
	// Files are the selected untracked/ignored regular files, sorted.
	Files []string
	// Warnings are human-readable diagnostics for validate and doctor.
	Warnings []string
}

// GitIncludeResolver resolves includes by asking git which files are
// untracked or ignored, per repository.
type GitIncludeResolver struct{}

// ResolveIncludes implements IncludeResolver.
func (GitIncludeResolver) ResolveIncludes(projectDir string, repoPaths []string) ([]string, error) {
	r, err := AnalyzeInclude(projectDir, repoPaths)
	if err != nil {
		return nil, err
	}
	return r.Files, nil
}

// AnalyzeInclude parses <projectDir>/.clocheinclude and matches it against the
// files of the project's git repositories. repoPaths are the [[repositories]]
// paths (relative to projectDir, or absolute inside it); the project root is
// always a candidate repository. Patterns match project-root-relative paths,
// so "services/api/.env.local" names that file in the nested repo at
// services/api. A missing .clocheinclude yields an empty report.
//
// Warnings: a pattern that matches no file at all; a pattern that matches only
// tracked files (it does nothing, git already carries them).
func AnalyzeInclude(projectDir string, repoPaths []string) (IncludeReport, error) {
	var rep IncludeReport
	patterns, err := parsePatternFile(filepath.Join(projectDir, IncludeFileName))
	if err != nil {
		return rep, err
	}
	if len(patterns) == 0 {
		return rep, nil
	}

	tracked, other, err := collectGitFiles(projectDir, repoPaths)
	if err != nil {
		return rep, err
	}

	for _, f := range other {
		if includeMatches(patterns, f) && regularFile(projectDir, f) {
			rep.Files = append(rep.Files, f)
		}
	}
	sort.Strings(rep.Files)

	for _, p := range patterns {
		if p.negated {
			continue
		}
		one := []ignorePattern{p}
		if anyMatch(one, other) {
			continue
		}
		if anyMatch(one, tracked) {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf(
				"%s line %d: pattern %q names a tracked path; git already carries tracked files, so it does nothing",
				IncludeFileName, p.line, p.raw))
			continue
		}
		rep.Warnings = append(rep.Warnings, fmt.Sprintf(
			"%s line %d: pattern %q matches no untracked or ignored file",
			IncludeFileName, p.line, p.raw))
	}
	return rep, nil
}

func anyMatch(patterns []ignorePattern, files []string) bool {
	for _, f := range files {
		if includeMatches(patterns, f) {
			return true
		}
	}
	return false
}

// includeMatches reports whether rel (a file, forward slashes) is selected by
// patterns. Last matching pattern wins, as in gitignore; a pattern matching an
// ancestor directory selects the files beneath it, and a later negation of the
// file (or a nearer directory) takes it back out.
func includeMatches(patterns []ignorePattern, rel string) bool {
	parts := strings.Split(rel, "/")
	selected := false
	for i := 1; i <= len(parts); i++ {
		isDir := i < len(parts)
		sub := strings.Join(parts[:i], "/")
		matched, neg := lastMatch(patterns, sub, isDir)
		if matched {
			selected = !neg
		}
	}
	return selected
}

// lastMatch reports whether any pattern matches relPath and whether the last
// matching one is a negation.
func lastMatch(patterns []ignorePattern, relPath string, isDir bool) (matched, negated bool) {
	for _, p := range patterns {
		if p.dirOnly && !isDir {
			continue
		}
		// Evaluate non-negated so a negation pattern reports a match.
		q := p
		q.negated = false
		if isIgnored([]ignorePattern{q}, relPath, isDir) {
			matched, negated = true, p.negated
		}
	}
	return matched, negated
}

// regularFile reports whether rel is a regular file that is not a symlink.
// Symlinks and special files are refused: a symlink could point at any host
// file, which the copy would then publish into the container.
func regularFile(projectDir, rel string) bool {
	fi, err := os.Lstat(filepath.Join(projectDir, filepath.FromSlash(rel)))
	return err == nil && fi.Mode().IsRegular()
}

// collectGitFiles lists, project-relative, the tracked files and the
// untracked-or-ignored files of the project root repo and each nested repo.
func collectGitFiles(projectDir string, repoPaths []string) (tracked, other []string, err error) {
	roots := []string{"."}
	seen := map[string]bool{".": true}
	for _, rp := range repoPaths {
		if filepath.IsAbs(rp) {
			rel, rerr := filepath.Rel(projectDir, rp)
			if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			rp = rel
		}
		rp = path.Clean(filepath.ToSlash(rp))
		if strings.HasPrefix(rp, "../") || rp == ".." || seen[rp] {
			continue
		}
		seen[rp] = true
		roots = append(roots, rp)
	}

	gotRepo := false
	for _, root := range roots {
		dir := filepath.Join(projectDir, filepath.FromSlash(root))
		if st, serr := os.Stat(dir); serr != nil || !st.IsDir() {
			continue
		}
		t, terr := gitList(dir, "ls-files", "-z")
		if terr != nil {
			// Not a git repo (ls-files failed); nothing to match there. If no
			// root is a repo at all, we return an error below.
			continue
		}
		gotRepo = true
		u, uerr := gitList(dir, "ls-files", "-z", "--others", "--exclude-standard")
		if uerr != nil {
			return nil, nil, fmt.Errorf("listing untracked files in %s: %w", root, uerr)
		}
		ig, ierr := gitList(dir, "ls-files", "-z", "--others", "--ignored", "--exclude-standard")
		if ierr != nil {
			return nil, nil, fmt.Errorf("listing ignored files in %s: %w", root, ierr)
		}
		tracked = append(tracked, prefixAll(root, t)...)
		other = append(other, prefixAll(root, u)...)
		other = append(other, prefixAll(root, ig)...)
	}
	if !gotRepo {
		return nil, nil, fmt.Errorf("%s is not inside a git repository", projectDir)
	}
	return tracked, dedupe(other), nil
}

func gitList(dir string, args ...string) ([]string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	var files []string
	for _, f := range strings.Split(out.String(), "\x00") {
		// A trailing "/" is a nested repository; it is handled as its own root.
		if f != "" && !strings.HasSuffix(f, "/") {
			files = append(files, f)
		}
	}
	return files, nil
}

func prefixAll(root string, files []string) []string {
	if root == "." {
		return files
	}
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = root + "/" + f
	}
	return out
}

func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0:0]
	for _, f := range in {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}
