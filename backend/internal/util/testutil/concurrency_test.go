package testutil

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunTogetherReturnsTheErrorOfEachCall(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	err := RunTogether(t, 4, func(i int) error {
		calls.Add(1)
		if i%2 == 1 {
			return fmt.Errorf("call %d", i)
		}
		return nil
	})
	require.EqualError(t, err, "call 1\ncall 3")
	assert.Equal(t, int32(4), calls.Load())
	require.NoError(t, RunTogether(t, 2, func(int) error { return nil }))
}

func TestAllGoroutineStacks(t *testing.T) {
	t.Parallel()
	stacks := AllGoroutineStacks()
	assert.Contains(t, stacks, "TestAllGoroutineStacks")
}
