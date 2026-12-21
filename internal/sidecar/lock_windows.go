//go:build windows

package sidecar

import "os"

// tryFlock: Windows has no flock; the in-process slot serialises Ensure calls
// within one process and the file lock is not taken across processes.
func tryFlock(f *os.File) (held bool, err error) { return true, nil }

func funlock(f *os.File) {}
