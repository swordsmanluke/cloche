package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// swapPrep replaces the egress and archive-prep seams for one test.
func swapPrep(t *testing.T, egress func(context.Context, string, string, *ports.LockedConfig) (string, string, error), prep func(ports.ContainerConfig, string) (startArchiveInput, func(), error)) {
	t.Helper()
	oe, op := startEgressFn, prepareArchiveFn
	startEgressFn, prepareArchiveFn = egress, prep
	t.Cleanup(func() { startEgressFn, prepareArchiveFn = oe, op })
}

func lockedCfg() ports.ContainerConfig {
	return ports.ContainerConfig{RunID: "run-1", Image: "dra:latest", Locked: DRAProfile("n.md")}
}

func TestPrepareStart_EgressRunsConcurrentlyWithArchivePrep(t *testing.T) {
	egressStarted := make(chan struct{})
	prepSawEgress := false
	swapPrep(t,
		func(context.Context, string, string, *ports.LockedConfig) (string, string, error) {
			close(egressStarted)
			return "net", "10.0.0.2", nil
		},
		func(ports.ContainerConfig, string) (startArchiveInput, func(), error) {
			// A sequential implementation would never have started egress yet.
			select {
			case <-egressStarted:
				prepSawEgress = true
			case <-time.After(5 * time.Second):
			}
			return startArchiveInput{TaskID: "t"}, func() {}, nil
		})
	in, eg, cleanup, err := (&Runtime{}).prepareStart(context.Background(), lockedCfg(), "run-1")
	require.NoError(t, err)
	defer cleanup()
	assert.True(t, prepSawEgress, "egress must be created while the archive input is prepared")
	assert.Equal(t, egressInfo{"net", "10.0.0.2"}, eg)
	assert.Equal(t, "t", in.TaskID)
}

func TestPrepareStart_EgressFailureFailsClosed(t *testing.T) {
	var cleaned atomic.Bool
	swapPrep(t,
		func(context.Context, string, string, *ports.LockedConfig) (string, string, error) {
			return "", "", errors.New("network create refused")
		},
		func(ports.ContainerConfig, string) (startArchiveInput, func(), error) {
			return startArchiveInput{}, func() { cleaned.Store(true) }, nil
		})
	_, _, _, err := (&Runtime{}).prepareStart(context.Background(), lockedCfg(), "run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "starting egress sidecar")
	assert.Contains(t, err.Error(), "network create refused")
	assert.True(t, cleaned.Load(), "staged overrides are removed when egress fails")
}

func TestPrepareStart_PrepFailureTearsDownEgress(t *testing.T) {
	fake := installFakeDocker(t)
	require.NoError(t, fake.AddNetwork("net-x", nil))
	swapPrep(t,
		func(context.Context, string, string, *ports.LockedConfig) (string, string, error) {
			return "net-x", "10.0.0.2", nil
		},
		func(ports.ContainerConfig, string) (startArchiveInput, func(), error) {
			return startArchiveInput{}, func() {}, errors.New("bad override merge")
		})
	_, _, _, err := (&Runtime{}).prepareStart(context.Background(), lockedCfg(), "run-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad override merge")
	assert.False(t, fake.HasNetwork("net-x"), "a start that fails after egress was created must not leave it behind")
}

func TestPrepareStart_NormalRunCreatesNoEgress(t *testing.T) {
	swapPrep(t,
		func(context.Context, string, string, *ports.LockedConfig) (string, string, error) {
			t.Fatal("egress must not be created for a normal run")
			return "", "", nil
		},
		func(ports.ContainerConfig, string) (startArchiveInput, func(), error) {
			return startArchiveInput{}, func() {}, nil
		})
	_, eg, _, err := (&Runtime{}).prepareStart(context.Background(), ports.ContainerConfig{RunID: "r"}, "r")
	require.NoError(t, err)
	assert.Equal(t, egressInfo{}, eg)
}

func TestPrepareStart_LockedNeedsName(t *testing.T) {
	_, _, _, err := (&Runtime{}).prepareStart(context.Background(), lockedCfg(), "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "needs a run or attempt id")
}

func TestPrepareStart_ConcurrentDRAsGetOwnNetworks(t *testing.T) {
	var nets [2]string
	swapPrep(t,
		func(_ context.Context, name, _ string, _ *ports.LockedConfig) (string, string, error) {
			n, _ := egressNames(name)
			return n, "10.0.0.2", nil
		},
		func(ports.ContainerConfig, string) (startArchiveInput, func(), error) {
			return startArchiveInput{}, func() {}, nil
		})
	done := make(chan struct{}, 2)
	for i, name := range []string{"attempt-a-dra", "attempt-b-dra"} {
		go func() {
			defer func() { done <- struct{}{} }()
			_, eg, _, err := (&Runtime{}).prepareStart(context.Background(), lockedCfg(), name)
			if err == nil {
				nets[i] = eg.network
			}
		}()
	}
	<-done
	<-done
	assert.NotEmpty(t, nets[0])
	assert.NotEqual(t, nets[0], nets[1])
}

func TestPrepareStartArchiveInput_StagesAndCleansUp(t *testing.T) {
	proj := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(proj, ".cloche", "overrides"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(proj, ".cloche", "overrides", "o.txt"), []byte("x"), 0o644))
	in, cleanup, err := prepareStartArchiveInput(ports.ContainerConfig{ProjectDir: proj, TaskID: "t"}, "c")
	require.NoError(t, err)
	require.NotEmpty(t, in.StageDir)
	_, err = os.Stat(filepath.Join(in.StageDir, "o.txt"))
	require.NoError(t, err)
	cleanup()
	_, err = os.Stat(in.StageDir)
	assert.True(t, os.IsNotExist(err))
	assert.False(t, strings.Contains(in.StageDir, proj))
}
