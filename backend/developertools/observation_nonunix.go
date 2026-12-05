//go:build !darwin && !linux

package developertools

import (
	"context"
	"os"
)

func observeCommand(ctx context.Context, path string) (observedFile, error) {
	return observeRegular(ctx, path, false)
}
func readLinkAt(*os.File, string) (observedFile, bool, error) { return observedFile{}, false, nil }
