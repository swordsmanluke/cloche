package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// migrateRegisteredProjects creates the table of projects registered by
// `cloche init`. ListProjects unions it with the projects that have runs, so
// existing databases need no backfill.
func migrateRegisteredProjects(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS registered_projects (
		project_dir TEXT PRIMARY KEY
	)`); err != nil {
		return fmt.Errorf("registered_projects migration: %w", err)
	}
	return nil
}

// RegisterProject implements ports.ProjectRegistrar. It is idempotent, and
// ignores empty paths and linked-worktree paths, which are never projects.
func (s *Store) RegisterProject(ctx context.Context, projectDir string) error {
	if projectDir == "" || strings.Contains(projectDir, "/.gitworktrees/") {
		return nil
	}
	_, err := s.write.ExecContext(ctx,
		`INSERT OR IGNORE INTO registered_projects (project_dir) VALUES (?)`, projectDir)
	return err
}
