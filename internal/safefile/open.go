// Package safefile opens files that another party may be rewriting, such as a
// run directory a container can write, without following links.
package safefile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrUnsafe is wrapped by every refusal: a symlink, a non-regular file, a path
// through a symlinked directory, or a file swapped between check and open.
var ErrUnsafe = errors.New("not a regular file")

// OpenRegular opens path for reading only if it is a regular file reached
// through real directories, never through a link. path must be absolute.
//
// The final component is Lstat-checked, opened with openFlag (pass NoFollow
// where it exists) and the opened file must be the one that was checked, so a
// swap after the check cannot redirect the read. beforeOpen, when set, runs
// between the check and the open so a test can model the swap.
//
// Every refusal wraps ErrUnsafe and names path.
func OpenRegular(path string, openFlag int, beforeOpen func(path string)) (*os.File, os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return nil, nil, fmt.Errorf("%s: %w: path must be absolute", path, ErrUnsafe)
	}
	path = filepath.Clean(path)
	dir := filepath.Dir(path)
	if resolved, err := filepath.EvalSymlinks(dir); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	} else if resolved != dir {
		return nil, nil, fmt.Errorf("%s: %w: a parent directory is a symlink", path, ErrUnsafe)
	}
	lfi, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case lfi.Mode()&os.ModeSymlink != 0:
		return nil, nil, fmt.Errorf("%s: %w: it is a symlink", path, ErrUnsafe)
	case !lfi.Mode().IsRegular():
		return nil, nil, fmt.Errorf("%s: %w: it is a %s", path, ErrUnsafe, kind(lfi.Mode()))
	}
	id, err := CaptureIdentity(path, lfi)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w: %v", path, ErrUnsafe, err)
	}
	if beforeOpen != nil {
		beforeOpen(path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|openFlag, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w: cannot be opened without following a link: %v", path, ErrUnsafe, err)
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !id.Matches(f, fi) {
		f.Close()
		return nil, nil, fmt.Errorf("%s: %w: it changed while being opened", path, ErrUnsafe)
	}
	return f, fi, nil
}

func kind(m os.FileMode) string {
	switch {
	case m.IsDir():
		return "directory"
	case m&os.ModeNamedPipe != 0:
		return "named pipe"
	case m&os.ModeSocket != 0:
		return "socket"
	case m&os.ModeDevice != 0:
		return "device"
	}
	return "special file"
}
