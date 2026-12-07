package docker

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

const (
	// labelAttempt marks the service containers and the network of an
	// attempt (cloche.attempt=<attempt id>).
	labelAttempt = "cloche.attempt"
	// labelKeep marks the services of a --keep-container run, which the
	// startup sweep leaves running.
	labelKeep = "cloche.keep"
	// labelService marks a container as a support service and names it.
	labelService = "cloche.service"
	// labelServiceNet is set on agent containers started on an attempt's
	// service network, so Runtime.Remove can drop the network with the last
	// of them (as labelEgressNet does for the DRA egress network).
	labelServiceNet = "cloche.service-network"

	// readyPollInterval is how often a service's ready command runs.
	readyPollInterval = time.Second
	// serviceLogTail is how many lines of a failing service's docker logs go
	// into the run log.
	serviceLogTail = 50
	// serviceSettle is how long a service without a ready command must stay
	// up before it counts as ready, so a container that exits on start is
	// caught.
	serviceSettle = 300 * time.Millisecond
)

// serviceStarter is the pool's real ServiceStarter. It creates the attempt's
// network and starts each service on it with the docker CLI.
type serviceStarter struct {
	ensurer ports.ImageEnsurer // builds or pulls service images; nil = use as-is

	pollInterval time.Duration
	settle       time.Duration

	mu       sync.Mutex
	attempts map[string]*startedAttempt
}

// startedAttempt is what Teardown needs to know about an attempt's Start.
type startedAttempt struct {
	network string
	runLog  func(string)
	// failed is set when Start failed: its failure and log tail are in the
	// run log already, so Teardown does not repeat them.
	failed bool
}

func newServiceStarter(rt ports.ContainerRuntime) *serviceStarter {
	s := &serviceStarter{
		pollInterval: readyPollInterval,
		settle:       serviceSettle,
		attempts:     make(map[string]*startedAttempt),
	}
	s.ensurer, _ = rt.(ports.ImageEnsurer)
	return s
}

// serviceContainerName is the docker name of an attempt's service.
func serviceContainerName(network, service string) string {
	return network + "-" + service
}

// Start creates cfg.Network and starts cfg.Services on it, each with its
// name as network alias, returning once every service is ready. On error
// nothing is torn down here: the pool calls Teardown.
func (s *serviceStarter) Start(ctx context.Context, cfg ports.ContainerConfig, runLog func(string)) error {
	if cfg.Network == "" {
		return fmt.Errorf("no network for the attempt's services")
	}
	st := &startedAttempt{network: cfg.Network, runLog: runLog}
	s.mu.Lock()
	s.attempts[cfg.AttemptID] = st
	s.mu.Unlock()
	err := s.start(ctx, cfg, runLog)
	if err != nil {
		s.mu.Lock()
		st.failed = true
		s.mu.Unlock()
	}
	return err
}

func (s *serviceStarter) start(ctx context.Context, cfg ports.ContainerConfig, runLog func(string)) error {
	attempt, network := cfg.AttemptID, cfg.Network

	// Images first: a failed build or pull leaves nothing running.
	if s.ensurer != nil {
		projectDir := cfg.HostProjectDir
		if projectDir == "" {
			projectDir = cfg.ProjectDir
		}
		for _, svc := range cfg.Services {
			spec, ok := cfg.ServiceImages[svc.Name]
			if !ok {
				continue
			}
			if err := ensureImage(ctx, s.ensurer, projectDir, spec, nil); err != nil {
				return fmt.Errorf("service %s: %w", svc.Name, err)
			}
		}
	}

	if _, err := dockerRun(ctx, "network", "create", "--label", labelAttempt+"="+attempt, network); err != nil {
		// A network left by an earlier Start of this attempt is reused.
		if _, inspectErr := dockerRun(ctx, "network", "inspect", network); inspectErr != nil {
			return fmt.Errorf("creating network %s: %w", network, err)
		}
	}

	for _, svc := range cfg.Services {
		if err := s.runService(ctx, cfg, svc, network); err != nil {
			return s.failed(ctx, runLog, network, svc.Name, err)
		}
	}
	for _, svc := range cfg.Services {
		if err := s.waitReady(ctx, network, svc); err != nil {
			return s.failed(ctx, runLog, network, svc.Name, err)
		}
		runLog(fmt.Sprintf("service %s: ready", svc.Name))
	}
	return nil
}

// runService starts one service container: on the attempt's network under
// its name, with no published ports, mounts or volumes.
func (s *serviceStarter) runService(ctx context.Context, cfg ports.ContainerConfig, svc domain.Service, network string) error {
	image := svc.Image
	if spec, ok := cfg.ServiceImages[svc.Name]; ok && spec.Tag != "" {
		image = spec.Tag
	}
	args := []string{"run", "-d",
		"--name", serviceContainerName(network, svc.Name),
		"--network", network,
		"--network-alias", svc.Name,
		"--label", labelAttempt + "=" + cfg.AttemptID,
		"--label", labelService + "=" + svc.Name,
	}
	if cfg.KeepContainer {
		args = append(args, "--label", labelKeep+"=true")
	}
	keys := make([]string, 0, len(svc.Env))
	for k := range svc.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+svc.Env[k])
	}
	args = append(args, image)
	if _, err := dockerRun(ctx, args...); err != nil {
		return fmt.Errorf("starting: %w", err)
	}
	return nil
}

