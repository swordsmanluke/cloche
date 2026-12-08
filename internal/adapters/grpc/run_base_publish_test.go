package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

type failingKVStore struct{ ports.RunStore }

func (failingKVStore) SetContextKey(context.Context, string, string, string, string, string) error {
	return errors.New("disk full")
}

// Without the key a merge lands on HEAD, so a step must not run when the base
// branch can't be read or published.
func TestDaemonExecutor_Execute_FailsWhenRunBaseBranchCannotBePublished(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  DaemonExecutorConfig
		want string
	}{
		"write fails": {DaemonExecutorConfig{Store: failingKVStore{}, BaseBranch: "feature/a"}, "disk full"},
		"read failed": {DaemonExecutorConfig{BaseBranchErr: errors.New("db locked")}, "db locked"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.cfg.ProjectDir, tc.cfg.TaskID, tc.cfg.AttemptID = t.TempDir(), "t1", "at01"
			d := NewDaemonExecutor(tc.cfg)
			d.SetHostExecutor(&host.Executor{HostRunID: "at01-main"})

			// No workflow in ctx: getting past the publish would fail differently.
			_, err := d.Execute(context.Background(), &domain.Step{Name: "merge"})

			assert.ErrorContains(t, err, tc.want)
		})
	}
}
