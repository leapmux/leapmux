package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/skills"
)

// DiffSkillRoot resolves the target directory to its canonical root, verifies
// its parent chain without following links below that root, and compares the
// rooted reader with the verified handle.
func DiffSkillRoot(ctx context.Context, dir string, pin *skills.PinnedRoot, names []string, options skills.DiffOptions) ([]skills.SkillDiff, error) {
	resolved, err := skills.ResolveSkillRoot(dir)
	if err != nil {
		return nil, err
	}
	return readSkillRoot(ctx, resolved, pin, func(root *os.Root) ([]skills.SkillDiff, error) {
		return skills.DiffAtRoot(root, resolved, names, options)
	})
}

// InspectSkillRoot reads metadata from the same verified directory used by the
// diff path. A saved pin must still identify the root that the Worker displays.
func InspectSkillRoot(ctx context.Context, dir string, pin *skills.PinnedRoot) ([]skills.SkillStatus, error) {
	resolved, err := skills.ResolveSkillRoot(dir)
	if err != nil {
		return nil, err
	}
	return readSkillRoot(ctx, resolved, pin, func(root *os.Root) ([]skills.SkillStatus, error) {
		return skills.InspectAtRoot(root, resolved), nil
	})
}

func readSkillRoot[T any](ctx context.Context, dir string, pin *skills.PinnedRoot, read func(*os.Root) ([]T, error)) ([]T, error) {
	path := filepath.Join(dir, skills.MarkerFileName)
	parent, err := inspectParentChecked(path, pin, nil)
	if err != nil {
		return nil, err
	}
	defer parent.close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(parent.remaining) > 1 {
		return read(nil)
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
	rows, err := read(root)
	if err != nil {
		return nil, err
	}
	d := reviewedDirectory{path: path, parent: parent}
	if err := d.check(); err != nil {
		return nil, errors.Join(ErrReviewChanged, err)
	}
	return rows, nil
}
