package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestSplitWorkflowRef(t *testing.T) {
	m, w, err := domain.SplitWorkflowRef("slack::await-answer")
	require.NoError(t, err)
	assert.Equal(t, []string{"slack", "await-answer"}, []string{m, w})

	m, w, err = domain.SplitWorkflowRef("develop")
	require.NoError(t, err)
	assert.Equal(t, []string{"", "develop"}, []string{m, w})

	for _, bad := range []string{"slack:ask", "::ask", "slack::", "::", "a::b::c", "a:::b", "a::b c", "a:b::c", ":ask"} {
		_, _, err := domain.SplitWorkflowRef(bad)
		assert.Error(t, err, bad)
	}
}
