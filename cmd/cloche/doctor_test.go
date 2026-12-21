package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// TestCheckResult_statusString verifies status label mapping.
func TestCheckResult_statusString(t *testing.T) {
	tests := []struct {
		status checkStatus
		want   string
	}{
		{checkOK, "ok"},
		{checkWarning, "warning"},
		{checkFail, "FAIL"},
	}
	for _, tt := range tests {
		r := checkResult{status: tt.status}
		if got := r.statusString(); got != tt.want {
			t.Errorf("statusString() = %q, want %q", got, tt.want)
		}
	}
}

// TestCheckDocker_notFound simulates a missing docker binary.
func TestCheckDocker_notFound(t *testing.T) {
	// Override PATH so docker is not found.
	origPath := os.Getenv("PATH")
	t.Cleanup(func() { os.Setenv("PATH", origPath) })
	os.Setenv("PATH", t.TempDir()) // empty directory — no docker binary

	dr := &doctorRunner{}
	result := dr.checkDocker()
	if result.status != checkFail {
		t.Errorf("expected checkFail, got %v", result.status)
	}
	if result.remediation == "" {
		t.Error("expected non-empty remediation")
	}
}

// TestCheckBaseImage_notFound simulates both base images missing.
func TestCheckBaseImage_notFound(t *testing.T) {
	// Override PATH so docker is not found (image inspect will fail).
	origPath := os.Getenv("PATH")
	t.Cleanup(func() { os.Setenv("PATH", origPath) })
	os.Setenv("PATH", t.TempDir())

	dr := &doctorRunner{}
	result := dr.checkBaseImage()
	if result.status != checkFail {
		t.Errorf("expected checkFail, got %v", result.status)
	}
	if !strings.Contains(result.remediation, "make docker-base") {
		t.Errorf("expected remediation to mention 'make docker-base', got %q", result.remediation)
	}
}

// TestCheckDaemon_unreachable verifies failure when no daemon is listening.
func TestCheckDaemon_unreachable(t *testing.T) {
	dr := &doctorRunner{addr: "127.0.0.1:19999"} // nothing listens here
	result := dr.checkDaemon()
	if result.status != checkFail {
		t.Errorf("expected checkFail, got %v", result.status)
	}
	if result.remediation == "" {
		t.Error("expected non-empty remediation")
	}
}

// TestCheckAuth_apiKeySet verifies OK when ANTHROPIC_API_KEY is present.
func TestCheckAuth_apiKeySet(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "test-key")

	dr := &doctorRunner{}
	result := dr.checkAuth()
	if result.status != checkOK {
		t.Errorf("expected checkOK, got %v", result.status)
	}
	if !strings.Contains(result.detail, "ANTHROPIC_API_KEY") {
		t.Errorf("expected detail to mention ANTHROPIC_API_KEY, got %q", result.detail)
	}
}

