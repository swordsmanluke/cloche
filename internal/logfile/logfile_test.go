package logfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureAppendSurvivesExternalTruncate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := EnsureAppend(f); err != nil {
		t.Fatal(err)
	}
	f.WriteString("old history\n")
	if err := os.Truncate(p, 0); err != nil {
		t.Fatal(err)
	}
	f.WriteString("new\n")
	got, _ := os.ReadFile(p)
	if string(got) != "new\n" {
		t.Fatalf("got %q, want only new bytes with no NUL gap", got)
	}
}

func TestEnsureAppendLeavesNonRegularFiles(t *testing.T) {
	r, w, _ := os.Pipe()
	defer r.Close()
	defer w.Close()
	if err := EnsureAppend(w); err != nil {
		t.Fatalf("pipe: %v", err)
	}
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if err := EnsureAppend(null); err != nil {
		t.Fatalf("devnull: %v", err)
	}
}

func TestEnsureAppendIdempotentOnAppendFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log")
	f, _ := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	defer f.Close()
	if err := EnsureAppend(f); err != nil {
		t.Fatal(err)
	}
	f.WriteString("a")
	os.Truncate(p, 0)
	f.WriteString("b")
	if got, _ := os.ReadFile(p); string(got) != "b" {
		t.Fatalf("got %q", got)
	}
}

func TestEnsureAll(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log")
	a, _ := os.OpenFile(p, os.O_WRONLY|os.O_CREATE, 0o644)
	b, _ := os.OpenFile(p, os.O_WRONLY, 0)
	defer a.Close()
	defer b.Close()
	EnsureAll(a, b)
	a.WriteString("12345")
	os.Truncate(p, 0)
	b.WriteString("x")
	a.WriteString("y")
	if got, _ := os.ReadFile(p); string(got) != "xy" {
		t.Fatalf("got %q", got)
	}
}

func TestRotatingWriter(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "d.log")
	w, err := NewRotatingWriter(p, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("12345678")) // under limit
	if _, err := os.Stat(p + ".1"); err == nil {
		t.Fatal("rotated under the limit")
	}
	w.Write([]byte("abcdef")) // 14 > 10: rotate before this write
	if got, _ := os.ReadFile(p + ".1"); string(got) != "12345678" {
		t.Fatalf(".1 = %q", got)
	}
	if got, _ := os.ReadFile(p); string(got) != "abcdef" {
		t.Fatalf("current = %q", got)
	}
	w.Write([]byte("ghijklmn")) // rotate again, replacing .1
	if got, _ := os.ReadFile(p + ".1"); string(got) != "abcdef" {
		t.Fatalf(".1 = %q", got)
	}
	if got, _ := os.ReadFile(p); string(got) != "ghijklmn" {
		t.Fatalf("current = %q", got)
	}
	if _, err := os.Stat(p + ".2"); err == nil {
		t.Fatal("unbounded backups")
	}
}

func TestRotatingWriterContinuesExistingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d.log")
	os.WriteFile(p, []byte("123456"), 0o644)
	w, _ := NewRotatingWriter(p, 10)
	defer w.Close()
	w.Write([]byte("abcde"))
	if got, _ := os.ReadFile(p + ".1"); string(got) != "123456" {
		t.Fatalf(".1 = %q", got)
	}
}

func TestRotatingWriterRenameFailure(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "log")
	blocker := p + ".1"
	if err := os.MkdirAll(filepath.Join(blocker, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := NewRotatingWriter(p, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for _, s := range []string{"123456\n", "abcdefg\n", "tail\n"} {
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatalf("write %q: %v", s, err)
		}
	}
	got, _ := os.ReadFile(p)
	if string(got) != "123456\nabcdefg\ntail\n" {
		t.Fatalf("got %q", got)
	}
}
