package sqlite

import (
	"context"
	"fmt"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// finishedRunsWhere is the set ListDoneRunsByProject returns, across projects.
const finishedRunsWhere = `COALESCE(parent_run_id, '') = ''
	  AND workflow_name != 'list-tasks'
	  AND state IN ('succeeded', 'failed', 'cancelled')
	  AND COALESCE(completed_at, '') != ''`

// completedMsExpr is completed_at as unix milliseconds. Stored values are
// RFC3339Nano text whose fractional part is trimmed, so comparing the text
// would misorder runs; SQLite's julianday parses every stored form.
const completedMsExpr = `CAST(ROUND((julianday(completed_at) - 2440587.5) * 86400000) AS INTEGER)`

// ListFinishedRuns implements ports.FinishedRunStore.
func (s *Store) ListFinishedRuns(ctx context.Context, q ports.FinishedRunQuery) ([]*domain.Run, error) {
	query := `SELECT ` + runSelectCols + ` FROM runs WHERE ` + finishedRunsWhere
	var args []interface{}
	if q.FailedOnly {
		query += ` AND state = 'failed'`
	}
	if q.ProjectDir != "" {
		query += ` AND project_dir = ?`
		args = append(args, q.ProjectDir)
	}
	if q.BeforeMs != 0 {
		query += ` AND (` + completedMsExpr + ` < ? OR (` + completedMsExpr + ` = ? AND id < ?))`
		args = append(args, q.BeforeMs, q.BeforeMs, q.BeforeID)
	}
	query += ` ORDER BY ` + completedMsExpr + ` DESC, id DESC`
	if q.Limit > 0 {
		query += fmt.Sprintf(` LIMIT %d`, q.Limit)
	}
	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// CountFinishedSince implements ports.FinishedRunStore.
func (s *Store) CountFinishedSince(ctx context.Context, sinceMs int64, projectDir string) (finished, failed int, err error) {
	query := `SELECT COUNT(*), COALESCE(SUM(CASE WHEN state = 'failed' THEN 1 ELSE 0 END), 0)
		 FROM runs WHERE ` + finishedRunsWhere + ` AND ` + completedMsExpr + ` > ?`
	args := []interface{}{sinceMs}
	if projectDir != "" {
		query += ` AND project_dir = ?`
		args = append(args, projectDir)
	}
	err = s.read.QueryRowContext(ctx, query, args...).Scan(&finished, &failed)
	return finished, failed, err
}
