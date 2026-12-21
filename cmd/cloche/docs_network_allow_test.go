package main

import (
	"os/exec"
	"testing"
)

// network_allow is enforced; no tracked doc may still call it documentation only.
func TestDocsDoNotCallNetworkAllowDocumentationOnly(t *testing.T) {
	out, err := exec.Command("git", "grep", "-il", "documentation only", "--", "../../docs/SAFETY.md", "../../docs/USAGE.md", "../../docs/workflows.md").Output()
	if err == nil {
		t.Errorf("docs still say \"documentation only\": %s", out)
	}
}
