package skills

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/internal/setupfs"
)

// CheckObstructionAtRoot reports whether skill name inside targetRoot is
// obstructed by a non-directory entry (regular file or symlink). When verify is
// true, it also checks that targetDir is writable and that the obstructing
// entry can be read and backed up safely.
func CheckObstructionAtRoot(targetRoot *os.Root, targetDir, name string, verify bool) (obstructed bool, info os.FileInfo, err error) {
	if targetRoot == nil {
		return false, nil, nil
	}
	info, err = targetRoot.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil, nil
		}
		return false, nil, err
	}
	if info.IsDir() {
		return false, info, nil
	}
	if !verify {
		return true, info, nil
	}
	if _, writable, wErr := setupfs.NearestExistingDirWritable(targetDir); wErr != nil || !writable {
		return true, info, os.ErrPermission
	}
	if info.Mode().IsRegular() {
		file, openErr := setupfs.OpenRegular(targetRoot, name)
		if openErr != nil {
			return true, info, openErr
		}
		return true, info, file.Close()
	}
	leaf := filepath.Join(targetDir, name)
	if !setupfs.SupportedSymlink(leaf, info) {
		return true, info, ErrUnsafeSymlink
	}
	if _, linkErr := targetRoot.Readlink(name); linkErr != nil {
		return true, info, linkErr
	}
	return true, info, nil
}

// ReplaceObstruction removes a verified non-directory obstruction at
// targetDir/name, creates the skill directory under targetRoot, records the
// created directory in opts.ChangedFiles when provided, and writes the bundled
// skill files. It returns removed=true once the original obstruction has been
// removed so callers know whether rollback must invoke RestoreObstruction.
func ReplaceObstruction(targetDir, name string, opts Options) (removed bool, err error) {
	return replaceObstructionWith(targetDir, name, opts, (*os.Root).Mkdir, Install)
}

func replaceObstructionWith(
	targetDir, name string,
	opts Options,
	mkdir func(*os.Root, string, os.FileMode) error,
	install func(string, []string, Options) ([]InstallOutcome, error),
) (removed bool, err error) {
	if _, ok := Lookup(name); !ok {
		return false, fmt.Errorf("%w %q (available: %s)", ErrUnknownSkill, name, strings.Join(Names(), ", "))
	}
	targetRoot, err := os.OpenRoot(targetDir)
	if err != nil {
		return false, err
	}
	obstructed, _, err := CheckObstructionAtRoot(targetRoot, targetDir, name, true)
	if err != nil {
		_ = targetRoot.Close()
		return false, err
	}
	if !obstructed {
		_ = targetRoot.Close()
		return false, fmt.Errorf("%w: expected non-directory obstruction at %s", ErrSkillUnmanaged, filepath.Join(targetDir, name))
	}
	if opts.DryRun {
		_ = targetRoot.Close()
		return false, nil
	}
	if err := targetRoot.Remove(name); err != nil {
		_ = targetRoot.Close()
		return false, err
	}
	if err := mkdir(targetRoot, name, 0o755); err != nil {
		_ = targetRoot.Close()
		return true, err
	}
	if opts.ChangedFiles != nil {
		*opts.ChangedFiles = append(*opts.ChangedFiles, createdSkillDirectory())
	}
	_ = targetRoot.Close()
	_, err = install(targetDir, []string{name}, opts)
	return true, err
}

// RestoreObstruction undoes any skill files and directories recorded in files
// and recreates the original non-directory obstruction at targetDir/name from
// backupPath.
func RestoreObstruction(targetDir, name, backupPath string, info os.FileInfo, files []ChangedFile) error {
	if info == nil {
		return errors.New("missing obstruction metadata")
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("invalid skill name %q", name)
	}
	if err := RestoreBackup(targetDir, name, "", files); err != nil {
		return err
	}
	f, err := setupfs.OpenRegularFile(backupPath)
	if err != nil {
		return err
	}
	raw, readErr := io.ReadAll(f)
	closeErr := f.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return setupfs.RestoreSymlink(strings.TrimSuffix(string(raw), "\n"), filepath.Join(targetDir, name), info)
	}
	targetRoot, err := os.OpenRoot(targetDir)
	if err != nil {
		return err
	}
	defer func() { _ = targetRoot.Close() }()
	file, err := targetRoot.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		// On Windows, OpenFile with O_CREATE|O_EXCL|O_WRONLY against an existing
		// directory returns syscall.EISDIR rather than os.ErrExist. Match POSIX
		// O_CREAT|O_EXCL by reporting os.ErrExist when a colliding entry exists.
		if !errors.Is(err, os.ErrExist) {
			if _, statErr := targetRoot.Lstat(name); statErr == nil {
				return fmt.Errorf("%w: %w", os.ErrExist, err)
			}
		}
		return err
	}
	_, err = file.Write(raw)
	return errors.Join(err, file.Chmod(info.Mode().Perm()), file.Close())
}
