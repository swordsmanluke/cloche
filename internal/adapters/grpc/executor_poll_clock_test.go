package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// pollingAgentRuntime is a fake agent for one container poll step: it reports
// polling if reportsPolling, and answers after answerAfter (0: never).
type pollingAgentRuntime struct {
	*fakeAgentRuntime
	reportsPolling bool
	answerAfter    time.Duration
	answer         string // the answer's result; "" is success
}

func (r *pollingAgentRuntime) Start(context.Context, ports.ContainerConfig) (string, error) {
	const id = "polling-agent"
	r.mu.Lock()
	r.stops[id] = make(chan struct{})
	r.mu.Unlock()
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		go func() {
			if r.reportsPolling {
				r.pool.NotifyPolling(id, es.StepName)
			}
			if r.answerAfter > 0 {
				time.Sleep(r.answerAfter)
				result := r.answer
				if result == "" {
					result = "success"
				}
				r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: result})
			}
		}()
		return nil
	})
	return id, nil
}

func TestDaemonExecutor_ContainerPollWaitAndCallerTimeout(t *testing.T) {
	const limit = 200 * time.Millisecond
	cases := []struct {
		name           string
		skip           string
		reportsPolling bool
		answerAfter    time.Duration
		pollTimeout    time.Duration
		answer         string
		want           string // the calling step's result
	}{
		{name: "the wait does not count", answerAfter: 3 * limit, want: "success"},
		{name: "with a skip command, the wait after it does not count", skip: "false", reportsPolling: true, answerAfter: 3 * limit, want: "success"},
		{name: "a skip command still running counts", skip: "sleep 60", answerAfter: 10 * limit, want: "timeout"},
		{name: "a failed answer is the calling step's fail", answerAfter: limit / 4, answer: "fail", want: "fail"},
		{name: "the poll step keeps its own timeout", pollTimeout: 3 * limit, want: "fail"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := &pollingAgentRuntime{fakeAgentRuntime: newFakeAgentRuntime(), reportsPolling: tc.reportsPolling, answerAfter: tc.answerAfter, answer: tc.answer}
			rt.pool = docker.NewContainerPool(rt)

			config := map[string]string{"poll": "check", "interval": "1s"}
			if tc.skip != "" {
				config["skip"] = tc.skip
			}
			if tc.pollTimeout > 0 {
				config["timeout"] = tc.pollTimeout.String()
			}
			callee := &domain.Workflow{
				Name: "waiter", Location: domain.LocationContainer, EntryStep: "wait",
				Steps:  map[string]*domain.Step{"wait": {Name: "wait", Type: domain.StepTypePoll, Config: config, Results: []string{"success", "fail", "timeout"}}},
				Wiring: []domain.Wire{{From: "wait", Result: "success", To: domain.StepDone}, {From: "wait", Result: "fail", To: domain.StepAbort}, {From: "wait", Result: "timeout", To: domain.StepAbort}},
			}
			caller := &domain.Workflow{
				Name: "main", Location: domain.LocationHost, EntryStep: "call",
				Steps: map[string]*domain.Step{"call": {
					Name: "call", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail", "timeout"},
					Config: map[string]string{"workflow_name": "waiter", "timeout": limit.String()},
				}},
				Wiring: []domain.Wire{
					{From: "call", Result: "success", To: domain.StepDone},
					{From: "call", Result: "fail", To: domain.StepAbort},
					{From: "call", Result: "timeout", To: domain.StepAbort},
				},
			}
			de := NewDaemonExecutor(DaemonExecutorConfig{
				Pool: rt.pool, ProjectDir: t.TempDir(), AttemptID: "att1", Image: "img",
				AllWFs: map[string]*domain.Workflow{"main": caller, "waiter": callee},
			})
			defer de.Close(false)

			run, err := engine.New(de).Run(context.Background(), caller)
			require.NoError(t, err)
			require.Len(t, run.StepExecutions, 1)
			assert.Equal(t, tc.want, run.StepExecutions[0].Result)
		})
	}
}
