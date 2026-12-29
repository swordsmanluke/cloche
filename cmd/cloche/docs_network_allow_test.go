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

// The docs say plainly what recording domains cannot do, and how it is switched.
func TestDocsStateTheLimitsOfDomainRecording(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile("../../" + p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		return string(b)
	}
	safety := read("docs/SAFETY.md")
	for _, want := range []string{
		"bare IP addresses", "DNS over HTTPS", "a lookup is not proof that a connection was made",
		"the counts are lookups, not requests", "can bypass it", "not for enforcement",
		"~/.config/cloche/<basename>-<hash>/config.toml", "### Recording domains", "never fails a run",
	} {
		if !strings.Contains(safety, want) {
			t.Errorf("SAFETY.md does not say %q", want)
		}
	}
	usage := read("docs/USAGE.md")
	for _, want := range []string{"record_domains", "~/.config/cloche/<basename>-<hash>/config.toml", "bare IP addresses", "cloche network domains clear", "not for enforcement"} {
		if !strings.Contains(usage, want) {
			t.Errorf("USAGE.md does not say %q", want)
		}
	}
	web := read("docs/web-dashboard.md")
	for _, want := range []string{"Domains requested", "bare IP addresses", "Copy", "never writes into a workflow file"} {
		if !strings.Contains(web, want) {
			t.Errorf("web-dashboard.md does not say %q", want)
		}
	}
}

// NODE_EXTRA_CA_CERTS is set for a bundle file only; the docs must not imply
// Node is covered when ca_path is a directory.
func TestDocsSayNodeExtraCAIsBundleFileOnly(t *testing.T) {
	for _, f := range []string{"../../docs/SAFETY.md", "../../docs/USAGE.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(b)), " ")
		for _, want := range []string{
			"`NODE_EXTRA_CA_CERTS` is set for a bundle file only",
			"Node gets no extra CA when `ca_path` is a directory",
			"CA-only bundle file still works for Node but breaks other clients",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q", f, want)
			}
		}
		if strings.Contains(text, "only `NODE_EXTRA_CA_CERTS` is additive") {
			t.Errorf("%s still says NODE_EXTRA_CA_CERTS is additive for both shapes", f)
		}
	}
}
