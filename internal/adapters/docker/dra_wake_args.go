package docker

import "github.com/swordsmanluke/cloche/internal/ports"

// Exported views of how a DRA wake container is wired, for the feature
// scenarios in features/dra_http_reach_test.go, which run without Docker.

// EgressArgv is the argv the egress sidecar of a locked container runs.
func EgressArgv(lc *ports.LockedConfig) ([]string, error) { return egressCmd(lc) }

// DRAEnvArgs is the "-e KEY=VALUE" docker create flags a DRA wake container
// gets for the daemon's DRA API (CLOCHE_DRA_URL, CLOCHE_DRA_TOKEN,
// CLOCHE_DRA_NAME), given the daemon's HTTP listen address.
func DRAEnvArgs(secret []byte, httpAddr string, cfg ports.ContainerConfig) []string {
	return draEnvArgs(secret, httpAddr, cfg)
}
