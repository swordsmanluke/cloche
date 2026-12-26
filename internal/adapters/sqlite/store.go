package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/swordsmanluke/cloche/internal/activitylog"
	"github.com/swordsmanluke/cloche/internal/builtin"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	_ "modernc.org/sqlite"
)

// readPoolSize is the number of concurrent connections in the read pool.
// WAL mode allows this many readers to proceed in parallel with each other
// and with the single writer, instead of every Get/List/Query call queuing
// behind whichever request currently holds the one connection.
const readPoolSize = 8

// memoryDBSeq disambiguates successive ":memory:" DSNs within one process
// (e.g. one per test) so they don't share a single named in-memory database.
var memoryDBSeq atomic.Int64

type Store struct {
	// write is the single connection used for all mutations and
	// migrations, serializing Go-side writes so SQLite never sees
	// concurrent writers (WAL + busy_timeout as defense-in-depth).
	write *sql.DB
	// read is a pool of read-only connections used by all Get/List/Query
	// methods. WAL semantics mean reads never block behind the writer.
	read *sql.DB

	// inFlightMu guards inFlight, the ephemeral (non-persisted) streaming
	// usage cache — see StreamingUsageTracker.
	inFlightMu sync.Mutex
	inFlight   map[inFlightUsageKey]inFlightUsageEntry

	// mailNow and mailNewID are the mail store's clock and id generator;
	// nil means time.Now and random ids. Tests may set them.
	mailNow func() time.Time
	// domainNow is the clock of the domains-requested record; nil means time.Now.
	domainNow func() time.Time
	mailNewID func() string
	// mailRand is the entropy source of task addresses; nil means crypto/rand.
	mailRand io.Reader

	// mailSubMu guards mailSubs, the subscribers told when mail state
	// changes (SubscribeMail).
	mailSubMu sync.Mutex
	mailSubs  map[chan struct{}]struct{}
}

// inFlightUsageKey identifies a single running step's streaming usage entry.
type inFlightUsageKey struct {
	runID    string
	stepName string
}

// inFlightUsageEntry is the running usage total tracked for a step that
// hasn't completed yet (see StreamingUsageTracker).
type inFlightUsageEntry struct {
	projectDir   string
	agentName    string
	inputTokens  int64
	outputTokens int64
	startedAt    time.Time
}

func NewStore(dsn string) (*Store, error) {
	base := memoryAwareDSN(dsn)

	write, err := sql.Open("sqlite", withPragmas(base, "busy_timeout(5000)", "journal_mode(WAL)"))
	if err != nil {
		return nil, fmt.Errorf("opening sqlite (write): %w", err)
	}
	write.SetMaxOpenConns(1)

	read, err := sql.Open("sqlite", withPragmas(base, "busy_timeout(5000)", "query_only(1)"))
	if err != nil {
		write.Close()
		return nil, fmt.Errorf("opening sqlite (read): %w", err)
	}
	read.SetMaxOpenConns(readPoolSize)

	return newStore(write, read)
}

// memoryAwareDSN rewrites a literal ":memory:" DSN into a uniquely-named,
// shared-cache in-memory database. Without this, the write pool and read
// pool (and even separate connections within the same pool) would each get
// their own private, empty in-memory database instead of sharing one.
func memoryAwareDSN(dsn string) string {
	if dsn != ":memory:" {
		return dsn
	}
	return fmt.Sprintf("file:clochemem%d?mode=memory&cache=shared", memoryDBSeq.Add(1))
}

