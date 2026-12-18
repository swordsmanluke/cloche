//go:build windows

package web

func diskBytes(dir string) (used, total int64, ok bool) { return 0, 0, false }
