package devtools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/useronly"
)

func ensurePrivateDir(dir string) error {
	clean := filepath.Clean(dir)
	var missing []string
	cur := clean
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := useronly.Mkdir(missing[i]); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return useronly.VerifyDirectory(clean)
}

func withAccountLock(ctx context.Context, a Account, fn func() error) error {
	if !checkAccount(a) {
		return errInvalidAccount
	}
	root := a.stateRoot()
	if err := validateDestinationPath(a, root); err != nil {
		return err
	}
	if err := ensurePrivateDir(root); err != nil {
		return fmt.Errorf("prepare account lock directory: %w", err)
	}
	lockPath := filepath.Join(root, "account.lock")
	if err := validateDestinationPath(a, lockPath); err != nil {
		return err
	}
	f, err := filelock.Open(lockPath, false)
	if err != nil {
		return fmt.Errorf("open account lock: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := useronly.VerifyOpen(f); err != nil {
		return fmt.Errorf("verify account lock: %w", err)
	}
	if err := filelock.Lock(ctx, f); err != nil {
		return err
	}
	defer func() { _ = filelock.Unlock(f) }()
	if err := checkAdmission(ctx); err != nil {
		return err
	}
	return fn()
}

func backupDirectory(a Account) string { return filepath.Join(a.stateRoot(), "backups") }

// backupFile copies an existing file, symlink record, or directory into
// <stateRoot>/backups/<YYYYMMDD-HHMMSS>/<rel> without following symlinks.
func backupFile(a Account, now time.Time, srcPath string) (string, error) {
	info, err := os.Lstat(srcPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}

	rel := backupRelPath(a.Home, srcPath)
	stamp := now.UTC().Format("20060102-150405")
	backupRoot := filepath.Join(backupDirectory(a), stamp)
	basePath := filepath.Join(backupRoot, rel)
	ext := ""
	if info.Mode()&os.ModeSymlink != 0 {
		ext = ".symlink.txt"
	}
	dstPath := basePath + ext
	for suffix := 1; ; suffix++ {
		_, lErr := os.Lstat(dstPath)
		if errors.Is(lErr, os.ErrNotExist) {
			break
		}
		if lErr != nil {
			return "", fmt.Errorf("inspect backup destination %s: %w", dstPath, lErr)
		}
		dstPath = fmt.Sprintf("%s-%d%s", basePath, suffix, ext)
	}
	if err := validateDestinationPath(a, dstPath); err != nil {
		return "", err
	}
	if err := ensurePrivateDir(filepath.Dir(dstPath)); err != nil {
		return "", fmt.Errorf("prepare backup directory: %w", err)
	}

	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(srcPath)
		if err != nil {
			return "", fmt.Errorf("read symlink for backup: %w", err)
		}
		if err := atomicfile.WriteFile(dstPath, []byte(target+"\n"), 0o600); err != nil {
			return "", fmt.Errorf("write symlink backup: %w", err)
		}
		return dstPath, nil
	}

	if info.IsDir() {
		if err := copyDirNoFollow(srcPath, dstPath); err != nil {
			return "", fmt.Errorf("back up directory %s: %w", srcPath, err)
		}
		return dstPath, nil
	}

	raw, err := readRegularNoFollow(srcPath)
	if err != nil {
		return "", fmt.Errorf("read file for backup: %w", err)
	}
	if err := atomicfile.WriteFile(dstPath, raw, 0o600); err != nil {
		return "", fmt.Errorf("write backup file: %w", err)
	}
	return dstPath, nil
}

func backupRelPath(home, path string) string {
	if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) && rel != "." {
		return rel
	}
	clean := filepath.Clean(path)
	clean = strings.TrimPrefix(clean, filepath.VolumeName(clean))
	clean = strings.TrimLeft(clean, `/\`)
	if clean == "" {
		return "file"
	}
	return clean
}

func readRegularNoFollow(path string) ([]byte, error) {
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	f, err := setupfs.OpenEntry(parent, filepath.Base(path), false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return io.ReadAll(f)
}

func copyDirNoFollow(srcDir, dstDir string) error {
	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return err
	}
	defer func() { _ = srcRoot.Close() }()
	if err := ensurePrivateDir(dstDir); err != nil {
		return err
	}
	return fs.WalkDir(srcRoot.FS(), ".", func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if p == "." {
			return nil
		}
		osRel := filepath.FromSlash(p)
		fi, err := srcRoot.Lstat(osRel)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstDir, osRel)
		if fi.Mode()&os.ModeSymlink != 0 {
			// Skip symlinks inside directories during backup.
			return nil
		}
		if fi.IsDir() {
			return ensurePrivateDir(dst)
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		f, err := setupfs.OpenRegular(srcRoot, osRel)
		if err != nil {
			return err
		}
		data, rErr := io.ReadAll(f)
		_ = f.Close()
		if rErr != nil {
			return rErr
		}
		return atomicfile.WriteFile(dst, data, 0o600)
	})
}

func requiredBackup(a Account, now time.Time, path string) (string, error) {
	backup, err := backupFile(a, now, path)
	if err == nil && backup == "" {
		err = os.ErrNotExist
	}
	if err != nil {
		return "", fmt.Errorf("back up %s: %w", path, err)
	}
	return backup, nil
}

func restoreLeaf(backup, path string, info os.FileInfo) error {
	raw, err := readRegularNoFollow(backup)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return restoreSkillLink(strings.TrimSuffix(string(raw), "\n"), path, info)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = file.Write(raw)
	return errors.Join(err, file.Chmod(info.Mode().Perm()), file.Close())
}
