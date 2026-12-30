//go:build unix

package devtools

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

func hasCommandExecuteAccess(path string) bool {
	return unix.Access(path, unix.X_OK) == nil
}

func installCLIBinary(binDir, name, source string, _ ManagedCLIEntry, requireVacant bool) (cliWriteResult, error) {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return cliWriteResult{}, fmt.Errorf("create CLI directory %s: %w", binDir, err)
	}
	dest := filepath.Join(binDir, commandFilename(name))
	if name == "lmx" {
		source = "leapmux"
	}
	if requireVacant {
		if err := os.Symlink(source, dest); err != nil {
			return cliWriteResult{}, fmt.Errorf("publish CLI symlink %s: %w", dest, err)
		}
	} else {
		tmp := filepath.Join(binDir, ".leapmux-link-"+uuid.NewString())
		if err := os.Symlink(source, tmp); err != nil {
			return cliWriteResult{}, fmt.Errorf("stage CLI symlink for %s: %w", name, err)
		}
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.Remove(tmp)
			return cliWriteResult{}, fmt.Errorf("publish CLI symlink %s: %w", dest, err)
		}
	}
	return cliWriteResult{
		entry: ManagedCLIEntry{
			Path:       dest,
			LinkTarget: source,
		},
		owned: true,
	}, nil
}
