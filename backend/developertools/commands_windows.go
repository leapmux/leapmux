//go:build windows

package developertools

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
)

func hasCommandExecuteAccess(string) bool { return true }

func isWindowsLockedError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// sweepOldWindowsBinaries removes any .<name>-old-<pid>.exe rename-aside files
// left behind by an earlier upgrade or self-uninstall once their process exits.
func sweepOldWindowsBinaries(binDir string) {
	entries, err := os.ReadDir(binDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, ".") && strings.Contains(lower, "-old-") && strings.HasSuffix(lower, ".exe") {
			_ = os.Remove(filepath.Join(binDir, name))
		}
	}
}

func renameAsideWindowsLocked(binDir, baseName, targetPath string) error {
	stem := strings.TrimSuffix(baseName, filepath.Ext(baseName))
	pid := os.Getpid()
	for attempt := 0; attempt < 32; attempt++ {
		asideName := fmt.Sprintf(".%s-old-%d.exe", stem, pid)
		if attempt > 0 {
			asideName = fmt.Sprintf(".%s-old-%d-%d.exe", stem, pid, attempt)
		}
		asidePath := filepath.Join(binDir, asideName)
		if _, err := os.Lstat(asidePath); err == nil {
			continue
		}
		return os.Rename(targetPath, asidePath)
	}
	return fmt.Errorf("could not find a free rename-aside slot for %s", targetPath)
}

func replaceWindowsLockedBinary(binDir, name, stagedPath string) error {
	dest := filepath.Join(binDir, commandFilename(name))
	if err := renameAsideWindowsLocked(binDir, filepath.Base(dest), dest); err != nil {
		return err
	}
	return os.Rename(stagedPath, dest)
}

func installCLIBinary(binDir, name, source string) (ManagedCLIEntry, error) {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return ManagedCLIEntry{}, fmt.Errorf("create CLI directory %s: %w", binDir, err)
	}
	sweepOldWindowsBinaries(binDir)
	raw, err := readRegularNoFollow(source)
	if err != nil {
		return ManagedCLIEntry{}, fmt.Errorf("read CLI source %s: %w", source, err)
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])

	dest := filepath.Join(binDir, commandFilename(name))
	tmp := filepath.Join(binDir, ".leapmux-bin-"+uuid.NewString()+".tmp")
	if err := os.WriteFile(tmp, raw, 0o755); err != nil {
		return ManagedCLIEntry{}, fmt.Errorf("stage CLI binary for %s: %w", name, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		if isWindowsLockedError(err) {
			if rErr := replaceWindowsLockedBinary(binDir, name, tmp); rErr == nil {
				return ManagedCLIEntry{Path: dest, SHA256: hash}, nil
			}
		}
		_ = os.Remove(tmp)
		return ManagedCLIEntry{}, fmt.Errorf("publish CLI binary %s: %w", dest, err)
	}
	return ManagedCLIEntry{
		Path:   dest,
		SHA256: hash,
	}, nil
}

func removeCLIBinary(path string) error {
	binDir := filepath.Dir(path)
	sweepOldWindowsBinaries(binDir)
	err := os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if isWindowsLockedError(err) {
		return renameAsideWindowsLocked(binDir, filepath.Base(path), path)
	}
	return err
}
