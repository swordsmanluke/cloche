package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/logfile"
	"golang.org/x/sys/unix"
)

// secureLogOutput makes the given output files (stdout and stderr in main)
// append-only when they are regular files, so an external truncation of the
// log cannot leave a NUL-filled hole whatever launched the daemon.
func secureLogOutput(files ...*os.File) {
	if err := logfile.EnsureAll(files...); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not make log output append-only: %v\n", err)
	}
}

// resolveFdPath returns the absolute filesystem path the open fd refers to,
// read from /proc/self/fd. Pipes, sockets and deleted files have no usable
// path and return an error.
func resolveFdPath(fd int) (string, error) {
	p, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("fd %d is not a file path: %q", fd, p)
	}
	if strings.HasSuffix(p, " (deleted)") {
		return "", fmt.Errorf("fd %d refers to a deleted file: %q", fd, p)
	}
	return p, nil
}

// copyLog copies src to dst until src ends. A failed write discards that
// chunk but later chunks are still tried, so a transient error (ENOSPC) does
// not lose output forever; only the first failure is reported. src is always
// drained, so the writer of the pipe never blocks.
func copyLog(dst io.Writer, src io.Reader, report func(error)) {
	buf := make([]byte, 32*1024)
	reported := false
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil && !reported {
				reported = true
				report(werr)
			}
		}
		if rerr != nil {
			return
		}
	}
}

// reportTo returns a report callback that writes the warning to saved, the
// original stderr. It must never target fd 2 itself: after redirectFds that
// is the pipe copyLog reads, so the warning would be swallowed or deadlock.
func reportTo(saved io.Writer) func(error) {
	return func(err error) {
		fmt.Fprintf(saved, "warning: log rotation write failed, output may be lost: %v\n", err)
	}
}

// dupSavedStderr duplicates fd as a close-on-exec *os.File, so children do
// not inherit it. The dup shares its open file description with fd, and with
// the parent shell/tty, journal stream or supervisor pipe and any other
// process holding the original stderr, so the description is never modified
// here: no O_NONBLOCK or other F_SETFL. Wrap the result in newDropWriter to
// write to it without risk of blocking.
func dupSavedStderr(fd int) (*os.File, error) {
	n, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(n), "saved-stderr"), nil
}

// pipeBuf is PIPE_BUF on Linux: writes up to this size are atomic.
const pipeBuf = 4096

// errDropped is returned by dropWriter when the output is not writable.
var errDropped = errors.New("output not writable, dropped")

// dropWriter writes to a blocking fd without ever stalling: before each write
// it polls for POLLOUT with zero timeout and drops the write if the fd is not
// ready. Writes are capped at PIPE_BUF so a pipe that reports writable (room
// for one atomic write) accepts the whole write without blocking.
type dropWriter struct {
	f  *os.File
	fd int
}

func newDropWriter(f *os.File) *dropWriter { return &dropWriter{f: f, fd: int(f.Fd())} }

func (d *dropWriter) Write(p []byte) (int, error) {
	if len(p) > pipeBuf {
		p = p[:pipeBuf]
	}
	for {
		fds := []unix.PollFd{{Fd: int32(d.fd), Events: unix.POLLOUT}}
		n, err := unix.Poll(fds, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 || fds[0].Revents&unix.POLLOUT == 0 {
			return 0, errDropped
		}
		return unix.Write(d.fd, p)
	}
}

// fdOps are the fd syscalls redirectFds needs, injectable for tests.
type fdOps struct {
	dup   func(fd int) (int, error)
	dup2  func(oldfd, newfd int) error
	close func(fd int) error
}

var realFdOps = fdOps{dup: unix.Dup, dup2: unix.Dup2, close: unix.Close}

// redirectFds points fds 1 and 2 at target. If that fails part-way, the
// original fds 1 and 2 are restored and an error is returned.
func redirectFds(target int, ops fdOps) error {
	orig1, err := ops.dup(1)
	if err != nil {
		return err
	}
	orig2, err := ops.dup(2)
	if err != nil {
		_ = ops.close(orig1)
		return err
	}
	var rerr error
	if rerr = ops.dup2(target, 1); rerr == nil {
		rerr = ops.dup2(target, 2)
	}
	if rerr != nil {
		// Best-effort restore: the redirect error is the one worth returning.
		_ = ops.dup2(orig1, 1)
		_ = ops.dup2(orig2, 2)
	}
	// The saved fds are only duplicates; a failed close leaks nothing we can act on.
	_ = ops.close(orig1)
	_ = ops.close(orig2)
	return rerr
}

// startLogRotation, when CLOCHE_LOG_MAX_BYTES is set and stdout is a regular
// file, routes fds 1 and 2 through a pipe into a size-rotating writer on the
// file stdout actually points to. Off by default.
func startLogRotation() {
	max := config.LogMaxBytes()
	if max <= 0 {
		return
	}
	var st unix.Stat_t
	if unix.Fstat(1, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return
	}
	path, err := resolveFdPath(1)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: log rotation disabled: %v\n", err)
		return
	}
	w, err := logfile.NewRotatingWriter(path, max)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: log rotation disabled: %v\n", err)
		return
	}
	r, pw, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: log rotation disabled: %v\n", err)
		w.Close()
		return
	}
	saved, err := dupSavedStderr(2)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: log rotation disabled: %v\n", err)
		pw.Close()
		r.Close()
		w.Close()
		return
	}
	if err := redirectFds(int(pw.Fd()), realFdOps); err != nil {
		fmt.Fprintf(os.Stderr, "warning: log rotation disabled: %v\n", err)
		saved.Close()
		pw.Close()
		r.Close()
		w.Close()
		return
	}
	pw.Close()
	go func() {
		defer saved.Close()
		copyLog(w, r, reportTo(newDropWriter(saved)))
	}()
}
