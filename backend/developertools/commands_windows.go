//go:build windows

package developertools

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/setupfs"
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

func renameAsideWindowsLocked(binDir, baseName, targetPath string) (string, error) {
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
		if err := os.Rename(targetPath, asidePath); err != nil {
			return "", err
		}
		return asidePath, nil
	}
	return "", fmt.Errorf("could not find a free rename-aside slot for %s", targetPath)
}

func replaceWindowsLockedBinary(binDir, name, stagedPath string) error {
	dest := filepath.Join(binDir, commandFilename(name))
	asidePath, err := renameAsideWindowsLocked(binDir, filepath.Base(dest), dest)
	if err != nil {
		return err
	}
	if err := os.Rename(stagedPath, dest); err != nil {
		_ = os.Rename(asidePath, dest)
		return err
	}
	return nil
}

func stageCLIBinaryCopy(source, tmpPath string) (string, error) {
	parent, err := os.Open(filepath.Dir(source))
	if err != nil {
		return "", fmt.Errorf("open CLI source directory: %w", err)
	}
	defer func() { _ = parent.Close() }()
	srcFile, err := setupfs.OpenEntry(parent, filepath.Base(source), false)
	if err != nil {
		return "", fmt.Errorf("open CLI source %s: %w", source, err)
	}
	defer func() { _ = srcFile.Close() }()
	info, err := srcFile.Stat()
	if err != nil {
		return "", fmt.Errorf("stat CLI source %s: %w", source, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("CLI source %s is not a regular file", source)
	}

	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return "", fmt.Errorf("create staged CLI binary: %w", err)
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(tmpFile, hash), srcFile)
	closeErr := tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("stage CLI binary from %s: %w", source, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close staged CLI binary: %w", closeErr)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func installCLIBinary(binDir, name, source string) (ManagedCLIEntry, error) {
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return ManagedCLIEntry{}, fmt.Errorf("create CLI directory %s: %w", binDir, err)
	}
	sweepOldWindowsBinaries(binDir)
	dest := filepath.Join(binDir, commandFilename(name))
	tmp := filepath.Join(binDir, ".leapmux-bin-"+uuid.NewString()+".tmp")
	hash, err := stageCLIBinaryCopy(source, tmp)
	if err != nil {
		return ManagedCLIEntry{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		if isWindowsLockedError(err) {
			rErr := replaceWindowsLockedBinary(binDir, name, tmp)
			if rErr == nil {
				return ManagedCLIEntry{Path: dest, SHA256: hash}, nil
			}
			_ = os.Remove(tmp)
			return ManagedCLIEntry{}, fmt.Errorf("publish CLI binary %s: %w", dest, errors.Join(err, rErr))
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
		_, rErr := renameAsideWindowsLocked(binDir, filepath.Base(path), path)
		return rErr
	}
	return err
}