// withPragmas appends one or more sqlite `_pragma` DSN parameters. These are
// applied by the driver to every connection it opens, unlike a one-off
// db.Exec("PRAGMA ...") call which only affects whichever single connection
// happens to run it — the distinction that matters once a pool holds more
// than one connection (the read pool).
func withPragmas(dsn string, pragmas ...string) string {
	v := url.Values{}
	for _, p := range pragmas {
		v.Add("_pragma", p)
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + v.Encode()
}

// NewStoreWithDB wraps an already-opened *sql.DB, running migrations against
// it and using it for both reads and writes. Exposed mainly so tests can
// inject a wrapped driver (e.g. to count queries) while still going through
// the same migration path as NewStore.
func NewStoreWithDB(db *sql.DB) (*Store, error) {
	return newStore(db, db)
}

// NewStoreWithDBs wraps already-opened write and read *sql.DB handles,
// running migrations against write. Exposed so tests can instrument the
// read and write pools independently (e.g. to prove reads run concurrently)
// while still going through the same migration path as NewStore.
func NewStoreWithDBs(write, read *sql.DB) (*Store, error) {
	return newStore(write, read)
}

func newStore(write, read *sql.DB) (*Store, error) {
	if err := migrate(write); err != nil {
		write.Close()
		if read != write {
			read.Close()
		}
		return nil, fmt.Errorf("migrating: %w", err)
	}

	return &Store{write: write, read: read}, nil
}

func (s *Store) Close() error {
	if s.read != s.write {
		if err := s.read.Close(); err != nil {
			s.write.Close()
			return err
		}
	}
	return s.write.Close()
}

func migrate(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS runs (
			id TEXT PRIMARY KEY,
			workflow_name TEXT NOT NULL,
			state TEXT NOT NULL,
			active_steps TEXT,
			started_at TEXT,
			completed_at TEXT
		);
		CREATE TABLE IF NOT EXISTS step_executions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL,
			step_name TEXT NOT NULL,
			result TEXT,
			started_at TEXT NOT NULL,
			completed_at TEXT,
			logs TEXT,
			git_ref TEXT,
			FOREIGN KEY (run_id) REFERENCES runs(id)
		);
	`)
	if err != nil {
		return err
	}

	// Schema additions (idempotent)
	alterStmts := []string{
		`ALTER TABLE runs ADD COLUMN project_dir TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE step_executions ADD COLUMN prompt_text TEXT`,
		`ALTER TABLE step_executions ADD COLUMN agent_output TEXT`,
		`ALTER TABLE step_executions ADD COLUMN attempt_number INTEGER DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN error_message TEXT`,
		`ALTER TABLE runs ADD COLUMN container_id TEXT`,
		`ALTER TABLE runs ADD COLUMN base_sha TEXT`,
		`ALTER TABLE runs ADD COLUMN container_kept INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN is_host INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN parent_run_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN task_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN task_title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN parent_step_name TEXT`,
		`ALTER TABLE runs ADD COLUMN parked_thread_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN parked_title TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE step_executions ADD COLUMN input_tokens INTEGER DEFAULT 0`,
		`ALTER TABLE step_executions ADD COLUMN output_tokens INTEGER DEFAULT 0`,
		`ALTER TABLE step_executions ADD COLUMN agent_name TEXT DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN is_builtin INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN user_initiated INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE runs ADD COLUMN repository TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE runs ADD COLUMN repositories TEXT NOT NULL DEFAULT ''`,
	}
	for _, stmt := range alterStmts {
		db.Exec(stmt) // ignore "duplicate column" errors
	}

	_, errLog := db.Exec(`CREATE TABLE IF NOT EXISTS log_files (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id TEXT NOT NULL,
		step_name TEXT,
		file_type TEXT NOT NULL,
		file_path TEXT NOT NULL,
		file_size INTEGER,
		created_at TEXT NOT NULL,
		FOREIGN KEY (run_id) REFERENCES runs(id)
	)`)
	if errLog != nil {
		return errLog
	}

	_, errMQ := db.Exec(`CREATE TABLE IF NOT EXISTS merge_queue (
		run_id TEXT PRIMARY KEY,
		branch TEXT NOT NULL,
		project TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		enqueued_at TEXT NOT NULL,
		completed_at TEXT
	)`)
	if errMQ != nil {
		return errMQ
	}

	// v2: Task-oriented schema migration — creates tasks/attempts tables
	// and adds attempt_id column. Data migration (creating task/attempt
	// records, moving log files) happens per-project via MigrateProjectLogs.
	if err := migrateV2Schema(db); err != nil {
		return fmt.Errorf("v2 schema migration: %w", err)
	}

	// Backfill is_builtin/user_initiated for runs created before these columns
	// existed, using workflow_name/task_id as a proxy for the original dispatch
	// context (no longer recoverable). Requires the _migrations table created
	// just above for its one-shot gate. Rows whose task_id is backfilled later
	// by the per-project v2 log migration (very old pre-v2 runs) are missed,
	// same as any other one-shot global migration here.
	if err := backfillRunOrigin(db); err != nil {
		return fmt.Errorf("backfilling run origin columns: %w", err)
	}

	// Backfill runs.repositories for rows created before richer repo
	// attribution existed (see internal/domain.ResolveRunRepositories), and
	// fold runs whose project_dir was itself a sub-repo path into their
	// parent project. Must run after the "repositories" column is added
	// above and after migrateV2Schema created _migrations.
	if err := backfillRunRepositories(db); err != nil {
		return fmt.Errorf("backfilling run repositories: %w", err)
	}

	// v3: Recreate runs table with pk autoincrement + UNIQUE(attempt_id, id)
	// so run IDs are attempt-scoped (just the workflow name) rather than
	// globally unique with a random prefix.
	if err := migrateRunsCompositeKey(db); err != nil {
		return fmt.Errorf("v3 runs composite key migration: %w", err)
	}

	// v3.1: Secondary indexes on runs/step_executions/attempts/log_files —
	// these tables previously only had primary keys, so every lookup by
	// project_dir, task_id, parent_run_id, attempt_id, state, or run_id was
	// a full table scan. Must run after migrateRunsCompositeKey, which
	// recreates the runs table (and would otherwise drop these indexes).
	if err := migrateSecondaryIndexes(db); err != nil {
		return fmt.Errorf("secondary indexes migration: %w", err)
	}

	// v4: Add previous_attempt_id to attempts for resume lineage tracing.
	// Idempotent — ignored if column already exists.
	db.Exec(`ALTER TABLE attempts ADD COLUMN previous_attempt_id TEXT NOT NULL DEFAULT ''`)

	// Repos an attempt's containers need, comma-separated; empty means all.
	// Idempotent — ignored if column already exists.
	db.Exec(`ALTER TABLE attempts ADD COLUMN repos TEXT NOT NULL DEFAULT ''`)
	db.Exec(`ALTER TABLE attempts ADD COLUMN base_branch TEXT NOT NULL DEFAULT ''`)
	// JSON object repo -> paths when the attempt selected components; empty
	// means every selected repo is whole.
	db.Exec(`ALTER TABLE attempts ADD COLUMN path_set TEXT NOT NULL DEFAULT ''`)

	// Base branch a task's work is based on; empty means unset.
	// Idempotent — ignored if column already exists.
	db.Exec(`ALTER TABLE tasks ADD COLUMN base_branch TEXT NOT NULL DEFAULT ''`)

	// Single-row counter behind NextAttemptID.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS attempt_id_sequence (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		next_seq INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("attempt_id_sequence migration: %w", err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO attempt_id_sequence (id, next_seq) VALUES (1, 1)`); err != nil {
		return fmt.Errorf("attempt_id_sequence seed: %w", err)
	}

	_, errAL := db.Exec(`CREATE TABLE IF NOT EXISTS attempt_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		attempt_id TEXT NOT NULL,
		task_id TEXT NOT NULL,
		file_type TEXT NOT NULL,
		file_path TEXT NOT NULL,
		file_size INTEGER,
		created_at TEXT NOT NULL,
		FOREIGN KEY (attempt_id) REFERENCES attempts(id)
	)`)
	if errAL != nil {
		return errAL
	}

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS step_seeds (
		run_id TEXT NOT NULL,
		key    TEXT NOT NULL,
		record TEXT NOT NULL,
		PRIMARY KEY (run_id, key)
	)`); err != nil {
		return err
	}

	_, errKV := db.Exec(`CREATE TABLE IF NOT EXISTS context_kv (
		task_id    TEXT NOT NULL,
		attempt_id TEXT NOT NULL,
		run_id     TEXT NOT NULL DEFAULT '',
		key        TEXT NOT NULL,
		value      TEXT NOT NULL,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (task_id, attempt_id, run_id, key)
	)`)
	if errKV != nil {
		return errKV
	}

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`); err != nil {
		return err
	}

	// Migrate existing context_kv tables that lack the run_id column.
	if err := migrateContextKVRunID(db); err != nil {
		return fmt.Errorf("context_kv run_id migration: %w", err)
	}

	// v5: Activity log table — replaces per-project .cloche/activity.log files.
	_, errAct := db.Exec(`CREATE TABLE IF NOT EXISTS activity_log (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		ts          TEXT NOT NULL,
		kind        TEXT NOT NULL,
		project_dir TEXT NOT NULL,
		task_id     TEXT NOT NULL DEFAULT '',
		attempt_id  TEXT NOT NULL DEFAULT '',
		workflow    TEXT NOT NULL DEFAULT '',
		step        TEXT NOT NULL DEFAULT '',
		result      TEXT NOT NULL DEFAULT '',
		state       TEXT NOT NULL DEFAULT ''
	)`)
	if errAct != nil {
		return errAct
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS activity_log_project_ts ON activity_log (project_dir, ts)`)
	db.Exec(`ALTER TABLE activity_log ADD COLUMN message TEXT NOT NULL DEFAULT ''`) // ignore "duplicate column" errors

	// v6: Poll step poll tracking — persists last_poll_at so the daemon can
	// surface "waiting" status and survive restarts mid-poll.
	// The table was originally named human_step_polls; rename in place so
	// in-flight waiting runs keep their poll state across the upgrade
	// (errors ignored: the old table no longer exists after the first run).
	db.Exec(`ALTER TABLE human_step_polls RENAME TO step_polls`)
	_, errHP := db.Exec(`CREATE TABLE IF NOT EXISTS step_polls (
		run_id      TEXT NOT NULL,
		step_name   TEXT NOT NULL,
		started_at  TEXT NOT NULL,
		last_poll_at TEXT NOT NULL,
		poll_count  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (run_id, step_name)
	)`)
	if errHP != nil {
		return errHP
	}

	if err := migrateDomains(db); err != nil {
		return err
	}
	if err := migrateStartTimings(db); err != nil {
		return err
	}
	if err := migrateMail(db); err != nil {
		return err
	}
	if err := migrateRegisteredProjects(db); err != nil {
		return err
	}
	if err := migrateHistory(db); err != nil {
		return err
	}

	// Step inputs: the exact input each execution of a step ran with (see
	// domain.StepInput). One row per (run, step, attempt); deleted with the run.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS step_inputs (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id     TEXT NOT NULL,
		step_name  TEXT NOT NULL,
		attempt    INTEGER NOT NULL,
		kind       TEXT NOT NULL,
		content    TEXT NOT NULL,
		created_at TEXT NOT NULL,
		UNIQUE (run_id, step_name, attempt)
	)`); err != nil {
		return err
	}

	// Feedback signals received on the intake endpoint (see internal/signal).
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS signals (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		project_dir TEXT NOT NULL,
		source      TEXT NOT NULL,
		key         TEXT NOT NULL,
		severity    TEXT NOT NULL,
		title       TEXT NOT NULL,
		evidence    TEXT NOT NULL DEFAULT '',
		domain      TEXT NOT NULL DEFAULT '',
		received_at TEXT NOT NULL
	)`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_signals_project_source_key ON signals (project_dir, source, key)`); err != nil {
		return err
	}

	// v7: Per-project repository table. No `default` column — the sole row is
	// the implicit default when auto-seeded on first access.
	_, errRepo := db.Exec(`CREATE TABLE IF NOT EXISTS repositories (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		project_dir TEXT NOT NULL,
		name        TEXT NOT NULL DEFAULT '',
		path        TEXT NOT NULL,
		remote_url  TEXT NOT NULL DEFAULT ''
	)`)
	if errRepo != nil {
		return errRepo
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS repositories_project_dir ON repositories(project_dir)`)

	// v8: Help channel tables. The help channel is gone and nothing reads or
	// writes them any more; they are still created so existing databases and
	// new ones keep one schema, and a project purge still clears their rows.
	// Threads an older version stored are left in place, unread.
	_, errHelpThreads := db.Exec(`CREATE TABLE IF NOT EXISTS help_threads (
		id          TEXT PRIMARY KEY,
		channel     TEXT NOT NULL,
		name        TEXT NOT NULL,
		task_id     TEXT NOT NULL DEFAULT '',
		attempt_id  TEXT NOT NULL DEFAULT '',
		run_id      TEXT NOT NULL DEFAULT '',
		step_name   TEXT NOT NULL DEFAULT '',
		title       TEXT NOT NULL DEFAULT '',
		state       TEXT NOT NULL,
		created_at  TEXT NOT NULL,
		updated_at  TEXT NOT NULL,
		archived_at TEXT,
		UNIQUE(channel, name)
	)`)
	if errHelpThreads != nil {
		return errHelpThreads
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS help_threads_task ON help_threads(task_id)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS help_threads_run ON help_threads(run_id)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS help_threads_state ON help_threads(state)`)

	_, errHelpMessages := db.Exec(`CREATE TABLE IF NOT EXISTS help_messages (
		id         TEXT PRIMARY KEY,
		thread_id  TEXT NOT NULL,
		author     TEXT NOT NULL,
		body       TEXT NOT NULL,
		options    TEXT NOT NULL DEFAULT '',
		ask_key    TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	)`)
	if errHelpMessages != nil {
		return errHelpMessages
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS help_messages_thread ON help_messages(thread_id)`)

	_, errHelpBindings := db.Exec(`CREATE TABLE IF NOT EXISTS help_bindings (
		thread_id    TEXT NOT NULL,
		channel_name TEXT NOT NULL,
		external_id  TEXT NOT NULL,
		PRIMARY KEY (channel_name, external_id)
	)`)
	if errHelpBindings != nil {
		return errHelpBindings
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS help_bindings_thread ON help_bindings(thread_id)`)

	return nil
}

func (s *Store) CreateRun(ctx context.Context, run *domain.Run) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO runs (id, workflow_name, state, active_steps, started_at, completed_at, project_dir, error_message, container_id, base_sha, container_kept, title, is_host, parent_run_id, task_id, task_title, attempt_id, parent_step_name, parked_thread_id, parked_title, is_builtin, user_initiated, repository, repositories)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.WorkflowName, string(run.State), run.ActiveStepsString(),
		formatTime(run.StartedAt), formatTime(run.CompletedAt), run.ProjectDir, truncateErrorMessage(run.ErrorMessage), run.ContainerID, run.BaseSHA, boolToInt(run.ContainerKept), run.Title, boolToInt(run.IsHost), run.ParentRunID, run.TaskID, run.TaskTitle, run.AttemptID, nullableString(run.ParentStepName), run.ParkedThreadID, run.ParkedTitle, boolToInt(run.IsBuiltin), boolToInt(run.UserInitiated), run.Repository, run.RepositoriesString(),
	)
	return err
}

