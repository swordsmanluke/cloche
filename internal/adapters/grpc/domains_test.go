package grpc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domains"
)

// The daemon's list and clear, over the real store: the contract between the
// CLI and web UI and the database.
func TestRequestedDomains_ListAndClear(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	proj := t.TempDir()
	other := t.TempDir()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetDomainStore(store)
	ctx := context.Background()

	for _, o := range []domains.Observation{
		{Project: proj, Workflow: "dev", Host: "a.example.com"},
		{Project: proj, Workflow: "dev", Host: "a.example.com"},
		{Project: proj, Workflow: "dev", Host: "b.example.com", Decision: domains.Refused},
		{Project: other, Workflow: "dev", Host: "z.example.com"},
	} {
		require.NoError(t, store.ObserveDomain(o))
	}

	resp, err := srv.ListRequestedDomains(ctx, &pb.ListRequestedDomainsRequest{ProjectDir: proj})
	require.NoError(t, err)
	assert.False(t, resp.Recording, "the switch is off")
	require.Len(t, resp.Domains, 2)
	assert.Equal(t, "a.example.com", resp.Domains[0].Host)
	assert.Equal(t, int64(2), resp.Domains[0].Count)
	assert.Equal(t, "refused", resp.Domains[1].Decision)
	assert.NotEmpty(t, resp.Domains[0].FirstSeen)

	require.NoError(t, os.MkdirAll(filepath.Join(proj, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(proj, ".cloche", "config.toml"), []byte("[network]\nrecord_domains = true\n"), 0o644))
	resp, _ = srv.ListRequestedDomains(ctx, &pb.ListRequestedDomainsRequest{ProjectDir: proj})
	assert.True(t, resp.Recording)

	_, err = srv.ClearRequestedDomains(ctx, &pb.ClearRequestedDomainsRequest{ProjectDir: proj})
	require.NoError(t, err)
	resp, _ = srv.ListRequestedDomains(ctx, &pb.ListRequestedDomainsRequest{ProjectDir: proj})
	assert.Empty(t, resp.Domains)
	resp, _ = srv.ListRequestedDomains(ctx, &pb.ListRequestedDomainsRequest{ProjectDir: other})
	assert.Len(t, resp.Domains, 1)
}
