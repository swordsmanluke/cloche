package bundled

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestMergeCopyMatchesVendored(t *testing.T) {
	src := filepath.Join("..", "..", "..", ".cloche", "modules", "merge")
	err := fs.WalkDir(MergeFS(), ".", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		want, err := fs.ReadFile(MergeFS(), p)
		if err != nil {
			return err
		}
		got, err := os.ReadFile(filepath.Join(src, p))
		if err != nil {
			t.Errorf("%s missing from .cloche/modules/merge: %v", p, err)
			return nil
		}
		if string(got) != string(want) {
			t.Errorf("%s differs; refresh internal/module/bundled/merge from .cloche/modules/merge", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// And nothing extra on the vendored side.
	filepath.WalkDir(src, func(p string, d fs.DirEntry, _ error) error {
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		if _, err := fs.Stat(MergeFS(), filepath.ToSlash(rel)); err != nil {
			t.Errorf("%s is not in the bundled copy", rel)
		}
		return nil
	})
}

func TestVendorMergeIsExecutableAndSkipsExisting(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "merge")
	created, _, err := VendorMerge(dst)
	if err != nil || len(created) == 0 {
		t.Fatalf("VendorMerge: %v (%d files)", err, len(created))
	}
	st, err := os.Stat(filepath.Join(dst, "scripts", "merge-result.sh"))
	if err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("merge-result.sh missing or not executable: %v", err)
	}
	os.WriteFile(filepath.Join(dst, "README.md"), []byte("mine"), 0o644)
	_, skipped, _ := VendorMerge(dst)
	if len(skipped) == 0 {
		t.Fatal("expected existing files to be skipped")
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "README.md")); string(b) != "mine" {
		t.Fatal("existing file was overwritten")
	}
}
