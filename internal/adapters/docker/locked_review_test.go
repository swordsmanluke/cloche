package docker

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The daemon port must not yield duplicate/conflicting sidecar listeners, nor
// one on the proxy's own CONNECT port.
func TestLockedConfig_NoDuplicateForwardPorts(t *testing.T) {
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:50051")
	lc := lockedConfig(nil)
	seen := map[string]bool{}
	for _, f := range lc.ForwardAddrs {
		if seen[f] {
			t.Fatalf("duplicate forward %q: sidecar would fail with address already in use", f)
		}
		seen[f] = true
	}
	t.Setenv("CLOCHE_ADDR", "127.0.0.1:3128")
	lc = lockedConfig(nil)
	argv, err := egressCmd(lc)
	require.NoError(t, err)
	for _, f := range lc.ForwardAddrs {
		if f == "host.docker.internal:"+egressProxyPort {
			t.Fatalf("forward on proxy port conflicts with CONNECT listener: %v", argv)
		}
	}
}