// runSelectCols is the standard column list for scanning a Run row.
const runSelectCols = `pk, id, workflow_name, state, active_steps, started_at, completed_at, project_dir, COALESCE(error_message,''), COALESCE(container_id,''), COALESCE(base_sha,''), COALESCE(container_kept,0), COALESCE(title,''), COALESCE(is_host,0), COALESCE(parent_run_id,''), COALESCE(task_id,''), COALESCE(task_title,''), COALESCE(attempt_id,''), COALESCE(parent_step_name,''), COALESCE(parked_thread_id,''), COALESCE(parked_title,''), COALESCE(is_builtin,0), COALESCE(user_initiated,0), COALESCE(repository,''), COALESCE(repositories,'')`

// scanRun scans a single row into a *domain.Run.
func scanRun(scanner interface{ Scan(...any) error }) (*domain.Run, error) {
	run := &domain.Run{}
	var activeSteps, startedAt, completedAt, repositories string
	var containerKept, isHost, isBuiltin, userInitiated int
	err := scanner.Scan(&run.PK, &run.ID, &run.WorkflowName, &run.State, &activeSteps, &startedAt, &completedAt, &run.ProjectDir, &run.ErrorMessage, &run.ContainerID, &run.BaseSHA, &containerKept, &run.Title, &isHost, &run.ParentRunID, &run.TaskID, &run.TaskTitle, &run.AttemptID, &run.ParentStepName, &run.ParkedThreadID, &run.ParkedTitle, &isBuiltin, &userInitiated, &run.Repository, &repositories)
	if err != nil {
		return nil, err
	}
	run.SetActiveStepsFromString(activeSteps)
	run.SetRepositoriesFromString(repositories)
	run.StartedAt = parseTime(startedAt)
	run.CompletedAt = parseTime(completedAt)
	run.ContainerKept = containerKept != 0
	run.IsHost = isHost != 0
	run.IsBuiltin = isBuiltin != 0
	run.UserInitiated = userInitiated != 0
	return run, nil
}

func (s *Store) GetRun(ctx context.Context, id string) (*domain.Run, error) {
	row := s.read.QueryRowContext(ctx,
		`SELECT `+runSelectCols+` FROM runs WHERE id = ? ORDER BY pk DESC LIMIT 1`, id)

	run, err := scanRun(row)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("run %q not found", id)
	}
	return run, err
}

// GetRunByAttempt returns the run with the given attempt ID and run ID.
// This is the preferred lookup when the attempt is known, since run IDs are
// only unique within an attempt.
func (s *Store) GetRunByAttempt(ctx context.Context, attemptID, id string) (*domain.Run, error) {
	row := s.read.QueryRowContext(ctx,
		`SELECT `+runSelectCols+` FROM runs WHERE attempt_id = ? AND id = ? LIMIT 1`, attemptID, id)

	run, err := scanRun(row)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("run %q for attempt %q not found", id, attemptID)
	}
	return run, err
}

func (s *Store) UpdateRun(ctx context.Context, run *domain.Run) error {
	// Use pk when available (populated after reads); fall back to
	// attempt_id+id composite which is unique by schema constraint.
	if run.PK != 0 {
		_, err := s.write.ExecContext(ctx,
			`UPDATE runs SET state = ?, active_steps = ?, started_at = ?, completed_at = ?, error_message = ?, container_id = ?, base_sha = ?, container_kept = ?, title = ?, is_host = ?, parent_run_id = ?, task_id = ?, task_title = ?, attempt_id = ?, parent_step_name = ?, parked_thread_id = ?, parked_title = ?, is_builtin = ?, user_initiated = ?, repository = ?, repositories = ? WHERE pk = ?`,
			string(run.State), run.ActiveStepsString(),
			formatTime(run.StartedAt), formatTime(run.CompletedAt),
			truncateErrorMessage(run.ErrorMessage), run.ContainerID, run.BaseSHA, boolToInt(run.ContainerKept), run.Title, boolToInt(run.IsHost), run.ParentRunID, run.TaskID, run.TaskTitle, run.AttemptID, nullableString(run.ParentStepName), run.ParkedThreadID, run.ParkedTitle, boolToInt(run.IsBuiltin), boolToInt(run.UserInitiated), run.Repository, run.RepositoriesString(), run.PK,
		)
		return err
	}
	_, err := s.write.ExecContext(ctx,
		`UPDATE runs SET state = ?, active_steps = ?, started_at = ?, completed_at = ?, error_message = ?, container_id = ?, base_sha = ?, container_kept = ?, title = ?, is_host = ?, parent_run_id = ?, task_id = ?, task_title = ?, attempt_id = ?, parent_step_name = ?, parked_thread_id = ?, parked_title = ?, is_builtin = ?, user_initiated = ?, repository = ?, repositories = ? WHERE attempt_id = ? AND id = ?`,
		string(run.State), run.ActiveStepsString(),
		formatTime(run.StartedAt), formatTime(run.CompletedAt),
		truncateErrorMessage(run.ErrorMessage), run.ContainerID, run.BaseSHA, boolToInt(run.ContainerKept), run.Title, boolToInt(run.IsHost), run.ParentRunID, run.TaskID, run.TaskTitle, run.AttemptID, nullableString(run.ParentStepName), run.ParkedThreadID, run.ParkedTitle, boolToInt(run.IsBuiltin), boolToInt(run.UserInitiated), run.Repository, run.RepositoriesString(),
		run.AttemptID, run.ID,
	)
	return err
}

