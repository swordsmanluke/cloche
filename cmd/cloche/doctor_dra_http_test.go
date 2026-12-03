package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckDRAHTTPReach(t *testing.T) {
	plain := &doctorRunner{projectDir: t.TempDir()}
	if _, ok := plain.checkDRAHTTPReach("localhost:8080"); ok {
		t.Fatal("check applied to a project without a DRA workflow")
	}

	d := t.TempDir()
	if err := os.MkdirAll(filepath.Join(d, ".cloche"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, ".cloche", "a.cloche"), []byte("workflow \"a\" {\n  container { profile = \"dra\" }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dr := &doctorRunner{projectDir: d}
	for addr, want := range map[string]checkStatus{
		"localhost:8080": checkWarning,
		"127.0.0.1:8080": checkWarning,
		"[::1]:8080":     checkWarning,
		"":               checkWarning,
		"0.0.0.0:8080":   checkOK,
		":8080":          checkOK,
	} {
		r, ok := dr.checkDRAHTTPReach(addr)
		if !ok || r.status != want {
			t.Errorf("%q: got status %v (applies=%v), want %v: %s", addr, r.status, ok, want, r.detail)
		}
	}
}
