package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeHardStop struct {
	count int32
	err   error
	dir   string
}

func (f *fakeHardStop) ShutDownRuns(_ context.Context, projectDir string) (int32, error) {
	f.dir = projectDir
	return f.count, f.err
}

func TestCmdLoopHardStop(t *testing.T) {
	for _, n := range []int32{0, 3} {
		var buf bytes.Buffer
		runner := &fakeHardStop{count: n}
		require.NoError(t, cmdLoopHardStop(context.Background(), runner, "/proj", &buf))
		assert.Equal(t, "/proj", runner.dir)
		want := map[int32]string{0: "Shut down 0 running task(s)", 3: "Shut down 3 running task(s)"}[n]
		assert.Contains(t, buf.String(), want)
	}

	err := cmdLoopHardStop(context.Background(), &fakeHardStop{err: errors.New("daemon down")}, "/proj", &bytes.Buffer{})
	assert.ErrorContains(t, err, "hard stop: daemon down")
}
