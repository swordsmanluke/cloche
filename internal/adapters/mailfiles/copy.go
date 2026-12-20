// Package mailfiles keeps mail attachments in the daemon's own store.
package mailfiles

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/safefile"
)

// Hooks lets a test model a race. The zero value is the production behaviour.
type Hooks struct {
	// BeforeOpen runs between the safety check and the open of each file.
	BeforeOpen func(path string)
	// NoNoFollow opens without O_NOFOLLOW, as on Windows, so only the
	// post-open identity check guards against a swap.
	NoNoFollow bool
}

// Copy copies each absolute path into storeDir and returns the attachments in
// order. Only regular files reached without a link are accepted (the
// question-file safety rules: a container can write the run directory). If any
// file is refused or fails, nothing is left in storeDir and the error names
// that file. There is no limit on size or count (D20).
//
// Names are the files' base names; a repeated name gets a "-2", "-3" suffix
// before its extension so two attachments never overwrite each other.
func Copy(paths []string, storeDir string, hooks Hooks) ([]domain.MailAttachment, error) {
	flag := safefile.NoFollow
	if hooks.NoNoFollow {
		flag = 0
	}
	var out []domain.MailAttachment
	used := map[string]bool{}
	for _, p := range paths {
		a, err := copyOne(p, storeDir, flag, hooks.BeforeOpen, used)
		if err != nil {
			Remove(storeDir, out)
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func copyOne(path, storeDir string, flag int, before func(string), used map[string]bool) (domain.MailAttachment, error) {
	f, fi, err := safefile.OpenRegular(path, flag, before)
	if err != nil {
		return domain.MailAttachment{}, err
	}
	defer f.Close()

	name := uniqueName(filepath.Base(path), used)
	used[name] = true
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return domain.MailAttachment{}, err
	}
	dir := hex.EncodeToString(id[:])
	if err := os.MkdirAll(filepath.Join(storeDir, dir), 0o700); err != nil {
		return domain.MailAttachment{}, fmt.Errorf("%s: %w", path, err)
	}
	ref := dir + "/" + name
	dst, err := os.OpenFile(filepath.Join(storeDir, dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		os.Remove(filepath.Join(storeDir, dir))
		return domain.MailAttachment{}, fmt.Errorf("%s: %w", path, err)
	}
	n, err := io.Copy(dst, io.LimitReader(f, fi.Size()))
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != fi.Size() {
		err = fmt.Errorf("changed while being copied")
	}
	if err != nil {
		os.RemoveAll(filepath.Join(storeDir, dir))
		return domain.MailAttachment{}, fmt.Errorf("%s: %w", path, err)
	}
	return domain.MailAttachment{Name: name, Size: n, Ref: ref}, nil
}

func uniqueName(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s-%d%s", stem, i, ext); !used[n] {
			return n
		}
	}
}

// Remove deletes the stored copies of the given attachments. Missing files are
// ignored.
func Remove(storeDir string, atts []domain.MailAttachment) {
	for _, a := range atts {
		if d := filepath.Dir(a.Ref); d != "." && d != "" && !hasDotDotElement(d) {
			os.RemoveAll(filepath.Join(storeDir, d))
		}
	}
}

// Open opens a stored attachment for reading. The ref must be one Copy
// produced: a relative path with no ".." element.
func Open(storeDir string, a domain.MailAttachment) (*os.File, error) {
	if filepath.IsAbs(a.Ref) || a.Ref == "" || hasDotDotElement(a.Ref) {
		return nil, fmt.Errorf("attachment %q has an invalid store reference", a.Name)
	}
	return os.Open(filepath.Join(storeDir, filepath.FromSlash(a.Ref)))
}

// hasDotDotElement reports whether any path element of ref is "..". A name that
// merely contains two dots, like "a..b.txt", is fine.
func hasDotDotElement(ref string) bool {
	for _, e := range strings.FieldsFunc(ref, func(r rune) bool { return r == '/' || r == '\\' }) {
		if e == ".." {
			return true
		}
	}
	return false
}
