package bundled

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/module"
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

// The modules shipped with cloche declare their interface, so binding it is
// accepted. Missing host binaries (bd, gh, saga) are the only errors allowed.
func TestShippedModulesDeclareTheirInterface(t *testing.T) {
	for _, tc := range []struct{ module, iface string }{
		{"saga", "qa"}, {"beads-tasks", "tasks"}, {"github-tasks", "tasks"}, {"merge", "merge"},
	} {
		t.Run(tc.module, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join("..", "..", "..", ".cloche", "modules", tc.module)
			if err := os.CopyFS(filepath.Join(dir, ".cloche", "modules", tc.module), os.DirFS(src)); err != nil {
				t.Fatal(err)
			}
			project := "module " + tc.module + " { }\nbind " + tc.iface + " = " + tc.module + "\n"
			if err := os.WriteFile(filepath.Join(dir, ".cloche", module.ProjectFile), []byte(project), 0o644); err != nil {
				t.Fatal(err)
			}
			reg, err := module.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if m := reg.Modules[tc.module]; m == nil || m.Interface != tc.iface {
				t.Fatalf("module %s should declare interface %s: %+v", tc.module, tc.iface, m)
			}
			for _, e := range module.Check(dir, nil, nil).Errors {
				if !strings.Contains(e, "required binary") {
					t.Errorf("unexpected error: %s", e)
				}
			}
		})
	}
}
