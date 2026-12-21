package sqlite

import (
	"database/sql"
	"time"

	"github.com/swordsmanluke/cloche/internal/domains"
)

// The domains-requested record: one row per project, workflow, host and
// decision. These columns are all there is; a test pins the list so that no
// column for a URL, path, query or address can be added unnoticed.
func migrateDomains(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS requested_domains (
		project    TEXT NOT NULL,
		workflow   TEXT NOT NULL,
		host       TEXT NOT NULL,
		decision   TEXT NOT NULL DEFAULT '',
		first_seen TEXT NOT NULL,
		last_seen  TEXT NOT NULL,
		count      INTEGER NOT NULL,
		PRIMARY KEY (project, workflow, host, decision)
	)`)
	return err
}

var _ domains.Store = (*Store)(nil)

// ObserveDomain counts one request for a host.
func (s *Store) ObserveDomain(o domains.Observation) error {
	now := time.Now
	if s.domainNow != nil {
		now = s.domainNow
	}
	at := formatTime(now().UTC())
	_, err := s.write.Exec(`INSERT INTO requested_domains (project, workflow, host, decision, first_seen, last_seen, count)
		VALUES (?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (project, workflow, host, decision) DO UPDATE SET last_seen = excluded.last_seen, count = count + 1`,
		o.Project, o.Workflow, o.Host, string(o.Decision), at, at)
	return err
}

// ListDomains returns a project's rows ordered by host, workflow, decision.
func (s *Store) ListDomains(project string) ([]domains.Row, error) {
	rows, err := s.read.Query(`SELECT project, workflow, host, decision, first_seen, last_seen, count
		FROM requested_domains WHERE project = ? ORDER BY host, workflow, decision`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domains.Row
	for rows.Next() {
		var r domains.Row
		var dec, first, last string
		if err := rows.Scan(&r.Project, &r.Workflow, &r.Host, &dec, &first, &last, &r.Count); err != nil {
			return nil, err
		}
		r.Decision, r.FirstSeen, r.LastSeen = domains.Decision(dec), parseTime(first), parseTime(last)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ClearDomains deletes a project's rows, and no one else's.
func (s *Store) ClearDomains(project string) error {
	_, err := s.write.Exec(`DELETE FROM requested_domains WHERE project = ?`, project)
	return err
}
