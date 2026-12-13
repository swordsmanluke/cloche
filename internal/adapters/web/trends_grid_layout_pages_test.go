package web

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// gridLayoutEnv names the directory TestWriteTrendsGridLayoutPage writes to.
const gridLayoutEnv = "CLOCHE_GRID_LAYOUT_DIR"

// TestWriteTrendsGridLayoutPage renders the Trends overview with nine full
// cards into trends-grid.html in CLOCHE_GRID_LAYOUT_DIR. trends-grid-layout.test.js
// runs it.
func TestWriteTrendsGridLayoutPage(t *testing.T) {
	out := os.Getenv(gridLayoutEnv)
	if out == "" {
		t.Skip(gridLayoutEnv + " is not set; run by trends-grid-layout.test.js")
	}
	body := cardsPage(t, cardsTrends(), "/trends")
	require.NoError(t, os.WriteFile(filepath.Join(out, "trends-grid.html"), []byte(body), 0o644))
}
