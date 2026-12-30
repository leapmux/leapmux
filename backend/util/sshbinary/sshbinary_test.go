package sshbinary

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolve_PrefersTheOpenSSHOfWindows(t *testing.T) {
	t.Parallel()

	fakeFileInfo := func(t *testing.T) os.FileInfo {
		t.Helper()
		f := filepath.Join(t.TempDir(), "ssh.exe")
		require.NoError(t, os.WriteFile(f, []byte("exe"), 0o600))
		info, err := os.Stat(f)
		require.NoError(t, err)
		return info
	}(t)

	sysRootEnv := func(k string) string {
		if k == "SystemRoot" {
			return `C:\Windows`
		}
		return ""
	}
	sys32Stat := func(p string) (os.FileInfo, error) {
		if p == `C:\Windows\System32\OpenSSH\ssh.exe` {
			return fakeFileInfo, nil
		}
		return nil, os.ErrNotExist
	}
	missingStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }

	t.Run("honors native Win32 OpenSSH on PATH over legacy System32", func(t *testing.T) {
		got := resolveWith(
			"windows",
			sysRootEnv,
			sys32Stat,
			func(string) (string, error) { return `C:\Program Files\OpenSSH\ssh.exe`, nil },
		)
		assert.Equal(t, `C:\Program Files\OpenSSH\ssh.exe`, got)
	})

	t.Run("prefers System32 over Git for Windows, MSYS2, and Cygwin ssh.exe on PATH", func(t *testing.T) {
		for _, unixEmuPath := range []string{
			`C:\Program Files\Git\usr\bin\ssh.exe`,
			`C:\msys64\usr\bin\ssh.exe`,
			`C:\cygwin64\bin\ssh.exe`,
		} {
			got := resolveWith(
				"windows",
				sysRootEnv,
				sys32Stat,
				func(string) (string, error) { return unixEmuPath, nil },
			)
			assert.Equal(t, `C:\Windows\System32\OpenSSH\ssh.exe`, got, unixEmuPath)
		}
	})

	t.Run("falls back to Git for Windows on PATH when System32 OpenSSH is absent", func(t *testing.T) {
		fallback := resolveWith(
			"windows",
			sysRootEnv,
			missingStat,
			func(string) (string, error) { return `C:\Program Files\Git\usr\bin\ssh.exe`, nil },
		)
		assert.Equal(t, `C:\Program Files\Git\usr\bin\ssh.exe`, fallback)
	})

	t.Run("uses System32 when ssh is not on PATH", func(t *testing.T) {
		got := resolveWith(
			"windows",
			sysRootEnv,
			sys32Stat,
			func(string) (string, error) { return "", exec.ErrNotFound },
		)
		assert.Equal(t, `C:\Windows\System32\OpenSSH\ssh.exe`, got)
	})
}
