package docker

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsInsideDir(t *testing.T) {
	cases := []struct {
		path   string
		dir    string
		inside bool
	}{
		{"/a/b", "/a/b", true},   // equal
		{"/a/b/c", "/a/b", true}, // child
		{"/a/b", "/a/bc", false}, // sibling with shared prefix
		{"/a", "/a/b", false},    // parent
		{"/a/bc", "/a/b", false}, // sibling
	}
	for _, tc := range cases {
		got := isInsideDir(tc.path, tc.dir)
		assert.Equal(t, tc.inside, got, "isInsideDir(%q, %q)", tc.path, tc.dir)
	}
}

func skipDockerIfUnavailable(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available, skipping integration test")
	}
}
