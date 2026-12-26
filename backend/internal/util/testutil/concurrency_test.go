package testutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAllGoroutineStacks(t *testing.T) {
	t.Parallel()
	stacks := AllGoroutineStacks()
	assert.Contains(t, stacks, "TestAllGoroutineStacks")
}