func writeClaudeEnv(t *testing.T, content string, mode os.FileMode) *doctorRunner {
	t.Helper()
	t.Setenv("ANTHROPIC_API_KEY", "")
	dir := t.TempDir()
	cred := filepath.Join(dir, ".cloche", "credentials")
	if err := os.MkdirAll(cred, 0755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(cred, "claude.env")
	if err := os.WriteFile(f, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	os.Chmod(f, mode)
	return &doctorRunner{projectDir: dir}
}

// TestCheckAuth_claudeEnv verifies OK for a 0600 claude.env holding the token.
func TestCheckAuth_claudeEnv(t *testing.T) {
	dr := writeClaudeEnv(t, "# token\nCLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-x\n", 0600)
	if r := dr.checkAuth(); r.status != checkOK || !strings.Contains(r.detail, "claude.env") {
		t.Errorf("expected checkOK for claude.env, got %v (%q)", r.status, r.detail)
	} else {
		for _, want := range []string{"at each container start", ".cloche/credentials/claude.env"} {
			if !strings.Contains(r.detail, want) {
				t.Errorf("detail %q missing %q", r.detail, want)
			}
		}
		for _, bad := range []string{"baked", "rebuild"} {
			if strings.Contains(r.detail, bad) {
				t.Errorf("detail %q still mentions %q", r.detail, bad)
			}
		}
	}
}

// TestCheckAuth_claudeEnvTooOpen warns when others can read the token, and
// never prints it.
func TestCheckAuth_claudeEnvTooOpen(t *testing.T) {
	dr := writeClaudeEnv(t, "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-secret\n", 0644)
	r := dr.checkAuth()
	if r.status != checkWarning || !strings.Contains(r.remediation, "chmod 600") {
		t.Errorf("expected chmod warning, got %v (%q)", r.status, r.remediation)
	}
	if strings.Contains(r.detail+r.remediation, "secret") {
		t.Error("token leaked into doctor output")
	}
}

// TestCheckAuth_claudeEnvNoToken warns when the file lacks the variable.
func TestCheckAuth_claudeEnvNoToken(t *testing.T) {
	dr := writeClaudeEnv(t, "# empty\nCLAUDE_CODE_OAUTH_TOKEN=\n", 0600)
	if r := dr.checkAuth(); r.status != checkWarning {
		t.Errorf("expected checkWarning, got %v", r.status)
	} else if r := dr.checkAuth(); !strings.Contains(r.remediation, "CLAUDE_CODE_OAUTH_TOKEN") ||
		strings.Contains(r.remediation, "rebuild") || strings.Contains(r.remediation, "image") {
		t.Errorf("bad remediation: %q", r.remediation)
	}
}

// TestCheckAuth_noCreds verifies warning when no credentials exist.
func TestCheckAuth_noCreds(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")

	// A host session in ~/.claude no longer counts: containers do not get it.
	fakeHome := t.TempDir()
	os.MkdirAll(filepath.Join(fakeHome, ".claude"), 0755)
	os.WriteFile(filepath.Join(fakeHome, ".claude", "credentials"), []byte("fake"), 0600)
	origHome := os.Getenv("HOME")
	t.Cleanup(func() { os.Setenv("HOME", origHome) })
	os.Setenv("HOME", fakeHome)

	dr := &doctorRunner{projectDir: t.TempDir()}
	result := dr.checkAuth()
	if result.status != checkWarning {
		t.Errorf("expected checkWarning, got %v", result.status)
	}
	if result.remediation == "" {
		t.Error("expected non-empty remediation")
	}
	if !strings.Contains(result.remediation, "claude.env") || strings.Contains(result.remediation, "rebuild") {
		t.Errorf("bad remediation: %q", result.remediation)
	}
}

// TestDoctorRunner_printResults_allPass verifies "All checks passed" is printed.
func TestDoctorRunner_printResults_allPass(t *testing.T) {
	// Redirect stdout.
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	dr := &doctorRunner{}
	dr.printResults([]checkResult{
		{label: "Checking foo", status: checkOK},
		{label: "Checking bar", status: checkOK, detail: "v1.2.3"},
	})

	w.Close()
	os.Stdout = old

	var buf strings.Builder
	tmp := make([]byte, 4096)
	for {
		n, err := r.Read(tmp)
		buf.Write(tmp[:n])
		if err != nil {
			break
		}
	}
	output := buf.String()

	if !strings.Contains(output, "All checks passed.") {
		t.Errorf("expected 'All checks passed.' in output, got:\n%s", output)
	}
}

// TestDoctorRunner_printResults_withFailure verifies failure output.
func TestDoctorRunner_printResults_withFailure(t *testing.T) {
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	dr := &doctorRunner{}
	dr.printResults([]checkResult{
		{label: "Checking foo", status: checkFail, remediation: "Fix it with: foo --repair"},
	})

	w.Close()
	os.Stdout = old

	var buf strings.Builder
	tmp := make([]byte, 4096)
	for {
		n, err := r.Read(tmp)
		buf.Write(tmp[:n])
		if err != nil {
			break
		}
	}
	output := buf.String()

	if !strings.Contains(output, "FAIL") {
		t.Errorf("expected FAIL in output, got:\n%s", output)
	}
	if !strings.Contains(output, "Fix it with: foo --repair") {
		t.Errorf("expected remediation in output, got:\n%s", output)
	}
}

// TestDoctorRunner_printResults_verboseTogglesDetail verifies that --verbose
// controls whether a passing check's detail is shown: without it, only "ok"
// prints; with it, "ok (<detail>)" prints. Previously both branches of this
// logic were identical, so detail always showed regardless of the flag.
func TestDoctorRunner_printResults_verboseTogglesDetail(t *testing.T) {
	results := []checkResult{
		{label: "Checking base image", status: checkOK, detail: "cloche-base:latest"},
	}

	quiet := captureStdout(t, func() {
		dr := &doctorRunner{verbose: false}
		dr.printResults(results)
	})
	if strings.Contains(quiet, "cloche-base:latest") {
		t.Errorf("expected detail hidden without --verbose, got:\n%s", quiet)
	}

	verbose := captureStdout(t, func() {
		dr := &doctorRunner{verbose: true}
		dr.printResults(results)
	})
	if !strings.Contains(verbose, "ok (cloche-base:latest)") {
		t.Errorf("expected detail shown with --verbose, got:\n%s", verbose)
	}
}

// TestCheckSSHKey_notConfigured verifies OK when ssh_key is not set.
func TestCheckSSHKey_notConfigured(t *testing.T) {
	dir := t.TempDir()
	dr := &doctorRunner{projectDir: dir}
	result := dr.checkSSHKey()
	if result.status != checkOK {
		t.Errorf("expected checkOK when ssh_key not set, got %v (detail: %q)", result.status, result.detail)
	}
	if result.detail != "not configured" {
		t.Errorf("expected detail %q, got %q", "not configured", result.detail)
	}
}

// TestCheckSSHKey_fileExists verifies OK when ssh_key points to an existing readable file.
func TestCheckSSHKey_fileExists(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyFile, []byte("fake-key"), 0600); err != nil {
		t.Fatal(err)
	}

	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte("[git]\nssh_key = \""+keyFile+"\"\n"), 0644)

	dr := &doctorRunner{projectDir: dir}
	result := dr.checkSSHKey()
	if result.status != checkOK {
		t.Errorf("expected checkOK for existing key file, got %v (detail: %q)", result.status, result.detail)
	}
	if result.detail != keyFile {
		t.Errorf("expected detail to be the key path %q, got %q", keyFile, result.detail)
	}
}

