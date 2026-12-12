//go:build windows

package web

import "os"

// mkfifo creates a regular file on Windows, which has no FIFOs.
func mkfifo(path string) error { return os.WriteFile(path, nil, 0o644) }
