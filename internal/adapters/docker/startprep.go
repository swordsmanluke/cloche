package docker

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// egressInfo is a locked container's own egress sidecar address. Each start
// creates its own network and sidecar (named from the container name), so two
// DRAs never share either (G8).
type egressInfo struct{ network, ip string }

// startEgressFn creates a locked container's egress sidecar and internal
// network. A variable so tests can observe concurrency and inject failures.
var startEgressFn = startEgress

// prepareArchiveFn does the host-side archive prep. A variable for the same reason.
var prepareArchiveFn = prepareStartArchiveInput

// prepareStart runs the host-side archive prep (ignore rules, staged
// overrides, manifest, auth) and, for a locked container, creates its egress
// sidecar and network at the same time. docker create needs the sidecar
// address, so both finish before it. If either fails the start fails closed:
// the other's output is discarded and a created sidecar/network is torn down.
// cleanup removes the staged overrides directory.
func (r *Runtime) prepareStart(ctx context.Context, cfg ports.ContainerConfig, containerName string) (startArchiveInput, egressInfo, func(), error) {
	return prepareStartWith(ctx, cfg, containerName, startEgressFn, prepareArchiveFn)
}

type egressFunc = func(ctx context.Context, containerName, image string, lc *ports.LockedConfig) (network, ip string, err error)
type prepFunc = func(cfg ports.ContainerConfig, label string) (startArchiveInput, func(), error)

func prepareStartWith(ctx context.Context, cfg ports.ContainerConfig, containerName string, startEgressFn egressFunc, prepareArchiveFn prepFunc) (in startArchiveInput, eg egressInfo, cleanup func(), err error) {
	cleanup = func() {}
	if cfg.Locked != nil && containerName == "" {
		return in, eg, cleanup, fmt.Errorf("locked container needs a run or attempt id for its name")
	}

	type egressResult struct {
		eg  egressInfo
		err error
	}
	var egressCh chan egressResult
	if cfg.Locked != nil {
		egressCh = make(chan egressResult, 1)
		go func() {
			t := time.Now()
			network, ip, err := startEgressFn(ctx, containerName, cfg.Image, cfg.Locked)
			log.Printf("runtime.Start: egress for %s ready in parallel with archive prep (%.1fs)", containerName, time.Since(t).Seconds())
			egressCh <- egressResult{egressInfo{network, ip}, err}
		}()
	}

	in, stageCleanup, prepErr := prepareArchiveFn(cfg, containerName)

	if egressCh != nil {
		res := <-egressCh // always joined: no goroutine or sidecar outlives a failed start
		if res.err != nil {
			stageCleanup()
			return in, eg, func() {}, fmt.Errorf("starting egress sidecar: %w", res.err)
		}
		eg = res.eg
		if prepErr != nil {
			teardownEgress(context.Background(), eg.network)
		}
	}
	if prepErr != nil {
		stageCleanup()
		return in, eg, func() {}, prepErr
	}
	return in, eg, stageCleanup, nil
}

