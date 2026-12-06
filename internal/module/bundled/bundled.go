// Package bundled embeds modules shipped with cloche so `cloche init` can
// vendor them into a new project.
//
// merge/ is a byte-for-byte copy of this repository's .cloche/modules/merge
// (go:embed cannot reach into a dot directory). TestMergeCopyMatchesVendored
// fails when the two drift; refresh with:
//
//	rm -rf internal/module/bundled/merge && cp -r .cloche/modules/merge internal/module/bundled/merge
package bundled

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed all:merge
var mergeFS embed.FS

// VendorMerge writes the merge module to dst (normally .cloche/modules/merge).
// Existing files are left alone and reported in skipped.
func VendorMerge(dst string) (created, skipped []string, err error) {
	err = fs.WalkDir(mergeFS, "merge", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, "merge"), "/")
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if _, serr := os.Lstat(target); serr == nil {
			skipped = append(skipped, target)
			return nil
		}
		data, rerr := mergeFS.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(p, ".sh") {
			mode = 0o755
		}
		if werr := os.WriteFile(target, data, mode); werr != nil {
			return fmt.Errorf("writing %s: %w", target, werr)
		}
		created = append(created, target)
		return nil
	})
	return created, skipped, err
}

// MergeFS returns the embedded module tree rooted at the module directory.
func MergeFS() fs.FS {
	sub, _ := fs.Sub(mergeFS, "merge")
	return sub
}
