package features_test

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/intent"
)

func init() { registerScenarios(initStaleDRAStepMatchingScenarios) }

type staleMatchWorld struct {
	w       *staleDRAWorld
	rowErr  error
	lockID  string
	lockErr error
}

// ensure loads the real requirements once per scenario, then lets scenarios
// mutate a private copy so the repository is never touched.
func (m *staleMatchWorld) ensure() error {
	if m.w.reqs != nil {
		return nil
	}
	return m.w.load()
}

func (m *staleMatchWorld) reset() {
	m.w = &staleDRAWorld{}
	m.rowErr, m.lockID, m.lockErr = nil, "", nil
}

func (m *staleMatchWorld) mutate(id string, f func(*intent.Requirement)) error {
	if err := m.ensure(); err != nil {
		return err
	}
	r, ok := m.w.reqs[id]
	if !ok {
		return fmt.Errorf("%s is missing", id)
	}
	c := *r
	f(&c)
	m.w.reqs[id] = &c
	return nil
}

func (m *staleMatchWorld) runRow(id string) error {
	if err := m.ensure(); err != nil {
		return err
	}
	m.w.checked = nil
	m.rowErr = m.w.notActiveDRA(id)
	return nil
}

func (m *staleMatchWorld) onlyChecked(id string) error {
	if len(m.w.checked) != 1 || m.w.checked[0] != id {
		return fmt.Errorf("checked %v, want only [%s]", m.w.checked, id)
	}
	return nil
}

func (m *staleMatchWorld) markStale(id string) error {
	return m.mutate(id, func(r *intent.Requirement) {
		r.Status = intent.StatusActive
		r.Body += "\nDRAs are described in charter.md.\n"
	})
}

func (m *staleMatchWorld) rowPasses() error {
	if m.rowErr != nil {
		return fmt.Errorf("row should pass: %v", m.rowErr)
	}
	return nil
}

func (m *staleMatchWorld) rowFails(id string) error {
	if m.rowErr == nil {
		return fmt.Errorf("row should fail naming %s but passed", id)
	}
	if !strings.Contains(m.rowErr.Error(), id) {
		return fmt.Errorf("failure does not name %s: %v", id, m.rowErr)
	}
	return nil
}

func (m *staleMatchWorld) lookup() error {
	if err := m.ensure(); err != nil {
		return err
	}
	r, err := lockedReqIn(m.w.reqs)
	m.lockErr = err
	if r != nil {
		m.lockID = r.ID
	}
	return nil
}

func (m *staleMatchWorld) found(id string) error {
	if m.lockErr != nil || m.lockID != id {
		return fmt.Errorf("found %q (err %v), want %s", m.lockID, m.lockErr, id)
	}
	return nil
}

func (m *staleMatchWorld) addOtherLocked() error {
	if err := m.ensure(); err != nil {
		return err
	}
	m.w.reqs["req-test-other"] = &intent.Requirement{
		ID: "req-test-other", Status: intent.StatusActive,
		Body: "The locked DRA image runs with no-new-privileges.",
	}
	return nil
}

func (m *staleMatchWorld) failsNamingOther() error {
	if m.lockErr == nil || !strings.Contains(m.lockErr.Error(), "req-test-other") {
		return fmt.Errorf("lookup should fail naming req-test-other, got %v", m.lockErr)
	}
	return nil
}

func (m *staleMatchWorld) reword(string, string) error {
	return m.mutate("req-b5c0", func(r *intent.Requirement) {
		r.Body = strings.NewReplacer("no-new-privileges", "nnp", "locked", "sealed").Replace(r.Body)
	})
}

// runStaleFeature runs the stale-DRA requirements feature in a nested godog
// suite (without this feature's own scenarios, to avoid recursion).
func (m *staleMatchWorld) runStaleFeature() error {
	var out strings.Builder
	status := godog.TestSuite{
		Name: "stale-dra-nested",
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			initRetireDraRequirementsScenarios(ctx)
			initStaleDRAIntentScenarios(ctx)
		},
		Options: &godog.Options{
			Format: "progress", Output: io.MultiWriter(io.Discard, &out),
			Paths: []string{"stale_dra_intent_requirements.feature"},
		},
	}.Run()
	if status != 0 {
		return fmt.Errorf("nested stale-DRA feature failed (status %d):\n%s", status, out.String())
	}
	return nil
}

func initStaleDRAStepMatchingScenarios(ctx *godog.ScenarioContext) {
	m := &staleMatchWorld{}
	m.reset()
	// "the project's intent requirements" is bound by retire_dra_requirements_test.go.
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) { m.reset(); return c, nil })
	ctx.Step(`^the stale-DRA outline runs for the id "([^"]*)"$`, m.runRow)
	ctx.Step(`^only requirement "([^"]*)" is checked$`, m.onlyChecked)
	ctx.Step(`^requirement "([^"]*)" is an active description of removed DRA behaviour$`, m.markStale)
	ctx.Step(`^the row passes$`, m.rowPasses)
	ctx.Step(`^the row fails naming "([^"]*)"$`, m.rowFails)
	ctx.Step(`^the locked-container requirement is looked up$`, m.lookup)
	ctx.Step(`^the requirement found is "([^"]*)"$`, m.found)
	ctx.Step(`^another active requirement describes a locked DRA image$`, m.addOtherLocked)
	ctx.Step(`^the lookup fails naming the other requirement$`, m.failsNamingOther)
	ctx.Step(`^req-b5c0 no longer contains the words "([^"]*)" and "([^"]*)"$`, m.reword)
	ctx.Step(`^the stale-DRA feature is run$`, func() error { return nil })
	ctx.Step(`^every scenario in it passes$`, m.runStaleFeature)
}