// prepareStartArchiveInput gathers everything buildStartArchive needs that
// comes from the host: ignore rules, staged overrides and their manifest, and
// auth files. cleanup removes the staging directory.
func prepareStartArchiveInput(cfg ports.ContainerConfig, label string) (startArchiveInput, func(), error) {
	in := startArchiveInput{
		ProjectDir: cfg.ProjectDir,
		ExtraDirs:  cfg.ExtraDirs,
		TaskID:     cfg.TaskID,
		Prompt:     cfg.Prompt,
	}
	cleanup := func() {}
	if cfg.ProjectDir != "" {
		patterns, err := parseClocheignore(cfg.ProjectDir)
		if err != nil {
			return in, cleanup, fmt.Errorf("parsing .clocheignore: %w", err)
		}
		patterns = append(patterns, excludePatterns(cfg.ExcludePaths)...)
		if len(cfg.ExcludePaths) > 0 {
			log.Printf("runtime.Start: leaving unselected repos out of %s: %v", label, cfg.ExcludePaths)
		}
		if len(cfg.CopyOnly) > 0 {
			only, err := copyOnlyPatterns(cfg.ProjectDir, cfg.CopyOnly)
			if err != nil {
				return in, cleanup, fmt.Errorf("limiting project copy: %w", err)
			}
			patterns = append(patterns, only...)
			log.Printf("runtime.Start: limiting copy into %s to: %v", label, cfg.CopyOnly)
		}
		in.Patterns = patterns

		// Apply .cloche/overrides/ on top of the workspace: plain files are
		// copied, *.merge.<ext> files are merged into their targets. Staged
		// on the host first so a bad merge file fails the run before
		// anything reaches the container.
		stageDir, err := os.MkdirTemp("", "cloche-overrides")
		if err != nil {
			return in, cleanup, fmt.Errorf("staging overrides: %w", err)
		}
		cleanup = func() { os.RemoveAll(stageDir) }
		if err := stageOverrides(cfg.ProjectDir, patterns, stageDir); err != nil {
			return in, cleanup, fmt.Errorf("applying .cloche/overrides: %w", err)
		}
		in.StageDir = stageDir
		// Record what the overrides wrote (merged content included) so
		// extraction can keep it out of the result branch. Always written: a
		// missing manifest then reliably means "pre-manifest container".
		manifest, err := buildOverridesManifest(stageDir)
		if err != nil {
			return in, cleanup, fmt.Errorf("writing overrides manifest: %w", err)
		}
		in.Manifest = manifest
	}
	// Only auth-relevant files — not the full ~/.claude directory, which holds
	// large history, session and debug data.
	if home, err := os.UserHomeDir(); err == nil {
		in.AuthFiles = collectAuthFiles(home+"/.claude", cfg.Interactive, label)
		// ~/.claude.json holds UI state interactive sessions need; autonomous
		// runs skip it because it leaks cached rate-limit info between containers.
		if cfg.Interactive {
			if data, err := os.ReadFile(home + "/.claude.json"); err == nil {
				in.ClaudeJSON = data
			}
		}
	}
	return in, cleanup, nil
}

// Seams for the BDD features, which exercise the parallel egress start with
// named fakes instead of a Docker daemon.

// EgressFunc and PrepFunc are the two concurrent halves of a start.
type (
	EgressFunc = egressFunc
	PrepFunc   = prepFunc
)

// PrepareStartVia runs the concurrent egress + archive-prep stage with the
// given halves and returns the sidecar network and IP.
func PrepareStartVia(ctx context.Context, cfg ports.ContainerConfig, containerName string, egress EgressFunc, prep PrepFunc) (network, ip string, err error) {
	_, eg, cleanup, err := prepareStartWith(ctx, cfg, containerName, egress, prep)
	if err != nil {
		return "", "", err
	}
	cleanup()
	return eg.network, eg.ip, nil
}

// EgressNames is the network and sidecar name a container name maps to.
func EgressNames(containerName string) (network, sidecar string) { return egressNames(containerName) }

// LockedNetworkArgs are the docker create args that put a locked container on
// its sidecar's network.
func LockedNetworkArgs(network, ip string) []string { return lockedNetworkArgs(network, ip) }

// PollRunningVia runs the start-up running check with the real schedule for
// settle (true = locked). It returns nil once the container counts as started.
func PollRunningVia(ctx context.Context, inspect func(context.Context, string) (*ports.ContainerStatus, error), settle bool) error {
	a, i := runningPollSchedule(settle)
	err := pollRunning(ctx, inspect, "container", settle, a, i)
	if err == errNotRunningYet {
		return fmt.Errorf("not running within the polling window")
	}
	return err
}

// SettleWindow is the span a locked container is observed for.
func SettleWindow() time.Duration { return time.Duration(settleAttempts-1) * settleInterval }
