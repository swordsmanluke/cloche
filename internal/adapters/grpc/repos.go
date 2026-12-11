package grpc

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// resolvedRepo describes one repository the daemon should extract changes into
// for a given workflow run. Alias of config.ResolvedRepo, the shared
// repo-resolution type also used by the intent-scan collector.
type resolvedRepo = config.ResolvedRepo

// attemptRepoSelection resolves the repos the current attempt's containers hold
// and extract to. An attempt that selected none gets every configured repo.
func (d *DaemonExecutor) attemptRepoSelection(ctx context.Context) (*config.RepoSelection, error) {
	cfg, err := config.Load(d.projectDir)
	if err != nil {
		log.Printf("daemon executor: config.Load(%s): %v — treating as no [[repositories]] declared", d.projectDir, err)
		cfg = nil
	}
	// A failed read is an error: treating it as "nothing selected" would drop
	// the path set, and with it the landing check.
	attempt, err := readAttempt(ctx, d.store, d.attemptID)
	if err != nil {
		return nil, err
	}
	sel, err := cfg.SelectRepositories(d.projectDir, attempt.Repos)
	if err != nil {
		return nil, err
	}
	// The set recorded at creation wins over what the config says now.
	return sel.WithPathSet(attempt.PathSet), nil
}

// readAttempt returns attemptID's record, or an empty one when it has none.
func readAttempt(ctx context.Context, store ports.RunStore, attemptID string) (*domain.Attempt, error) {
	if store == nil || attemptID == "" {
		return &domain.Attempt{}, nil
	}
	attempt, err := store.GetAttempt(ctx, attemptID)
	if errors.Is(err, ports.ErrAttemptNotFound) || (err == nil && attempt == nil) {
		return &domain.Attempt{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading attempt %s: %w", attemptID, err)
	}
	return attempt, nil
}

// rootLandablePaths returns the paths a result of run's project-root repository
// is limited to: the root's entry in the path set recorded on the attempt, or
// nil when the root was delivered whole.
func (s *ClocheServer) rootLandablePaths(ctx context.Context, run *domain.Run) ([]string, error) {
	attempt, err := readAttempt(ctx, s.store, run.AttemptID)
	if err != nil || len(attempt.PathSet) == 0 {
		return nil, err
	}
	cfg, err := config.Load(run.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("loading config to check the run's landable paths: %w", err)
	}
	for _, r := range cfg.ResolveRepositories(run.ProjectDir) {
		if r.SubPath == "" {
			return attempt.PathSet[r.Name], nil
		}
	}
	return nil, nil
}

// checkPathSetAtBase fails when a component path of sel's path set is absent
// at the commit its repository is seeded from, naming the path.
func checkPathSetAtBase(sel *config.RepoSelection, root RepoSeed, children []ChildRepoSeed) error {
	for _, r := range sel.Extract {
		paths := sel.PathSet[r.Name]
		if len(paths) == 0 {
			continue
		}
		sha := root.SHA
		if r.SubPath != "" {
			sha = ""
			for _, c := range children {
				if c.Name == r.Name {
					sha = c.Seed.SHA
				}
			}
		}
		if sha == "" {
			continue
		}
		if missing := config.MissingPathsAt(r.Path, sha, paths); len(missing) > 0 {
			return fmt.Errorf("component path %q does not exist at the base commit %s of repository %q", missing[0], sha[:min(12, len(sha))], r.Name)
		}
	}
	return nil
}

// attemptRepos returns the repos attemptID selected, or nil when it selected
// none or has no record.
func attemptRepos(ctx context.Context, store ports.RunStore, attemptID string) []string {
	if store == nil || attemptID == "" {
		return nil
	}
	attempt, err := store.GetAttempt(ctx, attemptID)
	if err != nil || attempt == nil {
		return nil
	}
	return attempt.Repos
}

// attemptBaseBranch returns the base branch attemptID was started with, or ""
// when it has none or no record. A failed read is an error: treating it as ""
// would seed the run from HEAD.
func attemptBaseBranch(ctx context.Context, store ports.RunStore, attemptID string) (string, error) {
	attempt, err := readAttempt(ctx, store, attemptID)
	if err != nil {
		return "", err
	}
	return attempt.BaseBranch, nil
}
