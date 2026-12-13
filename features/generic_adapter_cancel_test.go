//go:build !windows

package features_test

import (
	"os"
	"strconv"
	"strings"
)

func readPid(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}
