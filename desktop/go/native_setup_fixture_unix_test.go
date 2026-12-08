//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func nativeDeveloperToolsState(_ *testing.T, home string) string {
	return filepath.Join(home, ".local", "share", "leapmux", "developer-tools")
}

// removeNativeStage removes the extracted package. Unix removes an executable
// even while a process runs it, so one attempt is enough.
func removeNativeStage(stage string) error {
	return os.RemoveAll(stage)
}
