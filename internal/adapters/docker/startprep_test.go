package docker

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// Egress is set up alongside the host preparation, so a preparation failure
// happens with a sidecar and network already made: they must not survive it.
func TestStart_NetworkAllowPrepFailureLeavesNoEgressAndNoContainer(t *testing.T) {
	fake := installFakeDocker(t)
	t.Setenv("HOME", t.TempDir())
	useFakeSidecar(t)
	proj := t.TempDir()
	bad := filepath.Join(proj, ".cloche", "overrides", "settings.merge.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(bad), 0o755))
	require.NoError(t, os.WriteFile(bad, []byte("{not json"), 0o644))

	_, err := (&Runtime{}).Start(context.Background(), ports.ContainerConfig{
		Image: "allowlist", RunID: "run-1", ProjectDir: proj,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"},
		Egress:   &ports.EgressConfig{},
	})
	require.ErrorContains(t, err, "applying .cloche/overrides")

	assert.False(t, fake.HasNetwork("cloche-egress-run-1"))
	_, sidecar := fake.Container("cloche-egress-run-1-sidecar")
	assert.False(t, sidecar, "egress sidecar left behind")
	_, main := fake.Container("run-1")
	assert.False(t, main, "the agent container must not be created")
}
