package developertools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

func observedEntry(ctx context.Context, dir *os.File, name, ancestor string) (observedFile, error) {
	link, ok, err := readLinkAt(dir, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return observedFile{}, err
	}
	if ok {
		link.ancestor = ancestor
		return link, nil
	}
	return readEntry(ctx, &inspectedParent{dir: dir, remaining: []string{name}, ancestry: ancestor}, false)
}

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

func parentForStep(step *pb.SetupJournalStep, j *pb.SetupJournal, persist func() error) (*reviewedDirectory, error) {
	dir := filepath.Dir(step.Path)
	for range step.MissingParentComponents {
		dir = filepath.Dir(dir)
	}
	ancestry := step.ParentIdentity
	for _, component := range step.MissingParentComponents {
		next := filepath.Join(dir, component)
		parent, err := openReviewedDirectory(next, ancestry)
		if err != nil {
			return nil, err
		}
		var prior *pb.SetupCreatedDirectory
		for _, entry := range j.CreatedDirectories {
			if entry.Path == next {
				prior = entry
				break
			}
		}
		if prior == nil {
			err = parent.write(func(f *os.File, name string) error {
				if err := createDirectoryEntry(f, name); err != nil {
					return err
				}
				return syncDirectoryHandle(f)
			})
		}
		if err != nil {
			parent.parent.close()
			return nil, err
		}
		id, err := childDirectoryIdentity(parent.parent.dir, component)
		if err == nil {
			err = parent.check()
		}
		parent.parent.close()
		if err != nil {
			return nil, err
		}
		if prior == nil {
			j.CreatedDirectories = append(j.CreatedDirectories, &pb.SetupCreatedDirectory{Path: next, ParentIdentity: ancestry, ObjectId: id})
			if err := persist(); err != nil {
				return nil, err
			}
		} else if prior.ObjectId != id || prior.ParentIdentity != ancestry {
			return nil, ErrReviewChanged
		}
		ancestry = digestParts(ancestry, id)
		dir = next
	}
	return openReviewedDirectory(step.Path, ancestry)

}

func captureMatches(o observedFile, step *pb.SetupJournalStep) bool {
	o.ancestor = step.ParentIdentity
	return o.missing == "" && o.identity.object == step.BeforeObjectId && o.digest == step.BeforeDigest && o.identity.links == 1 && o.revision() == step.BeforeIdentity
}

func newContentMatches(o observedFile, step *pb.SetupJournalStep) bool {
	if step.RemoveFile && step.AfterIdentity == "" {
		return o.missing != ""
	}
	return o.missing == "" && o.identity.object == step.AfterIdentity && o.digest == step.ExpectedDigest
}

