//go:build windows

package cdp

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsPeerPipeClosed(t *testing.T) {
	t.Parallel()
	assert.True(t, isPeerPipeClosed(syscall.ERROR_BROKEN_PIPE))
	assert.True(t, isPeerPipeClosed(fmt.Errorf("write: %w", windowsErrorNoData)))
	assert.False(t, isPeerPipeClosed(syscall.ERROR_ACCESS_DENIED))
}

func TestNewPipesUsesOverlappedWorkerEndsAndSynchronousChildEnds(t *testing.T) {
	t.Parallel()
	pipes, err := NewPipes()
	require.NoError(t, err)
	t.Cleanup(pipes.Close)

	deadline := time.Now().Add(time.Second)
	assert.NoError(t, pipes.parentReader.SetReadDeadline(deadline),
		"Worker response reader must be IOCP-pollable so Close evicts active reads")
	assert.NoError(t, pipes.parentWriter.SetWriteDeadline(deadline),
		"Worker command writer must be IOCP-pollable")
	assert.ErrorIs(t, pipes.childReader.SetReadDeadline(deadline), os.ErrNoDeadline,
		"browser command reader must stay synchronous for Chromium _open_osfhandle")
	assert.ErrorIs(t, pipes.childWriter.SetWriteDeadline(deadline), os.ErrNoDeadline,
		"browser response writer must stay synchronous for Chromium _open_osfhandle")
}
