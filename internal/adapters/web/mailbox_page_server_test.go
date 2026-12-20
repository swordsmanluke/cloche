package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// mailboxServeEnv names the directory TestServeMailboxPage works in.
const mailboxServeEnv = "CLOCHE_MAILBOX_PAGE_DIR"

// TestServeMailboxPage serves the real handler, with an in-memory mail store,
// on a real socket. It writes the base URL to "url" in the directory named by
// CLOCHE_MAILBOX_PAGE_DIR and runs until a file "stop" appears there.
// mailbox-page.test.js starts it and drives the pages in a browser.
func TestServeMailboxPage(t *testing.T) {
	dir := os.Getenv(mailboxServeEnv)
	if dir == "" {
		t.Skip(mailboxServeEnv + " is not set; run by mailbox-page.test.js")
	}
	h := mailHandler(t, inbox())
	srv := httptest.NewServer(h)
	defer srv.Close()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "url"), []byte(srv.URL), 0o644))
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
