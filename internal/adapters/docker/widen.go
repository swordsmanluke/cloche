package docker

// Widening a container workspace that is a partial clone with a cone sparse
// checkout (docs/plans/2026-11-30-monorepo-subset-design.md, "Fixes outside the
// parent's subset"): the host sends a filtered pack of the base for the added
// units' directories, copies the units in from a host-side commit, and grows
// the sparse checkout without checking the copied files out again.

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"
	"time"
)

// NewExecTransport reaches containerID through docker exec.
func NewExecTransport(containerID string) SeedTransport {
	return dockerSeedTransport{containerID}
}

// containerRepoDir is where the repository checked out at sub (a
// project-relative path, "" for the project root) lives in the container.
func containerRepoDir(sub string) string {
	if p := strings.Trim(path.Clean(sub), "/"); p != "" && p != "." {
		return workspaceDir + "/" + p
	}
	return workspaceDir
}

// CopyIn copies paths (repo-relative files, or directories with everything
// below them) from commit of the host repository repoDir into the repository at
// sub in the container, as the agent user. Files come from the commit, never
// from another container's tree. A path the commit does not hold is skipped.
func CopyIn(ctx context.Context, t SeedTransport, repoDir, sub, commit string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	entries, err := lsTreeEntries(ctx, repoDir, commit, paths)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(writeTar(ctx, pw, repoDir, entries)) }()
	out, err := t.ExecStdin(ctx, "agent", pr, "tar", "-x", "-C", containerRepoDir(sub))
	if err != nil {
		io.Copy(io.Discard, pr)
		return fmt.Errorf("copying %d files into the container: %s: %w", len(entries), strings.TrimSpace(string(out)), err)
	}
	return nil
}

// RemoveFrom deletes the repo-relative files from the repository at sub in the
// container.
func RemoveFrom(ctx context.Context, t SeedTransport, sub string, files []string) error {
	dir := containerRepoDir(sub)
	for _, f := range files {
		if out, err := t.Exec(ctx, "agent", "rm", "-f", "--", dir+"/"+f); err != nil {
			return fmt.Errorf("removing %s in the container: %s: %w", f, strings.TrimSpace(string(out)), err)
		}
	}
	return nil
}

type commitEntry struct{ mode, sha, path string }

func lsTreeEntries(ctx context.Context, repoDir, commit string, paths []string) ([]commitEntry, error) {
	args := append([]string{"-C", repoDir, "ls-tree", "-r", "-z", commit, "--"}, paths...)
	cmd := exec.CommandContext(ctx, "git", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("listing %s: %s: %w", shortSHA(commit), strings.TrimSpace(stderr.String()), err)
	}
	var entries []commitEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, p, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 3 || f[1] != "blob" { // submodules are not copied
			continue
		}
		entries = append(entries, commitEntry{mode: f[0], sha: f[2], path: p})
	}
	return entries, nil
}

