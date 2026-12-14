package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/config"
)

func TestStdoutPath_ResolvesRedirectTarget(t *testing.T) {
	p := filepath.Join(t.TempDir(), "out.log")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want, _ := filepath.EvalSymlinks(p)
	got, err := resolveFdPath(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got == config.DefaultLogPath() {
		t.Fatal("must differ from default log path")
	}
}

func TestStdoutPath_Unresolvable(t *testing.T) {
	r, w, _ := os.Pipe()
	defer r.Close()
	if _, err := resolveFdPath(int(w.Fd())); err == nil {
		t.Error("pipe: want error")
	}
	w.Close()
	if _, err := resolveFdPath(int(w.Fd())); err == nil {
		t.Error("closed fd: want error")
	}
	p := filepath.Join(t.TempDir(), "gone")
	f, _ := os.Create(p)
	defer f.Close()
	os.Remove(p)
	if _, err := resolveFdPath(int(f.Fd())); err == nil {
		t.Error("deleted file: want error")
	}
}

type failWriter struct {
	calls int
	err   error
}

func (f *failWriter) Write(p []byte) (int, error) { f.calls++; return 0, f.err }

func TestCopyLog_DrainsAfterWriteError(t *testing.T) {
	fw := &failWriter{err: errors.New("disk full")}
	src := bytes.NewReader(make([]byte, 300*1024))
	var reports []error
	copyLog(fw, src, func(e error) { reports = append(reports, e) })
	if src.Len() != 0 {
		t.Fatalf("%d bytes left undrained", src.Len())
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	if fw.calls != 1 {
		t.Fatalf("writes after failure: calls = %d", fw.calls)
	}
}

func TestCopyLog_CopiesAll(t *testing.T) {
	var dst bytes.Buffer
	in := strings.Repeat("abc", 50000)
	copyLog(&dst, strings.NewReader(in), func(e error) { t.Errorf("unexpected report: %v", e) })
	if dst.String() != in {
		t.Fatal("output differs from input")
	}
}

func TestRedirectFds_RestoresOnSecondDup2Failure(t *testing.T) {
	type call struct{ old, new int }
	var dup2s []call
	var closed []int
	next := 100
	ops := fdOps{
		dup: func(fd int) (int, error) { next++; return next, nil },
		dup2: func(o, n int) error {
			dup2s = append(dup2s, call{o, n})
			if len(dup2s) == 2 {
				return errors.New("boom")
			}
			return nil
		},
		close: func(fd int) error { closed = append(closed, fd); return nil },
	}
	if err := redirectFds(50, ops); err == nil {
		t.Fatal("want error")
	}
	want := []call{{50, 1}, {50, 2}, {101, 1}, {102, 2}}
	if len(dup2s) != len(want) {
		t.Fatalf("calls = %v", dup2s)
	}
	for i := range want {
		if dup2s[i] != want[i] {
			t.Fatalf("calls = %v, want %v", dup2s, want)
		}
	}
	if len(closed) != 2 {
		t.Fatalf("closed = %v", closed)
	}
}
