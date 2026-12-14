package runcontext

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContextPath(t *testing.T) {
	got := ContextPath("/projects/myapp", "cloche-abc1")
	want := filepath.Join("/projects/myapp", ".cloche", "runs", "cloche-abc1", "context.json")
	if got != want {
		t.Errorf("ContextPath = %q, want %q", got, want)
	}
}

func TestRunDir(t *testing.T) {
	got := RunDir("/projects/myapp", "cloche-abc1")
	want := filepath.Join("/projects/myapp", ".cloche", "runs", "cloche-abc1")
	if got != want {
		t.Errorf("RunDir = %q, want %q", got, want)
	}
}

func TestPromptPath(t *testing.T) {
	got := PromptPath("/projects/myapp", "cloche-abc1")
	want := filepath.Join("/projects/myapp", ".cloche", "runs", "cloche-abc1", "prompt.txt")
	if got != want {
		t.Errorf("PromptPath = %q, want %q", got, want)
	}
}

func TestWriteRequest_EmptyRemovesStaleRequest(t *testing.T) {
	dir := t.TempDir()
	if err := WriteRequest(dir, "t1", "old prompt"); err != nil {
		t.Fatal(err)
	}
	if err := WriteRequest(dir, "t1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(RequestPath(dir, "t1")); !os.IsNotExist(err) {
		t.Fatalf("stale request.txt still present: %v", err)
	}
}

func TestWriteRequest_EmptyWithNothingToRemove(t *testing.T) {
	if err := WriteRequest(t.TempDir(), "t1", ""); err != nil {
		t.Fatal(err)
	}
}

func TestWriteRequest_EmptyTaskIDLeavesOthersAlone(t *testing.T) {
	dir := t.TempDir()
	if err := WriteRequest(dir, "t1", "keep"); err != nil {
		t.Fatal(err)
	}
	if err := WriteRequest(dir, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(RequestPath(dir, "t1")); err != nil {
		t.Fatalf("other task's request removed: %v", err)
	}
}
