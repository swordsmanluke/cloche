package docker

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSweepDocker is an in-memory sweepDocker.
type fakeSweepDocker struct {
	containers   []ServiceContainer
	networks     map[string]string // name -> attempt
	attached     map[string]bool   // network name -> a container is attached
	listErr      error
	failRemoveOf map[string]bool // container name -> removal fails
	removedC     []string
	removedN     []string
}

func (f *fakeSweepDocker) ListServiceContainers(context.Context) ([]ServiceContainer, error) {
	return f.containers, f.listErr
}
func (f *fakeSweepDocker) ListNetworks(context.Context) ([]ServiceNetwork, error) {
	var out []ServiceNetwork
	for n, a := range f.networks {
		out = append(out, ServiceNetwork{Name: n, Attempt: a})
	}
	return out, nil
}
func (f *fakeSweepDocker) RemoveContainer(_ context.Context, name string) error {
	if f.failRemoveOf[name] {
		return errors.New("boom")
	}
	f.removedC = append(f.removedC, name)
	return nil
}
func (f *fakeSweepDocker) RemoveNetworkIfEmpty(_ context.Context, name string) error {
	if f.attached[name] {
		return nil
	}
	f.removedN = append(f.removedN, name)
	return nil
}

func never(string) bool { return false }

func TestSweep_OrphanRemovedWithEmptyNetwork(t *testing.T) {
	f := &fakeSweepDocker{
		containers: []ServiceContainer{{"a1-db", "a1", false}, {"a1-cache", "a1", false}},
		networks:   map[string]string{"net-a1": "a1"},
	}
	n, err := SweepServices(context.Background(), f, never)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	sort.Strings(f.removedC)
	assert.Equal(t, []string{"a1-cache", "a1-db"}, f.removedC)
	assert.Equal(t, []string{"net-a1"}, f.removedN)
}

func TestSweep_RunningAttemptUntouched(t *testing.T) {
	f := &fakeSweepDocker{
		containers: []ServiceContainer{{"a2-db", "a2", false}},
		networks:   map[string]string{"net-a2": "a2"},
	}
	n, err := SweepServices(context.Background(), f, func(a string) bool { return a == "a2" })
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Empty(t, f.removedC)
	assert.Empty(t, f.removedN)
}

func TestSweep_KeepLabelSurvives(t *testing.T) {
	f := &fakeSweepDocker{
		containers: []ServiceContainer{{"a3-db", "a3", true}, {"a3-x", "a3", false}},
		networks:   map[string]string{"net-a3": "a3"},
	}
	n, err := SweepServices(context.Background(), f, never)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Empty(t, f.removedC)
	assert.Empty(t, f.removedN)
}

func TestSweep_AttachedNetworkSurvives(t *testing.T) {
	f := &fakeSweepDocker{
		containers: []ServiceContainer{{"a4-db", "a4", false}},
		networks:   map[string]string{"net-a4": "a4"},
		attached:   map[string]bool{"net-a4": true},
	}
	_, err := SweepServices(context.Background(), f, never)
	require.NoError(t, err)
	assert.Equal(t, []string{"a4-db"}, f.removedC)
	assert.Empty(t, f.removedN)
}

func TestSweep_FailureOfOneAttemptDoesNotStopOthers(t *testing.T) {
	f := &fakeSweepDocker{
		containers:   []ServiceContainer{{"a5-db", "a5", false}, {"a6-db", "a6", false}},
		networks:     map[string]string{"net-a5": "a5", "net-a6": "a6"},
		failRemoveOf: map[string]bool{"a5-db": true},
	}
	n, err := SweepServices(context.Background(), f, never)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a5-db")
	assert.Equal(t, 1, n)
	assert.Equal(t, []string{"a6-db"}, f.removedC)
	assert.Equal(t, []string{"net-a6"}, f.removedN)
}

func TestSweep_ListFailureIsErrorAndReportedAsWarning(t *testing.T) {
	f := &fakeSweepDocker{listErr: errors.New("docker down")}
	n, err := SweepServices(context.Background(), f, never)
	require.Error(t, err)
	assert.Zero(t, n)

	var buf bytes.Buffer
	ReportServiceSweep(&buf, n, err)
	assert.Contains(t, buf.String(), "warning: failed to sweep orphaned services: ")
	assert.NotContains(t, buf.String(), "startup:")
}

func TestReportServiceSweep_Silent(t *testing.T) {
	var buf bytes.Buffer
	ReportServiceSweep(&buf, 0, nil)
	assert.Empty(t, buf.String())
	ReportServiceSweep(&buf, 2, nil)
	assert.Equal(t, "startup: removed services of 2 orphaned attempt(s)\n", buf.String())
}
