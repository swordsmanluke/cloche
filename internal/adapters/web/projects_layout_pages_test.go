package web

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// projectsLayoutEnv names the directory TestWriteProjectsLayoutPage writes to.
const projectsLayoutEnv = "CLOCHE_PROJECTS_LAYOUT_DIR"

// TestWriteProjectsLayoutPage renders the Projects page with many projects,
// one with a very long name, into projects.html in CLOCHE_PROJECTS_LAYOUT_DIR.
// projects-layout.test.js runs it.
func TestWriteProjectsLayoutPage(t *testing.T) {
	out := os.Getenv(projectsLayoutEnv)
	if out == "" {
		t.Skip(projectsLayoutEnv + " is not set; run by projects-layout.test.js")
	}
	h, store := setupHandler(t)
	for i := 0; i < 25; i++ {
		require.NoError(t, store.RegisterProject(context.Background(), "/work/project-"+string(rune('a'+i))))
	}
	require.NoError(t, store.RegisterProject(context.Background(), "/work/"+strings.Repeat("a-very-long-project-name-", 6)))
	WithLoopStatusFunc(func(string) bool { return true })(h)
	_, body := get(h, "/projects")
	require.NoError(t, os.WriteFile(filepath.Join(out, "projects.html"), []byte(body), 0o644))
}
