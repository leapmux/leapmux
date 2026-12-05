package main

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func prepareNativeWindowsAccountPath(t *testing.T, directory string) {
	t.Helper()
	requireHostedNativeSetup(t)
	require.True(t, filepath.IsAbs(directory), directory)
	containsDirectory := func(path string) bool {
		return slices.ContainsFunc(filepath.SplitList(path), func(entry string) bool {
			return sameNativePath(directory, strings.TrimSpace(entry))
		})
	}
	path, extensions := nativeWindowsAccountPath(t)
	if !containsDirectory(path) {
		prependNativeWindowsUserPath(t, directory)
		path, extensions = nativeWindowsAccountPath(t)
	}
	require.True(t, containsDirectory(path), "the effective Windows account PATH does not include %s", directory)
	t.Logf("The effective Windows account PATH includes %s", directory)
	t.Setenv("PATH", path)
	if extensions == "" {
		extensions = ".COM;.EXE;.BAT;.CMD"
	}
	t.Setenv("PATHEXT", extensions)
}

func nativeWindowsAccountPath(t *testing.T) (path, extensions string) {
	t.Helper()
	// Verify reads a fresh environment block for the current process token.
	var token windows.Token
	require.NoError(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token))
	defer func() { assert.NoError(t, token.Close()) }()
	env, err := token.Environ(false)
	require.NoError(t, err, "read the effective Windows account environment")
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "PATH":
			path = value
		case "PATHEXT":
			extensions = value
		}
	}
	return path, extensions
}

func prependNativeWindowsUserPath(t *testing.T, directory string) {
	t.Helper()
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	require.NoError(t, err, "open the disposable account's user environment")
	t.Cleanup(func() { assert.NoError(t, key.Close()) })

	previous, kind, err := key.GetStringValue("Path")
	previousExists := err == nil
	if !previousExists {
		require.ErrorIs(t, err, registry.ErrNotExist, "read the raw user PATH and its registry type")
	}
	write := key.SetStringValue
	if kind == registry.EXPAND_SZ {
		write = key.SetExpandStringValue
	}
	t.Cleanup(func() {
		if previousExists {
			assert.NoError(t, write("Path", previous), "restore the original user PATH")
		} else if err := key.DeleteValue("Path"); !errors.Is(err, registry.ErrNotExist) {
			assert.NoError(t, err, "restore the absent user PATH")
		}
	})

	path := directory
	if previous != "" {
		path += ";" + previous
	}
	require.NoError(t, write("Path", path), "add %s to the disposable account's user PATH", directory)
}
