//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/util/accountpaths"
)

func nativeDevtoolsState(_ *testing.T, home string) string {
	// The product writes under the data root XDG_DATA_HOME selects, the same
	// root as every other mode of LeapMux. The fixture sets XDG_DATA_HOME.
	return filepath.Join(accountpaths.DataRootIn(os.Getenv, home), "devtools")
}

// removeNativeStage removes the extracted package. Unix removes an executable
// even while a process runs it, so one attempt is enough.
func removeNativeStage(stage string) error {
	return os.RemoveAll(stage)
}
