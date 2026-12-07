package docker

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// The real CLI lister and remover, end to end against the fake docker command.
func TestSweepOrphanedServices_DockerCLI(t *testing.T) {
	fake := installFakeDocker(t)
	svc := func(a, name, keep string) map[string]string {
		l := map[string]string{"cloche.attempt": a, "cloche.service": name}
		if keep != "" {
			l["cloche.keep"] = keep
		}
		return l
	}
	require.NoError(t, fake.AddContainer("orph-db", "net-orph", svc("orph", "db", ""), true))
	require.NoError(t, fake.AddContainer("orph-cache", "net-orph", svc("orph", "cache", "false"), true))
	require.NoError(t, fake.AddNetwork("net-orph", map[string]string{"cloche.attempt": "orph"}))
	require.NoError(t, fake.AddContainer("kept-db", "", svc("kept", "db", "true"), true))
	require.NoError(t, fake.AddNetwork("net-kept", map[string]string{"cloche.attempt": "kept"}))
	require.NoError(t, fake.AddContainer("live-db", "", svc("live", "db", ""), true))
	// An orphaned network with a stopped agent container still attached.
	require.NoError(t, fake.AddNetwork("net-att", map[string]string{"cloche.attempt": "att"}))
	require.NoError(t, fake.AddContainer("att-agent", "net-att", map[string]string{"cloche.agent": "x"}, false))
	// Unlabelled bystander.
	require.NoError(t, fake.AddContainer("other", "", map[string]string{}, true))

	n, err := SweepOrphanedServices(context.Background(), func(a string) bool { return a == "live" })
	require.NoError(t, err)
	assert.Equal(t, 2, n) // orph and att

	assert.False(t, hasContainer(fake, "orph-db"))
	assert.False(t, hasContainer(fake, "orph-cache"))
	assert.False(t, fake.HasNetwork("net-orph"))
	assert.True(t, hasContainer(fake, "kept-db"), "keep=true survives")
	assert.True(t, fake.HasNetwork("net-kept"))
	assert.True(t, hasContainer(fake, "live-db"), "running attempt untouched")
	assert.True(t, fake.HasNetwork("net-att"), "attached network survives")
	assert.True(t, hasContainer(fake, "att-agent"))
	assert.True(t, hasContainer(fake, "other"))
}

func hasContainer(f *fakedocker.Fake, name string) bool {
	_, ok := f.Container(name)
	return ok
}

type stubAttempts struct {
	a   *domain.Attempt
	err error
}

func (s stubAttempts) GetAttempt(context.Context, string) (*domain.Attempt, error) { return s.a, s.err }

func TestStoreRunningCheck(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		s    stubAttempts
		want bool
	}{
		{"running", stubAttempts{a: &domain.Attempt{Result: domain.AttemptResultRunning}}, true},
		{"failed", stubAttempts{a: &domain.Attempt{Result: domain.AttemptResultFailed}}, false},
		{"unknown attempt", stubAttempts{err: fmt.Errorf("x: %w", ports.ErrAttemptNotFound)}, false},
		{"transient error protects", stubAttempts{err: errors.New("db locked")}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, StoreRunningCheck(ctx, c.s)("a"))
		})
	}
}
