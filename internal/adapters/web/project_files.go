package web

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// maxSourceBytes bounds a file a source viewer shows.
const maxSourceBytes = 256 << 10

var (
	errOutsideRoot = errors.New("leads outside its directory")
	errNotText     = errors.New("is not a text file")
	errTooLarge    = errors.New("is too large to show")
)

// within returns root with symlinks resolved and the path, relative to it, of
// what name really is. name is absolute or relative to root. It fails with
// errOutsideRoot when name, or a symlink on the way to it, leaves root.
func within(root, name string) (realRoot, rel string, err error) {
	if !filepath.IsAbs(name) {
		// Not filepath.Join: it would drop "link/.." before the link is followed.
		name = root + string(filepath.Separator) + name
	}
	if realRoot, err = filepath.EvalSymlinks(root); err != nil {
		return "", "", err
	}
	real, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "", "", err
	}
	if rel, err = filepath.Rel(realRoot, real); err != nil || !filepath.IsLocal(rel) {
		return "", "", errOutsideRoot
	}
	return realRoot, rel, nil
}

// readWithin reads a regular text file that really is inside root. It returns
// the file's symlink-free location as (realRoot, rel).
func readWithin(root, name string) (data []byte, realRoot, rel string, err error) {
	if realRoot, rel, err = within(root, name); err != nil {
		return nil, "", "", err
	}
	// os.Root keeps the open inside realRoot even if a link appears meanwhile.
	r, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, "", "", err
	}
	defer r.Close()
	// O_NONBLOCK: opening a FIFO must not hang the request.
	f, err := r.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, "", "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", "", errNotText
	}
	if data, err = io.ReadAll(io.LimitReader(f, maxSourceBytes+1)); err != nil {
		return nil, "", "", err
	}
	if len(data) > maxSourceBytes {
		return nil, "", "", errTooLarge
	}
	if !isTextContent(data) {
		return nil, "", "", errNotText
	}
	return data, realRoot, rel, nil
}

// readProblem says why a file cannot be shown and what to do about it. what is
// "prompt", "script" or "workflow".
func readProblem(what, path string, err error) string {
	subject := "The " + what + " file " + path
	switch {
	case errors.Is(err, os.ErrNotExist):
		return subject + " is missing. Create it, or point the workflow at the right file, then reload."
	case errors.Is(err, errOutsideRoot):
		return subject + " leads outside the project or module directory, so it is not shown. Replace it with a file inside that directory, then reload."
	case errors.Is(err, errNotText), errors.Is(err, errTooLarge):
		return subject + " " + err.Error() + ". Open it on the host instead."
	}
	return subject + " could not be read: " + strings.TrimSpace(err.Error()) + ". Fix the file or its permissions, then reload."
}
