//go:build windows

package shelldiscovery

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolveShellEnv_Windows_AbsolutePath(t *testing.T) {
	t.Setenv("TEST_SHELL_ENV", `C:\Windows\System32\cmd.exe`)
	assert.Equal(t, `C:\Windows\System32\cmd.exe`, resolveShellEnv("TEST_SHELL_ENV"))
}

func TestResolveShellEnv_Windows_BareNameResolved(t *testing.T) {
	t.Setenv("TEST_SHELL_ENV", "cmd")
	result := resolveShellEnv("TEST_SHELL_ENV")
	assert.NotEmpty(t, result)
	assert.True(t, filepath.IsAbs(result), "expected absolute path, got %q", result)
	assert.True(t, strings.HasSuffix(strings.ToLower(result), `\cmd.exe`), "expected to end with \\cmd.exe, got %q", result)
}
