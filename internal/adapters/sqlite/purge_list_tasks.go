package sqlite

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
)

// purgeListTasksMigrationID gates the one-off list-tasks cleanup in
// _migrations. It is written only once the delete and the vacuum both
// finished, so an interrupted sweep resumes on the next daemon start.
const purgeListTasksMigrationID = "purge-list-tasks-runs-v1"

// DefaultPurgeListTasksBatch is how many runs one delete transaction removes.
const DefaultPurgeListTasksBatch = 200

// PurgeListTasksResult reports what PurgeListTasksRuns did.
type PurgeListTasksResult struct {
	// Skipped is true when the one-off cleanup already completed earlier.
	Skipped bool
	// Deleted counts the rows removed per table.
	Deleted map[string]int64
	// Vacuumed is true when the file was rebuilt to give the space back.
	Vacuumed bool
}

// Total returns the number of rows deleted across all tables.
func (r PurgeListTasksResult) Total() int64 {
	var n int64
	for _, c := range r.Deleted {
		n += c
	}
	return n
}

// PurgeListTasksRuns is the one-off cleanup for the list-tasks poll history
// written before polls became silent (wrapped_cloche-xa0): it deletes every
// succeeded list-tasks run together with the rows that hang off it, then
// VACUUMs so the file shrinks.
//
// Failed list-tasks runs are KEPT — a failed poll is meant to stay visible.
//
// It runs from the daemon at startup (see cmd/cloched) rather than as a
// migration inside migrate(), so opening the store stays fast on a large db.
// Deletes go in batches of `batch` runs, one short transaction each, with the
// write connection released in between so the daemon's own writes interleave.
// The final VACUUM is the one long write lock; it only happens once, and only
// when the delete left free pages behind.
//
// Idempotent: once complete it is recorded in _migrations and later calls
// return Skipped; if interrupted it is safe to call again.
func (s *Store) PurgeListTasksRuns(ctx context.Context, batch int) (PurgeListTasksResult, error) {
	res := PurgeListTasksResult{Deleted: map[string]int64{}}
	if batch <= 0 {
		batch = DefaultPurgeListTasksBatch
	}

	var done int
	if err := s.write.QueryRowContext(ctx, `SELECT COUNT(*) FROM _migrations WHERE id = ?`, purgeListTasksMigrationID).Scan(&done); err != nil {
		return res, err
	}
	if done > 0 {
		res.Skipped = true
		return res, nil
	}

	// Activity entries carry no run id; the workflow name is the link.
	// Only the poll-succeeded runs wrote activity (failures were not
	// distinguished), so all list-tasks entries go with them.
	if r, err := s.write.ExecContext(ctx, `DELETE FROM activity_log WHERE workflow = 'list-tasks'`); err != nil {
		return res, fmt.Errorf("deleting list-tasks activity: %w", err)
	} else if n, _ := r.RowsAffected(); n > 0 {
		res.Deleted["activity_log"] += n
	}

	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		n, err := s.purgeListTasksBatch(ctx, batch, res.Deleted)
		if err != nil {
			return res, err
		}
		if n < batch {
			break
		}
		time.Sleep(10 * time.Millisecond) // let the daemon's own writers in
	}

	vacuumed, err := s.reclaimFreePages(ctx)
	if err != nil {
		return res, fmt.Errorf("vacuum after list-tasks cleanup: %w", err)
	}
	res.Vacuumed = vacuumed

	if _, err := s.write.ExecContext(ctx, `INSERT OR IGNORE INTO _migrations (id, applied_at) VALUES (?, ?)`,
		purgeListTasksMigrationID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return res, err
	}
	return res, nil
}

// purgeListTasksBatch deletes up to limit succeeded list-tasks runs and all
// their dependents in one transaction, adding per-table counts to into. It
// returns how many runs it deleted.
func (s *Store) purgeListTasksBatch(ctx context.Context, limit int, into map[string]int64) (int, error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM runs WHERE workflow_name = 'list-tasks' AND state = 'succeeded' LIMIT ?`, limit)
	if err != nil {
		return 0, err
	}
	var ids []any
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	in := `(` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `)`
	threads := `(SELECT id FROM help_threads WHERE run_id IN ` + in + `)`

	stmts := []struct{ table, sql string }{
		{"help_messages", `DELETE FROM help_messages WHERE thread_id IN ` + threads},
		{"help_bindings", `DELETE FROM help_bindings WHERE thread_id IN ` + threads},
		{"help_threads", `DELETE FROM help_threads WHERE run_id IN ` + in},
		{"step_executions", `DELETE FROM step_executions WHERE run_id IN ` + in},
		{"step_inputs", `DELETE FROM step_inputs WHERE run_id IN ` + in},
		{"log_files", `DELETE FROM log_files WHERE run_id IN ` + in},
		{"step_polls", `DELETE FROM step_polls WHERE run_id IN ` + in},
		{"merge_queue", `DELETE FROM merge_queue WHERE run_id IN ` + in},
		{"context_kv", `DELETE FROM context_kv WHERE run_id IN ` + in},
		{"runs", `DELETE FROM runs WHERE id IN ` + in},
	}
	for _, st := range stmts {
		if ok, err := tableExists(ctx, tx, st.table); err != nil {
			return 0, err
		} else if !ok {
			continue
		}
		args := ids
		if strings.Count(st.sql, "?") != len(ids) {
			return 0, fmt.Errorf("purge statement for %s has wrong placeholder count", st.table)
		}
		r, err := tx.ExecContext(ctx, st.sql, args...)
		if err != nil {
			return 0, fmt.Errorf("deleting %s: %w", st.table, err)
		}
		if n, _ := r.RowsAffected(); n > 0 {
			into[st.table] += n
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// reclaimFreePages gives free pages back to the filesystem: an incremental
// vacuum when auto_vacuum=INCREMENTAL is set, a full VACUUM otherwise. It
// does nothing when there are no free pages.
func (s *Store) reclaimFreePages(ctx context.Context) (bool, error) {
	var free, autoVacuum int
	if err := s.write.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
		return false, err
	}
	if free == 0 {
		return false, nil
	}
	if err := s.write.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
		return false, err
	}
	if autoVacuum == 2 { // INCREMENTAL
		if _, err := s.write.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
			return false, err
		}
	} else if _, err := s.write.ExecContext(ctx, `VACUUM`); err != nil {
		return false, err
	}
	// In WAL mode the vacuumed file lands in the WAL first; fold it back so
	// the main file (and the WAL) actually shrink. Best effort: a busy
	// reader just defers it to the next automatic checkpoint.
	_, _ = s.write.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return true, nil
}

// RunPurgeListTasksRuns runs the one-off cleanup for the daemon, logging the
// outcome. Intended as a background goroutine at startup.
func (s *Store) RunPurgeListTasksRuns(ctx context.Context) {
	res, err := s.PurgeListTasksRuns(ctx, 0)
	switch {
	case err != nil:
		log.Printf("list-tasks cleanup: %v (will retry on next start)", err)
	case res.Skipped:
	default:
		log.Printf("list-tasks cleanup: deleted %d rows %v, vacuumed=%v", res.Total(), res.Deleted, res.Vacuumed)
	}
}