// TestCheckSSHKey_fileMissing verifies warning when ssh_key points to a nonexistent file.
func TestCheckSSHKey_fileMissing(t *testing.T) {
	dir := t.TempDir()
	missingKey := filepath.Join(dir, "nonexistent_key")

	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte("[git]\nssh_key = \""+missingKey+"\"\n"), 0644)

	dr := &doctorRunner{projectDir: dir}
	result := dr.checkSSHKey()
	if result.status != checkWarning {
		t.Errorf("expected checkWarning for missing key file, got %v (detail: %q)", result.status, result.detail)
	}
	if result.remediation == "" {
		t.Error("expected non-empty remediation")
	}
	if !strings.Contains(result.remediation, "ssh_key") {
		t.Errorf("expected remediation to mention ssh_key, got %q", result.remediation)
	}
}

// TestCheckSSHKey_tildeExpansion verifies that ~/... paths are expanded before the file check.
func TestCheckSSHKey_tildeExpansion(t *testing.T) {
	// Write key to the real home directory to simulate a tilde path resolving to an existing file.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("cannot determine home dir")
	}
	keyFile := filepath.Join(home, ".ssh", "cloche_test_key_doctor")
	// Ensure the file exists for this test and remove it after.
	os.MkdirAll(filepath.Dir(keyFile), 0700)
	if err := os.WriteFile(keyFile, []byte("fake"), 0600); err != nil {
		t.Skipf("cannot write test key file: %v", err)
	}
	defer os.Remove(keyFile)

	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte("[git]\nssh_key = \"~/.ssh/cloche_test_key_doctor\"\n"), 0644)

	dr := &doctorRunner{projectDir: dir}
	result := dr.checkSSHKey()
	if result.status != checkOK {
		t.Errorf("expected checkOK after tilde expansion to existing file, got %v (detail: %q)", result.status, result.detail)
	}
}

