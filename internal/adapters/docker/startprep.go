package docker

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// hostPrep is the part of a start that happens on the host and needs no
// container: the copy filter, the staged overrides with their manifest, and the
// staged auth files. A locked start does it while its egress is being set up.
type hostPrep struct {
	patterns     []ignorePattern
	seedFilter   PathFilter // nil when the workspace is not seeded
	overridesDir string     // staged .cloche/overrides; "" without a project dir
	manifest     overridesManifest
	authDir      string // staged ~/.claude auth files; "" when there is no home
}

// remove deletes the staging directories. Safe on a nil or partial prep.
func (p *hostPrep) remove() {
	if p == nil {
		return
	}
	for _, d := range []string{p.overridesDir, p.authDir} {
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
		if p.seedFilter, err = SeedFilter(cfg); err != nil {
			return nil, err
		}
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
		if p.manifest, err = buildOverridesManifest(p.overridesDir); err != nil {
			return nil, fmt.Errorf("writing overrides manifest: %w", err)
		}
	}
	p.authDir = stageAuthFiles(cfg.Interactive, label)
	return p, nil
}

// stageAuthFiles copies the auth-relevant files of ~/.claude (not the whole
// directory, which holds large history, session and debug data) into a temp
// dir, so one docker cp also creates the target directory. Best effort: a
// failure is logged, not returned, and "" means nothing was staged.
func stageAuthFiles(interactive bool, label string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Printf("runtime.Start: no auth files for %s: %v", label, err)
		return ""
	}
	dir, err := os.MkdirTemp("", "cloche-auth")
	if err != nil {
		log.Printf("runtime.Start: no auth files for %s: %v", label, err)
		return ""
	}
	// Autonomous runs get credentials plus the auth/env keys of settings.json
	// only (see filterAgentSettings); settings.local.json is host permissions
	// and is not copied. Interactive consoles get all three files unchanged.
	for _, name := range []string{".credentials.json", "settings.json", "settings.local.json"} {
		data, err := os.ReadFile(filepath.Join(home, ".claude", name))
		if err != nil {
			continue
		}
		if !interactive {
			if name == "settings.local.json" {
				continue
			}
			if name == "settings.json" {
				var kept []string
				data, kept = filterAgentSettings(data)
				log.Printf("runtime.Start: settings.json for %s reduced to auth keys %v (autonomous run)", label, kept)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			log.Printf("runtime.Start: staging %s for %s: %v", name, label, err)
		}
	}
	return dir
}

// prepareWithEgress sets up a locked start's egress sidecar and network while
// the host side of the start is prepared. docker create needs the sidecar's
// address, so both finish before it. The egress goroutine is always joined, so
// on a failure Runtime.Start's teardown sees everything it created; nothing is
// created or started after a failure of either half.
func prepareWithEgress(ctx context.Context, cfg ports.ContainerConfig, seeded bool, containerName string) (network, ip string, prep *hostPrep, err error) {
	egressDone := make(chan error, 1)
	go func() {
		var err error
		network, ip, err = startEgress(ctx, containerName, cfg.Image, cfg.Locked)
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
