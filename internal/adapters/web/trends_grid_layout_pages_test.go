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
// cards into trends-grid.html, and a detail page into trends-detail.html in CLOCHE_GRID_LAYOUT_DIR. trends-grid-layout.test.js
// runs it.
func TestWriteTrendsGridLayoutPage(t *testing.T) {
	out := os.Getenv(gridLayoutEnv)
	if out == "" {
		t.Skip(gridLayoutEnv + " is not set; run by trends-grid-layout.test.js")
	}
	body := cardsPage(t, cardsTrends(), "/trends")
	require.NoError(t, os.WriteFile(filepath.Join(out, "trends-grid.html"), []byte(body), 0o644))
	// A detail page, with its breakdown tables, for the same overflow check.
	detail := detailPage(t, detailTrends(), "/trends/tokens")
	require.NoError(t, os.WriteFile(filepath.Join(out, "trends-detail.html"), []byte(detail), 0o644))
}
