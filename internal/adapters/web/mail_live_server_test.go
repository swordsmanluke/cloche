package web

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// mailLiveServeEnv names the directory TestServeMailLive works in.
const mailLiveServeEnv = "CLOCHE_MAIL_LIVE_DIR"

// TestServeMailLive serves the real handler over the real mail store (the one
// the daemon uses, so the event stream is the real one) on a real socket, with
// a mailbox "ops" holding one message. It writes the base URL to "url" in the
// directory named by CLOCHE_MAIL_LIVE_DIR. Whenever a file "send" appears
// there it sends a message to @ops with the file's content as subject, as the
// CLI or a step would, and removes the file; a file "reply" makes it reply to
// that first message with the file's content. It runs until a file "stop"
// appears. mail-live-push.test.js starts it and watches the pages in a browser.
func TestServeMailLive(t *testing.T) {
	dir := os.Getenv(mailLiveServeEnv)
	if dir == "" {
		t.Skip(mailLiveServeEnv + " is not set; run by mail-live-push.test.js")
	}
	h, store := setupHandler(t)
	WithMailSource(store)(h)
	ctx := context.Background()
	require.NoError(t, store.CreateMailbox(ctx, domain.Mailbox{Name: "ops", Type: domain.MailboxGeneral, Addresses: []string{"@ops"}}))
	first, err := store.SendMessage(ctx, "@ops", domain.Sender{Human: "ann"}, "first message", "body", true, nil)
	require.NoError(t, err)

	srv := httptest.NewServer(h)
	defer srv.Close()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "url"), []byte(srv.URL), 0o644))
	send, reply := filepath.Join(dir, "send"), filepath.Join(dir, "reply")
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
		if subject, err := os.ReadFile(send); err == nil {
			require.NoError(t, os.Remove(send))
			_, err := store.SendMessage(ctx, "@ops", domain.Sender{Human: "ann"}, strings.TrimSpace(string(subject)), "body", false, nil)
			require.NoError(t, err)
		}
		if body, err := os.ReadFile(reply); err == nil {
			require.NoError(t, os.Remove(reply))
			_, err := store.ReplyToMessage(ctx, first.ID, domain.Sender{Human: "bob"}, "", strings.TrimSpace(string(body)), false)
			require.NoError(t, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