func stageReplacement(ctx context.Context, recovery *reviewedDirectory, dst *reviewedDirectory, step *pb.SetupJournalStep) error {
	if step.RemoveFile {
		return nil
	}
	stageName := filepath.Base(step.StagedPath)
	if step.StableSource != "" && runtime.GOOS != "windows" {
		if err := recovery.write(func(dir *os.File, _ string) error { return stageCommandLink(dir, stageName, step.StableSource) }); err != nil {
			return err
		}
		step.ExpectedDigest = blockDigest(step.StableSource)
	} else {
		if err := recovery.write(func(dir *os.File, _ string) error {
			f, err := createRegularEntry(dir, stageName, 0o600)
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			if step.StableSource != "" {
				srcp, err := inspectParent(step.StableSource)
				if err != nil {
					return err
				}
				defer srcp.close()
				if len(srcp.remaining) != 1 {
					return ErrReviewChanged
				}
				src, err := setupfs.OpenEntry(srcp.dir, srcp.remaining[0], false)
				if err != nil {
					return err
				}
				defer func() { _ = src.Close() }()
				step.ExpectedDigest = step.ManagedAfter.InstalledDigest
				if err := copyVerified(src, f, step.ExpectedDigest); err != nil {
					return err
				}
			} else {
				if _, err := f.Write(step.ReviewedPayload); err != nil {
					return err
				}
				if step.BeforeObjectId != "" {
					source, err := setupfs.OpenEntry(dst.parent.dir, filepath.Base(step.Path), false)
					if err != nil {
						return err
					}
					defer func() { _ = source.Close() }()
					meta, err := readMetadata(source)
					if err != nil {
						return err
					}
					if err := copyAccessMetadata(source, f, meta); err != nil {
						return err
					}
					got, err := readMetadata(f)
					if err != nil {
						return err
					}
					if !sameAccessMetadata(meta, got) {
						return errors.New("the staged file did not preserve the original access permissions")
					}
				}
			}
			return f.Sync()
		}); err != nil {
			return err
		}
	}
	staged, err := observedEntry(ctx, recovery.parent.dir, stageName, recovery.parent.ancestry)
	if err != nil {
		return err
	}
	if staged.missing != "" || staged.digest != step.ExpectedDigest {
		return errors.New("the staged entry failed verification")
	}
	step.AfterIdentity = staged.identity.object
	if step.ManagedAfter != nil {
		step.ManagedAfter.InstalledObjectId = step.AfterIdentity
	}
	return syncDirectoryHandle(recovery.parent.dir)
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
	if before.link == "" {
		src, err := setupfs.OpenEntry(dst.parent.dir, name, false)
		if err != nil {
			return err
		}
		defer func() { _ = src.Close() }()
		meta, err := readMetadata(src)
		if err != nil {
			return err
		}
		if err := recovery.write(func(dir *os.File, _ string) error {
			f, err := createRegularEntry(dir, "backup", 0o600)
			if err != nil {
				return err
			}
			err = errors.Join(copyVerified(src, f, step.BeforeDigest), f.Close())
			if err != nil {
				return err
			}
			if err := privateBackupMetadata(dir, "backup.metadata", meta); err != nil {
				return err
			}
			return syncDirectoryHandle(dir)
		}); err != nil {
			return err
		}
		back, err := observedEntry(ctx, recovery.parent.dir, "backup", recovery.parent.ancestry)
		if err != nil {
			return err
		}
		if back.digest != step.BeforeDigest {
			return errors.New("the backup failed its content check")
		}
		step.BackupPath = filepath.Join(recovery.parent.dir.Name(), "backup")
	}
	slot, err := createRegularEntry(recovery.parent.dir, "captured", 0o600)
	if err != nil {
		return err
	}
	id, err := inspectIdentity(slot)
	if err = errors.Join(err, slot.Sync(), slot.Close(), syncDirectoryHandle(recovery.parent.dir)); err != nil {
		return err
	}
	step.CapturePlaceholderIdentity = id.object
	return nil
}

type fileWriter struct {
	afterPrepared, afterCapture func(string)
	beforePublication           func(string)
	store                       journalStore
	journal                     *pb.SetupJournal
	persist                     func() error
}

