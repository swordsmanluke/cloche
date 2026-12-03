package features_test

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/drawaketest"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for dra_http_reach.feature (wrapped_cloche-9xy): a DRA
// wake container reaches the daemon's HTTP API through the egress sidecar.
//
// L1 ships the sidecar HTTP forward, CLOCHE_DRA_URL rewriting and the docs
// table row. L2 ships the Docker-backed in-container scenarios (skipped
// without Docker or the DRA image) and the docs Tests mention.

func init() { registerScenarios(initDRAHTTPReachScenarios) }

func initDRAHTTPReachScenarios(ctx *godog.ScenarioContext) {
	// In-container path: a real DRA wake container, egress sidecar and DRA
	// API handler (drawaketest); only the tracker behind the API is fake.
	// Skipped when Docker or the DRA image is unavailable.
	var (
		wake      *drawaketest.Wake
		taskID    string
		cmdOut    string
		cmdCode   int
		probeLine string
	)
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if wake != nil {
			wake.Close()
			wake = nil
		}
		return c, nil
	})
	ctx.Step(`^a DRA wake container for the domain "([^"]*)" with its egress sidecar$`, func(c context.Context, domain string) error {
		if drawaketest.Available() != nil {
			return godog.ErrSkip
		}
		w, err := drawaketest.Start(c, domain, nil)
		if err != nil {
			return err
		}
		wake = w
		return nil
	})
	ctx.Step(`^the daemon has a task labelled "([^"]*)" that is not ready$`, func(label string) error {
		taskID = label + "-1"
		wake.Tracker.Add(taskID, label)
		return nil
	})
	ctx.Step(`^the wake runs "cloche tasks update" on that task adding the "([^"]*)" label$`, func(c context.Context, label string) error {
		var err error
		cmdOut, cmdCode, err = wake.UpdateTask(c, taskID, label)
		return err
	})
	ctx.Step(`^the command succeeds inside the wake container$`, func() error {
		if cmdCode != 0 {
			return fmt.Errorf("cloche tasks update exited %d: %s", cmdCode, cmdOut)
		}
		if s := wake.LastStatus("POST", "/api/dra/tasks/update"); s != 200 {
			return fmt.Errorf("DRA API answered %d, want 200", s)
		}
		return nil
	})
	ctx.Step(`^the daemon's task carries the "([^"]*)" label$`, func(label string) error {
		if !wake.Tracker.HasLabel(taskID, label) {
			return fmt.Errorf("task %s labels %v lack %q", taskID, wake.Tracker.Labels(taskID), label)
		}
		return nil
	})
	ctx.Step(`^the command fails inside the wake container with HTTP (\d+)$`, func(code int) error {
		if cmdCode == 0 {
			return fmt.Errorf("cloche tasks update succeeded, want a refusal: %s", cmdOut)
		}
		if s := wake.LastStatus("POST", "/api/dra/tasks/update"); s != code {
			return fmt.Errorf("DRA API answered %d, want %d (output: %s)", s, code, cmdOut)
		}
		return nil
	})
	ctx.Step(`^the refusal names the DRA domain "([^"]*)"$`, func(domain string) error {
		if !strings.Contains(cmdOut, `"`+domain+`"`) {
			return fmt.Errorf("refusal does not name the domain %q: %s", domain, cmdOut)
		}
		return nil
	})
	ctx.Step(`^the daemon's task does not carry the "([^"]*)" label$`, func(label string) error {
		if wake.Tracker.HasLabel(taskID, label) {
			return fmt.Errorf("task %s carries %q: %v", taskID, label, wake.Tracker.Labels(taskID))
		}
		return nil
	})
	ctx.Step(`^the wake makes a request to a host that is not allowlisted$`, func(c context.Context) error {
		var err error
		probeLine, err = wake.ConnectDisallowed(c)
		return err
	})
	ctx.Step(`^the wake's request is refused by the egress sidecar$`, func() error {
		if !strings.Contains(probeLine, " 403") {
			return fmt.Errorf("egress sidecar answered %q, want 403", probeLine)
		}
		return nil
	})

	// Wake setup: sidecar forwards and CLOCHE_DRA_URL. The daemon's listen
	// addresses reach the docker adapter through CLOCHE_ADDR / CLOCHE_HTTP,
	// as cloched sets them; restore them after each scenario.
	var (
		grpcListen, httpListen string
		sidecar                []string
		draEnv                 []string
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		grpcListen, httpListen, sidecar, draEnv = "0.0.0.0:50051", "", nil, nil
		return c, nil
	})
	ctx.Step(`^the daemon listens for gRPC on port (\d+) and for HTTP on port (\d+)$`, func(grpcPort, httpPort int) error {
		grpcListen, httpListen = fmt.Sprintf("0.0.0.0:%d", grpcPort), fmt.Sprintf("localhost:%d", httpPort)
		return nil
	})
	ctx.Step(`^the daemon listens for gRPC and for HTTP on the same port (\d+)$`, func(port int) error {
		grpcListen, httpListen = fmt.Sprintf("0.0.0.0:%d", port), fmt.Sprintf("127.0.0.1:%d", port)
		return nil
	})
	ctx.Step(`^the daemon's HTTP listen address is configured as "([^"]*)"$`, func(listen string) error {
		httpListen = listen
		return nil
	})
	ctx.Step(`^a DRA wake container is set up$`, func() error {
		restore := setEnvs(map[string]string{"CLOCHE_ADDR": grpcListen, "CLOCHE_HTTP": httpListen})
		defer restore()
		cfg := ports.ContainerConfig{RunID: "wake-1", ProjectDir: "/p", DRA: "games"}
		if err := docker.ApplyProfile(&cfg, "games", map[string]string{"container.profile": "dra"}); err != nil {
			return err
		}
		var err error
		if sidecar, err = docker.EgressArgv(cfg.Locked); err != nil {
			return err
		}
		draEnv = docker.DRAEnvArgs([]byte("secret"), httpListen, cfg)
		return nil
	})
	forwardCount := func(port int) int {
		want := fmt.Sprintf(":%d=host.docker.internal:%d", port, port)
		n := 0
		for i := 0; i+1 < len(sidecar); i++ {
			if sidecar[i] == "--forward" && sidecar[i+1] == want {
				n++
			}
		}
		return n
	}
	ctx.Step(`^the wake's sidecar forwards port (\d+) to the daemon$`, func(port int) error {
		if forwardCount(port) == 0 {
			return fmt.Errorf("sidecar does not forward port %d: %v", port, sidecar)
		}
		return nil
	})
	ctx.Step(`^the wake's sidecar forwards port (\d+) to the daemon exactly once$`, func(port int) error {
		if n := forwardCount(port); n != 1 {
			return fmt.Errorf("sidecar forwards port %d %d times: %v", port, n, sidecar)
		}
		if n := strings.Count(strings.Join(sidecar, " "), "--forward"); n != 1 {
			return fmt.Errorf("sidecar has %d forwards, want 1: %v", n, sidecar)
		}
		return nil
	})
	ctx.Step(`^the wake's CLOCHE_DRA_URL targets "([^"]*)"$`, func(hostPort string) error {
		want := "CLOCHE_DRA_URL=http://" + hostPort
		for _, a := range draEnv {
			if a == want {
				return nil
			}
		}
		return fmt.Errorf("want %s in DRA env, got %v", want, draEnv)
	})

	// Docs.
	var destRow string
	ctx.Step(`^docs/dras\.md is read for the DRA network destinations$`, func() error {
		b, err := os.ReadFile("../docs/dras.md")
		if err != nil {
			return err
		}
		text := string(b)
		i := strings.Index(text, "### Network")
		if i < 0 {
			return fmt.Errorf("docs/dras.md has no Network section")
		}
		text = text[i:]
		if j := strings.Index(text[4:], "\n### "); j >= 0 {
			text = text[:j+4]
		}
		destRow = ""
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "|") && strings.Contains(l, "HTTP API") {
				destRow = l
			}
		}
		return nil
	})
	ctx.Step(`^the destination table has a row for the daemon HTTP API "([^"]*)" as a TCP forward$`, func(path string) error {
		if destRow == "" || !strings.Contains(destRow, path) || !strings.Contains(destRow, "TCP forward") {
			return fmt.Errorf("no destination-table row for the HTTP API %s as a TCP forward (found %q)", path, destRow)
		}
		return nil
	})
	ctx.Step(`^that row says it is used under the DRA credential$`, func() error {
		if !strings.Contains(destRow, "DRA credential") {
			return fmt.Errorf("HTTP API row does not mention the DRA credential: %q", destRow)
		}
		return nil
	})
	var testsSection string
	ctx.Step(`^docs/dras\.md is read for the DRA tests$`, func() error {
		b, err := os.ReadFile("../docs/dras.md")
		if err != nil {
			return err
		}
		text := string(b)
		i := strings.Index(text, "### Tests")
		if i < 0 {
			return fmt.Errorf("docs/dras.md has no Tests section")
		}
		text = text[i:]
		if j := strings.Index(text[4:], "\n#"); j >= 0 {
			text = text[:j+4]
		}
		testsSection = text
		return nil
	})
	ctx.Step(`^the Tests section describes a Docker-backed test of a DRA wake reaching the HTTP API through the sidecar$`, func() error {
		for _, want := range []string{"TestDRAWake_ReachesHTTPAPIThroughSidecar", "HTTP API", "sidecar", "Docker", "403"} {
			if !strings.Contains(testsSection, want) {
				return fmt.Errorf("Tests section does not mention %q:\n%s", want, testsSection)
			}
		}
		return nil
	})
}

// setEnvs sets each variable (an empty value unsets it) and returns a func
// restoring the previous values.
func setEnvs(vars map[string]string) func() {
	type prev struct {
		v  string
		ok bool
	}
	saved := map[string]prev{}
	for k, v := range vars {
		old, ok := os.LookupEnv(k)
		saved[k] = prev{old, ok}
		if v == "" {
			os.Unsetenv(k)
		} else {
			os.Setenv(k, v)
		}
	}
	return func() {
		for k, p := range saved {
			if p.ok {
				os.Setenv(k, p.v)
			} else {
				os.Unsetenv(k)
			}
		}
	}
}
