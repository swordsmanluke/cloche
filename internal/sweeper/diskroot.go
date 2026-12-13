package sweeper

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// DockerRootDir asks Docker where it keeps its data (often a separate mount).
func DockerRootDir(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "info", "-f", "{{.DockerRootDir}}").Output()
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", errors.New("docker reported no root directory")
	}
	return dir, nil
}

// DiskPercentFunc measures the disk holding Docker's data: the directory
// rootDir reports, or fallbackDir (the daemon database's) when Docker cannot
// report one or its disk cannot be read. percent is how full the disk holding
// a directory is, negative when unknown.
func DiskPercentFunc(rootDir func(context.Context) (string, error), fallbackDir string, percent func(string) int) func() int {
	return func() int {
		if dir, err := rootDir(context.Background()); err == nil {
			if p := percent(dir); p >= 0 {
				return p
			}
		}
		return percent(fallbackDir)
	}
}
