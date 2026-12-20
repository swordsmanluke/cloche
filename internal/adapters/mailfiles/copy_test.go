package mailfiles

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/safefile"
)

func write(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func storeEmpty(t *testing.T, store string) {
	t.Helper()
	var found []string
	filepath.Walk(store, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			found = append(found, p)
		}
		return nil
	})
	if len(found) != 0 {
		t.Errorf("store should hold no files, has %v", found)
	}
}

func TestCopy_RefusesUnsafe(t *testing.T) {
	src := t.TempDir()
	store := filepath.Join(t.TempDir(), "store")
	target := write(t, filepath.Join(src, "target.txt"), []byte("secret"))
	realDir := filepath.Join(src, "realdir")
	os.Mkdir(realDir, 0o755)

	mk := map[string]func(string) error{
		"linkfile.txt": func(p string) error { return os.Symlink(target, p) },
		"linkdir":      func(p string) error { return os.Symlink(realDir, p) },
		"dangling.txt": func(p string) error { return os.Symlink(filepath.Join(src, "nope"), p) },
		"adir":         func(p string) error { return os.Mkdir(p, 0o755) },
		"fifo.pipe":    func(p string) error { return syscall.Mkfifo(p, 0o644) },
	}
	for name, make := range mk {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(src, name)
			if err := make(p); err != nil {
				t.Skipf("cannot create: %v", err)
			}
			good := write(t, filepath.Join(src, "good-"+name), []byte("ok"))
			_, err := Copy([]string{good, p}, store, Hooks{})
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("want an error naming %q, got %v", name, err)
			}
			if !errors.Is(err, safefile.ErrUnsafe) && !os.IsNotExist(err) {
				t.Errorf("unexpected error kind: %v", err)
			}
			storeEmpty(t, store) // the good file before it was not kept either
		})
	}
}

func TestCopy_RefusesSymlinkedParent(t *testing.T) {
	src := t.TempDir()
	store := t.TempDir()
	real := filepath.Join(src, "real")
	os.Mkdir(real, 0o755)
	write(t, filepath.Join(real, "f.txt"), []byte("x"))
	link := filepath.Join(src, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	_, err := Copy([]string{filepath.Join(link, "f.txt")}, store, Hooks{})
	if err == nil || !strings.Contains(err.Error(), "f.txt") {
		t.Fatalf("want refusal naming f.txt, got %v", err)
	}
	storeEmpty(t, store)
}

func TestCopy_SwapAfterCheckIsRefused(t *testing.T) {
	for _, flag := range []struct {
		name string
		h    func(func(string)) Hooks
	}{
		{"nofollow", func(f func(string)) Hooks { return Hooks{BeforeOpen: f} }},
		{"without-nofollow", func(f func(string)) Hooks { return Hooks{BeforeOpen: f, NoNoFollow: true} }},
	} {
		t.Run(flag.name, func(t *testing.T) {
			src := t.TempDir()
			store := t.TempDir()
			secret := write(t, filepath.Join(src, "secret.txt"), []byte("TOP-SECRET-CONTENT"))
			victim := write(t, filepath.Join(src, "report.txt"), []byte("report"))
			swap := func(p string) {
				os.Remove(p)
				if err := os.Symlink(secret, p); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Copy([]string{victim}, store, flag.h(swap))
			if err == nil || !strings.Contains(err.Error(), "report.txt") {
				t.Fatalf("want refusal naming report.txt, got %v", err)
			}
			storeEmpty(t, store)
		})
	}
}

func TestCopy_CopiesByteIdentical(t *testing.T) {
	src := t.TempDir()
	store := filepath.Join(t.TempDir(), "store")
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MiB
	sub := filepath.Join(src, "sub")
	os.Mkdir(sub, 0o755)
	paths := []string{
		write(t, filepath.Join(src, "empty.txt"), nil),
		write(t, filepath.Join(src, "big.bin"), big),
		write(t, filepath.Join(src, "same.txt"), []byte("first")),
		write(t, filepath.Join(sub, "same.txt"), []byte("second")),
	}
	got, err := Copy(paths, store, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	wants := [][]byte{nil, big, []byte("first"), []byte("second")}
	names := map[string]bool{}
	for i, a := range got {
		names[a.Name] = true
		data, err := os.ReadFile(filepath.Join(store, a.Ref))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, wants[i]) || a.Size != int64(len(wants[i])) {
			t.Errorf("attachment %d (%s): content or size differs", i, a.Name)
		}
	}
	if len(names) != 4 || !names["empty.txt"] || !names["big.bin"] || !names["same.txt"] {
		t.Errorf("names must be kept and unique: %v", names)
	}
}

func TestCopy_NoCountCap(t *testing.T) {
	src := t.TempDir()
	store := t.TempDir()
	var paths []string
	for i := 0; i < 50; i++ {
		paths = append(paths, write(t, filepath.Join(src, strings.Repeat("a", i+1)), []byte{byte(i)}))
	}
	got, err := Copy(paths, store, Hooks{})
	if err != nil || len(got) != 50 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
}

func TestCopy_RelativePathRefused(t *testing.T) {
	_, err := Copy([]string{"rel.txt"}, t.TempDir(), Hooks{})
	if err == nil || !strings.Contains(err.Error(), "rel.txt") {
		t.Fatalf("got %v", err)
	}
}

func TestRemove(t *testing.T) {
	src := t.TempDir()
	store := t.TempDir()
	a, _ := Copy([]string{write(t, filepath.Join(src, "a"), []byte("1"))}, store, Hooks{})
	b, _ := Copy([]string{write(t, filepath.Join(src, "b"), []byte("2"))}, store, Hooks{})
	Remove(store, a)
	if _, err := os.Stat(filepath.Join(store, a[0].Ref)); !os.IsNotExist(err) {
		t.Error("a not removed")
	}
	if _, err := os.Stat(filepath.Join(store, b[0].Ref)); err != nil {
		t.Error("b touched")
	}
}

func TestCopy_DotDotInName(t *testing.T) {
	src := write(t, filepath.Join(t.TempDir(), "a..b.txt"), []byte("hello"))
	store := t.TempDir()
	atts, err := Copy([]string{src}, store, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Open(store, atts[0])
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var buf bytes.Buffer
	buf.ReadFrom(f)
	f.Close()
	if buf.String() != "hello" {
		t.Fatalf("got %q", buf.String())
	}
	Remove(store, atts)
	if _, err := os.Stat(filepath.Join(store, filepath.Dir(atts[0].Ref))); !os.IsNotExist(err) {
		t.Fatalf("stored copy leaked: %v", err)
	}
}

func TestOpen_RefusesDotDotElement(t *testing.T) {
	store := t.TempDir()
	for _, ref := range []string{"../x", "a/../../x", "..", `a\..\x`, "/etc/passwd", ""} {
		if f, err := Open(store, domain.MailAttachment{Name: "x", Ref: ref}); err == nil {
			f.Close()
			t.Errorf("Open(%q) succeeded", ref)
		} else if !strings.Contains(err.Error(), "invalid store reference") {
			t.Errorf("Open(%q): %v", ref, err)
		}
	}
}

func TestRemove_RefusesDotDotElement(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "store")
	outside := filepath.Join(root, "outside")
	os.MkdirAll(store, 0o700)
	os.MkdirAll(outside, 0o700)
	write(t, filepath.Join(outside, "f"), []byte("x"))
	Remove(store, []domain.MailAttachment{{Name: "f", Ref: "../outside/f"}})
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside dir removed: %v", err)
	}
}
