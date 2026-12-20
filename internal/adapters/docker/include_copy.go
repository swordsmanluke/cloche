package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/safefile"
)

// TarIncludeCopier streams .clocheinclude files from the live project dir into
// a container's /workspace. Copy is one way: nothing is read back from the
// container and nothing is written to the project directory.
type TarIncludeCopier struct{}

// CopyIn implements IncludeCopier. The container is created but not started;
// the start wrapper's `chown -R agent:agent /workspace` gives the files to the
// agent user, so entries carry no host uid/gid.
func (TarIncludeCopier) CopyIn(ctx context.Context, srcDir, containerID string, files []string) (map[string]string, error) {
	if len(files) == 0 {
		return map[string]string{}, nil
	}
	var buf bytes.Buffer
	digests, err := WriteIncludeTar(&buf, srcDir, files)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "docker", "cp", "-", containerID+":/workspace/")
	cmd.Stdin = &buf
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("copying .clocheinclude files to container: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	if s := strings.TrimSpace(stderr.String()); s != "" {
		return nil, fmt.Errorf("copying .clocheinclude files to container: %s", s)
	}
	return digests, nil
}

// WriteIncludeTar writes the project-relative files (slash paths) under
// projectDir to w as a tar archive and returns each file's content digest.
//
// Unlike the project copy (tarWalkFunc), which inlines symlinks that leave the
// project, this never follows a link: a file that is not a regular file, is
// reached through a symlinked directory, or resolves outside projectDir is an
// error-free skip. A container-bound copy of a link target would publish an
// arbitrary host file (req-a308). The file is opened with O_NOFOLLOW and
// checked again after open, so a swap after resolution cannot slip through.
func WriteIncludeTar(w io.Writer, projectDir string, files []string) (map[string]string, error) {
	return writeIncludeTar(w, projectDir, files, safefile.NoFollow, nil)
}

// WriteIncludeTarWithoutNoFollow is WriteIncludeTar as it runs on a platform
// without O_NOFOLLOW (Windows): files are opened with no no-follow flag, so
// only the post-open identity check guards against a swap. beforeOpen, when
// set, runs between the Lstat and the open of each file (full path) so a test
// can model the swap. Tests only.
func WriteIncludeTarWithoutNoFollow(w io.Writer, projectDir string, files []string, beforeOpen func(fullPath string)) (map[string]string, error) {
	return writeIncludeTar(w, projectDir, files, 0, beforeOpen)
}

func writeIncludeTar(w io.Writer, projectDir string, files []string, openFlag int, beforeOpen func(string)) (map[string]string, error) {
	absProject, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return nil, fmt.Errorf("resolving project dir: %w", err)
	}
	tw := tar.NewWriter(w)
	digests := make(map[string]string, len(files))
	for _, rel := range files {
		if !validManifestPath(rel) {
			continue
		}
		digest, err := addIncludeFile(tw, absProject, rel, openFlag, beforeOpen)
		if err != nil {
			return nil, err
		}
		if digest != "" {
			digests[rel] = digest
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return digests, nil
}

func addIncludeFile(tw *tar.Writer, absProject, rel string, openFlag int, beforeOpen func(string)) (string, error) {
	full := filepath.Join(absProject, filepath.FromSlash(rel))
	// Every directory on the way must be a real directory inside the project.
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(full)); err != nil || !isInsideDir(resolved, absProject) || resolved != filepath.Dir(full) {
		return "", nil
	}
	lfi, err := os.Lstat(full)
	if err != nil || !lfi.Mode().IsRegular() {
		return "", nil // gone, a symlink, or special: never copied
	}
	id, err := safefile.CaptureIdentity(full, lfi)
	if err != nil {
		return "", nil
	}
	if beforeOpen != nil {
		beforeOpen(full)
	}
	f, err := os.OpenFile(full, os.O_RDONLY|openFlag, 0)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", nil
	}
	// Without O_NOFOLLOW (Windows) the path may have been swapped after the
	// Lstat: the opened file must be the one that was checked.
	if !id.Matches(f, fi) {
		return "", nil
	}
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: rel, Mode: int64(fi.Mode().Perm()), Size: fi.Size(), ModTime: fi.ModTime()}
	if err := tw.WriteHeader(hdr); err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tw, h), io.LimitReader(f, fi.Size()))
	if err != nil {
		return "", err
	}
	if n != fi.Size() { // truncated while reading; tar would be corrupt
		return "", fmt.Errorf("%s changed while being copied", rel)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// includeFilesFor resolves the .clocheinclude files for a run and drops those
// the run's repo selection keeps out of the workspace (scope: exclude and
// copy-only patterns).
func includeFilesFor(resolver IncludeResolver, srcDir string, repoPaths []string, scope []ignorePattern) ([]string, error) {
	files, err := resolver.ResolveIncludes(srcDir, repoPaths)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		if !excludedFromCopy(scope, f) {
			out = append(out, f)
		}
	}
	return out, nil
}

// UntouchedManifestFiles returns the manifest paths (relative to dir) whose
// file in dir still matches the recorded digest. Extraction applies the same
// rule to the result tree (untouchedOverrides); this directory form serves the
// .clocheinclude tests, which model the container workspace as a directory.
func UntouchedManifestFiles(files map[string]string, dir string) ([]string, error) {
	var out []string
	for rel, want := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
			continue
		}
		if err != nil {
			return nil, err
		}
		got, err := fileDigest(full)
		if err != nil {
			return nil, err
		}
		if got == want {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out, nil
}
