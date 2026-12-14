package integration_test

import (
	"os"
	"strings"
	"testing"
)

// The Makefile's direct cloched launches must append to the log, never
// truncate it with a plain '>' redirect.
func TestMakefileLaunchesClochedAppending(t *testing.T) {
	out, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		if !strings.Contains(l, "bin/cloched") || !strings.Contains(l, "nohup") {
			continue
		}
		n++
		if strings.Contains(l, `> "$$log"`) && !strings.Contains(l, `>> "$$log"`) {
			t.Errorf("truncating redirect: %s", l)
		}
		if !strings.Contains(l, `>> "$$log"`) {
			t.Errorf("launch does not append: %s", l)
		}
	}
	if n == 0 {
		t.Fatal("no cloched launch found in Makefile")
	}
}
