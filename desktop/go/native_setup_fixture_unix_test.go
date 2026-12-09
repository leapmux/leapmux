//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/util/accountpaths"
)

func nativeDevtoolsState(_ *testing.T, home string) string {
	// The product writes under the state root XDG_STATE_HOME selects.
	return filepath.Join(accountpaths.StateRootIn(os.Getenv, home), "devtools")
}

// removeNativeStage removes the extracted package. Unix removes an executable
// even while a process runs it, so one attempt is enough.
func removeNativeStage(stage string) error {
	return os.RemoveAll(stage)
}
