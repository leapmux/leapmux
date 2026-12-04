//go:build !windows

package developertools

import (
	"context"
	"os"

	"github.com/leapmux/leapmux/internal/setupfs"
)

func observeVerificationEntry(ctx context.Context, path string) (observedFile, error) {
	return observeCommand(ctx, path)
}

func openVerificationProgram(parent *inspectedParent, _ string) (*os.File, error) {
	return setupfs.OpenEntry(parent.dir, parent.remaining[0], false)
}

func hasCommandExecuteAccess(string) bool {
	// The preceding absolute exec.LookPath already tests execute access.
	return true
}
