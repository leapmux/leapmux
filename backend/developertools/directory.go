package developertools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// reviewedDirectory holds the exact directory authorized for a filesystem
// operation. An external rename can move that object while a write is in
// progress. Check again before admitting another operation and keep captures
// available if the reviewed location changed.
type reviewedDirectory struct {
	path                string
	parent              *inspectedParent
	profilePaths        []*pb.SetupProfilePath
	profilePhysicalKeys []string
	checkDirectory      func(*os.File) error
	skillCreation       bool
}

func openReviewedDirectory(path, ancestry string) (*reviewedDirectory, error) {
	return openReviewedDirectoryChecked(path, ancestry, nil)
}

func openReviewedDirectoryChecked(path, ancestry string, check func(*os.File) error) (*reviewedDirectory, error) {
	p, err := inspectParentChecked(path, nil, check)
	if err != nil {
		return nil, err
	}
	if len(p.remaining) != 1 || p.ancestry != ancestry {
		p.close()
		return nil, ErrReviewChanged
	}
	return &reviewedDirectory{path: path, parent: p, checkDirectory: check}, nil
}

func (d *reviewedDirectory) check() error {
	current, err := inspectParentChecked(d.path, nil, d.checkDirectory)
	if err != nil {
		return errors.Join(ErrReviewChanged, err)
	}
	defer current.close()
	if len(current.remaining) != 1 || current.ancestry != d.parent.ancestry {
		return fmt.Errorf("%w: the directory at %s moved or was replaced", ErrReviewChanged, filepath.Dir(d.path))
	}
	if len(d.profilePaths) == 0 {
		return nil
	}
	entryKey := startupParentEntryKey(current)
	if entryKey == "" || len(d.profilePhysicalKeys) != 0 && !slices.Contains(d.profilePhysicalKeys, entryKey) {
		return ErrReviewChanged
	}
	for _, path := range d.profilePaths {
		if path.Path == d.path && path.ConfirmedLeafRevision == "" {
			continue
		}
		alias, err := openReviewedDirectory(path.Path, path.ParentIdentity)
		if err != nil {
			return err
		}
		matches := startupParentEntryKey(alias.parent) == entryKey &&
			(path.ConfirmedLeafRevision == "" || ownedProfileDirectory(alias.parent.dir))
		alias.parent.close()
		if !matches {
			return ErrReviewChanged
		}
	}
	return nil
}

func (d *reviewedDirectory) write(fn func(*os.File, string) error) error {
	if err := d.check(); err != nil {
		return err
	}
	err := fn(d.parent.dir, filepath.Base(d.path))
	return errors.Join(err, d.check())
}

// createChild accepts a directory only when the live entry still identifies
// the object that the native create or exclusive publication returned.
func (d *reviewedDirectory) createChild(private bool, afterCreate func(string)) (string, error) {
	var created string
	err := d.write(func(dir *os.File, name string) error {
		var err error
		created, err = publishNewDirectory(dir, name, private)
		if err != nil {
			return err
		}
		if afterCreate != nil {
			afterCreate(d.path)
		}
		live, err := childDirectoryIdentity(dir, name)
		if err != nil || live != created {
			return errors.Join(ErrReviewChanged, err)
		}
		return syncDirectoryHandle(dir)
	})
	return created, err
}
