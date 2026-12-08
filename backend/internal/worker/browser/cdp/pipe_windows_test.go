//go:build windows

package cdp

import (
	"fmt"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsPeerPipeClosed(t *testing.T) {
	t.Parallel()
	assert.True(t, isPeerPipeClosed(syscall.ERROR_BROKEN_PIPE))
	assert.True(t, isPeerPipeClosed(fmt.Errorf("write: %w", windowsErrorNoData)))
	assert.False(t, isPeerPipeClosed(syscall.ERROR_ACCESS_DENIED))
}
