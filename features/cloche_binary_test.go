package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

var (
	qcliBuildOnce sync.Once
	qcliBinary    string
	qcliBuildErr  error
)

func questionsBinary() (string, error) {
	qcliBuildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "cloche-bin-")
		if err != nil {
			qcliBuildErr = err
			return
		}
		qcliBinary = filepath.Join(dir, "cloche")
		out, err := exec.Command("go", "build", "-o", qcliBinary, "github.com/swordsmanluke/cloche/cmd/cloche").CombinedOutput()
		if err != nil {
			qcliBuildErr = fmt.Errorf("build cloche: %v\n%s", err, out)
		}
	})
	return qcliBinary, qcliBuildErr
}
