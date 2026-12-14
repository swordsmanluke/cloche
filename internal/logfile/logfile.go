// Package logfile makes the daemon's log output safe against truncation and
// unbounded growth.
package logfile

import (
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// EnsureAppend sets O_APPEND on f if f is a regular file. A log fd opened
// without O_APPEND keeps its offset when the file is truncated externally and
// writes past a hole of NUL bytes; with O_APPEND every write lands at the end.
// Non-regular files (pipes, ttys, /dev/null) are left untouched.
func EnsureAppend(f *os.File) error {
	if f == nil {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil
	}
	flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if flags&unix.O_APPEND != 0 {
		return nil
	}
	_, err = unix.FcntlInt(f.Fd(), unix.F_SETFL, flags|unix.O_APPEND)
	return err
}

// EnsureAll applies EnsureAppend to each file and returns the first error
// after trying all of them.
func EnsureAll(files ...*os.File) error {
	var first error
	for _, f := range files {
		if err := EnsureAppend(f); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// RotatingWriter appends to a file and, when a write would take it past
// maxBytes, renames it to <path>.1 (replacing any older one) and starts a
// fresh file. At most two files are retained.
type RotatingWriter struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

// NewRotatingWriter opens path for append.
func NewRotatingWriter(path string, maxBytes int64) (*RotatingWriter, error) {
	w := &RotatingWriter{path: path, max: maxBytes}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f, w.size = f, st.Size()
	return nil
}

func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.size > 0 && w.size+int64(len(p)) > w.max {
		w.f.Close()
		if err := os.Rename(w.path, w.path+".1"); err != nil {
			// Keep logging to the same file rather than lose output.
			if oerr := w.open(); oerr != nil {
				return 0, oerr
			}
		} else if err := w.open(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

// Close closes the current file.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.f.Close()
}
