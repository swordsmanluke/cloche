package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// outsideState is the working-tree state of one file outside .cloche/ as git
// reports it: its status code and, when the file exists, its content.
type outsideState struct {
	status string
	data   []byte
	mode   os.FileMode
	exists bool
}

// outsideSnapshot records every file git reports as modified, deleted or
// untracked outside .cloche/. A nil snapshot means the directory is not a git
// work tree, so nothing can be guarded.
type outsideSnapshot map[string]outsideState

// takeOutsideSnapshot reads `git status` in dir.
func takeOutsideSnapshot(dir string) outsideSnapshot {
	// git prints status paths relative to the repository root, not to dir, so
	// strip dir's own prefix inside the repository to get project-relative paths.
	pre := exec.Command("git", "rev-parse", "--show-prefix")
	pre.Dir = dir
	prefixOut, err := pre.Output()
	if err != nil {
		return nil
	}
	prefix := strings.TrimSpace(string(prefixOut))
	cmd := exec.Command("git", "status", "--porcelain", "-z", "--untracked-files=all", "--", ".")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	snap := outsideSnapshot{}
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		status, path := e[:2], e[3:]
		paths := []string{path}
		if status[0] == 'R' || status[0] == 'C' {
			// A rename lists the origin as the next entry.
			if i+1 < len(entries) {
				i++
				paths = append(paths, entries[i])
			}
		}
		for _, p := range paths {
			if !strings.HasPrefix(p, prefix) {
				continue // outside the project directory
			}
			p = strings.TrimPrefix(p, prefix)
			if p == ".cloche" || strings.HasPrefix(p, ".cloche/") {
				continue
			}
			st := outsideState{status: status}
			full := filepath.Join(dir, p)
			if info, err := os.Lstat(full); err == nil && info.Mode().IsRegular() {
				if data, err := os.ReadFile(full); err == nil {
					st.data, st.mode, st.exists = data, info.Mode().Perm(), true
				}
			}
			snap[p] = st
		}
	}
	return snap
}

// changedSince lists the paths whose state differs from before, sorted.
func (after outsideSnapshot) changedSince(before outsideSnapshot) []string {
	var changed []string
	seen := map[string]bool{}
	for p, a := range after {
		seen[p] = true
		if b, ok := before[p]; !ok || b.status != a.status || b.exists != a.exists || !bytes.Equal(b.data, a.data) {
			changed = append(changed, p)
		}
	}
	for p := range before {
		if !seen[p] {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	return changed
}

// revertOutside puts the listed paths back to their state in before; paths
// that were clean then go back to HEAD (tracked) or are removed (untracked).
func revertOutside(dir string, before outsideSnapshot, paths []string) {
	for _, p := range paths {
		full := filepath.Join(dir, p)
		if b, ok := before[p]; ok {
			if b.exists {
				err := os.MkdirAll(filepath.Dir(full), 0755)
				if err == nil {
					err = os.WriteFile(full, b.data, b.mode)
				}
				if err != nil {
					fmt.Fprintf(os.Stderr, "warning: could not restore %s: %v\n", p, err)
				}
			} else if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				fmt.Fprintf(os.Stderr, "warning: could not remove %s: %v\n", p, err)
			}
			continue
		}
		check := exec.Command("git", "ls-files", "--error-unmatch", "--", p)
		check.Dir = dir
		if check.Run() == nil {
			co := exec.Command("git", "checkout", "HEAD", "--", p)
			co.Dir = dir
			if out, err := co.CombinedOutput(); err != nil {
				fmt.Fprintf(os.Stderr, "warning: could not restore %s: %v\n%s", p, err, out)
			}
			continue
		}
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "warning: could not remove %s: %v\n", p, err)
			continue
		}
		// Drop directories the agent created for it.
		for d := filepath.Dir(full); d != dir && strings.HasPrefix(d, dir); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
}

// reportOutsideChanges warns about agent edits outside .cloche/ and, when
// revert is set, undoes them. It returns the changed paths.
func reportOutsideChanges(dir string, before outsideSnapshot, revert bool) []string {
	if before == nil {
		return nil
	}
	changed := takeOutsideSnapshot(dir).changedSince(before)
	if len(changed) == 0 {
		return nil
	}
	fmt.Fprintf(os.Stderr, "warning: the agent changed files outside .cloche/ (it was told to write only inside .cloche/):\n")
	for _, p := range changed {
		fmt.Fprintf(os.Stderr, "  %s\n", p)
	}
	if revert {
		revertOutside(dir, before, changed)
		fmt.Fprintf(os.Stderr, "  reverted the changes outside .cloche/\n")
	} else {
		fmt.Fprintf(os.Stderr, "  review them with 'git status' and 'git diff'; they were not reverted.\n")
	}
	return changed
}