// ClearContainerKept implements ports.RunStore: it clears only the kept flag,
// so concurrent changes to the rest of the row are never overwritten.
func (s *Store) ClearContainerKept(ctx context.Context, attemptID, id string) error {
	if attemptID != "" {
		_, err := s.write.ExecContext(ctx,
			`UPDATE runs SET container_kept = 0 WHERE attempt_id = ? AND id = ?`, attemptID, id)
		return err
	}
	_, err := s.write.ExecContext(ctx, `UPDATE runs SET container_kept = 0 WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteRun(ctx context.Context, id string) error {
	_, err := s.write.ExecContext(ctx, `DELETE FROM step_executions WHERE run_id = ?`, id)
	if err != nil {
		return err
	}
	if _, err := s.write.ExecContext(ctx, `DELETE FROM step_inputs WHERE run_id = ?`, id); err != nil {
		return err
	}
	if _, err := s.write.ExecContext(ctx, `DELETE FROM container_start_timings WHERE run_id = ?`, id); err != nil {
		return err
	}
	_, err = s.write.ExecContext(ctx, `DELETE FROM runs WHERE id = ?`, id)
	return err
}

func (s *Store) ListRuns(ctx context.Context, since time.Time) ([]*domain.Run, error) {
	var rows *sql.Rows
	var err error
	if since.IsZero() {
		rows, err = s.read.QueryContext(ctx,
			`SELECT `+runSelectCols+` FROM runs ORDER BY CASE WHEN state = 'running' THEN 0 ELSE 1 END, started_at DESC`)
	} else {
		rows, err = s.read.QueryContext(ctx,
			`SELECT `+runSelectCols+` FROM runs WHERE started_at >= ? ORDER BY CASE WHEN state = 'running' THEN 0 ELSE 1 END, started_at DESC`,
			formatTime(since))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// scanRuns scans all rows into a []*domain.Run slice.
func scanRuns(rows *sql.Rows) ([]*domain.Run, error) {
	var runs []*domain.Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (s *Store) ListRunsByProject(ctx context.Context, projectDir string, since time.Time) ([]*domain.Run, error) {
	var rows *sql.Rows
	var err error
	if since.IsZero() {
		rows, err = s.read.QueryContext(ctx,
			`SELECT `+runSelectCols+` FROM runs WHERE project_dir = ? ORDER BY CASE WHEN state = 'running' THEN 0 ELSE 1 END, started_at DESC`,
			projectDir)
	} else {
		rows, err = s.read.QueryContext(ctx,
			`SELECT `+runSelectCols+` FROM runs WHERE project_dir = ? AND started_at >= ? ORDER BY CASE WHEN state = 'running' THEN 0 ELSE 1 END, started_at DESC`,
			projectDir, formatTime(since))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// ListRecentRunsByProject returns the limit most recent runs for a project,
// ordered strictly by start time (most recent first). Backed by the
// runs_project_dir_started_at index, so — unlike ListRunsByProject — cost
// doesn't grow with the project's full run history.
func (s *Store) ListRecentRunsByProject(ctx context.Context, projectDir string, limit int) ([]*domain.Run, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT `+runSelectCols+` FROM runs WHERE project_dir = ? ORDER BY started_at DESC LIMIT ?`,
		projectDir, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// ListActiveRunsByProject returns the project's runs whose state is in
// domain.ActiveRunStates, newest first. The state filter is served by the
// runs_state index, so cost doesn't grow with terminal run history.
func (s *Store) ListActiveRunsByProject(ctx context.Context, projectDir string) ([]*domain.Run, error) {
	args := []any{projectDir}
	marks := make([]string, 0, len(domain.ActiveRunStates))
	for _, st := range domain.ActiveRunStates {
		marks = append(marks, "?")
		args = append(args, string(st))
	}
	rows, err := s.read.QueryContext(ctx,
		`SELECT `+runSelectCols+` FROM runs WHERE state IN (`+strings.Join(marks, ",")+`) AND project_dir = ? ORDER BY started_at DESC`,
		append(args[1:], args[0])...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// ListDoneRunsByProject implements ports.RunStore. It restricts the scan to
// top-level (no parent run), non-list-tasks, terminal-state runs so the
// task-stack Done group can page through completion history without ever
// loading the full run table (see handler_task_stack.go's fetchDonePage).
// before, when set, is inclusive: callers wanting to resume strictly after a
// specific row handle that exclusion themselves (see fetchDonePage), so ties
// on completed_at aren't silently dropped at a page boundary.
func (s *Store) ListDoneRunsByProject(ctx context.Context, projectDir string, before time.Time, limit int) ([]*domain.Run, error) {
	query := `SELECT ` + runSelectCols + ` FROM runs
		WHERE project_dir = ?
		  AND COALESCE(parent_run_id, '') = ''
		  AND workflow_name != 'list-tasks'
		  AND state IN ('succeeded', 'failed', 'cancelled')
		  AND COALESCE(completed_at, '') != ''`
	args := []interface{}{projectDir}
	if !before.IsZero() {
		query += ` AND completed_at <= ?`
		args = append(args, formatTime(before))
	}
	// A deterministic secondary sort (rather than leaving completed_at ties
	// in whatever order SQLite happens to return) is what makes the Done
	// page's cursor stable: paging from a cursor re-scans the same order
	// every time, so a tie never gets skipped or repeated across pages.
	query += ` ORDER BY completed_at DESC, task_id DESC, id DESC`
	if limit > 0 {
		query += fmt.Sprintf(` LIMIT %d`, limit)
	}

	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// CountDoneRunsByProjectGroupedByRepo implements ports.DoneRepoCounter: a
// per-repository count of terminal-state runs for projectDir, using the same
// state/parent/workflow filter as ListDoneRunsByProject but without its
// pagination or per-task dedup (see that interface's doc comment for why an
// approximate count is an acceptable trade-off here). A run attributed to
// more than one repository (see domain.ResolveRunRepositories) increments
// every one of its repos' counts, so the sum across the map's non-""
// entries can exceed the row count; the "" entry is the unattributed count
// (runs with no resolved repository at all), shown on the "all repos" tab.
func (s *Store) CountDoneRunsByProjectGroupedByRepo(ctx context.Context, projectDir string) (map[string]int, error) {
	rows, err := s.read.QueryContext(ctx, `
		SELECT COALESCE(repository, ''), COALESCE(repositories, '') FROM runs
		WHERE project_dir = ?
		  AND COALESCE(parent_run_id, '') = ''
		  AND workflow_name != 'list-tasks'
		  AND state IN ('succeeded', 'failed', 'cancelled')
		  AND COALESCE(completed_at, '') != ''`, projectDir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var repository, repositories string
		if err := rows.Scan(&repository, &repositories); err != nil {
			return nil, err
		}
		repos := splitRepositories(repositories)
		if len(repos) == 0 && repository != "" {
			repos = []string{repository}
		}
		if len(repos) == 0 {
			counts[""]++
			continue
		}
		for _, repo := range repos {
			counts[repo]++
		}
	}
	return counts, rows.Err()
}

// splitRepositories parses a comma-joined runs.repositories column value
// (see domain.Run.RepositoriesString) back into its component names.
func splitRepositories(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// CountActiveRunsByProject returns the number of pending/running runs for a
// project — deliberately excluding waiting/parked runs, since this mirrors
// the concurrency-slot occupancy concept (a waiting run holds no slot; see
// internal/host's occupancy model), not the broader "should this show as
// active in the console" idea (see domain.ActiveRunStates /
// web.Handler.countVisibleActiveRuns for that). hostOnly, when true,
// restricts the count to host-orchestration runs.
func (s *Store) CountActiveRunsByProject(ctx context.Context, projectDir string, hostOnly bool) (int, error) {
	return s.countRunsByProject(ctx, projectDir, hostOnly, "'pending', 'running'")
}

// CountWaitingRunsByProject returns the number of runs of a project waiting at
// a poll step. Such a run holds no slot, so it is not in
// CountActiveRunsByProject. hostOnly restricts the count to host-orchestration
// runs.
func (s *Store) CountWaitingRunsByProject(ctx context.Context, projectDir string, hostOnly bool) (int, error) {
	return s.countRunsByProject(ctx, projectDir, hostOnly, "'waiting'")
}

// countRunsByProject counts a project's runs in the given states (a SQL list
// of constants, never user input).
func (s *Store) countRunsByProject(ctx context.Context, projectDir string, hostOnly bool, states string) (int, error) {
	query := `SELECT COUNT(*) FROM runs WHERE project_dir = ? AND state IN (` + states + `)`
	if hostOnly {
		query += ` AND is_host = 1`
	}
	var count int
	err := s.read.QueryRowContext(ctx, query, projectDir).Scan(&count)
	return count, err
}

// HasCompletedRunBefore reports whether projectDir has at least one
// terminal-state run completed strictly before the given time, without
// loading the run itself. Implements ports.RunHistoryProbe.
func (s *Store) HasCompletedRunBefore(ctx context.Context, projectDir string, before time.Time) (bool, error) {
	var exists int
	err := s.read.QueryRowContext(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM runs
			WHERE project_dir = ?
			  AND state IN ('succeeded', 'failed', 'cancelled')
			  AND completed_at < ?
			LIMIT 1
		)`,
		projectDir, formatTime(before),
	).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists != 0, nil
}

func (s *Store) ListRunsFiltered(ctx context.Context, filter domain.RunListFilter) ([]*domain.Run, error) {
	query := `SELECT ` + runSelectCols + ` FROM runs WHERE 1=1`
	var args []interface{}

	if filter.ProjectDir != "" {
		query += ` AND project_dir = ?`
		args = append(args, filter.ProjectDir)
	}
	if filter.State != "" {
		query += ` AND state = ?`
		args = append(args, string(filter.State))
	}
	if filter.TaskID != "" {
		query += ` AND task_id = ?`
		args = append(args, filter.TaskID)
	}
	if filter.AttemptID != "" {
		query += ` AND attempt_id = ?`
		args = append(args, filter.AttemptID)
	}
	if !filter.Since.IsZero() || !filter.Before.IsZero() {
		timeClause := ""
		var timeArgs []interface{}
		if !filter.Since.IsZero() {
			timeClause += ` AND completed_at >= ?`
			timeArgs = append(timeArgs, formatTime(filter.Since))
		}
		if !filter.Before.IsZero() {
			timeClause += ` AND completed_at < ?`
			timeArgs = append(timeArgs, formatTime(filter.Before))
		}
		query += ` AND (state IN ('running', 'pending', 'waiting', 'parked') OR (1=1` + timeClause + `))`
		args = append(args, timeArgs...)
	}

	query += ` ORDER BY CASE WHEN state = 'running' THEN 0 ELSE 1 END, started_at DESC`

	if filter.Limit > 0 {
		query += fmt.Sprintf(` LIMIT %d`, filter.Limit)
	}

	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// IsBuiltinByTaskIDs returns, for each of taskIDs that has at least one run,
// whether that task's runs are built-in workflow runs — taken from a single
// representative run per task (the same running-priority/most-recent-first
// pick ListRunsFiltered's default ordering would return), in one batched
// query rather than one query per task. Implements ports.BuiltinLookup.
func (s *Store) IsBuiltinByTaskIDs(ctx context.Context, taskIDs []string) (map[string]bool, error) {
	if len(taskIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(taskIDs))
	args := make([]interface{}, len(taskIDs))
	for i, id := range taskIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.read.QueryContext(ctx,
		`SELECT task_id, is_builtin FROM (
			SELECT task_id, COALESCE(is_builtin,0) AS is_builtin,
			       ROW_NUMBER() OVER (
			           PARTITION BY task_id
			           ORDER BY CASE WHEN state = 'running' THEN 0 ELSE 1 END, started_at DESC
			       ) AS rn
			FROM runs
			WHERE task_id IN (`+strings.Join(placeholders, ",")+`)
		) WHERE rn = 1`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string]bool, len(taskIDs))
	for rows.Next() {
		var taskID string
		var isBuiltin int
		if err := rows.Scan(&taskID, &isBuiltin); err != nil {
			return nil, err
		}
		result[taskID] = isBuiltin != 0
	}
	return result, rows.Err()
}

func (s *Store) ListProjects(ctx context.Context) ([]string, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT project_dir FROM (
			SELECT project_dir FROM runs
			UNION
			SELECT project_dir FROM registered_projects
		) WHERE project_dir != '' AND project_dir NOT LIKE '%/.gitworktrees/%' ORDER BY project_dir`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var projects []string
	for rows.Next() {
		var dir string
		if err := rows.Scan(&dir); err != nil {
			return nil, err
		}
		projects = append(projects, dir)
	}
	return projects, rows.Err()
}

func (s *Store) ListChildRuns(ctx context.Context, parentRunID string) ([]*domain.Run, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT `+runSelectCols+` FROM runs WHERE parent_run_id = ? ORDER BY started_at ASC`,
		parentRunID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

func (s *Store) SaveCapture(ctx context.Context, runID string, exec *domain.StepExecution) error {
	var inputTokens, outputTokens int64
	var agentName string
	if exec.Usage != nil {
		inputTokens = exec.Usage.InputTokens
		outputTokens = exec.Usage.OutputTokens
		agentName = exec.Usage.AgentName
	}

	startedAt := exec.StartedAt
	if startedAt.IsZero() && !exec.CompletedAt.IsZero() {
		// Completion-only capture (recordStepComplete/OnStepComplete save the
		// started_at and completed_at halves of a step as two separate rows,
		// leaving this one's StartedAt unset). Backfill it from the step's
		// still-open start row so QueryUsage can window usage by when the
		// work actually happened, not just when it finished.
		var startedAtStr string
		err := s.read.QueryRowContext(ctx,
			`SELECT started_at FROM step_executions
			 WHERE run_id = ? AND step_name = ? AND started_at != '' AND completed_at = ''
			 ORDER BY id DESC LIMIT 1`, runID, exec.StepName).Scan(&startedAtStr)
		if err == nil {
			startedAt = parseTime(startedAtStr)
		}
	}

	_, err := s.write.ExecContext(ctx,
		`INSERT INTO step_executions (run_id, step_name, result, started_at, completed_at, logs, git_ref, input_tokens, output_tokens, agent_name)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		runID, exec.StepName, exec.Result,
		formatTime(startedAt), formatTime(exec.CompletedAt),
		exec.Logs, exec.GitRef, inputTokens, outputTokens, agentName,
	)
	return err
}

// UpdateStreamingUsage records the running (not-yet-final) token usage for a
// step that is still executing. See ports.StreamingUsageTracker.
func (s *Store) UpdateStreamingUsage(ctx context.Context, runID, stepName, projectDir string, usage *domain.TokenUsage, startedAt time.Time) error {
	if usage == nil {
		return nil
	}
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlight == nil {
		s.inFlight = make(map[inFlightUsageKey]inFlightUsageEntry)
	}
	s.inFlight[inFlightUsageKey{runID: runID, stepName: stepName}] = inFlightUsageEntry{
		projectDir:   projectDir,
		agentName:    usage.AgentName,
		inputTokens:  usage.InputTokens,
		outputTokens: usage.OutputTokens,
		startedAt:    startedAt,
	}
	return nil
}

// ClearStreamingUsage removes a step's running usage entry, typically once
// its final usage has been persisted via SaveCapture. See
// ports.StreamingUsageTracker.
func (s *Store) ClearStreamingUsage(ctx context.Context, runID, stepName string) error {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	delete(s.inFlight, inFlightUsageKey{runID: runID, stepName: stepName})
	return nil
}

// GetStreamingUsage returns the running usage for every in-flight step of
// runID, keyed by step name. See ports.StreamingUsageTracker.
func (s *Store) GetStreamingUsage(ctx context.Context, runID string) (map[string]*domain.TokenUsage, error) {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	var out map[string]*domain.TokenUsage
	for k, v := range s.inFlight {
		if k.runID != runID {
			continue
		}
		if out == nil {
			out = make(map[string]*domain.TokenUsage)
		}
		out[k.stepName] = &domain.TokenUsage{
			InputTokens:  v.inputTokens,
			OutputTokens: v.outputTokens,
			AgentName:    v.agentName,
		}
	}
	return out, nil
}

func (s *Store) GetCaptures(ctx context.Context, runID string) ([]*domain.StepExecution, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT step_name, result, started_at, completed_at, COALESCE(logs,''), COALESCE(git_ref,''), COALESCE(input_tokens,0), COALESCE(output_tokens,0), COALESCE(agent_name,'')
		 FROM step_executions WHERE run_id = ? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var execs []*domain.StepExecution
	for rows.Next() {
		e := &domain.StepExecution{}
		var startedAt, completedAt string
		var inputTokens, outputTokens int64
		var agentName string
		if err := rows.Scan(&e.StepName, &e.Result, &startedAt, &completedAt, &e.Logs, &e.GitRef, &inputTokens, &outputTokens, &agentName); err != nil {
			return nil, err
		}
		e.StartedAt = parseTime(startedAt)
		e.CompletedAt = parseTime(completedAt)
		if inputTokens > 0 || outputTokens > 0 || agentName != "" {
			e.Usage = &domain.TokenUsage{
				InputTokens:  inputTokens,
				OutputTokens: outputTokens,
				AgentName:    agentName,
			}
		}
		execs = append(execs, e)
	}
	return execs, rows.Err()
}

func (s *Store) QueryUsage(ctx context.Context, q ports.UsageQuery) ([]domain.UsageSummary, error) {
	sinceStr := formatTime(q.Since)
	untilStr := formatTime(q.Until)

	// Windowed by started_at, not completed_at: a step's tokens are earned
	// while it runs, so attributing them to the hour it happened to finish
	// in (rather than the hour it did the work) misattributes any step that
	// straddles a window boundary.
	rows, err := s.read.QueryContext(ctx,
		`SELECT
			COALESCE(se.agent_name, '') AS agent_name,
			SUM(se.input_tokens) AS input_tokens,
			SUM(se.output_tokens) AS output_tokens
		FROM step_executions se
		JOIN runs r ON se.run_id = r.id
		WHERE se.completed_at != ''
		  AND (? = '' OR r.project_dir = ?)
		  AND (? = '' OR se.agent_name = ?)
		  AND (? = '' OR se.started_at >= ?)
		  AND (? = '' OR se.started_at <= ?)
		GROUP BY COALESCE(se.agent_name, '')`,
		q.ProjectDir, q.ProjectDir,
		q.AgentName, q.AgentName,
		sinceStr, sinceStr,
		untilStr, untilStr,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Compute window seconds for burn rate calculation.
	var windowSeconds int64
	if !q.Since.IsZero() {
		until := q.Until
		if until.IsZero() {
			until = time.Now()
		}
		windowSeconds = int64(until.Sub(q.Since).Seconds())
	}

	byAgent := make(map[string]*domain.UsageSummary)
	var order []string
	for rows.Next() {
		var agentName string
		var input, output int64
		if err := rows.Scan(&agentName, &input, &output); err != nil {
			return nil, err
		}
		byAgent[agentName] = &domain.UsageSummary{AgentName: agentName, InputTokens: input, OutputTokens: output}
		order = append(order, agentName)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Merge in still-running steps' streamed usage so the burn rate reflects
	// work in progress instead of reading zero until each step completes.
	// Entries are keyed by the same started_at window as completed rows
	// above, and disappear the moment a step's final usage is persisted (see
	// ClearStreamingUsage), so a step is never counted in both places.
	s.inFlightMu.Lock()
	for _, entry := range s.inFlight {
		if q.ProjectDir != "" && entry.projectDir != q.ProjectDir {
			continue
		}
		if q.AgentName != "" && entry.agentName != q.AgentName {
			continue
		}
		if !q.Since.IsZero() && !entry.startedAt.IsZero() && entry.startedAt.Before(q.Since) {
			continue
		}
		if !q.Until.IsZero() && !entry.startedAt.IsZero() && entry.startedAt.After(q.Until) {
			continue
		}
		summary, ok := byAgent[entry.agentName]
		if !ok {
			summary = &domain.UsageSummary{AgentName: entry.agentName}
			byAgent[entry.agentName] = summary
			order = append(order, entry.agentName)
		}
		summary.InputTokens += entry.inputTokens
		summary.OutputTokens += entry.outputTokens
		summary.InFlight = true
	}
	s.inFlightMu.Unlock()

	summaries := make([]domain.UsageSummary, 0, len(order))
	for _, name := range order {
		summary := byAgent[name]
		summary.TotalTokens = summary.InputTokens + summary.OutputTokens
		summary.WindowSeconds = windowSeconds
		if windowSeconds > 0 {
			summary.BurnRate = float64(summary.TotalTokens) / (float64(windowSeconds) / 3600.0)
		}
		summaries = append(summaries, *summary)
	}
	return summaries, nil
}

func (s *Store) SaveLogFile(ctx context.Context, entry *ports.LogFileEntry) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO log_files (run_id, step_name, file_type, file_path, file_size, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		entry.RunID, entry.StepName, entry.FileType, entry.FilePath, entry.FileSize,
		formatTime(entry.CreatedAt),
	)
	return err
}

func (s *Store) GetLogFiles(ctx context.Context, runID string) ([]*ports.LogFileEntry, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, run_id, COALESCE(step_name,''), file_type, file_path, COALESCE(file_size,0), created_at
		 FROM log_files WHERE run_id = ? ORDER BY id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLogFiles(rows)
}

func (s *Store) GetLogFilesByStep(ctx context.Context, runID, stepName string) ([]*ports.LogFileEntry, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, run_id, COALESCE(step_name,''), file_type, file_path, COALESCE(file_size,0), created_at
		 FROM log_files WHERE run_id = ? AND step_name = ? ORDER BY id`, runID, stepName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLogFiles(rows)
}

func (s *Store) GetLogFileByType(ctx context.Context, runID, fileType string) ([]*ports.LogFileEntry, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, run_id, COALESCE(step_name,''), file_type, file_path, COALESCE(file_size,0), created_at
		 FROM log_files WHERE run_id = ? AND file_type = ? ORDER BY id`, runID, fileType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLogFiles(rows)
}

func scanLogFiles(rows *sql.Rows) ([]*ports.LogFileEntry, error) {
	var entries []*ports.LogFileEntry
	for rows.Next() {
		e := &ports.LogFileEntry{}
		var createdAt string
		if err := rows.Scan(&e.ID, &e.RunID, &e.StepName, &e.FileType, &e.FilePath, &e.FileSize, &createdAt); err != nil {
			return nil, err
		}
		e.CreatedAt = parseTime(createdAt)
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (s *Store) SaveTask(ctx context.Context, task *domain.Task) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT OR REPLACE INTO tasks (id, title, source, project_dir, created_at, base_branch)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		task.ID, task.Title, string(task.Source), task.ProjectDir, formatTime(task.CreatedAt), task.BaseBranch,
	)
	return err
}

func (s *Store) GetTask(ctx context.Context, id string) (*domain.Task, error) {
	row := s.read.QueryRowContext(ctx,
		`SELECT id, title, source, project_dir, created_at, base_branch FROM tasks WHERE id = ?`, id)

	task := &domain.Task{}
	var createdAt string
	err := row.Scan(&task.ID, &task.Title, &task.Source, &task.ProjectDir, &createdAt, &task.BaseBranch)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("task %q: %w", id, ports.ErrTaskNotFound)
	}
	if err != nil {
		return nil, err
	}
	task.CreatedAt = parseTime(createdAt)

	attempts, err := s.ListAttempts(ctx, id)
	if err != nil {
		return nil, err
	}
	task.Attempts = attempts
	task.Status = task.DeriveStatus()
	return task, nil
}

func (s *Store) ListTasks(ctx context.Context, projectDir string) ([]*domain.Task, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if projectDir == "" {
		rows, err = s.read.QueryContext(ctx,
			`SELECT id, title, source, project_dir, created_at, base_branch FROM tasks ORDER BY created_at DESC`)
	} else {
		rows, err = s.read.QueryContext(ctx,
			`SELECT id, title, source, project_dir, created_at, base_branch FROM tasks WHERE project_dir = ? ORDER BY created_at DESC`,
			projectDir)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tasks []*domain.Task
	for rows.Next() {
		task := &domain.Task{}
		var createdAt string
		if err := rows.Scan(&task.ID, &task.Title, &task.Source, &task.ProjectDir, &createdAt, &task.BaseBranch); err != nil {
			return nil, err
		}
		task.CreatedAt = parseTime(createdAt)
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	attemptsByTask, err := s.listAttemptsByProject(ctx, projectDir)
	if err != nil {
		return nil, err
	}
	for _, task := range tasks {
		task.Attempts = attemptsByTask[task.ID]
		task.Status = task.DeriveStatus()
	}
	return tasks, nil
}

// ListTasksByIDs loads exactly the given tasks, with attempts populated via a
// single joined query — used by callers (e.g. the task-stack API) that
// already know which tasks they need rather than the whole project's list.
func (s *Store) ListTasksByIDs(ctx context.Context, ids []string) ([]*domain.Task, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	placeholders := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	inClause := strings.Join(placeholders, ",")

	rows, err := s.read.QueryContext(ctx,
		`SELECT id, title, source, project_dir, created_at, base_branch FROM tasks WHERE id IN (`+inClause+`) ORDER BY created_at DESC`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tasks []*domain.Task
	for rows.Next() {
		task := &domain.Task{}
		var createdAt string
		if err := rows.Scan(&task.ID, &task.Title, &task.Source, &task.ProjectDir, &createdAt, &task.BaseBranch); err != nil {
			return nil, err
		}
		task.CreatedAt = parseTime(createdAt)
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	attemptsByTask, err := s.listAttemptsByTaskIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, task := range tasks {
		task.Attempts = attemptsByTask[task.ID]
		task.Status = task.DeriveStatus()
	}
	return tasks, nil
}

// listAttemptsByProject loads every attempt for tasks in projectDir (or
// every attempt across all projects, when projectDir is empty) in a single
// joined query, grouped by task ID — the batched counterpart to ListAttempts
// used by ListTasks so it doesn't issue one query per task.
func (s *Store) listAttemptsByProject(ctx context.Context, projectDir string) (map[string][]*domain.Attempt, error) {
	var rows *sql.Rows
	var err error
	if projectDir == "" {
		rows, err = s.read.QueryContext(ctx,
			`SELECT a.id, a.task_id, a.started_at, COALESCE(a.ended_at,''), a.result, COALESCE(a.previous_attempt_id,'')
			 FROM attempts a ORDER BY a.task_id, a.started_at ASC`)
	} else {
		rows, err = s.read.QueryContext(ctx,
			`SELECT a.id, a.task_id, a.started_at, COALESCE(a.ended_at,''), a.result, COALESCE(a.previous_attempt_id,'')
			 FROM attempts a JOIN tasks t ON t.id = a.task_id
			 WHERE t.project_dir = ? ORDER BY a.task_id, a.started_at ASC`, projectDir)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAttemptsByTask(rows)
}

// listAttemptsByTaskIDs loads every attempt for the given task IDs in a
// single query, grouped by task ID.
func (s *Store) listAttemptsByTaskIDs(ctx context.Context, taskIDs []string) (map[string][]*domain.Attempt, error) {
	if len(taskIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(taskIDs))
	args := make([]interface{}, len(taskIDs))
	for i, id := range taskIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, task_id, started_at, COALESCE(ended_at,''), result, COALESCE(previous_attempt_id,'')
		 FROM attempts WHERE task_id IN (`+strings.Join(placeholders, ",")+`) ORDER BY task_id, started_at ASC`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAttemptsByTask(rows)
}

// scanAttemptsByTask scans attempt rows (id, task_id, started_at, ended_at,
// result, previous_attempt_id) into a map keyed by task ID.
func scanAttemptsByTask(rows *sql.Rows) (map[string][]*domain.Attempt, error) {
	byTask := make(map[string][]*domain.Attempt)
	for rows.Next() {
		attempt := &domain.Attempt{}
		var startedAt, endedAt string
		if err := rows.Scan(&attempt.ID, &attempt.TaskID, &startedAt, &endedAt, &attempt.Result, &attempt.PreviousAttemptID); err != nil {
			return nil, err
		}
		attempt.StartedAt = parseTime(startedAt)
		attempt.EndedAt = parseTime(endedAt)
		byTask[attempt.TaskID] = append(byTask[attempt.TaskID], attempt)
	}
	return byTask, rows.Err()
}

// NextAttemptID advances the persistent counter and returns its attempt ID. IDs
// generated randomly before the counter existed occupy the same space, so values
// already recorded on an attempt or run are skipped. Each value is visited once,
// so a skip never has to be retried.
func (s *Store) NextAttemptID(ctx context.Context) (string, error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var seq uint64
	if err := tx.QueryRowContext(ctx, `SELECT next_seq FROM attempt_id_sequence WHERE id = 1`).Scan(&seq); err != nil {
		return "", err
	}
	for ; seq < domain.AttemptIDSpace; seq++ {
		id := domain.AttemptIDFromSequence(seq)
		var used bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS(SELECT 1 FROM attempts WHERE id = ?) OR EXISTS(SELECT 1 FROM runs WHERE attempt_id = ?)`,
			id, id,
		).Scan(&used); err != nil {
			return "", err
		}
		if used {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE attempt_id_sequence SET next_seq = ? WHERE id = 1`, seq+1); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return id, nil
	}
	return "", fmt.Errorf("attempt ID space exhausted (%d IDs)", domain.AttemptIDSpace)
}

// SaveAttempt inserts an attempt or updates the existing row with the same ID.
// An attempt never moves between tasks: saving an ID that already belongs to a
// different task returns an error and leaves that task's history untouched.
// Repos, PathSet and BaseBranch are set on insert only: they are fixed for the attempt's
// life, and not every read that later re-saves an attempt loads them.
func (s *Store) SaveAttempt(ctx context.Context, attempt *domain.Attempt) error {
	res, err := s.write.ExecContext(ctx,
		`INSERT INTO attempts (id, task_id, started_at, ended_at, result, project_dir, previous_attempt_id, repos, base_branch, path_set)
		 VALUES (?, ?, ?, ?, ?, COALESCE((SELECT project_dir FROM tasks WHERE id = ?), ''), ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
			started_at = excluded.started_at,
			ended_at = excluded.ended_at,
			result = excluded.result,
			project_dir = excluded.project_dir,
			previous_attempt_id = excluded.previous_attempt_id
		 WHERE attempts.task_id = excluded.task_id`,
		attempt.ID, attempt.TaskID, formatTime(attempt.StartedAt),
		nullIfEmptyTime(attempt.EndedAt), string(attempt.Result), attempt.TaskID,
		attempt.PreviousAttemptID, strings.Join(attempt.Repos, ","), attempt.BaseBranch,
		encodePathSet(attempt.PathSet),
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("attempt ID %s already belongs to another task (saving for %s)", attempt.ID, attempt.TaskID)
	}
	return nil
}

func (s *Store) GetAttempt(ctx context.Context, id string) (*domain.Attempt, error) {
	row := s.read.QueryRowContext(ctx,
		`SELECT id, task_id, started_at, COALESCE(ended_at,''), result, COALESCE(previous_attempt_id,''), repos, base_branch, path_set FROM attempts WHERE id = ?`, id)

	attempt := &domain.Attempt{}
	var startedAt, endedAt, repos, pathSet string
	err := row.Scan(&attempt.ID, &attempt.TaskID, &startedAt, &endedAt, &attempt.Result, &attempt.PreviousAttemptID, &repos, &attempt.BaseBranch, &pathSet)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("attempt %q not found: %w", id, ports.ErrAttemptNotFound)
	}
	if err != nil {
		return nil, err
	}
	attempt.StartedAt = parseTime(startedAt)
	attempt.EndedAt = parseTime(endedAt)
	if repos != "" {
		attempt.Repos = strings.Split(repos, ",")
	}
	attempt.PathSet = decodePathSet(pathSet)
	return attempt, nil
}

func (s *Store) ListAttempts(ctx context.Context, taskID string) ([]*domain.Attempt, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, task_id, started_at, COALESCE(ended_at,''), result, COALESCE(previous_attempt_id,'')
		 FROM attempts WHERE task_id = ? ORDER BY started_at ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var attempts []*domain.Attempt
	for rows.Next() {
		attempt := &domain.Attempt{}
		var startedAt, endedAt string
		if err := rows.Scan(&attempt.ID, &attempt.TaskID, &startedAt, &endedAt, &attempt.Result, &attempt.PreviousAttemptID); err != nil {
			return nil, err
		}
		attempt.StartedAt = parseTime(startedAt)
		attempt.EndedAt = parseTime(endedAt)
		attempts = append(attempts, attempt)
	}
	return attempts, rows.Err()
}

func (s *Store) SaveAttemptLog(ctx context.Context, entry *ports.AttemptLogEntry) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO attempt_logs (attempt_id, task_id, file_type, file_path, file_size, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		entry.AttemptID, entry.TaskID, entry.FileType, entry.FilePath, entry.FileSize,
		formatTime(entry.CreatedAt),
	)
	return err
}

func (s *Store) GetAttemptLogs(ctx context.Context, attemptID string) ([]*ports.AttemptLogEntry, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT id, attempt_id, task_id, file_type, file_path, COALESCE(file_size,0), created_at
		 FROM attempt_logs WHERE attempt_id = ? ORDER BY id`, attemptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []*ports.AttemptLogEntry
	for rows.Next() {
		e := &ports.AttemptLogEntry{}
		var createdAt string
		if err := rows.Scan(&e.ID, &e.AttemptID, &e.TaskID, &e.FileType, &e.FilePath, &e.FileSize, &createdAt); err != nil {
			return nil, err
		}
		e.CreatedAt = parseTime(createdAt)
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (s *Store) FailStaleAttempts(ctx context.Context) (int64, error) {
	now := formatTime(time.Now())
	res, err := s.write.ExecContext(ctx,
		`UPDATE attempts SET result = 'failed', ended_at = ?
		 WHERE result = 'running'`,
		now,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// FailStaleRuns fails every run left pending/running/waiting by a previous
// daemon process and returns those runs as they are after the update, so the
// startup sweep can act on them (e.g. release an orphaned loop run's task
// claim, see host.ReleaseOrphanedTasks). Parked runs are not touched.
func (s *Store) FailStaleRuns(ctx context.Context) ([]*domain.Run, error) {
	now := formatTime(time.Now())
	rows, err := s.write.QueryContext(ctx,
		`UPDATE runs SET state = 'failed', completed_at = ?, error_message = 'daemon restarted while run was active'
		 WHERE state IN ('pending', 'running', 'waiting')
		 RETURNING `+runSelectCols,
		now,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// TakeShutdownCancelledRuns returns the runs the previous daemon's shutdown
// cancelled (state cancelled, marker domain.ShutdownCancelMessage). It leaves
// the marker in place: the caller clears it with ClearShutdownMarker once the
// run's task release succeeded, so a failed release is retried at the next
// startup. User-stopped cancelled runs carry no marker and are not returned.
func (s *Store) TakeShutdownCancelledRuns(ctx context.Context) ([]*domain.Run, error) {
	rows, err := s.write.QueryContext(ctx,
		`SELECT `+runSelectCols+` FROM runs
		 WHERE state = 'cancelled' AND error_message = ?`,
		domain.ShutdownCancelMessage,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// HasActiveRunForTask reports whether a run for the project and task is in a
// non-terminal state (pending, running, waiting or parked), ignoring the runs
// in excludeRunIDs (the ones being swept). It satisfies host.ActiveRunChecker.
func (s *Store) HasActiveRunForTask(ctx context.Context, projectDir, taskID string, excludeRunIDs []string) (bool, error) {
	q := `SELECT EXISTS(SELECT 1 FROM runs
		 WHERE project_dir = ? AND task_id = ?
		 AND state IN ('pending', 'running', 'waiting', 'parked')`
	args := []any{projectDir, taskID}
	for _, id := range excludeRunIDs {
		q += ` AND id != ?`
		args = append(args, id)
	}
	q += `)`
	var exists bool
	if err := s.write.QueryRowContext(ctx, q, args...).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

// ClearShutdownMarker clears the shutdown-cancel marker of the given runs so
// TakeShutdownCancelledRuns no longer returns them. Only runs that still carry
// the marker are touched; other IDs are ignored.
func (s *Store) ClearShutdownMarker(ctx context.Context, runIDs []string) error {
	for _, id := range runIDs {
		if _, err := s.write.ExecContext(ctx,
			`UPDATE runs SET error_message = ''
			 WHERE id = ? AND state = 'cancelled' AND error_message = ?`,
			id, domain.ShutdownCancelMessage,
		); err != nil {
			return err
		}
	}
	return nil
}

// ThreadParkedFailure is the error message of a run that an older version had
// parked on a help thread and that the upgrade sweep failed.
const ThreadParkedFailure = "this run was parked waiting on a help thread, and the help channel was removed; use an ask step to ask questions"

// FailThreadParkedRuns fails every run an older version parked on a help
// thread (state parked with a parked_thread_id) and returns those runs as they
// are after the update. Such a run can no longer be resumed: nothing delivers
// or reads thread replies. Budget-parked and quiesced runs have no thread id
// and are not touched. The stored help_* tables are neither read nor changed.
func (s *Store) FailThreadParkedRuns(ctx context.Context) ([]*domain.Run, error) {
	now := formatTime(time.Now())
	rows, err := s.write.QueryContext(ctx,
		`UPDATE runs SET state = 'failed', completed_at = ?, error_message = ?
		 WHERE state = 'parked' AND parked_thread_id != ''
		 RETURNING `+runSelectCols,
		now, ThreadParkedFailure,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuns(rows)
}

// ParkRunsByProject marks all resumable (pending/running/waiting) runs in a project
// as 'parked' so they are not failed at daemon restart and can be reviewed by the operator.
func (s *Store) ParkRunsByProject(ctx context.Context, projectDir string) (int64, error) {
	now := formatTime(time.Now())
	res, err := s.write.ExecContext(ctx,
		`UPDATE runs SET state = 'parked', completed_at = ?
		 WHERE project_dir = ? AND state IN ('pending', 'running', 'waiting')`,
		now, projectDir,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountParkedRunsByProject returns the number of runs in 'parked' state for the project.
func (s *Store) CountParkedRunsByProject(ctx context.Context, projectDir string) (int32, error) {
	var count int32
	err := s.read.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM runs WHERE project_dir = ? AND state = 'parked'`,
		projectDir,
	).Scan(&count)
	return count, err
}

// UpsertPoll inserts or updates the poll record for a poll step.
func (s *Store) UpsertPoll(ctx context.Context, record *ports.PollRecord) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO step_polls (run_id, step_name, started_at, last_poll_at, poll_count)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(run_id, step_name) DO UPDATE SET
		   last_poll_at = excluded.last_poll_at,
		   poll_count   = excluded.poll_count`,
		record.RunID, record.StepName,
		formatTime(record.StartedAt), formatTime(record.LastPollAt),
		record.PollCount,
	)
	return err
}

// GetPoll retrieves the poll record for a specific (run_id, step_name).
func (s *Store) GetPoll(ctx context.Context, runID, stepName string) (*ports.PollRecord, error) {
	row := s.read.QueryRowContext(ctx,
		`SELECT run_id, step_name, started_at, last_poll_at, poll_count
		 FROM step_polls WHERE run_id = ? AND step_name = ?`,
		runID, stepName,
	)
	r := &ports.PollRecord{}
	var startedAt, lastPollAt string
	err := row.Scan(&r.RunID, &r.StepName, &startedAt, &lastPollAt, &r.PollCount)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.StartedAt = parseTime(startedAt)
	r.LastPollAt = parseTime(lastPollAt)
	return r, nil
}

// DeletePoll removes the poll record for a (run_id, step_name). Called
// when a poll step completes (either via decision or failure/timeout).
func (s *Store) DeletePoll(ctx context.Context, runID, stepName string) error {
	_, err := s.write.ExecContext(ctx,
		`DELETE FROM step_polls WHERE run_id = ? AND step_name = ?`,
		runID, stepName,
	)
	return err
}

// ListPolls returns all active poll records for the given run.
func (s *Store) ListPolls(ctx context.Context, runID string) ([]*ports.PollRecord, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT run_id, step_name, started_at, last_poll_at, poll_count
		 FROM step_polls WHERE run_id = ?`,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []*ports.PollRecord
	for rows.Next() {
		r := &ports.PollRecord{}
		var startedAt, lastPollAt string
		if err := rows.Scan(&r.RunID, &r.StepName, &startedAt, &lastPollAt, &r.PollCount); err != nil {
			return nil, err
		}
		r.StartedAt = parseTime(startedAt)
		r.LastPollAt = parseTime(lastPollAt)
		records = append(records, r)
	}
	return records, rows.Err()
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullIfEmptyTime(t time.Time) interface{} {
	if t.IsZero() {
		return nil
	}
	return t.Format(time.RFC3339Nano)
}

// nullableString returns nil for an empty string so it is stored as SQL NULL.
func nullableString(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

// GetContextKey looks up a key in the per-attempt KV namespace, with fallback
// to broader scopes so that values pre-seeded at the task level — or set by a
// parent run — are visible to nested workflow runs whose (attemptID, runID) do
// not match the writer's. Lookup order:
//
//  1. (taskID, attemptID, runID) — exact match (per-run state)
//  2. (taskID, attemptID, "")    — attempt-scoped state
//  3. (taskID, "", "")           — task-scoped state (e.g. user-supplied
//     `CLOCHE_TASK_ID=… cloche set …` pre-run config)
//
// The first hit wins.
func (s *Store) GetContextKey(ctx context.Context, taskID, attemptID, runID, key string) (string, bool, error) {
	scopes := [][2]string{{attemptID, runID}}
	if runID != "" {
		scopes = append(scopes, [2]string{attemptID, ""})
	}
	if attemptID != "" {
		scopes = append(scopes, [2]string{"", ""})
	}
	for _, sc := range scopes {
		row := s.read.QueryRowContext(ctx,
			`SELECT value FROM context_kv WHERE task_id = ? AND attempt_id = ? AND run_id = ? AND key = ?`,
			taskID, sc[0], sc[1], key)
		var value string
		err := row.Scan(&value)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return "", false, err
		}
		return value, true, nil
	}
	return "", false, nil
}

func (s *Store) SetContextKey(ctx context.Context, taskID, attemptID, runID, key, value string) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO context_kv (task_id, attempt_id, run_id, key, value, updated_at)
		 VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(task_id, attempt_id, run_id, key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
		taskID, attemptID, runID, key, value)
	return err
}

func (s *Store) ListContextKeys(ctx context.Context, taskID, attemptID, runID string) ([]string, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT key FROM context_kv WHERE task_id = ? AND attempt_id = ? AND run_id = ? ORDER BY key`,
		taskID, attemptID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// backfillRunOrigin populates is_builtin/user_initiated on runs created
// before those columns existed. New rows set both flags accurately at
// creation time; for old rows the original dispatch context is gone, so this
// backfills from workflow_name/task_id instead: is_builtin follows the
// current built-in registry, and user_initiated defaults to true only for
// non-builtin runs with a synthetic "user-<attempt>" task ID (a plain
// `cloche run`). Built-in runs default to false — most existing ones are
// automatic triggers, which reused the same synthetic
// task ID despite not being user-initiated (the exact bug this backfill
// exists to stop masquerading as a task). Gated by _migrations so it only
// runs once.
func backfillRunOrigin(db *sql.DB) error {
	const migrationID = "run-origin-backfill-v1"
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM _migrations WHERE id = ?`, migrationID).Scan(&count); err == nil && count > 0 {
		return nil
	}

	for name := range builtin.All() {
		if _, err := db.Exec(`UPDATE runs SET is_builtin = 1 WHERE workflow_name = ?`, name); err != nil {
			return fmt.Errorf("backfilling is_builtin for %q: %w", name, err)
		}
	}

	if _, err := db.Exec(`UPDATE runs SET user_initiated = 1 WHERE is_builtin = 0 AND task_id LIKE 'user-%'`); err != nil {
		return fmt.Errorf("backfilling user_initiated: %w", err)
	}

	_, err := db.Exec(`INSERT OR IGNORE INTO _migrations (id, applied_at) VALUES (?, ?)`,
		migrationID, time.Now().UTC().Format(time.RFC3339))
	return err
}

// migrateContextKVRunID adds run_id to the context_kv primary key by
// recreating the table. Existing rows get run_id=”. Idempotent.
func migrateContextKVRunID(db *sql.DB) error {
	// Check if run_id column already exists.
	rows, err := db.Query(`PRAGMA table_info(context_kv)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt interface{}
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == "run_id" {
			return nil // already migrated
		}
	}

	// Recreate table with run_id in the primary key.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE context_kv_new (
			task_id    TEXT NOT NULL,
			attempt_id TEXT NOT NULL,
			run_id     TEXT NOT NULL DEFAULT '',
			key        TEXT NOT NULL,
			value      TEXT NOT NULL,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (task_id, attempt_id, run_id, key)
		)`,
		`INSERT INTO context_kv_new (task_id, attempt_id, run_id, key, value, updated_at)
		 SELECT task_id, attempt_id, '', key, value, updated_at FROM context_kv`,
		`DROP TABLE context_kv`,
		`ALTER TABLE context_kv_new RENAME TO context_kv`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("executing %q: %w", stmt[:40], err)
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteContextKeys(ctx context.Context, taskID, attemptID string) error {
	_, err := s.write.ExecContext(ctx,
		`DELETE FROM context_kv WHERE task_id = ? AND attempt_id = ?`,
		taskID, attemptID)
	return err
}

// ListRepositories returns repositories for the given project directory. On first
// access (no rows exist), it auto-seeds a single repository whose path is the
// project root, making it the implicit default by being the only entry.
func (s *Store) ListRepositories(ctx context.Context, projectDir string) ([]*domain.Repository, error) {
	rows, err := s.read.QueryContext(ctx,
		`SELECT name, path, remote_url FROM repositories WHERE project_dir = ?`, projectDir)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repos []*domain.Repository
	for rows.Next() {
		r := &domain.Repository{}
		if err := rows.Scan(&r.Name, &r.Path, &r.RemoteURL); err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(repos) == 0 {
		seed := &domain.Repository{
			Name: filepath.Base(projectDir),
			Path: projectDir,
		}
		_, err := s.write.ExecContext(ctx,
			`INSERT INTO repositories (project_dir, name, path, remote_url) VALUES (?, ?, ?, ?)`,
			projectDir, seed.Name, seed.Path, seed.RemoteURL)
		if err != nil {
			return nil, fmt.Errorf("seeding default repository: %w", err)
		}
		repos = []*domain.Repository{seed}
	}

	return repos, nil
}

// AppendActivityEntry inserts one activity log entry for the given project.
func (s *Store) AppendActivityEntry(ctx context.Context, projectDir string, entry activitylog.Entry) error {
	_, err := s.write.ExecContext(ctx,
		`INSERT INTO activity_log (ts, kind, project_dir, task_id, attempt_id, workflow, step, result, state, message)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		formatTime(entry.Timestamp), string(entry.Kind), projectDir,
		entry.TaskID, entry.AttemptID, entry.WorkflowName, entry.StepName, entry.Result, entry.State, entry.Message,
	)
	return err
}

// ReadActivityEntries returns activity log entries, optionally filtered by
// the time range, failure status, and cursor in opts. projectDir restricts
// to a single project; empty means all projects (ProjectDir is populated on
// each returned entry in that case).
//
// When opts.Limit is zero, results are ordered oldest-first over the whole
// matching range (used by the `cloche activity` CLI). When opts.Limit is
// set, the most recent Limit matching entries are returned instead (still
// oldest-first), which combined with opts.BeforeID lets a caller page a tail
// backwards into older history without ever scanning the full table.
func (s *Store) ReadActivityEntries(ctx context.Context, projectDir string, opts activitylog.ReadOptions) ([]activitylog.Entry, error) {
	query := `SELECT id, ts, kind, project_dir, task_id, attempt_id, workflow, step, result, state, COALESCE(message, '')
	          FROM activity_log WHERE 1 = 1`
	var args []interface{}
	if projectDir != "" {
		query += ` AND project_dir = ?`
		args = append(args, projectDir)
	}
	if !opts.Since.IsZero() {
		query += ` AND ts >= ?`
		args = append(args, formatTime(opts.Since))
	}
	if !opts.Until.IsZero() {
		query += ` AND ts <= ?`
		args = append(args, formatTime(opts.Until))
	}
	if opts.BeforeID > 0 {
		query += ` AND id < ?`
		args = append(args, opts.BeforeID)
	}
	if opts.FailuresOnly {
		query += ` AND ((kind = 'attempt_ended' AND state = 'failed') OR (kind = 'step_completed' AND result = 'fail'))`
	}
	if opts.Limit > 0 {
		query += ` ORDER BY id DESC LIMIT ?`
		args = append(args, opts.Limit)
	} else {
		query += ` ORDER BY ts ASC, id ASC`
	}

	rows, err := s.read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []activitylog.Entry
	for rows.Next() {
		var e activitylog.Entry
		var ts, kind string
		if err := rows.Scan(&e.ID, &ts, &kind, &e.ProjectDir, &e.TaskID, &e.AttemptID, &e.WorkflowName, &e.StepName, &e.Result, &e.State, &e.Message); err != nil {
			return nil, err
		}
		e.Timestamp = parseTime(ts)
		e.Kind = activitylog.EventKind(kind)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if opts.Limit > 0 {
		for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
			entries[i], entries[j] = entries[j], entries[i]
		}
	}
	return entries, nil
}

const maxErrorMessageLen = 1000

// truncateErrorMessage caps s to maxErrorMessageLen characters to prevent
// oversized agent output dumps from bloating the database. Full error
// details remain available in step logs.
func truncateErrorMessage(s string) string {
	if len(s) <= maxErrorMessageLen {
		return s
	}
	return s[:maxErrorMessageLen] + "... (truncated)"
}

// encodePathSet stores an attempt's path set as JSON, or "" when it has none.
func encodePathSet(set map[string][]string) string {
	if len(set) == 0 {
		return ""
	}
	b, err := json.Marshal(set)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodePathSet(s string) map[string][]string {
	if s == "" {
		return nil
	}
	var set map[string][]string
	if err := json.Unmarshal([]byte(s), &set); err != nil {
		return nil
	}
	return set
}