// TestCheckSSHKey_globalConfig verifies the check picks up ssh_key from the global config.
func TestCheckSSHKey_globalConfig(t *testing.T) {
	// Use a temp project dir (no project-level ssh_key).
	dir := t.TempDir()
	missingKey := filepath.Join(dir, "global_missing_key")

	// Temporarily redirect HOME so LoadGlobal reads our fake global config.
	fakeHome := t.TempDir()
	origHome := os.Getenv("HOME")
	t.Cleanup(func() { os.Setenv("HOME", origHome) })
	os.Setenv("HOME", fakeHome)

	globalCfgDir := filepath.Join(fakeHome, ".config", "cloche")
	os.MkdirAll(globalCfgDir, 0755)
	os.WriteFile(filepath.Join(globalCfgDir, "config"), []byte("[git]\nssh_key = \""+missingKey+"\"\n"), 0644)

	dr := &doctorRunner{projectDir: dir}
	result := dr.checkSSHKey()
	if result.status != checkWarning {
		t.Errorf("expected checkWarning for missing global ssh_key, got %v (detail: %q)", result.status, result.detail)
	}
	if !strings.Contains(result.remediation, "ssh_key") {
		t.Errorf("expected remediation to mention ssh_key, got %q", result.remediation)
	}
}

// TestCheckProjectConfig_noCloche verifies OK when there is no .cloche dir
// (the function itself should not be called in that case, but it handles it).
func TestCheckProjectConfig_missingConfigToml(t *testing.T) {
	dir := t.TempDir()
	// Create .cloche dir but no config.toml — should succeed with defaults.
	os.MkdirAll(filepath.Join(dir, ".cloche"), 0755)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkProjectConfig()
	// No config.toml means defaults; active=false is a warning.
	if result.status == checkFail {
		t.Errorf("expected OK or warning when config.toml absent, got FAIL: %s", result.detail)
	}
}

// TestCheckProjectConfig_activeTrue verifies OK when active=true and image set.
func TestCheckProjectConfig_activeTrue(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "myproject-cloche-agent:latest"
`), 0644)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkProjectConfig()
	if result.status != checkOK {
		t.Errorf("expected checkOK, got %v (detail: %q)", result.status, result.detail)
	}
}

// TestCheckProjectConfig_todoMarkers verifies warning when TODO(cloche-init) markers present.
func TestCheckProjectConfig_todoMarkers(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "myproject-cloche-agent:latest"
`), 0644)
	// Write a workflow file with a TODO marker.
	os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte(`
workflow develop {
  step test {
    # TODO(cloche-init): Replace with your test command
    run     = "echo test"
    results = [success]
  }
  test:success -> done
}
`), 0644)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkProjectConfig()
	if result.status != checkWarning {
		t.Errorf("expected checkWarning for TODO markers, got %v (detail: %q)", result.status, result.detail)
	}
	if !strings.Contains(result.detail, "TODO(cloche-init)") {
		t.Errorf("expected detail to mention TODO(cloche-init), got %q", result.detail)
	}
}

