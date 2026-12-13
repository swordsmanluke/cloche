package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A symlink that validateTree puts back is still named when it is outside the
// set, and a sibling sharing a prefix with a landable path is outside it.
func TestExtractFetchLandingNamesRefusedAndPrefixSiblings(t *testing.T) {
	repo, base, ws, opts := fetchExtractFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "app"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "app-v2"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".cloche"), 0o755))
	writeFile(t, filepath.Join(ws, "app/in.txt"), "in\n")
	writeFile(t, filepath.Join(ws, ".cloche/notes.md"), "root-subset files land\n")
	writeFile(t, filepath.Join(ws, "app-v2/out.txt"), "out\n")
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(ws, "leak")))
	opts.LandablePaths = []string{"app"}

	_, err := ExtractResults(context.Background(), opts)

	var outside *OutsideLandableError
	require.True(t, errors.As(err, &outside), "error = %v", err)
	assert.Equal(t, []string{"app-v2/out.txt", "leak"}, outside.Paths)
	assert.Equal(t, base, gitIn(t, repo, "rev-parse", opts.Branch), "nothing is published")
}

// A run limited to a component's paths that edits a tracked root file fails,
// naming the file; nothing is published.
func TestExtractFetchLandingRefusesAnEditedRootFile(t *testing.T) {
	repo, base, ws, opts := fetchExtractFixture(t)
	writeFile(t, filepath.Join(ws, "keep.txt"), "edited by the run\n")
	opts.LandablePaths = []string{"app"}

	_, err := ExtractResults(context.Background(), opts)

	var outside *OutsideLandableError
	require.True(t, errors.As(err, &outside), "error = %v", err)
	assert.Equal(t, []string{"keep.txt"}, outside.Paths)
	assert.Contains(t, err.Error(), "keep.txt")
	assert.Equal(t, base, gitIn(t, repo, "rev-parse", opts.Branch), "nothing is published")
}
