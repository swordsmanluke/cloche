package features_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
)

// tokenLimitCtx holds per-scenario state for token-limit BDD scenarios.
type tokenLimitCtx struct {
	// L1 state
	dslContent      string
	parsedWorkflows map[string]*domain.Workflow
	dslParseErr     error

	// L2 state
	engineWf            *domain.Workflow
	run                 *domain.Run
	mu                  sync.Mutex
	executorCallCount   int            // total across all steps
	executorCallsByStep map[string]int // per-step call counts
}

func (s *tokenLimitCtx) reset() {
	*s = tokenLimitCtx{}
}

// ─── L1: DSL parsing steps ───────────────────────────────────────────────────

func (s *tokenLimitCtx) aTokenLimitDSLFileContaining(content *godog.DocString) error {
	s.dslContent = content.Content
	return nil
}

func (s *tokenLimitCtx) theTokenLimitDSLFileIsParsed() error {
	workflows, err := dsl.ParseAll(s.dslContent)
	s.parsedWorkflows = workflows
	s.dslParseErr = err
	if err != nil {
		return nil
	}
	for _, wf := range workflows {
		s.dslParseErr = wf.Validate()
		if s.dslParseErr != nil {
			break
		}
	}
	return nil
}

func (s *tokenLimitCtx) noTokenLimitParseErrorIsReturned() error {
	if s.dslParseErr != nil {
		return fmt.Errorf("unexpected parse error: %w", s.dslParseErr)
	}
	return nil
}

func (s *tokenLimitCtx) stepHasConfigValue(stepName, workflowName, key, value string) error {
	wf, ok := s.parsedWorkflows[workflowName]
	if !ok {
		return fmt.Errorf("workflow %q not found", workflowName)
	}
	step, ok := wf.Steps[stepName]
	if !ok {
		return fmt.Errorf("step %q not found in workflow %q", stepName, workflowName)
	}
	got, ok := step.Config[key]
	if !ok {
		return fmt.Errorf("step %q in workflow %q has no config key %q", stepName, workflowName, key)
	}
	if got != value {
		return fmt.Errorf("step %q config[%q] = %q, want %q", stepName, key, got, value)
	}
	return nil
}

func (s *tokenLimitCtx) workflowHasConfigValue(workflowName, key, value string) error {
	wf, ok := s.parsedWorkflows[workflowName]
	if !ok {
		return fmt.Errorf("workflow %q not found", workflowName)
	}
	got, ok := wf.Config[key]
	if !ok {
		return fmt.Errorf("workflow %q has no config key %q", workflowName, key)
	}
	if got != value {
		return fmt.Errorf("workflow %q config[%q] = %q, want %q", workflowName, key, got, value)
	}
	return nil
}

func (s *tokenLimitCtx) stepHasImplicitResultWiredTo(stepName, workflowName, result, target string) error {
	wf, ok := s.parsedWorkflows[workflowName]
	if !ok {
		return fmt.Errorf("workflow %q not found", workflowName)
	}
	for _, w := range wf.Wiring {
		if w.From == stepName && w.Result == result && w.Implicit {
			if w.To != target {
				return fmt.Errorf("step %q has implicit %q wire to %q, want %q", stepName, result, w.To, target)
			}
			return nil
		}
	}
	return fmt.Errorf("step %q in workflow %q has no implicit %q wire", stepName, workflowName, result)
}

