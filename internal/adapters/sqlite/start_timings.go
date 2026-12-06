package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func migrateStartTimings(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS container_start_timings (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id  TEXT NOT NULL,
		locked  INTEGER NOT NULL DEFAULT 0,
		phases  TEXT NOT NULL
	)`)
	return err
}

// storedPhase is the JSON form of a domain.PhaseTiming.
type storedPhase struct {
	Phase string `json:"phase"`
	Nanos int64  `json:"nanos"`
}

// SaveStartTimings appends one container start's record to the run.
func (s *Store) SaveStartTimings(ctx context.Context, runID string, t domain.StartTimings) error {
	ph := make([]storedPhase, 0, len(t.Phases))
	for _, p := range t.Phases {
		ph = append(ph, storedPhase{Phase: string(p.Phase), Nanos: int64(p.Duration)})
	}
	b, err := json.Marshal(ph)
	if err != nil {
		return err
	}
	_, err = s.write.ExecContext(ctx,
		`INSERT INTO container_start_timings (run_id, locked, phases) VALUES (?, ?, ?)`,
		runID, t.Locked, string(b))
	return err
}

// StartTimings returns the container start records of a run, oldest first;
// empty for runs recorded before timings existed.
func (s *Store) StartTimings(ctx context.Context, runID string) ([]domain.StartTimings, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT locked, phases FROM container_start_timings WHERE run_id = ? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.StartTimings
	for rows.Next() {
		var locked bool
		var raw string
		if err := rows.Scan(&locked, &raw); err != nil {
			return nil, err
		}
		var ph []storedPhase
		if err := json.Unmarshal([]byte(raw), &ph); err != nil {
			return nil, err
		}
		rec := domain.StartTimings{Locked: locked}
		for _, p := range ph {
			rec.Phases = append(rec.Phases, domain.PhaseTiming{Phase: domain.StartPhase(p.Phase), Duration: time.Duration(p.Nanos)})
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
