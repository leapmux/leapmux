//go:build !windows

package main

import (
	"path/filepath"
	"testing"
)

func nativeDeveloperToolsState(_ *testing.T, home string) string {
	return filepath.Join(home, ".local", "state", "leapmux", "developer-tools")
}
