package domain

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStepLogDir(t *testing.T) {
	dir, name, ok := StepLogDir("/logs", "develop:consult:wait")
	assert.True(t, ok)
	assert.Equal(t, filepath.Join("/logs", "develop", "consult"), dir)
	assert.Equal(t, "wait", name)

	for _, bad := range []string{"", "a:", "..:passwd", "a:../../etc", "a/b"} {
		_, _, ok := StepLogDir("/logs", bad)
		assert.False(t, ok, "%q must not name a log", bad)
	}
}
