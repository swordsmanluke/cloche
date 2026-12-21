// Package sidecar is the network sidecar's image: its source files, the
// SHA-256 checksums of them compiled into the daemon, and the checks that
// refuse to build or start the sidecar when anything differs.
//
// There is deliberately no way to switch a check off: none of the functions
// here takes an option that skips one, and the daemon has no flag or config key
// for it.
package sidecar

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// Sum is the lowercase hex SHA-256 of data.
func Sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// Mismatch is one file whose content (or presence) is not what the daemon was
// built with. Its message names the file and both checksums.
type Mismatch struct {
	Path string
	Want string // compiled-in checksum; empty for a file the daemon does not know
	Got  string // checksum found on disk; empty for a missing file
}

func (m Mismatch) Error() string {
	switch {
	case m.Got == "":
		return fmt.Sprintf("sidecar file %s is missing: the daemon expects sha256 %s", m.Path, m.Want)
	case m.Want == "":
		return fmt.Sprintf("sidecar file %s is not one the daemon knows (found sha256 %s, expected none)", m.Path, m.Got)
	}
	return fmt.Sprintf("sidecar file %s differs: expected sha256 %s, found sha256 %s", m.Path, m.Want, m.Got)
}

// Mismatches is the error returned when inputs differ.
type Mismatches []Mismatch

func (ms Mismatches) Error() string {
	var parts []string
	for _, m := range ms {
		parts = append(parts, m.Error())
	}
	return "refusing to start the network sidecar: " + strings.Join(parts, "; ")
}

// VerifyInputs checks fsys against the expected checksums (path to hex
// SHA-256). Every expected file must exist with exactly that content; every
// file the Dockerfile COPYs must be in the table (a COPY of anything else is
// an input nobody pinned); and no other file may sit in the build context.
func VerifyInputs(fsys fs.FS, expected map[string]string) []Mismatch {
	var out []Mismatch
	seen := map[string]bool{}
	paths := make([]string, 0, len(expected))
	for p := range expected {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			out = append(out, Mismatch{Path: p, Want: expected[p]})
			continue
		}
		if got := Sum(data); got != expected[p] {
			out = append(out, Mismatch{Path: p, Want: expected[p], Got: got})
		}
	}
	if df, err := fs.ReadFile(fsys, "Dockerfile"); err == nil {
		for _, src := range DockerfileSources(df) {
			if _, ok := expected[src]; !ok && !seen[src] {
				seen[src] = true
				got := ""
				if data, err := fs.ReadFile(fsys, src); err == nil {
					got = Sum(data)
				} else {
					got = Sum([]byte("(missing) " + src))
				}
				out = append(out, Mismatch{Path: src, Got: got})
			}
		}
	}
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if _, ok := expected[p]; !ok && !seen[p] {
			seen[p] = true
			if data, err := fs.ReadFile(fsys, p); err == nil {
				out = append(out, Mismatch{Path: p, Got: Sum(data)})
			}
		}
		return nil
	})
	return out
}

// DockerfileSources lists the build-context files a Dockerfile COPYs or ADDs
// (not those copied --from another stage), joined to the context root.
func DockerfileSources(dockerfile []byte) []string {
	var out []string
	for _, line := range strings.Split(string(dockerfile), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || (!strings.EqualFold(f[0], "COPY") && !strings.EqualFold(f[0], "ADD")) {
			continue
		}
		args := f[1:]
		fromStage := false
		for len(args) > 0 && strings.HasPrefix(args[0], "--") {
			if strings.HasPrefix(args[0], "--from") {
				fromStage = true
			}
			args = args[1:]
		}
		if fromStage || len(args) < 2 {
			continue
		}
		for _, src := range args[:len(args)-1] {
			out = append(out, path.Clean(src))
		}
	}
	return out
}

// Combined is one checksum over the whole table: what names the image tag.
func Combined(sums map[string]string) string {
	paths := make([]string, 0, len(sums))
	for p := range sums {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		fmt.Fprintf(&b, "%s  %s\n", sums[p], p)
	}
	return Sum([]byte(b.String()))
}

// LabelPrefix starts the name of each image label carrying a file's checksum.
const LabelPrefix = "cloche.sidecar.sha256."

// Labels are the image labels the build sets: the checksum of each input.
func Labels(expected map[string]string) map[string]string {
	out := map[string]string{}
	for p, s := range expected {
		out[LabelPrefix+p] = s
	}
	return out
}

// ImageInfo is what the check needs of `docker image inspect`.
type ImageInfo struct {
	ID     string
	Labels map[string]string
}

// ImageError is a failed check of the built image.
type ImageError struct {
	What string // the label or "image id"
	Want string
	Got  string // "" when missing
}

func (e ImageError) Error() string {
	if e.Got == "" {
		return fmt.Sprintf("refusing to start the network sidecar: its image has no %s (expected %s)", e.What, e.Want)
	}
	return fmt.Sprintf("refusing to start the network sidecar: its image %s is %s, expected %s", e.What, e.Got, e.Want)
}

// VerifyImage checks that the image about to be started was built from exactly
// the expected inputs (its labels carry their checksums) and is the very image
// recorded when the daemon built it (recordedID).
func VerifyImage(info ImageInfo, expected map[string]string, recordedID string) error {
	paths := make([]string, 0, len(expected))
	for p := range expected {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		got := info.Labels[LabelPrefix+p]
		if got != expected[p] {
			return ImageError{What: "label " + LabelPrefix + p, Want: expected[p], Got: got}
		}
	}
	if recordedID == "" {
		return ImageError{What: "recorded id", Want: info.ID}
	}
	if info.ID != recordedID {
		return ImageError{What: "image id", Want: recordedID, Got: info.ID}
	}
	return nil
}
