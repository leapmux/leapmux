package developertools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/util/useronly"
)

func copyVerified(source, target *os.File, digest string) error {
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("only regular files can be copied for setup")
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(target, hash), io.LimitReader(source, info.Size()+1))
	if err != nil {
		return err
	}
	if n != info.Size() || hex.EncodeToString(hash.Sum(nil)) != digest {
		return ErrReviewChanged
	}
	return target.Sync()
}

func readBackupMetadata(recovery *reviewedDirectory) (backupMetadata, error) {
	var meta backupMetadata
	data, err := readPrivateBytes(filepath.Join(filepath.Dir(recovery.path), "backup.metadata"))
	if err != nil {
		return meta, err
	}
	return meta, json.Unmarshal(data, &meta)
}

func verifiedBackup(ctx context.Context, recovery *reviewedDirectory, step *pb.SetupJournalStep) (string, error) {
	backup, err := observedEntry(ctx, recovery.parent.dir, "backup", recovery.parent.ancestry)
	if err != nil {
		return "", err
	}
	if backup.missing != "" {
		return "", os.ErrNotExist
	}
	if !backup.mode.IsRegular() || backup.identity.links != 1 || backup.digest != step.BeforeDigest {
		return "", ErrReviewChanged
	}
	path := filepath.Join(filepath.Dir(recovery.path), "backup")
	if step.BackupPath != "" && step.BackupPath != path {
		return "", ErrReviewChanged
	}
	file, err := setupfs.OpenEntry(recovery.parent.dir, "backup", false)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	id, err := inspectIdentity(file)
	if err != nil || id != backup.identity {
		return "", errors.Join(ErrReviewChanged, err)
	}
	if err := useronly.VerifyOpen(file); err != nil {
		return "", err
	}
	meta, err := readBackupMetadata(recovery)
	if err != nil {
		return "", errors.Join(ErrReviewChanged, err)
	}
	backup.access, err = metadataFingerprint(meta)
	if err != nil {
		return "", err
	}
	// The backup is private. Its saved metadata, bytes and the original
	// object identity must reproduce the approved source revision.
	backup.mode = os.FileMode(meta.Mode)
	backup.identity.object = step.BeforeObjectId
	if !captureMatches(backup, step) {
		return "", ErrReviewChanged
	}
	if err := recovery.check(); err != nil {
		return "", err
	}
	return path, nil
}

func backupExisting(ctx context.Context, recovery, dst *reviewedDirectory, step *pb.SetupJournalStep) error {
	name := filepath.Base(step.Path)
	before, err := observedEntry(ctx, dst.parent.dir, name, dst.parent.ancestry)
	if err != nil {
		return err
	}
	if !captureMatches(before, step) {
		return ErrReviewChanged
	}
	// Capturing the original link preserves the link itself. Its target is never opened.
	if before.link != "" {
		return nil
	}
	path, err := verifiedBackup(ctx, recovery, step)
	if err == nil {
		step.BackupPath = path
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrReviewChanged) || step.BackupPath != "" {
		return errors.Join(ErrReviewChanged, err)
	}
	src, err := setupfs.OpenEntry(dst.parent.dir, name, false)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	id, err := inspectIdentity(src)
	if err != nil || id != before.identity {
		return errors.Join(ErrReviewChanged, err)
	}
	meta, err := readMetadata(src)
	if err != nil {
		return err
	}
	access, err := metadataFingerprint(meta)
	if err != nil || access != before.access {
		return errors.Join(ErrReviewChanged, err)
	}
	if err := recovery.write(func(dir *os.File, _ string) error {
		file, err := createRegularEntry(dir, "backup", 0o600)
		if err != nil {
			return err
		}
		if err := errors.Join(copyVerified(src, file, step.BeforeDigest), file.Close()); err != nil {
			return err
		}
		if err := privateBackupMetadata(dir, "backup.metadata", meta); err != nil {
			return err
		}
		return syncDirectoryHandle(dir)
	}); err != nil {
		return err
	}
	step.BackupPath, err = verifiedBackup(ctx, recovery, step)
	return err
}
