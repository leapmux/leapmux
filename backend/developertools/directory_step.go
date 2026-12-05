package developertools

import (
	"errors"
	"os"
	"strings"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

var errDirectoryStaged = errors.New("the reviewed directory awaits publication")

func (d *reviewedDirectory) stageDirectory(j *pb.SetupJournal, persist func() error) (*pb.SetupCreatedDirectory, error) {
	r := &pb.SetupCreatedDirectory{Path: d.path, ParentIdentity: d.parent.ancestry, StagingName: ".leapmux-dir-" + uuid.NewString()}
	err := d.write(func(dir *os.File, leaf string) error {
		if _, err := childDirectoryIdentity(dir, leaf); !errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrReviewChanged, err)
		}
		id, err := publishNewDirectory(dir, r.StagingName, d.checkDirectory != nil)
		if err != nil {
			return err
		}
		r.ObjectId = id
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
	err := d.write(func(dir *os.File, leaf string) error {
		current, err := childDirectoryIdentityChecked(dir, leaf, d.checkDirectory)
		if errors.Is(err, os.ErrNotExist) && r.StagingName != "" {
			staged, err := childDirectoryIdentityChecked(dir, r.StagingName, d.checkDirectory)
			if err != nil || staged != r.ObjectId {
				return errors.Join(ErrReviewChanged, err)
			}
			if persist == nil {
				return errDirectoryStaged
			}
			if err := publishDirectoryExclusive(dir, r.StagingName, leaf, r.ObjectId); err != nil {
				return err
			}
			if afterCreate != nil {
				afterCreate(d.path)
			}
			current, err = childDirectoryIdentityChecked(dir, leaf, d.checkDirectory)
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
