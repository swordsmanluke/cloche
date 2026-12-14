package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/config"
	"golang.org/x/sys/unix"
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
}

type flakyWriter struct {
	calls int
	got   bytes.Buffer
}

func (f *flakyWriter) Write(p []byte) (int, error) {
	f.calls++
	if f.calls == 1 {
		return 0, errors.New("ENOSPC")
	}
	return f.got.Write(p)
}

func TestCopyLog_RecoversAfterTransientError(t *testing.T) {
	fw := &flakyWriter{}
	reports := 0
	copyLog(fw, bytes.NewReader(make([]byte, 100*1024)), func(error) { reports++ })
	if reports != 1 {
		t.Fatalf("reports = %d, want 1", reports)
	}
	if fw.got.Len() == 0 {
		t.Fatal("later chunks never reached dst")
	}
}

func TestReportTo_WritesToSavedStderr(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	reportTo(w)(errors.New("boom"))
	w.Close()
	out, _ := io.ReadAll(r)
	if !strings.Contains(string(out), "log rotation write failed") || !strings.Contains(string(out), "boom") {
		t.Fatalf("saved stderr got %q", out)
	}
}

// With a failing dst and more input than a pipe buffer holds, copyLog must
// finish and the writer must not block: the report goes to the saved pipe,
// not back into src.
func TestCopyLog_NoDeadlockWithFailingDst(t *testing.T) {
	srcR, srcW, _ := os.Pipe()
	savedR, savedW, _ := os.Pipe()
	defer srcR.Close()
	defer savedR.Close()
	done := make(chan struct{})
	go func() {
		copyLog(&failWriter{err: errors.New("disk full")}, srcR, reportTo(savedW))
		close(done)
	}()
	wrote := make(chan struct{})
	go func() {
		srcW.Write(make([]byte, 256*1024))
		srcW.Close()
		close(wrote)
	}()
	for _, c := range []chan struct{}{wrote, done} {
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatal("deadlock")
		}
	}
	savedW.Close()
	out, _ := io.ReadAll(savedR)
	if !strings.Contains(string(out), "disk full") {
		t.Fatalf("saved stderr got %q", out)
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

func rawPipe(t *testing.T, flags int) (r, w int) {
	t.Helper()
	var p [2]int
	if err := unix.Pipe2(p[:], flags); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(p[0]); unix.Close(p[1]) })
	return p[0], p[1]
}

func fillPipe(t *testing.T, w int) {
	t.Helper()
	chunk := make([]byte, 4096)
	for {
		if _, err := unix.Write(w, chunk); err != nil {
			if err != unix.EAGAIN {
				t.Fatal(err)
			}
			return
		}
	}
}

func TestDupSavedStderr_Cloexec(t *testing.T) {
	_, w := rawPipe(t, 0)
	saved, err := dupSavedStderr(w)
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	fd := int(saved.Fd())
	if fd < 3 {
		t.Errorf("fd = %d, want >= 3", fd)
	}
	if fl, _ := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); fl&unix.FD_CLOEXEC == 0 {
		t.Error("saved fd is not CLOEXEC")
	}
}

func TestDupSavedStderr_DoesNotChangeOriginalNonblock(t *testing.T) {
	for _, flags := range []int{0, unix.O_NONBLOCK} {
		_, w := rawPipe(t, flags)
		before, _ := unix.FcntlInt(uintptr(w), unix.F_GETFL, 0)
		saved, err := dupSavedStderr(w)
		if err != nil {
			t.Fatal(err)
		}
		saved.Close()
		after, _ := unix.FcntlInt(uintptr(w), unix.F_GETFL, 0)
		if after != before {
			t.Errorf("flags %#x: F_GETFL changed %#x -> %#x", flags, before, after)
		}
		if (after&unix.O_NONBLOCK != 0) != (flags != 0) {
			t.Errorf("flags %#x: O_NONBLOCK now %#x", flags, after)
		}
	}
}

func TestDropWriter_DropsWhenFullDeliversWhenDrained(t *testing.T) {
	r, w := rawPipe(t, unix.O_NONBLOCK)
	saved, err := dupSavedStderr(w)
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	dw := newDropWriter(saved)
	fillPipe(t, w)
	start := time.Now()
	if _, err := dw.Write([]byte("lost\n")); err == nil {
		t.Error("write to full pipe succeeded")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("write to full pipe stalled")
	}
	buf := make([]byte, 1<<20)
	for {
		if _, err := unix.Read(r, buf); err != nil {
			break
		}
	}
	if _, err := dw.Write([]byte("hi\n")); err != nil {
		t.Fatalf("write to drained pipe: %v", err)
	}
	n, _ := unix.Read(r, buf)
	if string(buf[:n]) != "hi\n" {
		t.Errorf("got %q", buf[:n])
	}
}

func TestCopyLog_FullSavedStderrDoesNotBlock(t *testing.T) {
	_, w := rawPipe(t, unix.O_NONBLOCK)
	saved, err := dupSavedStderr(w)
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	fillPipe(t, w)
	srcR, srcW, _ := os.Pipe()
	defer srcR.Close()
	srcW.Write([]byte("hello\n"))
	srcW.Close()
	done := make(chan struct{})
	go func() {
		copyLog(&failWriter{err: errors.New("disk full")}, srcR, reportTo(newDropWriter(saved)))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("copyLog blocked on full saved stderr")
	}
}
