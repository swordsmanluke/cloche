package sidecar

import (
	"os/exec"
	"strings"
	"testing"
)

// exec_gitGrep looks, in tracked Go files outside tests, for an option that
// would skip the sidecar check.
func exec_gitGrep(t *testing.T) (string, error) {
	t.Helper()
	cmd := exec.Command("git", "grep", "-n", "-i", "-E",
		`(skip|disable|bypass|insecure|no-?verify)[-_ ]?(sidecar|checksum)|sidecar[-_ ]?(skip|insecure|no-?verify|unverified)`,
		"--", "*.go", ":!*_test.go")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return "", nil // git grep exits 1 for no match
	}
	return strings.TrimSpace(string(out)), nil
}