// serviceRunning reports whether the service container is running.
func serviceRunning(ctx context.Context, name string) (bool, error) {
	out, err := dockerRun(ctx, "inspect", "-f", "{{.State.Running}}", name)
	if err != nil {
		return false, err
	}
	return out == "true", nil
}

// waitReady runs the service's ready command every poll interval until it
// exits 0 or ready_timeout passes. A service without one is ready once it is
// running. A service that exits meanwhile fails at once.
func (s *serviceStarter) waitReady(ctx context.Context, network string, svc domain.Service) error {
	name := serviceContainerName(network, svc.Name)
	timeout := svc.ReadyTimeout
	if timeout <= 0 {
		timeout = domain.DefaultServiceReadyTimeout
	}

	if svc.Ready == "" {
		if err := sleepCtx(ctx, s.settle); err != nil {
			return err
		}
		running, err := serviceRunning(ctx, name)
		if err != nil {
			return err
		}
		if !running {
			return fmt.Errorf("exited right after starting")
		}
		return nil
	}

	deadline := time.Now().Add(timeout)
	probeCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for {
		running, err := serviceRunning(ctx, name)
		if err != nil {
			return err
		}
		if !running {
			return fmt.Errorf("exited before it was ready")
		}
		_, probeErr := dockerRun(probeCtx, "exec", name, "sh", "-c", svc.Ready)
		if probeErr == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("not ready within %s (ready = %q): %v", timeout, svc.Ready, probeErr)
		}
		// The last probe runs at the deadline itself.
		if err := sleepCtx(ctx, min(s.pollInterval, remaining)); err != nil {
			return err
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// failed records a service's start or readiness failure in the run log, with
// the tail of its docker logs, and returns the error for the step.
func (s *serviceStarter) failed(ctx context.Context, runLog func(string), network, service string, err error) error {
	runLog(fmt.Sprintf("service %s: %v", service, err))
	s.logTail(ctx, runLog, network, service)
	return fmt.Errorf("service %s: %w", service, err)
}

// logTail writes the last serviceLogTail lines of the service's docker logs
// to the run log. Best effort: a service that never got a container has none.
func (s *serviceStarter) logTail(ctx context.Context, runLog func(string), network, service string) {
	writeLogTail(context.WithoutCancel(ctx), runLog, service,
		serviceContainerName(network, service), "last %d lines of docker logs follow")
}

func writeLogTail(ctx context.Context, runLog func(string), service, container, headerFmt string) {
	tail := serviceLogLines(ctx, container)
	if tail == nil {
		return
	}
	runLog(fmt.Sprintf("service %s: "+headerFmt, service, serviceLogTail))
	for _, l := range tail {
		runLog(fmt.Sprintf("service %s | %s", service, l))
	}
}

// serviceLogLines returns the container's last serviceLogTail log lines, or
// nil when it has no container or no output.
func serviceLogLines(ctx context.Context, name string) []string {
	cmd := exec.CommandContext(ctx, "docker", "logs", "--tail", fmt.Sprint(serviceLogTail), name)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return nil
	}
	text := strings.TrimRight(out.String(), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// Teardown removes the attempt's service containers and, when no container
// is left on it, its network. A network still holding a kept (stopped) agent
// container stays until Runtime.Remove deletes that container. A service
// that is no longer running (it exited mid-run) gets its log tail written to
// the run log first.
func (s *serviceStarter) Teardown(ctx context.Context, attemptID string) error {
	s.mu.Lock()
	st := s.attempts[attemptID]
	delete(s.attempts, attemptID)
	s.mu.Unlock()

	out, err := dockerRun(ctx, "ps", "-a", "--format", "{{.Names}}",
		"--filter", "label="+labelAttempt+"="+attemptID,
		"--filter", "label="+labelService)
	if err != nil {
		return fmt.Errorf("listing services of attempt %s: %w", attemptID, err)
	}
	var errs []string
	for _, name := range strings.Fields(out) {
		if st != nil && st.runLog != nil && !st.failed {
			if running, err := serviceRunning(ctx, name); err == nil && !running {
				writeLogTail(ctx, st.runLog, strings.TrimPrefix(name, st.network+"-"), name,
					"exited before the attempt ended; last %d lines of docker logs follow")
			}
		}
		if _, err := dockerRun(ctx, "rm", "-f", name); err != nil {
			errs = append(errs, err.Error())
		}
	}
	network := "cloche-" + attemptID
	if st != nil {
		network = st.network
	}
	_ = removeNetworkIfEmpty(ctx, network) // best effort: a missing network is fine
	if len(errs) > 0 {
		return fmt.Errorf("removing services of attempt %s: %s", attemptID, strings.Join(errs, "; "))
	}
	return nil
}

// removeNetworkIfEmpty removes network unless a container (running or kept
// stopped) is still attached. It lists with `ps -a`: `network inspect` only
// shows running containers.
func removeNetworkIfEmpty(ctx context.Context, network string) error {
	out, err := dockerRun(ctx, "ps", "-a", "-q", "--filter", "network="+network)
	if err != nil || out != "" {
		return err
	}
	_, err = dockerRun(ctx, "network", "rm", network)
	return err
}

// serviceNetworkOf returns the service network a container joined (its
// labelServiceNet label), or "" when it has none.
func serviceNetworkOf(ctx context.Context, containerID string) string {
	out, err := dockerRun(ctx, "inspect", "-f",
		fmt.Sprintf(`{{index .Config.Labels %q}}`, labelServiceNet), containerID)
	if err != nil || out == "<no value>" {
		return ""
	}
	return out
}
