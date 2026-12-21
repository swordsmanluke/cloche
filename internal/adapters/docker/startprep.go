package docker

import (
	"context"
	"fmt"
	"os"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// hostPrep is the part of a start that happens on the host and needs no
// container: the copy filter and the staged overrides with their manifest. A start with an allowlist does it while its egress is being set up.
type hostPrep struct {
	patterns     []ignorePattern
	seedFilter   PathFilter // nil when the workspace is not seeded
	overridesDir string     // staged .cloche/overrides; "" without a project dir
	manifest     overridesManifest
}

// remove deletes the staging directories. Safe on a nil or partial prep.
func (p *hostPrep) remove() {
	if p == nil {
		return
	}
	for _, d := range []string{p.overridesDir} {
		if d != "" {
			os.RemoveAll(d)
		}
	}
}

// prepareHost stages everything copySmallFiles and the seed need from the host.
// label names the container in logs. On error nothing is left staged.
func prepareHost(cfg ports.ContainerConfig, seeded bool, label string) (_ *hostPrep, err error) {
	p := &hostPrep{}
	defer func() {
		if err != nil {
			p.remove()
		}
	}()
	if seeded {
		if p.patterns, err = projectPatterns(cfg, label); err != nil {
			return nil, err
		}
		p.seedFilter = SeedFilter(cfg)
	}
	if cfg.ProjectDir != "" {
		// Apply .cloche/overrides/ on top of the workspace: plain files are
		// copied, *.merge.<ext> files are merged into their targets. Staged
		// on the host first so a bad merge file fails the run before
		// anything reaches the container.
		if p.overridesDir, err = os.MkdirTemp("", "cloche-overrides"); err != nil {
			return nil, fmt.Errorf("staging overrides: %w", err)
		}
		if err = stageOverrides(cfg.ProjectDir, p.patterns, p.overridesDir); err != nil {
			return nil, fmt.Errorf("applying .cloche/overrides: %w", err)
		}
		if err = stageUserFiles(cfg.ProjectDir, config.UserDir(cfg.ProjectDir), p.overridesDir); err != nil {
			return nil, fmt.Errorf("staging user override files: %w", err)
		}
		if p.manifest, err = buildOverridesManifest(p.overridesDir); err != nil {
			return nil, fmt.Errorf("writing overrides manifest: %w", err)
		}
	}
	return p, nil
}

// prepareWithEgress sets up a start's egress sidecar and network while
// the host side of the start is prepared. docker create needs the sidecar's
// address, so both finish before it. The egress goroutine is always joined, so
// on a failure Runtime.Start's teardown sees everything it created; nothing is
// created or started after a failure of either half.
func prepareWithEgress(ctx context.Context, cfg ports.ContainerConfig, seeded bool, containerName string) (network, ip string, prep *hostPrep, err error) {
	egressDone := make(chan error, 1)
	go func() {
		var err error
		network, ip, err = startEgress(ctx, containerName, cfg.Image, cfg.Egress)
		egressDone <- err
	}()
	prep, prepErr := prepareHost(cfg, seeded, containerName)
	if err := <-egressDone; err != nil {
		prep.remove()
		return "", "", nil, fmt.Errorf("starting egress sidecar: %w", err)
	}
	if prepErr != nil {
		return "", "", nil, prepErr
	}
	return network, ip, prep, nil
}
