package pathutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWindowsPathExtensions(t *testing.T) {
	t.Parallel()

	defaults := []string{".com", ".exe", ".bat", ".cmd"}
	assert.Equal(t, defaults, WindowsPathExtensions(""))
	assert.Equal(t, defaults, WindowsPathExtensions(" ; ; "))
	assert.Equal(t, []string{".exe", ".cmd"}, WindowsPathExtensions(".EXE; .CMD ; .exe ; cmd"))
	assert.Equal(t, []string{".bat"}, WindowsPathExtensions(`.; .exe/bad; .cmd\x; .bat`))
	assert.Equal(t, defaults, WindowsPathExtensions(`.; .exe/bad; .cmd:x`))
}