// writeTar streams the blobs of entries as a tar archive.
func writeTar(ctx context.Context, w io.Writer, repoDir string, entries []commitEntry) error {
	cat := exec.CommandContext(ctx, "git", "-C", repoDir, "cat-file", "--batch")
	var in bytes.Buffer
	for _, e := range entries {
		in.WriteString(e.sha + "\n")
	}
	cat.Stdin = &in
	pipe, err := cat.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cat.Start(); err != nil {
		return err
	}
	rd := bufio.NewReader(pipe)
	tw := tar.NewWriter(w)
	now := time.Now()
	for _, e := range entries {
		var sha, typ string
		var size int64
		line, err := rd.ReadString('\n')
		if err != nil {
			return fmt.Errorf("reading %s: %w", e.path, err)
		}
		if _, err := fmt.Sscanf(line, "%s %s %d", &sha, &typ, &size); err != nil || typ != "blob" {
			return fmt.Errorf("reading %s: unexpected cat-file header %q", e.path, strings.TrimSpace(line))
		}
		hdr := &tar.Header{Name: e.path, Size: size, Mode: 0o644, ModTime: now, Typeflag: tar.TypeReg}
		if e.mode == "100755" {
			hdr.Mode = 0o755
		}
		var content []byte
		content = make([]byte, size)
		if _, err := io.ReadFull(rd, content); err != nil {
			return fmt.Errorf("reading %s: %w", e.path, err)
		}
		if _, err := rd.ReadByte(); err != nil { // the newline after the content
			return err
		}
		if e.mode == "120000" {
			hdr.Typeflag, hdr.Linkname, hdr.Size, hdr.Mode = tar.TypeSymlink, string(content), 0, 0o777
			content = nil
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := tw.Write(content); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return cat.Wait()
}

// WidenOptions says how to widen the partial clone at Sub in a container.
type WidenOptions struct {
	RepoDir string // the live host repository the objects are read from
	Sub     string // project-relative checkout of the repository, "" for the root
	BaseSHA string // the commit the container's clone was made at
	Result  string // the host commit the units are copied in from
	Units   []string
	// Deleted are repo-relative files the result deletes inside the units; they
	// are not copied and are removed after the checkout grows.
	Deleted []string
}

// WidenWorkspace grows the container's sparse checkout by the units (see the
// file comment). Units at the repository root are files that every cone
// checkout already holds: they need no pack and no sparse change.
func WidenWorkspace(ctx context.Context, t SeedTransport, o WidenOptions) error {
	var dirs []string
	for _, u := range o.Units {
		if d := unitDir(ctx, o, u); d != "" {
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	dirs = sortedUnique(dirs)
	dir := containerRepoDir(o.Sub)

	if len(dirs) > 0 {
		// Without the pack, git status would hit blobs it does not have.
		scoped, err := os.MkdirTemp("", "cloche-widen-")
		if err != nil {
			return fmt.Errorf("widening: %w", err)
		}
		defer os.RemoveAll(scoped)
		env := hostGitEnv("cloche", "cloche@localhost")
		if err := initScopedRepo(ctx, o.RepoDir, scoped, o.BaseSHA, env); err != nil {
			return fmt.Errorf("widening: %w", err)
		}
		if _, err := sendFilteredPack(ctx, t, o.BaseSHA, scoped, dir, dirs, env); err != nil {
			return fmt.Errorf("widening: sending the base of %s: %w", strings.Join(dirs, ", "), err)
		}
	}
	if err := CopyIn(ctx, t, o.RepoDir, o.Sub, o.Result, o.Units); err != nil {
		return fmt.Errorf("widening: %w", err)
	}
	if len(dirs) > 0 {
		sparse := dir + "/.git/info/sparse-checkout"
		cur, err := t.Exec(ctx, "agent", "cat", sparse)
		if err != nil {
			return seedErr("reading the sparse checkout", cur, err)
		}
		keep := sortedUnique(append(coneDirs(string(cur)), dirs...))
		sort.Strings(keep)
		if out, err := t.ExecStdin(ctx, "agent", strings.NewReader(coneFile(keep)), "sh", "-c", `cat > "$1"`, "sh", sparse); err != nil {
			return seedErr("writing the sparse checkout", out, err)
		}
		// The copied files differ from the index, so git leaves them as they
		// are; the others of the unit are checked out from the pack.
		if out, err := t.Exec(ctx, "agent", "git", "-C", dir, "sparse-checkout", "reapply"); err != nil {
			return seedErr("git sparse-checkout reapply", out, err)
		}
	}
	return RemoveFrom(ctx, t, o.Sub, o.Deleted)
}

// unitDir is the directory a unit needs in the cone: the unit itself when it
// is a directory (or is new), the containing directory of a file, and "" for a
// file at the repository root.
func unitDir(ctx context.Context, o WidenOptions, unit string) string {
	unit = strings.Trim(path.Clean(unit), "/")
	for _, rev := range []string{o.Result, o.BaseSHA} {
		out, err := exec.CommandContext(ctx, "git", "-C", o.RepoDir, "cat-file", "-t", rev+":"+unit).Output()
		if err == nil && strings.TrimSpace(string(out)) == "blob" {
			if d := path.Dir(unit); d != "." {
				return d
			}
			return ""
		}
	}
	return unit
}

func sortedUnique(s []string) []string {
	var out []string
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// coneFile renders info/sparse-checkout as git's cone mode writes it: the
// root's files, each ancestor's files, and each directory with everything
// below it. (conePatterns is the variant a --filter=sparse:oid pack reads.)
func coneFile(keep []string) string {
	var b strings.Builder
	b.WriteString("/*\n!/*/\n")
	done := map[string]bool{}
	for _, k := range keep {
		parts := strings.Split(k, "/")
		for i := 1; i < len(parts); i++ {
			if anc := strings.Join(parts[:i], "/"); !done[anc] {
				done[anc] = true
				fmt.Fprintf(&b, "/%s/\n!/%s/*/\n", anc, anc)
			}
		}
		fmt.Fprintf(&b, "/%s/\n", k)
	}
	return b.String()
}
