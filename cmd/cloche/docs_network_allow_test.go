package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/swordsmanluke/cloche/internal/disclosure"
	"github.com/swordsmanluke/cloche/internal/sidecar"
)

// network_allow is enforced; no tracked doc may still call it documentation only.
func TestDocsDoNotCallNetworkAllowDocumentationOnly(t *testing.T) {
	out, err := exec.Command("git", "grep", "-il", "documentation only", "--", "../../docs/SAFETY.md", "../../docs/USAGE.md", "../../docs/workflows.md").Output()
	if err == nil {
		t.Errorf("docs still say \"documentation only\": %s", out)
	}
}

// The SAFETY.md section on network sidecars names every file the daemon
// checksums, and the anchor the notices use exists as a heading. Tracked files
// only; the prose is not checked.
func TestSafetyDocNamesEverySidecarFileAndHasTheAnchor(t *testing.T) {
	data, err := exec.Command("git", "ls-files", "--full-name", "../../docs/SAFETY.md").Output()
	if err != nil || len(data) == 0 {
		t.Fatalf("docs/SAFETY.md is not tracked")
	}
	body, err := os.ReadFile("../../docs/SAFETY.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, p := range sidecar.Paths() {
		name := p
		if p == "Dockerfile" || p == "main.go" {
			name = "internal/sidecar/image/" + p
		}
		if !strings.Contains(text, name) {
			t.Errorf("SAFETY.md does not name the sidecar file %s", name)
		}
	}
	if !strings.Contains(text, "\n## "+"Network sidecars\n") {
		t.Errorf("SAFETY.md has no \"Network sidecars\" heading for the anchor %s", disclosure.Anchor)
	}
	if !strings.HasPrefix(disclosure.Anchor, "SAFETY.md#network-sidecars") {
		t.Errorf("anchor %q does not match the heading", disclosure.Anchor)
	}
}
