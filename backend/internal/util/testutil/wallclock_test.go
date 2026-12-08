package testutil

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWallClockContextEndsAfterTheWindow(t *testing.T) {
	before := time.Now()
	ctx := WallClockContext(t)
	after := time.Now()
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	assert.False(t, deadline.Before(before.Add(wallClockWindow)), "the window starts at the call")
	assert.False(t, deadline.After(after.Add(wallClockWindow)), "the window starts at the call")
	assert.Greater(t, wallClockWindow, deadlineWindow, "real work gets more time than a deadlock guard")
	require.NoError(t, ctx.Err())
}

func TestWallClockContextEndsWithTheTest(t *testing.T) {
	var ctx context.Context
	t.Run("child", func(t *testing.T) {
		ctx = WallClockContext(t)
		require.NoError(t, ctx.Err())
	})
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
}
