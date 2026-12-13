package web

import (
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestLatestAttemptRun(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 9, h, 0, 0, 0, time.UTC) }
	runs := []*domain.Run{
		{ID: "r2", StartedAt: at(10)},
		{ID: "r1", StartedAt: at(9)},
		{ID: "r2-child", ParentRunID: "r2", StartedAt: at(11)}, // belongs to attempt r2
	}
	if got := latestAttemptRun(runs); got == nil || got.ID != "r2" {
		t.Fatalf("latest = %v, want r2 (not the later child run, not the first-listed order)", got)
	}
	if got := latestAttemptRun(nil); got != nil {
		t.Fatalf("no runs: got %v, want nil", got)
	}
}

func TestRunLogsURLEscapes(t *testing.T) {
	if got, want := runLogsURL("a b", "t/1", "r"), "/a%20b/tasks/t%2F1/runs/r?tab=logs"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
