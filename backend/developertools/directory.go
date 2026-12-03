package developertools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// reviewedDirectory holds the exact directory authorized for a filesystem
// operation. An external rename can move that object while a write is in
// progress. Check again before admitting another operation and keep captures
// available if the reviewed location changed.
type reviewedDirectory struct {
	path   string
	parent *inspectedParent
}

func openReviewedDirectory(path, ancestry string) (*reviewedDirectory, error) {
	p, err := inspectParent(path)
	if err != nil {
		return nil, err
	}
	if len(p.remaining) != 1 || p.ancestry != ancestry {
		p.close()
		return nil, ErrReviewChanged
	}
	return &reviewedDirectory{path: path, parent: p}, nil
}

func (d *reviewedDirectory) check() error {
	current, err := inspectParent(d.path)
	if err != nil {
		return errors.Join(ErrReviewChanged, err)
	}
	defer current.close()
	if len(current.remaining) != 1 || current.ancestry != d.parent.ancestry {
		return fmt.Errorf("%w: the directory at %s moved or was replaced", ErrReviewChanged, filepath.Dir(d.path))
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
