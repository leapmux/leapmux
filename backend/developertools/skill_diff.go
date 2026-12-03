package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/skills"
)

// DiffSkillRoot obtains the target directory without following a link in its
// parent chain, then compares the rooted reader with the verified handle.
func DiffSkillRoot(ctx context.Context, dir string, names []string, options skills.DiffOptions) ([]skills.SkillDiff, error) {
	path := filepath.Join(dir, skills.MarkerFileName)
	parent, err := inspectParent(path)
	if err != nil {
		return nil, err
	}
	defer parent.close()
	if len(parent.remaining) > 1 {
		return skills.DiffAtRoot(nil, dir, names, options)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	opened, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	verified, err := parent.dir.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(opened, verified) {
		return nil, ErrReviewChanged
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := skills.DiffAtRoot(root, dir, names, options)
	if err != nil {
		return nil, err
	}
	d := reviewedDirectory{path: path, parent: parent}
	if err := d.check(); err != nil {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	return rows, nil
}
