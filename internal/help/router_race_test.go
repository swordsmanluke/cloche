package help_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/help"
)

// hookStore runs afterAppend once, right after the first message is persisted,
// to act inside the window where an ask is visible but not yet blocking.
type hookStore struct {
	*sqlite.Store
	afterAppend func(threadID string)
}

func (s *hookStore) AppendMessage(ctx context.Context, msg *domain.HelpMessage) error {
	err := s.Store.AppendMessage(ctx, msg)
	if hook := s.afterAppend; hook != nil {
		s.afterAppend = nil
		hook(msg.ThreadID)
	}
	return err
}

func TestRouter_AskIsOpenAsSoonAsItIsVisible(t *testing.T) {
	sqliteStore, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { sqliteStore.Close() })
	store := &hookStore{Store: sqliteStore}
	router := help.NewRouter(store, time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	store.afterAppend = func(threadID string) {
		_, err := router.Ask(ctx, help.AskParams{
			RunID: "run-1", Channel: "cloche", Question: "Second question?",
		})
		assert.ErrorContains(t, err, "already has an open ask")
		assert.NoError(t, router.Reply(ctx, threadID, "early answer", "cli"))
	}

	res, err := router.Ask(ctx, help.AskParams{
		RunID: "run-1", Channel: "cloche", Question: "First question?",
	})
	require.NoError(t, err)
	assert.Equal(t, "early answer", res.Answer)

	thread, _, err := router.GetThread(ctx, res.ThreadID)
	require.NoError(t, err)
	assert.Equal(t, domain.ThreadStateAwaitingAgent, thread.State)
}
