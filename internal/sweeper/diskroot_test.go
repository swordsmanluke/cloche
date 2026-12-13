package sweeper

import (
	"context"
	"errors"
	"testing"
)

func TestDiskPercentFuncPrefersDockerRoot(t *testing.T) {
	pct := func(dir string) int { return map[string]int{"/docker": 95, "/db": 10}[dir] }
	ok := func(context.Context) (string, error) { return "/docker", nil }
	if got := DiskPercentFunc(ok, "/db", pct)(); got != 95 {
		t.Fatalf("got %d, want 95", got)
	}
	bad := func(context.Context) (string, error) { return "", errors.New("no docker") }
	if got := DiskPercentFunc(bad, "/db", pct)(); got != 10 {
		t.Fatalf("fallback got %d, want 10", got)
	}
	unreadable := func(context.Context) (string, error) { return "/elsewhere", nil }
	pct2 := func(dir string) int {
		if dir == "/db" {
			return 10
		}
		return -1
	}
	if got := DiskPercentFunc(unreadable, "/db", pct2)(); got != 10 {
		t.Fatalf("unreadable root got %d, want fallback 10", got)
	}
}