// TestCheckProjectConfig_parseError verifies FAIL on malformed config.toml.
func TestCheckProjectConfig_parseError(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`not valid toml [[[[`), 0644)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkProjectConfig()
	if result.status != checkFail {
		t.Errorf("expected checkFail for parse error, got %v", result.status)
	}
}

// TestCheckWorkflows_valid verifies OK on a valid workflow file.
func TestCheckWorkflows_valid(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte(`workflow develop {
  step build {
    run     = "echo building"
    results = [success, fail]
  }
  build:success -> done
  build:fail    -> abort
}
`), 0644)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkWorkflows()
	if result.status != checkOK {
		t.Errorf("expected checkOK, got %v (detail: %q, remediation: %q)", result.status, result.detail, result.remediation)
	}
}

// TestCheckWorkflows_syntaxError verifies FAIL on a malformed workflow file.
func TestCheckWorkflows_syntaxError(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "bad.cloche"), []byte(`this is not valid cloche DSL {{{`), 0644)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkWorkflows()
	if result.status != checkFail {
		t.Errorf("expected checkFail for syntax error, got %v", result.status)
	}
	if result.remediation == "" {
		t.Error("expected non-empty remediation with error details")
	}
}

// TestCheckImageSourceDir_dockerNotFound verifies OK when docker is not available.
func TestCheckImageSourceDir_dockerNotFound(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "test-image:latest"
`), 0644)

	origPath := os.Getenv("PATH")
	t.Cleanup(func() { os.Setenv("PATH", origPath) })
	os.Setenv("PATH", t.TempDir()) // no docker binary

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkImageSourceDir()
	// Docker not available → treated as OK (checkDocker covers this failure).
	if result.status != checkOK {
		t.Errorf("expected checkOK when docker not found, got %v (detail: %q)", result.status, result.detail)
	}
}

// TestCheckImageSourceDir_imageAbsent verifies OK when the project image doesn't exist yet.
func TestCheckImageSourceDir_imageAbsent(t *testing.T) {
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("Docker not available")
	}
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "cloche-nonexistent-check-source-dir:latest"
`), 0644)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkImageSourceDir()
	if result.status != checkOK {
		t.Errorf("expected checkOK when image absent, got %v (detail: %q)", result.status, result.detail)
	}
}

// TestCheckImageBuild_noDockerfile verifies FAIL when Dockerfile is missing.
func TestCheckImageBuild_noDockerfile(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	// No Dockerfile created.
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "test-image:latest"
`), 0644)

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkImageBuild()
	if result.status != checkFail {
		t.Errorf("expected checkFail when Dockerfile missing, got %v", result.status)
	}
	if !strings.Contains(result.detail, "Dockerfile") {
		t.Errorf("expected detail to mention Dockerfile, got %q", result.detail)
	}
}

// TestCheckImageBuild_dockerNotFound verifies FAIL when docker binary is missing.
func TestCheckImageBuild_dockerNotFound(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "Dockerfile"), []byte("FROM scratch\n"), 0644)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "test-image:latest"
`), 0644)

	// Remove docker from PATH.
	origPath := os.Getenv("PATH")
	t.Cleanup(func() { os.Setenv("PATH", origPath) })
	os.Setenv("PATH", t.TempDir())

	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}
	result := dr.checkImageBuild()
	if result.status != checkFail {
		t.Errorf("expected checkFail when docker not found, got %v", result.status)
	}
}

