package main

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/swordsmanluke/cloche/internal/sidecar"
)

func sidecarFS() fstest.MapFS {
	m := fstest.MapFS{}
	for p, d := range sidecar.Files() {
		m[p] = &fstest.MapFile{Data: append([]byte{}, d...)}
	}
	return m
}

// Doctor lists each sidecar file with its checksum and ok.
func TestSidecarCheck_ListsEachFileAndItsChecksum(t *testing.T) {
	r := sidecarCheck(sidecar.Check(sidecarFS(), sidecar.Expected()), "built in")
	if r.status != checkOK {
		t.Fatalf("status = %v", r.status)
	}
	out := strings.Join(r.lines, "\n")
	for p, sum := range sidecar.Expected() {
		if !strings.Contains(out, p) || !strings.Contains(out, sum) {
			t.Errorf("missing %s %s in:\n%s", p, sum, out)
		}
	}
	if strings.Contains(out, "MISMATCH") {
		t.Errorf("unexpected MISMATCH:\n%s", out)
	}
}

// A changed file prints MISMATCH with both checksums and fails the check, which
// makes doctor exit non-zero.
func TestSidecarCheck_MismatchFails(t *testing.T) {
	fsys := sidecarFS()
	fsys["Dockerfile"].Data = append(fsys["Dockerfile"].Data, '#')
	r := sidecarCheck(sidecar.Check(fsys, sidecar.Expected()), "/x")
	if r.status != checkFail {
		t.Fatalf("status = %v, want fail", r.status)
	}
	out := strings.Join(r.lines, "\n")
	for _, want := range []string{"MISMATCH", "Dockerfile", sidecar.Expected()["Dockerfile"], sidecar.Sum(fsys["Dockerfile"].Data)} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if r.remediation == "" {
		t.Error("no remediation")
	}
}
