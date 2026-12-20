package integration_test

import (
	"os"
	"testing"
)

// TestMain points every cloche, clo and cloche-agent binary the tests run at
// an unreachable daemon address, so none can reach the developer's live daemon.
func TestMain(m *testing.M) {
	os.Setenv("CLOCHE_ADDR", "127.0.0.1:1")
	os.Exit(m.Run())
}
