package docker

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/netinfo"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/egress"
	"github.com/swordsmanluke/cloche/internal/domains"
	"github.com/swordsmanluke/cloche/internal/ports"
)

type spyRecorder struct{ got []domains.Observation }

func (s *spyRecorder) Record(o domains.Observation) { s.got = append(s.got, o) }

type starterSpy struct {
	calls int
	err   error
}

func (s *starterSpy) start(ctx context.Context, cfg ports.ContainerConfig, name string) (string, string, error) {
	s.calls++
	return "cloche-dns-" + name, "172.17.0.9", s.err
}

func TestRecorderArgs_SwitchOffStartsNothingAndChangesNothing(t *testing.T) {
	st := &starterSpy{}
	var lines []string
	args := recorderArgs(context.Background(), ports.ContainerConfig{}, "run1", st.start, func(l string) { lines = append(lines, l) })
	assert.Empty(t, args, "no --dns, no label")
	assert.Zero(t, st.calls, "no forwarder is requested")
	assert.Empty(t, lines)
}

func TestRecorderArgs_OnGivesTheForwarderAsResolver(t *testing.T) {
	st := &starterSpy{}
	args := recorderArgs(context.Background(), ports.ContainerConfig{RecordDomains: true}, "run1", st.start, func(string) {})
	assert.Equal(t, []string{"--dns", "172.17.0.9", "--label", "cloche.dns-sidecar=cloche-dns-run1"}, args)
	assert.Equal(t, 1, st.calls)
}

func TestRecorderArgs_RestrictedContainerGetsNoForwarder(t *testing.T) {
	st := &starterSpy{}
	cfg := ports.ContainerConfig{RecordDomains: true, Egress: &ports.EgressConfig{AllowHosts: []string{"a.test"}}}
	assert.Empty(t, recorderArgs(context.Background(), cfg, "run1", st.start, func(string) {}))
	assert.Zero(t, st.calls, "its egress sidecar records instead")
}

func TestRecorderArgs_ForwarderFailureIsNotAFailureOfTheRun(t *testing.T) {
	st := &starterSpy{err: errors.New("image check failed")}
	var lines []string
	args := recorderArgs(context.Background(), ports.ContainerConfig{RecordDomains: true}, "run1", st.start, func(l string) { lines = append(lines, l) })
	assert.Empty(t, args, "the container keeps its ordinary DNS settings")
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], "domain recording is off for this run")
}

