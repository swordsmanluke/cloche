package drawaketest

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

// runIDPrefix starts the run ID of every wake this process starts. It holds the
// PID because `go test` runs the packages that start wakes side by side, and
// one process's live wake must not count as another's leak.
var runIDPrefix = fmt.Sprintf("drawake-%d-", os.Getpid())

// NetworkPrefix is the name prefix of the egress networks this process's DRA
// wakes create (cloche-dra-<runID>).
var NetworkPrefix = "cloche-dra-" + runIDPrefix

// NetworksLeft lists the Docker networks whose name starts with prefix,
// sorted. Docker's name filter matches substrings, so results are
// re-filtered by prefix.
func NetworksLeft(prefix string) ([]string, error) {
	out, err := exec.Command("docker", "network", "ls", "--filter", "name="+prefix,
		"--format", "{{.Name}}").Output()
	if err != nil {
		return nil, fmt.Errorf("docker network ls: %w", err)
	}
	var names []string
	for _, n := range strings.Fields(string(out)) {
		if strings.HasPrefix(n, prefix) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names, nil
}

// NewNetworks returns the networks in now that are not in before.
func NewNetworks(before, now []string) []string {
	had := map[string]bool{}
	for _, n := range before {
		had[n] = true
	}
	var out []string
	for _, n := range now {
		if !had[n] {
			out = append(out, n)
		}
	}
	return out
}

// LeakReport formats a leak failure message naming the path that leaked
// ("normal Close" or "failed Start") and the leaked networks; "" if none.
func LeakReport(path string, leaked []string) string {
	if len(leaked) == 0 {
		return ""
	}
	return fmt.Sprintf("%s leaked %d %s* network(s): %s",
		path, len(leaked), NetworkPrefix, strings.Join(leaked, ", "))
}
