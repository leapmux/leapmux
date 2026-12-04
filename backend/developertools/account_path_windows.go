package developertools

import (
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
)

func platformAccountSearchPath(_ Account, launcher []string, runtimeDir string) accountSearchPath {
	// Build the current account's effective environment from the OS profile.
	// The process can have a stale copy of PATH and PATHEXT.
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token); err == nil {
		defer func() { _ = token.Close() }()
		if env, err := token.Environ(false); err == nil {
			return windowsAccountSearchPath(env, launcher, runtimeDir)
		}
	}
	return accountSearchPath{directories: launcher, discovery: launcher, extensions: commandPathExtensions("")}
}

func windowsAccountSearchPath(env, launcher []string, runtimeDir string) accountSearchPath {
	var path, pathext string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "PATH":
			path = value
		case "PATHEXT":
			pathext = value
		}
	}
	dirs := searchPathEntries(filepath.SplitList(path), runtimeDir)
	return accountSearchPath{
		directories: dirs,
		discovery:   searchPathEntries(append(slices.Clone(dirs), launcher...), runtimeDir),
		extensions:  commandPathExtensions(pathext), precedenceKnown: true,
	}
}
