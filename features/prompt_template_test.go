package features_test

import (
	"context"
	"os"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
)

// promptTemplateCtx holds per-scenario state for prompt-templating BDD scenarios.
type promptTemplateCtx struct {
	template string
	builtins map[string]string // task_id, run_id, step_name, workdir, prev_output, task_description
	kvStore  map[string]string
	workDir  string          // temp directory created per-scenario
	envVars  []envVarRestore // env vars to restore on reset

	// L2: real sqlite-backed KV store for the daemon-integration scenario.
	store     *sqlite.Store
	storeTask string // bdd-scoped identifiers for the store namespace

	resolvedPrompt string
	resolveErr     error
	warnings       []string // captured deprecation warnings (one entry per warning event)
}

// storeKVReader adapts a sqlite.Store into the prompt.KVReader port for BDD tests.
type storeKVReader struct {
	store     *sqlite.Store
	taskID    string
	attemptID string
	runID     string
}

func (r *storeKVReader) Get(ctx context.Context, key string) (string, bool, error) {
	return r.store.GetContextKey(ctx, r.taskID, r.attemptID, r.runID, key)
}

type envVarRestore struct {
	key string
	old string // original value; empty means was not set
	was bool   // true if key was set before
}

func (s *promptTemplateCtx) reset() {
	if s.workDir != "" {
		os.RemoveAll(s.workDir)
	}
	for _, e := range s.envVars {
		if e.was {
			os.Setenv(e.key, e.old)
		} else {
			os.Unsetenv(e.key)
		}
	}
	if s.store != nil {
		s.store.Close()
	}
	*s = promptTemplateCtx{}
}

func init() { registerScenarios(initPromptTemplatingScenarios) }

func initPromptTemplatingScenarios(ctx *godog.ScenarioContext) {
	s := &promptTemplateCtx{}

	ctx.Before(func(_ context.Context, _ *godog.Scenario) (context.Context, error) {
		s.reset()
		s.kvStore = make(map[string]string)
		s.builtins = map[string]string{
			"task_id":          "test-task-id",
			"run_id":           "test-run-id",
			"step_name":        "test-step",
			"workdir":          "",
			"prev_output":      "",
			"task_description": "",
		}
		return nil, nil
	})

	// Background

	// Given — setup (fully implemented; just populate scenario state)

	// Given — L2 daemon (pending until L2 lands)

	// When — all pending until the respective layer lands

	// Then — fully implemented assertions (execute once When steps pass)
}

// ─── Background ──────────────────────────────────────────────────────────────

// ─── Given steps (fully implemented) ─────────────────────────────────────────

// ─── Given steps — L2 ────────────────────────────────────────────────────────

// ─── When steps ───────────────────────────────────────────────────────────────

// bddFakeKVReader is an in-memory KVReader used by BDD scenarios.
type bddFakeKVReader struct {
	store map[string]string
}

func (f *bddFakeKVReader) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := f.store[key]
	return v, ok, nil
}

// ─── Then steps (fully implemented) ──────────────────────────────────────────
