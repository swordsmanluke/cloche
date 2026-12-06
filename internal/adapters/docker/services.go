package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Startup sweep of support services and networks left behind by attempts that
// died with a previous daemon (wrapped_cloche-r02).

// ServiceContainer is a labelled service container as seen by the sweep.
type ServiceContainer struct {
	Name    string
	Attempt string // value of the cloche.attempt label
	Keep    bool   // cloche.keep=true (started with --keep-container)
}

// ServiceNetwork is a labelled per-attempt network as seen by the sweep.
type ServiceNetwork struct {
	Name    string
	Attempt string // value of the cloche.attempt label
}

// sweepDocker is the Docker access the sweep needs. Implementations may live
// outside this package (the BDD fake), hence the exported parameter types.
type sweepDocker interface {
	ListServiceContainers(ctx context.Context) ([]ServiceContainer, error)
	ListNetworks(ctx context.Context) ([]ServiceNetwork, error)
	RemoveContainer(ctx context.Context, name string) error
	// RemoveNetworkIfEmpty removes the network unless a container is attached.
	RemoveNetworkIfEmpty(ctx context.Context, name string) error
}

// cliSweepDocker is the sweepDocker backed by the docker CLI.
type cliSweepDocker struct{}

func (cliSweepDocker) ListServiceContainers(ctx context.Context) ([]ServiceContainer, error) {
	out, err := dockerRun(ctx, "ps", "-a",
		"--filter", "label=cloche.attempt", "--filter", "label=cloche.service",
		"--format", `{{.Names}}|{{.Label "cloche.attempt"}}|{{.Label "cloche.keep"}}`)
	if err != nil {
		return nil, err
	}
	var cs []ServiceContainer
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 3 || f[0] == "" {
			continue
		}
		cs = append(cs, ServiceContainer{Name: f[0], Attempt: f[1], Keep: f[2] == "true"})
	}
	return cs, nil
}

func (cliSweepDocker) ListNetworks(ctx context.Context) ([]ServiceNetwork, error) {
	out, err := dockerRun(ctx, "network", "ls", "--filter", "label=cloche.attempt",
		"--format", `{{.Name}}|{{.Label "cloche.attempt"}}`)
	if err != nil {
		return nil, err
	}
	var ns []ServiceNetwork
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 2 || f[0] == "" {
			continue
		}
		ns = append(ns, ServiceNetwork{Name: f[0], Attempt: f[1]})
	}
	return ns, nil
}

func (cliSweepDocker) RemoveContainer(ctx context.Context, name string) error {
	_, err := dockerRun(ctx, "rm", "-f", name)
	return err
}

// RemoveNetworkIfEmpty leaves a network alone while any container (for
// example a stopped agent container kept for debugging) is attached.
func (cliSweepDocker) RemoveNetworkIfEmpty(ctx context.Context, name string) error {
	out, err := dockerRun(ctx, "network", "inspect", "-f", "{{len .Containers}}", name)
	if err != nil {
		return err
	}
	if out != "0" {
		return nil
	}
	_, err = dockerRun(ctx, "network", "rm", name)
	return err
}

// attemptGetter is the part of the store the running check needs.
type attemptGetter interface {
	GetAttempt(ctx context.Context, id string) (*domain.Attempt, error)
}

// StoreRunningCheck returns the sweep's isRunning predicate backed by the
// store. Call it after FailStaleAttempts so that only genuinely running
// attempts are protected. An unknown attempt is orphaned; any other lookup
// error is treated as running, so a transient failure never removes the
// services of a live attempt.
func StoreRunningCheck(ctx context.Context, store attemptGetter) func(attemptID string) bool {
	return func(attemptID string) bool {
		a, err := store.GetAttempt(ctx, attemptID)
		if errors.Is(err, ports.ErrAttemptNotFound) {
			return false
		}
		if err != nil {
			return true
		}
		return a.Result == domain.AttemptResultRunning
	}
}

// SweepOrphanedServices removes the service containers and networks of
// attempts for which isRunning is false. It returns the number of attempts
// swept.
func SweepOrphanedServices(ctx context.Context, isRunning func(attemptID string) bool) (int, error) {
	return SweepServices(ctx, cliSweepDocker{}, isRunning)
}

// SweepServices is SweepOrphanedServices over an explicit Docker backend.
func SweepServices(ctx context.Context, d sweepDocker, isRunning func(attemptID string) bool) (int, error) {
	containers, err := d.ListServiceContainers(ctx)
	if err != nil {
		return 0, fmt.Errorf("listing service containers: %w", err)
	}
	networks, err := d.ListNetworks(ctx)
	if err != nil {
		return 0, fmt.Errorf("listing service networks: %w", err)
	}

	byAttempt := map[string][]ServiceContainer{}
	for _, c := range containers {
		if c.Attempt != "" {
			byAttempt[c.Attempt] = append(byAttempt[c.Attempt], c)
		}
	}
	netsByAttempt := map[string][]ServiceNetwork{}
	for _, n := range networks {
		if n.Attempt != "" {
			netsByAttempt[n.Attempt] = append(netsByAttempt[n.Attempt], n)
		}
	}
	attemptSet := map[string]bool{}
	for a := range byAttempt {
		attemptSet[a] = true
	}
	for a := range netsByAttempt {
		attemptSet[a] = true
	}
	attempts := make([]string, 0, len(attemptSet))
	for a := range attemptSet {
		attempts = append(attempts, a)
	}
	sort.Strings(attempts)

	var errs []error
	swept := 0
	for _, a := range attempts {
		if isRunning(a) {
			continue
		}
		keep := false
		for _, c := range byAttempt[a] {
			if c.Keep {
				keep = true
			}
		}
		if keep {
			continue
		}
		failed := false
		for _, c := range byAttempt[a] {
			if err := d.RemoveContainer(ctx, c.Name); err != nil {
				errs = append(errs, fmt.Errorf("attempt %s: removing container %s: %w", a, c.Name, err))
				failed = true
			}
		}
		if failed {
			continue // network removal would fail while services are attached
		}
		for _, n := range netsByAttempt[a] {
			if err := d.RemoveNetworkIfEmpty(ctx, n.Name); err != nil {
				errs = append(errs, fmt.Errorf("attempt %s: removing network %s: %w", a, n.Name, err))
			}
		}
		swept++
	}
	return swept, errors.Join(errs...)
}

// ReportServiceSweep prints the startup sweep outcome the way cloched shows
// it: an error is a non-fatal warning, n>0 a one-line summary.
func ReportServiceSweep(w io.Writer, n int, err error) {
	if err != nil {
		fmt.Fprintf(w, "warning: failed to sweep orphaned services: %v\n", err)
	}
	if n > 0 {
		fmt.Fprintf(w, "startup: removed services of %d orphaned attempt(s)\n", n)
	}
}
