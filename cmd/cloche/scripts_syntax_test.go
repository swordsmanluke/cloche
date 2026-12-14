package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestClocheScriptsParse runs `bash -n` on every tracked shell script under
// .cloche/scripts, so a syntax error (e.g. an unterminated heredoc) is caught
// without running the script.
func TestClocheScriptsParse(t *testing.T) {
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	out, err := exec.Command("git", "-C", root, "ls-files", ".cloche/scripts").Output()
	require.NoError(t, err)
	files := strings.Fields(string(out))
	require.NotEmpty(t, files)
	for _, rel := range files {
		t.Run(rel, func(t *testing.T) {
			path := filepath.Join(root, rel)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			first, _, _ := strings.Cut(string(data), "\n")
			if !strings.HasPrefix(first, "#!") || !(strings.Contains(first, "bash") || strings.HasSuffix(first, "sh")) {
				t.Skipf("not a bash/sh script: %q", first)
			}
			if b, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
				t.Errorf("bash -n failed: %v\n%s", err, b)
			}
		})
	}
}
