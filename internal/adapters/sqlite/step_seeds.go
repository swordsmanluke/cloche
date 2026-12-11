package sqlite

import (
	"context"
	"database/sql"
	"errors"
)

// SaveStepSeed implements ports.StepSeedStore.
func (s *Store) SaveStepSeed(ctx context.Context, runID, key string, record []byte) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO step_seeds (run_id, key, record) VALUES (?, ?, ?)
		 ON CONFLICT(run_id, key) DO UPDATE SET record = excluded.record`,
		runID, key, string(record))
	return err
}

// GetStepSeed implements ports.StepSeedStore.
func (s *Store) GetStepSeed(ctx context.Context, runID, key string) ([]byte, bool, error) {
	var record string
	err := s.read.QueryRowContext(ctx, `SELECT record FROM step_seeds WHERE run_id = ? AND key = ?`, runID, key).Scan(&record)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return []byte(record), true, nil
}

// CopyStepSeeds implements ports.StepSeedStore.
func (s *Store) CopyStepSeeds(ctx context.Context, fromRunID, toRunID string) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT OR REPLACE INTO step_seeds (run_id, key, record)
		 SELECT ?, key, record FROM step_seeds WHERE run_id = ?`,
		toRunID, fromRunID)
	return err
}