// TestCheckAgentBinary_dockerNotFound verifies FAIL when docker binary is missing.
func TestCheckAgentBinary_dockerNotFound(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "test-image:latest"
`), 0644)

	// Remove docker from PATH.
	origPath := os.Getenv("PATH")
	t.Cleanup(func() { os.Setenv("PATH", origPath) })
	os.Setenv("PATH", t.TempDir())

	dr := &doctorRunner{projectDir: dir, timeout: 5 * time.Second}
	result := dr.checkAgentBinary()
	if result.status != checkFail {
		t.Errorf("expected checkFail when docker not found, got %v", result.status)
	}
}

// TestCheckAgentBinary_timeout verifies timeout behavior.
func TestCheckAgentBinary_timeout(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(clocheDir, 0755)
	os.WriteFile(filepath.Join(clocheDir, "config.toml"), []byte(`
active = true
[daemon]
image = "nonexistent-image-that-will-fail:latest"
`), 0644)

	// Use a very short timeout; the docker run will fail quickly since the image
	// doesn't exist, which tests that the timeout path and error path both work.
	dr := &doctorRunner{projectDir: dir, timeout: 5 * time.Second}
	result := dr.checkAgentBinary()
	// Either timeout or failure is acceptable here (image doesn't exist).
	if result.status != checkFail {
		t.Errorf("expected checkFail for nonexistent image, got %v", result.status)
	}
}

// TestScanForTODOMarkers verifies the marker-counting helper.
func TestScanForTODOMarkers(t *testing.T) {
	dir := t.TempDir()
	clocheDir := filepath.Join(dir, ".cloche")
	os.MkdirAll(filepath.Join(clocheDir, "prompts"), 0755)

	// No markers.
	os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte("workflow clean {}\n"), 0644)
	if n := scanForTODOMarkers(clocheDir); n != 0 {
		t.Errorf("expected 0 markers, got %d", n)
	}

	// One marker in a workflow file.
	os.WriteFile(filepath.Join(clocheDir, "develop.cloche"), []byte("# TODO(cloche-init): fix me\n"), 0644)
	if n := scanForTODOMarkers(clocheDir); n != 1 {
		t.Errorf("expected 1 marker, got %d", n)
	}

	// Marker in Dockerfile.
	os.WriteFile(filepath.Join(clocheDir, "Dockerfile"), []byte("# TODO(cloche-init): add deps\n"), 0644)
	if n := scanForTODOMarkers(clocheDir); n != 2 {
		t.Errorf("expected 2 markers, got %d", n)
	}
}

func TestCheckGitVersion(t *testing.T) {
	orig := hostGitVersion
	t.Cleanup(func() { hostGitVersion = orig })
	tests := []struct {
		out  string
		want checkStatus
	}{
		{"git version 2.37.9", checkFail},
		{"git version 1.9.1", checkFail},
		{"git version 2.38.0", checkOK},
		{"git version 2.39.3 (Apple Git-146)", checkOK},
		{"git version 3.0.0", checkOK},
		{"garbage", checkWarning},
	}
	for _, tt := range tests {
		hostGitVersion = func() (string, error) { return tt.out, nil }
		r := (&doctorRunner{}).checkGitVersion()
		if r.status != tt.want {
			t.Errorf("%q: status %v, want %v", tt.out, r.status, tt.want)
		}
		if tt.want == checkFail && !strings.Contains(r.detail+r.remediation, "2.38") {
			t.Errorf("%q: failure does not mention 2.38: %+v", tt.out, r)
		}
	}
	hostGitVersion = func() (string, error) { return "", os.ErrNotExist }
	if r := (&doctorRunner{}).checkGitVersion(); r.status != checkFail {
		t.Errorf("missing git: status %v, want fail", r.status)
	}
}

func TestImageGitResult(t *testing.T) {
	ok := imageGitResult("l", "img", "cone\nsparse-oid\npromisor\n", nil)
	if ok.status != checkOK {
		t.Fatalf("full support: %+v", ok)
	}
	// An old git: sparse-checkout --cone is unknown, and the script stops there.
	old := imageGitResult("l", "img", "error: unknown option `cone'\n", errors.New("exit status 129"))
	if old.status != checkFail || !strings.Contains(old.detail, "cone-mode sparse checkout") || !strings.Contains(old.remediation, "2.27") {
		t.Errorf("old git: %+v", old)
	}
	// Cone works but the filter does not.
	nofilter := imageGitResult("l", "img", "cone\nfatal: invalid filter-spec\n", errors.New("exit status 128"))
	if nofilter.status != checkFail || !strings.Contains(nofilter.detail, "sparse:oid") {
		t.Errorf("no sparse:oid: %+v", nofilter)
	}
}

