package main

import (
	"fmt"
	"io"
	"os"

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

// startLogRotation, when CLOCHE_LOG_MAX_BYTES is set and stdout is a regular
// file, routes fds 1 and 2 through a pipe into a size-rotating writer on the
// log path. Off by default.
func startLogRotation() {
	max := config.LogMaxBytes()
	if max <= 0 {
		return
	}
	var st unix.Stat_t
	if unix.Fstat(int(os.Stdout.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return
	}
	w, err := logfile.NewRotatingWriter(config.DefaultLogPath(), max)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: log rotation disabled: %v\n", err)
		return
	}
	r, pw, err := os.Pipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: log rotation disabled: %v\n", err)
		return
	}
	if unix.Dup2(int(pw.Fd()), 1) != nil || unix.Dup2(int(pw.Fd()), 2) != nil {
		fmt.Fprintln(os.Stderr, "warning: log rotation disabled: dup2 failed")
		return
	}
	pw.Close()
	go io.Copy(w, r)
}