// Through Runtime.Start with a fake docker: a failing forwarder leaves the
// create call exactly as a run without recording has it, and the start goes on.
func TestStart_RecordingOnWithFailingForwarderCreatesTheUsualContainer(t *testing.T) {
	log := fakeDockerCalls(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLOCHE_ADDR", "")
	old := startRecorder
	t.Cleanup(func() { startRecorder = old })
	st := &starterSpy{err: errors.New("nope")}
	startRecorder = st.start
	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-default", ProjectDir: proj, RecordDomains: true,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	_, _ = (&Runtime{}).Start(context.Background(), cfg)
	assert.Equal(t, 1, st.calls)
	assert.Equal(t, goldenDefaultCreate, createLine(t, callsOf(t, log), proj))
}

func TestStart_RecordingOffNeverAsksForAForwarder(t *testing.T) {
	log := fakeDockerCalls(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLOCHE_ADDR", "")
	old := startRecorder
	t.Cleanup(func() { startRecorder = old })
	st := &starterSpy{}
	startRecorder = st.start
	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-default", ProjectDir: proj,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	_, _ = (&Runtime{}).Start(context.Background(), cfg)
	assert.Zero(t, st.calls)
	got := createLine(t, callsOf(t, log), proj)
	assert.Equal(t, goldenDefaultCreate, got)
	assert.NotContains(t, got, "172.17.0.9")
}

func TestObservers_RestrictedDecisionsAndLookupsBecomeObservations(t *testing.T) {
	rec := &spyRecorder{}
	cfg := ports.ContainerConfig{RecordDomains: true, DomainRecorder: rec, ProjectDir: "/p", WorkflowName: "dev"}
	o := observersFor(cfg)
	o.decision(egress.Decision{Host: "ok.test", Port: "443", Decision: egress.DecisionAllowed})
	o.decision(egress.Decision{Host: "bad.test", Port: "22", Decision: egress.DecisionRefused})
	o.lookup(egress.Lookup{Name: "a.test"})
	assert.Equal(t, []domains.Observation{
		{Project: "/p", Workflow: "dev", Host: "ok.test", Decision: domains.Allowed},
		{Project: "/p", Workflow: "dev", Host: "bad.test", Decision: domains.Refused},
		{Project: "/p", Workflow: "dev", Host: "a.test", Decision: domains.None},
	}, rec.got)
}

func TestObservers_SwitchOffStoresNone(t *testing.T) {
	rec := &spyRecorder{}
	o := observersFor(ports.ContainerConfig{DomainRecorder: rec, ProjectDir: "/p"})
	o.decision(egress.Decision{Host: "ok.test", Decision: egress.DecisionAllowed})
	o.lookup(egress.Lookup{Name: "a.test"})
	assert.Empty(t, rec.got)
}

// The forwarder is started from the checksum-verified sidecar image, through
// sidecar.Ensure, and gets only its own arguments.
func TestStartDNSRecorder_UsesTheVerifiedImageAndOnlyForwarderArgs(t *testing.T) {
	fakeDockerCalls(t)
	f := useFakeSidecar(t)
	cfg := ports.ContainerConfig{RecordDomains: true, RunID: "r1"}
	name, ip, err := startDNSRecorder(context.Background(), cfg, "r1")
	require.NoError(t, err)
	assert.Equal(t, "cloche-dns-r1", name)
	assert.Equal(t, "10.0.0.2", ip)
	assert.True(t, f.built, "built from the verified build context")
	var create string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "create") {
			create = c
		}
	}
	assert.Contains(t, create, "cloche-sidecar:")
	assert.Contains(t, create, "--dns-listen :53 --dns-upstream 8.8.8.8:53 --dns-upstream 8.8.4.4:53")
	assert.Contains(t, create, "--read-only")
	assert.NotContains(t, create, "--allow")
}

// With the forwarder as resolver the ordinary public resolvers are not also
// given, or lookups would bypass it.
func TestStart_RecordingOnReplacesTheDefaultResolvers(t *testing.T) {
	log := fakeDockerCalls(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLOCHE_ADDR", "")
	old := startRecorder
	t.Cleanup(func() { startRecorder = old })
	st := &starterSpy{}
	startRecorder = st.start
	proj := t.TempDir()
	cfg := ports.ContainerConfig{Image: "proj:latest", RunID: "run-default", ProjectDir: proj, RecordDomains: true,
		SeedPush: &ports.PushSeed{RepoDir: proj, BaseSHA: "unused"}}
	_, _ = (&Runtime{}).Start(context.Background(), cfg)
	got := createLine(t, callsOf(t, log), proj)
	assert.Contains(t, got, "--dns 172.17.0.9")
	assert.NotContains(t, got, "8.8.8.8")
}

// A recording-only run has no allowlist, so neither the forwarder nor the
// agent container gets the CA: the saved record, notice and marker name none.
func TestStartDNSRecorder_ConfiguredCAIsNotDisclosed(t *testing.T) {
	fakeDockerCalls(t)
	f := useFakeSidecar(t)
	f.ca = config.SidecarConfig{CAPath: "/etc/corp-ca", Source: "/home/u/.config/cloche/config"}
	proj, logDir := t.TempDir(), t.TempDir()
	cfg := ports.ContainerConfig{RecordDomains: true, RunID: "r-ca", ProjectDir: proj, RunLogDir: logDir}
	_, _, err := startDNSRecorder(context.Background(), cfg, "r-ca")
	require.NoError(t, err)

	info, err := netinfo.Load(proj, "r-ca")
	require.NoError(t, err)
	require.NotNil(t, info.Sidecar)
	assert.Empty(t, info.Sidecar.Customisations)
	disclosed, err := json.Marshal(info.Sidecar)
	require.NoError(t, err)
	logged := ""
	require.NoError(t, filepath.WalkDir(logDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		logged += string(b)
		return err
	}))
	for _, text := range []string{string(disclosed), logged} {
		assert.NotContains(t, text, "/etc/corp-ca")
		assert.NotContains(t, text, "CA ")
		assert.NotContains(t, text, "certificate")
	}
	assert.NotEmpty(t, logged, "the run log has the marker")
}
