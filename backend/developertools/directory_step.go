package developertools

import (
	"errors"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

var errDirectoryStaged = errors.New("the reviewed directory awaits publication")

func (d *reviewedDirectory) stageDirectory(j *pb.SetupJournal, persist func() error) (*pb.SetupCreatedDirectory, error) {
	r := &pb.SetupCreatedDirectory{Path: d.path, ParentIdentity: d.parent.ancestry, StagingName: ".leapmux-dir-" + uuid.NewString()}
	err := d.write(func(dir *os.File, leaf string) error {
		if _, err := childDirectoryIdentity(dir, leaf); !errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrReviewChanged, err)
		}
		var private bool
		if d.skillCreation {
			var err error
			private, err = windowsSkillChildNeedsPrivate(dir, true)
			if err != nil {
				return err
			}
		}
		id, err := publishNewDirectory(dir, r.StagingName, private)
		if err != nil {
			return err
		}
		r.ObjectId = id
		if d.skillCreation {
			staged, err := setupfs.OpenEntry(dir, r.StagingName, true)
			if err != nil {
				return err
			}
			defer func() { _ = staged.Close() }()
			if err := checkEmptySkillDirectory(staged); err != nil {
				return err
			}
			access, err := windowsSkillPublicationObjectAccess(staged, r.ObjectId)
			if err != nil {
				return err
			}
			r.AccessFingerprint = skillDirectoryAccessFingerprint(access)
		}
		return syncDirectoryHandle(dir)
	})
	if err != nil {
		return nil, err
	}
	j.CreatedDirectories = append(j.CreatedDirectories, r)
	return r, persist()
}

func (d *reviewedDirectory) finishDirectory(r *pb.SetupCreatedDirectory, persist func() error, afterCreate func(string)) error {
	if r.ParentIdentity != d.parent.ancestry || r.ObjectId == "" {
		return ErrReviewChanged
	}
	if r.StagingName != "" {
		id, ok := strings.CutPrefix(r.StagingName, ".leapmux-dir-")
		if !ok || !canonicalUUID(id) {
			return ErrReviewChanged
		}
	}
	var check, checkStage func(*os.File) error
	if d.skillCreation {
		check = func(file *os.File) error {
			return checkCreatedSkillDirectory(file, r)
		}
		checkStage = func(file *os.File) error {
			if err := check(file); err != nil {
				return err
			}
			return checkEmptySkillDirectory(file)
		}
	}
	err := d.write(func(dir *os.File, leaf string) error {
		current, err := childDirectoryIdentityChecked(dir, leaf, check)
		if errors.Is(err, os.ErrNotExist) && r.StagingName != "" {
			staged, err := childDirectoryIdentityChecked(dir, r.StagingName, checkStage)
			if err != nil || staged != r.ObjectId {
				return errors.Join(ErrReviewChanged, err)
			}
			if persist == nil {
				return errDirectoryStaged
			}
			if err := publishDirectoryExclusive(dir, r.StagingName, leaf, r.ObjectId, checkStage); err != nil {
				return err
			}
			if afterCreate != nil {
				afterCreate(d.path)
			}
			current, err = childDirectoryIdentityChecked(dir, leaf, check)
			if err != nil {
				return err
			}
			if err := syncDirectoryHandle(dir); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if current != r.ObjectId {
			return ErrReviewChanged
		}
		return nil
	})
	if err != nil || r.StagingName == "" || persist == nil {
		return err
	}
	r.StagingName = ""
	return persist()
}

func checkEmptySkillDirectory(file *os.File) error {
	names, err := file.Readdirnames(1)
	if len(names) != 0 {
		return errors.Join(ErrReviewChanged, errors.New("the staged skill directory is no longer empty"))
	}
	if !errors.Is(err, io.EOF) {
		return errors.Join(ErrReviewChanged, err)
	}
	return nil
}