func (w fileWriter) write(ctx context.Context, step *pb.SetupJournalStep) error {
	if err := validateDestinationPath(w.store.account, step.Path); err != nil {
		return err
	}
	dst, err := parentForStep(step, w.journal, w.persist)
	if err != nil {
		return err
	}
	defer dst.parent.close()
	base := filepath.Join(w.store.account.stateRoot(), "backups", w.store.principal.namespace(w.store.account), w.journal.Receipt.OperationId, digestParts(step.ChangeId))
	recovery, err := privateParent(filepath.Join(base, "captured"), true)
	if err != nil {
		return err
	}
	defer recovery.parent.close()
	progress := func(value pb.SetupFileProgress) error { step.Progress = value; return w.persist() }
	name := filepath.Base(step.Path)
	if step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED {
		before, err := observedEntry(ctx, dst.parent.dir, name, dst.parent.ancestry)
		if err != nil {
			return err
		}
		if step.BeforeObjectId == "" && before.missing == "" || step.BeforeObjectId != "" && !captureMatches(before, step) {
			return ErrReviewChanged
		}
		if step.StableSource != "" {
			src, err := observeRegular(ctx, step.StableSource, false)
			if err != nil {
				return err
			}
			if src.commandSourceRevision() != step.SourceRevision {
				return ErrReviewChanged
			}
		}
		step.StagedPath = filepath.Join(base, "new")
		if step.BeforeObjectId != "" {
			step.CapturePath = filepath.Join(base, "captured")
			if err := w.persist(); err != nil {
				return err
			}
			if err := backupExisting(ctx, recovery, dst, step); err != nil {
				return err
			}
		}
		if err := stageReplacement(ctx, recovery, dst, step); err != nil {
			return err
		}
		if err := progress(pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED); err != nil {
			return err
		}
	}
	if w.afterPrepared != nil && step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		w.afterPrepared(step.Path)
	}
	if step.BeforeObjectId != "" && step.Progress == pb.SetupFileProgress_SETUP_FILE_PROGRESS_PREPARED {
		captured, err := observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
		if err != nil {
			return err
		}
		if captured.identity.object == step.CapturePlaceholderIdentity {
			err = dst.write(func(dir *os.File, leaf string) error {
				if err := recovery.check(); err != nil {
					return err
				}
				if err := captureEntry(dir, leaf, recovery.parent.dir, "captured", step.BeforeObjectId); err != nil {
					return err
				}
				return errors.Join(syncDirectoryHandle(dir), syncDirectoryHandle(recovery.parent.dir), recovery.check())
			})
			if err != nil {
				return err
			}
			if w.afterCapture != nil {
				w.afterCapture(step.Path)
			}
			captured, err = observedEntry(ctx, recovery.parent.dir, "captured", recovery.parent.ancestry)
		}
		if err != nil || !captureMatches(captured, step) {
			// Leave any new occupant in place. A successful restore returns the
			// original entry intact, including a symlink or FIFO.
			if captured.missing != "" {
				return errors.Join(err, ErrReviewChanged)
			}
			restore := dst.write(func(dir *os.File, leaf string) error {
				if err := recovery.check(); err != nil {
					return err
				}
				err := publishExclusive(recovery.parent.dir, "captured", dir, leaf)
				return errors.Join(err, syncDirectoryHandle(dir), syncDirectoryHandle(recovery.parent.dir))
			})
			return errors.Join(ErrReviewChanged, err, restore)
		}
		if err := progress(pb.SetupFileProgress_SETUP_FILE_PROGRESS_CAPTURED); err != nil {
			return err
		}
	}
	live, err := observedEntry(ctx, dst.parent.dir, name, dst.parent.ancestry)
	if err != nil {
		return err
	}
	if !newContentMatches(live, step) {
		if live.missing == "" || step.Progress >= pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED || step.AfterIdentity == "" {
			return ErrReviewChanged
		}
		staged, err := observedEntry(ctx, recovery.parent.dir, "new", recovery.parent.ancestry)
		if err != nil {
			return err
		}
		if !newContentMatches(staged, step) {
			return ErrReviewChanged
		}
		if err := dst.write(func(dir *os.File, leaf string) error {
			if err := recovery.check(); err != nil {
				return err
			}
			if w.beforePublication != nil {
				w.beforePublication(step.Path)
			}
			if err := publishExclusive(recovery.parent.dir, "new", dir, leaf); err != nil {
				return err
			}
			return errors.Join(syncDirectoryHandle(dir), syncDirectoryHandle(recovery.parent.dir), recovery.check())
		}); err != nil {
			return err
		}
		live, err = observedEntry(ctx, dst.parent.dir, name, dst.parent.ancestry)
		if err != nil {
			return err
		}
		if !newContentMatches(live, step) {
			return ErrReviewChanged
		}
	}
	if err := dst.check(); err != nil {
		return err
	}
	return progress(pb.SetupFileProgress_SETUP_FILE_PROGRESS_PUBLISHED)
}
