package dra

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// SessionsFile is the daemon's record of each DRA's named Claude Code
// session, under the project's gitignored runtime directory .cloche/runs/.
const SessionsFile = "dra-sessions.json"

// Session is what the daemon remembers about one DRA between wake-ups.
type Session struct {
	// ID is the named Claude Code session (--session-id the first time,
	// --resume afterwards). Empty until the first wake-up.
	ID string `json:"session_id,omitempty"`
	// LastRunID is the run record of the latest wake-up, LastWakeAt when it
	// started, LastResult how it ended ("running", "succeeded", "failed",
	// "cancelled" after `cloche stop`, or "parked" by the budget cap) and
	// LastMode how the session was obtained ("created", "resumed" or
	// "fallback": resume failed and a new session was started). A stopped
	// or parked wake-up keeps the previous ID and has no LastMode.
	LastRunID  string    `json:"last_run_id,omitempty"`
	LastWakeAt time.Time `json:"last_wake_at,omitempty"`
	LastResult string    `json:"last_result,omitempty"`
	LastMode   string    `json:"last_mode,omitempty"`
}

// Session modes.
const (
	ModeCreated  = "created"
	ModeResumed  = "resumed"
	ModeFallback = "fallback"
)

var sessionMu sync.Mutex

// SessionsPath is the sessions file of a project.
func SessionsPath(projectDir string) string {
	return filepath.Join(projectDir, ".cloche", "runs", SessionsFile)
}

// LoadSessions reads every DRA's session record, keyed by DRA name. A
// missing file is an empty map.
func LoadSessions(projectDir string) (map[string]Session, error) {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	return loadSessions(projectDir)
}

func loadSessions(projectDir string) (map[string]Session, error) {
	out := map[string]Session{}
	data, err := os.ReadFile(SessionsPath(projectDir))
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("reading %s: %w", SessionsPath(projectDir), err)
	}
	return out, nil
}

// UpdateSession applies mutate to the named DRA's record and saves it.
func UpdateSession(projectDir, name string, mutate func(*Session)) error {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	all, err := loadSessions(projectDir)
	if err != nil {
		return err
	}
	s := all[name]
	mutate(&s)
	all[name] = s
	return saveSessions(projectDir, all)
}

func saveSessions(projectDir string, all map[string]Session) error {
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	path := SessionsPath(projectDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// NewSessionID returns a random UUID (version 4), the form Claude Code's
// --session-id requires.
func NewSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// WakeRunStore is what SettleInterruptedWakes needs from the run store.
type WakeRunStore interface {
	ListProjects(ctx context.Context) ([]string, error)
	GetRun(ctx context.Context, id string) (*domain.Run, error)
}

// SettleInterruptedWakes is the daemon's startup fix-up for wakes a restart
// interrupted. The goroutine that records a wake's outcome in the session
// file died with the old daemon, so a session still saying "running" whose
// run is now terminal (FailStaleRuns has failed it) or gone would show
// "running" forever. Each such session takes the run's final state, or
// "failed" when the run is missing. It returns how many sessions it settled;
// a project whose sessions cannot be read or saved is reported in err and
// the rest are still settled.
func SettleInterruptedWakes(ctx context.Context, runs WakeRunStore) (int, error) {
	projects, err := runs.ListProjects(ctx)
	if err != nil {
		return 0, err
	}
	var settled int
	var errs []error
	for _, dir := range projects {
		n, err := settleProject(ctx, dir, runs)
		settled += n
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
		}
	}
	return settled, errors.Join(errs...)
}

func settleProject(ctx context.Context, projectDir string, runs WakeRunStore) (int, error) {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	all, err := loadSessions(projectDir)
	if err != nil {
		return 0, err
	}
	var n int
	for name, s := range all {
		if s.LastResult != "running" {
			continue
		}
		result := string(domain.RunStateFailed)
		// A lookup error is a missing run: GetRun does not tell the two
		// apart, and at startup no wake is in flight to be wrong about.
		if run, err := runs.GetRun(ctx, s.LastRunID); err == nil && run != nil {
			if !runEnded(run.State) {
				continue
			}
			result = string(run.State)
		}
		s.LastResult = result
		all[name] = s
		n++
	}
	if n == 0 {
		return 0, nil
	}
	return n, saveSessions(projectDir, all)
}

func runEnded(s domain.RunState) bool {
	switch s {
	case domain.RunStateSucceeded, domain.RunStateFailed, domain.RunStateCancelled:
		return true
	}
	return false
}
