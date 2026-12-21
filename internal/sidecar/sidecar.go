package sidecar

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/config"
)

//go:generate go run ./gensums

//go:embed image/Dockerfile image/main.go
var imageFS embed.FS

// BuiltIn is the build context compiled into this binary (Files), as a file
// system.
func BuiltIn() fs.FS { return builtInFS(Files()) }

// builtInFS is a read-only in-memory file system over a path-to-content map.
type builtInFS map[string][]byte

func (m builtInFS) Open(name string) (fs.File, error) {
	data, ok := m[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &memFile{Reader: bytes.NewReader(data), name: name, size: int64(len(data))}, nil
}

type memFile struct {
	*bytes.Reader
	name string
	size int64
}

func (f *memFile) Stat() (fs.FileInfo, error) { return f, nil }
func (f *memFile) Close() error               { return nil }
func (f *memFile) Name() string               { return path.Base(f.name) }
func (f *memFile) Size() int64                { return f.size }
func (f *memFile) Mode() fs.FileMode          { return 0o444 }
func (f *memFile) ModTime() time.Time         { return time.Time{} }
func (f *memFile) IsDir() bool                { return false }
func (f *memFile) Sys() any                   { return nil }

// Files returns the build context of the sidecar image as built into this
// daemon: path (relative to the context root) to content.
func Files() map[string][]byte {
	out := map[string][]byte{}
	for _, name := range []string{"Dockerfile", "main.go"} {
		data, _ := imageFS.ReadFile("image/" + name)
		out[name] = data
	}
	for _, name := range []string{"egress.go", "record.go", "dns.go"} {
		data, _ := egress.Sources.ReadFile(name)
		out["internal/adapters/egress/"+name] = data
	}
	return out
}

// Expected is the table of checksums compiled into the daemon (sums_gen.go).
func Expected() map[string]string {
	out := make(map[string]string, len(expectedSums))
	for k, v := range expectedSums {
		out[k] = v
	}
	return out
}

// Paths are the files of the build context, sorted.
func Paths() []string {
	var out []string
	for p := range expectedSums {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// DefaultRoot is where the daemon keeps the sidecar's build contexts:
// ~/.config/cloche/sidecar.
func DefaultRoot() string { return filepath.Join(config.StateDir(), "sidecar") }

// Tag is the image tag: named after the checksums, so a different input is a
// different image.
func Tag() string { return "cloche-sidecar:" + Combined(expectedSums)[:12] }

// Dir is where the build context lives on disk for the given state root:
// somewhere a person can read it, named after the checksums.
func Dir(root string) string { return filepath.Join(root, Combined(expectedSums)[:12]) }

// WriteMissing writes the embedded build context under dir, but never over a
// file that is already there: an edited file must stay edited so that the check
// sees it.
func WriteMissing(dir string) error {
	for p, data := range Files() {
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Docker runs one docker command and returns its trimmed standard output.
type Docker func(ctx context.Context, args ...string) (string, error)

// Image is a verified sidecar image, ready to start.
type Image struct {
	Tag    string
	ID     string
	Dir    string
	Sums   map[string]string
	Labels map[string]string
}

// InspectImage parses `docker image inspect` output.
func InspectImage(out string) (ImageInfo, error) {
	var parsed []struct {
		ID     string `json:"Id"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil || len(parsed) != 1 {
		return ImageInfo{}, fmt.Errorf("cannot read docker image inspect output")
	}
	return ImageInfo{ID: parsed[0].ID, Labels: parsed[0].Config.Labels}, nil
}

// Ensure is the one gate in front of building or starting the sidecar. It
// writes the build context if absent, checks every file against expected, and
// then either checks the existing image (labels and the image id recorded when
// it was built) or builds it from that very directory, setting the labels and
// recording the id. It returns an error, having run no `build` and started
// nothing, when any file differs.
func Ensure(ctx context.Context, docker Docker, root string, expected map[string]string) (*Image, error) {
	dir := filepath.Join(root, Combined(expected)[:12])
	tag := "cloche-sidecar:" + Combined(expected)[:12]
	unlock, err := lock(ctx, root)
	if err != nil {
		return nil, fmt.Errorf("waiting for the sidecar lock: %w", err)
	}
	defer unlock()
	if err := WriteMissing(dir); err != nil {
		return nil, fmt.Errorf("writing the sidecar build context: %w", err)
	}
	if ms := VerifyInputs(os.DirFS(dir), expected); len(ms) > 0 {
		return nil, Mismatches(ms)
	}
	img := &Image{Tag: tag, Dir: dir, Sums: expected, Labels: Labels(expected)}

	recorded, _ := os.ReadFile(filepath.Join(dir, "..", "image-id-"+filepath.Base(dir)))
	out, err := docker(ctx, "image", "inspect", tag)
	if err == nil {
		info, perr := InspectImage(out)
		if perr != nil {
			return nil, perr
		}
		if err := VerifyImage(info, expected, strings.TrimSpace(string(recorded))); err != nil {
			return nil, err
		}
		img.ID = info.ID
		return img, nil
	}

	args := []string{"build", "--pull=false", "-t", tag}
	var keys []string
	for k := range img.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--label", k+"="+img.Labels[k])
	}
	args = append(args, dir)
	if _, err := docker(ctx, args...); err != nil {
		return nil, fmt.Errorf("building the network sidecar image: %w", err)
	}
	out, err = docker(ctx, "image", "inspect", tag)
	if err != nil {
		return nil, err
	}
	info, err := InspectImage(out)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(filepath.Join(dir, "..", "image-id-"+filepath.Base(dir)), []byte(info.ID+"\n")); err != nil {
		return nil, err
	}
	if err := VerifyImage(info, expected, info.ID); err != nil {
		return nil, err
	}
	img.ID = info.ID
	return img, nil
}

// Report is one line of `cloche doctor`'s sidecar section.
type Report struct {
	Path string
	Want string
	Got  string
	OK   bool
}

// Check reports every expected file under fsys against its checksum.
func Check(fsys fs.FS, expected map[string]string) []Report {
	bad := map[string]Mismatch{}
	for _, m := range VerifyInputs(fsys, expected) {
		bad[m.Path] = m
	}
	var out []Report
	paths := make([]string, 0, len(expected))
	for p := range expected {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		r := Report{Path: p, Want: expected[p], Got: expected[p], OK: true}
		if m, ok := bad[p]; ok {
			r.Got, r.OK = m.Got, false
		}
		out = append(out, r)
	}
	return out
}
