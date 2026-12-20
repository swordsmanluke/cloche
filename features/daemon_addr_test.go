package features_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// unreachableDaemonAddr is where every cloche, clo and cloche-agent binary a
// test runs dials unless the test points it at its own daemon. Port 1 on the
// loopback is never listening, so a stray `cloche init` cannot register a
// project or create a mailbox on the developer's live daemon.
const unreachableDaemonAddr = "127.0.0.1:1"

// withDaemonAddr returns env with CLOCHE_ADDR set to unreachableDaemonAddr,
// unless env already names an address. Use it for every explicit environment
// handed to a binary (an env that does not start from os.Environ()).
func withDaemonAddr(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLOCHE_ADDR=") {
			return env
		}
	}
	return append(env, "CLOCHE_ADDR="+unreachableDaemonAddr)
}

// isolateDaemonAddr makes this process's own environment unreachable-by-default
// so commands that inherit it (cmd.Env nil, or built from os.Environ()) never
// reach the default daemon address. A test that wants a daemon appends its own
// CLOCHE_ADDR after os.Environ(); the last entry wins.
func isolateDaemonAddr() {
	os.Setenv("CLOCHE_ADDR", unreachableDaemonAddr)
}

func TestDaemonAddrIsolated(t *testing.T) {
	if got := os.Getenv("CLOCHE_ADDR"); got != unreachableDaemonAddr {
		t.Fatalf("CLOCHE_ADDR = %q, want %q (TestMain must call isolateDaemonAddr)", got, unreachableDaemonAddr)
	}
	if env := withDaemonAddr([]string{"A=1"}); env[len(env)-1] != "CLOCHE_ADDR="+unreachableDaemonAddr {
		t.Errorf("withDaemonAddr did not add the address: %v", env)
	}
	own := []string{"CLOCHE_ADDR=10.0.0.1:9"}
	if env := withDaemonAddr(own); len(env) != 1 || env[0] != own[0] {
		t.Errorf("withDaemonAddr overrode a test's own address: %v", env)
	}
}

// TestNoExplicitEnvWithoutDaemonAddr is the guard: a test file that builds an
// explicit environment for a command (one that does not start from
// os.Environ()) must route it through withDaemonAddr or name CLOCHE_ADDR, so a
// new test cannot silently fall back to the default daemon address.
func TestNoExplicitEnvWithoutDaemonAddr(t *testing.T) {
	out, err := exec.Command("git", "ls-files", "*_test.go").Output()
	if err != nil {
		t.Skipf("git ls-files: %v", err)
	}
	for _, f := range strings.Fields(string(out)) {
		if f == "daemon_addr_test.go" || strings.Contains(f, "/") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		src := string(b)
		if !strings.Contains(src, "exec.Command") {
			continue
		}
		for i, line := range strings.Split(src, "\n") {
			l := strings.TrimSpace(line)
			explicit := strings.Contains(l, ".Env = []string{") ||
				strings.Contains(l, "Env = env") ||
				strings.Contains(l, "cmd.Dir, cmd.Env = ")
			if !explicit || strings.Contains(l, "os.Environ()") {
				continue
			}
			if !strings.Contains(src, "withDaemonAddr(") && !strings.Contains(src, "CLOCHE_ADDR") {
				t.Errorf("%s:%d sets an explicit command environment but the file never uses withDaemonAddr or CLOCHE_ADDR:\n\t%s", f, i+1, l)
			}
		}
	}
}