func (s *tokenLimitCtx) workflowWireFromAnyStepGoesTo(workflowName, result, target string) error {
	wf, ok := s.parsedWorkflows[workflowName]
	if !ok {
		return fmt.Errorf("workflow %q not found", workflowName)
	}
	for stepName := range wf.Steps {
		found := false
		for _, w := range wf.Wiring {
			if w.From == stepName && w.Result == result {
				if w.To != target {
					return fmt.Errorf("step %q has %q wire to %q, want %q", stepName, result, w.To, target)
				}
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("step %q in workflow %q has no %q wire", stepName, workflowName, result)
		}
	}
	return nil
}

func (s *tokenLimitCtx) aTokenLimitParseErrorIsReturned() error {
	if s.dslParseErr == nil {
		return errors.New("expected a parse/validation error but got none")
	}
	return nil
}

func (s *tokenLimitCtx) theTokenLimitErrorMentions(keyword string) error {
	if s.dslParseErr == nil {
		return errors.New("no error to inspect")
	}
	if !strings.Contains(s.dslParseErr.Error(), keyword) {
		return fmt.Errorf("error %q does not mention %q", s.dslParseErr.Error(), keyword)
	}
	return nil
}

// ─── L2: Engine enforcement steps ────────────────────────────────────────────

// parseSingleStepWorkflow parses a DSL string and stores the resulting workflow.
func (s *tokenLimitCtx) parseSingleStepWorkflow(dslContent string) error {
	workflows, err := dsl.ParseAll(dslContent)
	if err != nil {
		return err
	}
	wf := workflows["test"]
	if wf == nil {
		return errors.New("workflow 'test' not found after parsing")
	}
	s.engineWf = wf
	s.executorCallsByStep = make(map[string]int)
	return nil
}

// makeExecutor builds a counting executor that returns controlled token usage.
// usagePerStep maps step names to specific usage; defaultUsage applies to all others.
func (s *tokenLimitCtx) makeExecutor(usagePerStep map[string]*domain.TokenUsage, defaultUsage *domain.TokenUsage) engine.StepExecutor {
	return engine.StepExecutorFunc(func(_ context.Context, step *domain.Step) (domain.StepResult, error) {
		s.mu.Lock()
		s.executorCallCount++
		s.executorCallsByStep[step.Name]++
		s.mu.Unlock()

		usage := defaultUsage
		if u, ok := usagePerStep[step.Name]; ok {
			usage = u
		}
		return domain.StepResult{Result: "success", Usage: usage}, nil
	})
}

// runEngine runs the engine with the given executor and captures the result.
func (s *tokenLimitCtx) runEngine(exec engine.StepExecutor) error {
	eng := engine.New(exec)
	run, err := eng.Run(context.Background(), s.engineWf)
	s.run = run
	return err
}

// ─── Step registration ────────────────────────────────────────────────────────

func init() { registerScenarios(initTokenLimitScenarios) }

func initTokenLimitScenarios(ctx *godog.ScenarioContext) {
	s := &tokenLimitCtx{}
	ctx.Before(func(_ context.Context, _ *godog.Scenario) (context.Context, error) {
		s.reset()
		return nil, nil
	})

	// L1: DSL parsing
	ctx.Step(`^a token-limit DSL file containing:$`, s.aTokenLimitDSLFileContaining)
	ctx.Step(`^the token-limit DSL file is parsed$`, s.theTokenLimitDSLFileIsParsed)
	ctx.Step(`^no token-limit parse error is returned$`, s.noTokenLimitParseErrorIsReturned)
	ctx.Step(`^step "([^"]*)" in workflow "([^"]*)" has a "([^"]*)" config value of "([^"]*)"$`, s.stepHasConfigValue)
	ctx.Step(`^workflow "([^"]*)" has a "([^"]*)" config value of "([^"]*)"$`, s.workflowHasConfigValue)
	ctx.Step(`^step "([^"]*)" in workflow "([^"]*)" has an implicit "([^"]*)" result wired to "([^"]*)"$`, s.stepHasImplicitResultWiredTo)
	ctx.Step(`^in workflow "([^"]*)" the wire from any step on "([^"]*)" goes to "([^"]*)"$`, s.workflowWireFromAnyStepGoesTo)
	ctx.Step(`^a token-limit parse error is returned$`, s.aTokenLimitParseErrorIsReturned)
	ctx.Step(`^the token-limit error mentions "([^"]*)"$`, s.theTokenLimitErrorMentions)

	// L2: Engine enforcement
}
