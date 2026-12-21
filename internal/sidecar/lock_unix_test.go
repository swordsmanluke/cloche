//go:build !windows

package sidecar

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsure_HoldsAFileLockUnderRoot(t *testing.T) {
	root := t.TempDir()
	f, err := os.OpenFile(LockFile(root), os.O_CREATE|os.O_RDWR, 0o644)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))

	d := &lockedDocker{f: &fakeDocker{id: "sha256:img1"}}
	done := make(chan error, 1)
	go func() {
		_, err := Ensure(context.Background(), d.run, root, Expected())
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("Ensure finished while the lock was held")
	case <-time.After(200 * time.Millisecond):
	}
	assert.Equal(t, 0, d.builds())
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_UN))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Ensure did not proceed after release")
	}
	assert.Equal(t, 1, d.builds())

	// Cancellation while waiting.
	require.NoError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = Ensure(ctx, d.run, root, Expected())
	require.Error(t, err)
}
