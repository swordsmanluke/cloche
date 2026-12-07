package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func TestTaskEffectiveBaseBranch(t *testing.T) {
	assert.Equal(t, "main", (&domain.Task{}).EffectiveBaseBranch())
	assert.Equal(t, "release/1.x", (&domain.Task{BaseBranch: "release/1.x"}).EffectiveBaseBranch())
}
