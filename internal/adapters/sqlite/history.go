package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

var (
	_ ports.HistoryStore    = (*Store)(nil)
	_ ports.HistoryRecorder = (*Store)(nil)
)

// A sample is one history_samples row (the machine) plus one history_projects
// row per project. Times are unix milliseconds; waits are comma-separated
// milliseconds. history_meta's single row says when collection started.
func migrateHistory(db *sql.DB) error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS history_samples (
			at     INTEGER PRIMARY KEY,
			disk   REAL NOT NULL,
			cpu    REAL NOT NULL,
			memory REAL NOT NULL,
			load   REAL NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS history_projects (
			at          INTEGER NOT NULL,
			project_dir TEXT NOT NULL,
			slots_busy  INTEGER NOT NULL,
			slot_limit  INTEGER NOT NULL,
			queued      INTEGER NOT NULL,
			waits       TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (at, project_dir)
		) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS history_meta (
			id               INTEGER PRIMARY KEY CHECK (id = 1),
			collecting_since INTEGER NOT NULL
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("history migration: %w", err)
		}
	}
	// poll_waiting came later: a database from before it reads 0.
	if _, err := db.Exec(`ALTER TABLE history_projects ADD COLUMN poll_waiting INTEGER NOT NULL DEFAULT 0`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		return fmt.Errorf("history migration: %w", err)
	}
	return nil
}

// diskUnknownStored is how an unknown disk reading is stored: the disk column
// is NOT NULL, and no real percentage is negative.
const diskUnknownStored = -1

// StartCollecting records when collection started; later calls keep the first.
func (s *Store) StartCollecting(ctx context.Context, at time.Time) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT OR IGNORE INTO history_meta (id, collecting_since) VALUES (1, ?)`, at.UnixMilli())
	return err
}

// CollectingSince is zero when collection never started.
func (s *Store) CollectingSince(ctx context.Context) (time.Time, error) {
	var ms int64
	err := s.read.QueryRowContext(ctx, `SELECT collecting_since FROM history_meta WHERE id = 1`).Scan(&ms)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(ms), nil
}

// SaveSample stores one sample.
func (s *Store) SaveSample(ctx context.Context, sample domain.HistorySample) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	at := sample.At.UnixMilli()
	h := sample.Host
	if h.DiskUnknown {
		h.DiskPercent = diskUnknownStored
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO history_samples (at, disk, cpu, memory, load) VALUES (?, ?, ?, ?, ?)`,
		at, h.DiskPercent, h.CPUPercent, h.MemoryPercent, h.Load); err != nil {
		return err
	}
	for _, p := range sample.Projects {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO history_projects (at, project_dir, slots_busy, slot_limit, queued, poll_waiting, waits)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			at, p.ProjectDir, p.SlotsBusy, p.SlotLimit, p.Queued, p.PollWaiting, encodeWaits(p.Waits)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteSamplesBefore drops the samples taken before t.
func (s *Store) DeleteSamplesBefore(ctx context.Context, t time.Time) error {
	for _, table := range []string{"history_samples", "history_projects"} {
		if _, err := s.write.ExecContext(ctx, `DELETE FROM `+table+` WHERE at < ?`, t.UnixMilli()); err != nil {
			return fmt.Errorf("pruning %s: %w", table, err)
		}
	}
	return nil
}

// Samples returns the samples taken in [from, to), oldest first.
func (s *Store) Samples(ctx context.Context, from, to time.Time) ([]domain.HistorySample, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT at, disk, cpu, memory, load FROM history_samples WHERE at >= ? AND at < ? ORDER BY at`,
		from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.HistorySample
	var times []int64 // each sample's at, to match the project rows
	for rows.Next() {
		var at int64
		var h domain.HostSample
		if err := rows.Scan(&at, &h.DiskPercent, &h.CPUPercent, &h.MemoryPercent, &h.Load); err != nil {
			return nil, err
		}
		if h.DiskPercent < 0 { // diskUnknownStored, or a negative reading stored before it existed
			h.DiskPercent, h.DiskUnknown = 0, true
		}
		times = append(times, at)
		out = append(out, domain.HistorySample{At: time.UnixMilli(at), Host: h})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	projects, err := s.read.QueryContext(ctx,
		`SELECT at, project_dir, slots_busy, slot_limit, queued, poll_waiting, waits FROM history_projects
		 WHERE at >= ? AND at < ? ORDER BY at, project_dir`,
		from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer projects.Close()
	i := 0
	for projects.Next() {
		var at int64
		var p domain.ProjectSample
		var waits string
		if err := projects.Scan(&at, &p.ProjectDir, &p.SlotsBusy, &p.SlotLimit, &p.Queued, &p.PollWaiting, &waits); err != nil {
			return nil, err
		}
		for i < len(times) && times[i] < at {
			i++
		}
		// A sample saved between the two queries has no host row here yet.
		if i == len(times) || times[i] != at {
			continue
		}
		if p.Waits, err = decodeWaits(waits); err != nil {
			return nil, err
		}
		out[i].Projects = append(out[i].Projects, p)
	}
	return out, projects.Err()
}

func encodeWaits(waits []time.Duration) string {
	parts := make([]string, len(waits))
	for i, w := range waits {
		parts[i] = strconv.FormatInt(w.Milliseconds(), 10)
	}
	return strings.Join(parts, ",")
}

func decodeWaits(s string) ([]time.Duration, error) {
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]time.Duration, len(parts))
	for i, p := range parts {
		ms, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("stored slot wait %q: %w", p, err)
		}
		out[i] = time.Duration(ms) * time.Millisecond
	}
	return out, nil
}
