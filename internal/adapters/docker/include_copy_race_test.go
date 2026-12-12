package docker

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteIncludeTarWithoutNoFollow_RefusesSwaps(t *testing.T) {
	swaps := map[string]func(t *testing.T, full, outside string){
		"symlink": func(t *testing.T, full, outside string) {
			os.Remove(full)
			if err := os.Symlink(outside, full); err != nil {
				t.Skip("symlinks unavailable:", err)
			}
		},
		"other file": func(t *testing.T, full, outside string) {
			// Create the new file before the old one is freed so it cannot
			// reuse the old inode number.
			tmp := full + ".new"
			if err := os.WriteFile(tmp, []byte("other"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, full); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, full, outside string) {
			os.Remove(full)
			if err := os.Mkdir(full, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, swap := range swaps {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			outside := filepath.Join(t.TempDir(), "secret")
			os.WriteFile(outside, []byte("secret"), 0o644)
			os.WriteFile(filepath.Join(dir, "a.txt"), []byte("mine"), 0o644)
			var buf bytes.Buffer
			digests, err := WriteIncludeTarWithoutNoFollow(&buf, dir, []string{"a.txt"}, func(full string) { swap(t, full, outside) })
			if err != nil {
				t.Fatal(err)
			}
			if len(digests) != 0 || bytes.Contains(buf.Bytes(), []byte("secret")) {
				t.Errorf("swapped include was copied: %v", digests)
			}
		})
	}
}

func TestWriteIncludeTarWithoutNoFollow_CopiesUnchanged(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("mine"), 0o644)
	var buf bytes.Buffer
	digests, err := WriteIncludeTarWithoutNoFollow(&buf, dir, []string{"a.txt"}, nil)
	if err != nil || len(digests) != 1 {
		t.Fatalf("digests=%v err=%v", digests, err)
	}
}