func TestCheckImageGit_RunsTheProbeInTheProjectImage(t *testing.T) {
	orig := runImageGitProbe
	t.Cleanup(func() { runImageGitProbe = orig })
	var gotImage string
	runImageGitProbe = func(_ context.Context, image string) (string, error) {
		gotImage = image
		return "cone\n", errors.New("exit status 1")
	}
	dir := t.TempDir()
	r := (&doctorRunner{projectDir: dir, timeout: time.Second}).checkImageGit()
	if r.status != checkFail {
		t.Errorf("status %v, want fail", r.status)
	}
	if !strings.HasSuffix(gotImage, "-cloche-agent:latest") {
		t.Errorf("probed image %q", gotImage)
	}
}

// TestCheckModules_ignoresModulesNothingLoads verifies doctor checks an
// installed module only once a block loads it.
func TestCheckModules_ignoresModulesNothingLoads(t *testing.T) {
	dir := t.TempDir()
	mod := filepath.Join(dir, ".cloche", "modules", "audit")
	os.MkdirAll(mod, 0755)
	os.WriteFile(filepath.Join(mod, "module.toml"), []byte("name = \"audit\"\nexports = [\"handle\"]\nrequires = [\"definitely-not-a-binary-xyz\"]\n"), 0644)
	dr := &doctorRunner{projectDir: dir, timeout: 60 * time.Second}

	if got := dr.checkModules(); len(got) != 0 {
		t.Fatalf("an unloaded module was checked: %+v", got)
	}

	os.WriteFile(filepath.Join(dir, ".cloche", "project.cloche"), []byte("module audit { }\n"), 0644)
	got := dr.checkModules()
	if len(got) != 1 || got[0].status != checkFail || !strings.Contains(got[0].detail, "definitely-not-a-binary-xyz") {
		t.Fatalf("want one failure naming the missing binary, got %+v", got)
	}
}

// A leftover .clocheignore is reported as a warning (never a failure); with no
// file the check reports nothing.
func TestCheckLeftoverIgnore(t *testing.T) {
	dir := t.TempDir()
	dr := &doctorRunner{projectDir: dir}
	if _, ok := dr.checkLeftoverIgnore(); ok {
		t.Error("no .clocheignore: the check must report nothing")
	}
	os.WriteFile(filepath.Join(dir, ".clocheignore"), []byte("secrets/\n"), 0644)
	r, ok := dr.checkLeftoverIgnore()
	if !ok {
		t.Fatal("a leftover .clocheignore must be reported")
	}
	if r.status != checkWarning {
		t.Errorf("status = %v, want checkWarning", r.status)
	}
	if !strings.Contains(r.detail, ".clocheignore is no longer read; delete it") {
		t.Errorf("detail = %q", r.detail)
	}
}

func TestEgressSummary(t *testing.T) {
	wf := func(name string, cfg map[string]string) *domain.Workflow {
		return &domain.Workflow{Name: name, Config: cfg}
	}
	if got := egressSummary([]*domain.Workflow{wf("a", nil), wf("b", map[string]string{"container.network_allow": "*"})}); len(got) != 0 {
		t.Errorf("unrestricted workflows summarised as %v", got)
	}
	got := egressSummary([]*domain.Workflow{
		wf("dev", map[string]string{"container.network_allow": "github.com, pypi.org"}),
		wf("sealed", map[string]string{"container.locked": "true"}),
	})
	if len(got) != 2 || !strings.Contains(got[0], "dev: egress restricted to github.com, pypi.org") ||
		!strings.Contains(got[1], "sealed: egress restricted to api.anthropic.com") {
		t.Errorf("summary = %v", got)
	}
}
