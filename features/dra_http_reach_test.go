package features_test

import "github.com/cucumber/godog"

// Step definitions for dra_http_reach.feature (wrapped_cloche-9xy): a DRA
// wake container reaches the daemon's HTTP API through the egress sidecar.
//
// L1 ships the sidecar HTTP forward, CLOCHE_DRA_URL rewriting and the docs
// table row. L2 ships the Docker-backed in-container scenarios and the docs
// Tests mention.

func init() { registerScenarios(initDRAHTTPReachScenarios) }

func initDRAHTTPReachScenarios(ctx *godog.ScenarioContext) {
	// In-container path (real container + sidecar + DRA API handler).
	ctx.Step(`^a DRA wake container for the domain "([^"]*)" with its egress sidecar$`, func(domain string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon has a task labelled "([^"]*)" that is not ready$`, func(label string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the wake runs "cloche tasks update" on that task adding the "([^"]*)" label$`, func(label string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the command succeeds inside the wake container$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon's task carries the "([^"]*)" label$`, func(label string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the command fails inside the wake container with HTTP (\d+)$`, func(code int) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the refusal names the DRA domain "([^"]*)"$`, func(domain string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the daemon's task does not carry the "([^"]*)" label$`, func(label string) error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the wake makes a request to a host that is not allowlisted$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the wake's request is refused by the egress sidecar$`, func() error {
		return godog.ErrPending // pending: L2
	})

	// Wake setup: sidecar forwards and CLOCHE_DRA_URL.
	ctx.Step(`^the daemon listens for gRPC on port (\d+) and for HTTP on port (\d+)$`, func(grpcPort, httpPort int) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the daemon listens for gRPC and for HTTP on the same port (\d+)$`, func(port int) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the daemon's HTTP listen address is configured as "([^"]*)"$`, func(listen string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^a DRA wake container is set up$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the wake's sidecar forwards port (\d+) to the daemon$`, func(port int) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the wake's sidecar forwards port (\d+) to the daemon exactly once$`, func(port int) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the wake's CLOCHE_DRA_URL targets "([^"]*)"$`, func(hostPort string) error {
		return godog.ErrPending // pending: L1
	})

	// Docs.
	ctx.Step(`^docs/dras\.md is read for the DRA network destinations$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the destination table has a row for the daemon HTTP API "([^"]*)" as a TCP forward$`, func(path string) error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^that row says it is used under the DRA credential$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^docs/dras\.md is read for the DRA tests$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the Tests section describes a Docker-backed test of a DRA wake reaching the HTTP API through the sidecar$`, func() error {
		return godog.ErrPending // pending: L2
	})
}
