package devtools

import (
	"context"
	"errors"
	"os"

	"github.com/leapmux/leapmux/internal/skills"
)

// DiffSkillRoot resolves dir to its canonical root without following symlinks
// inside managed skill directories and returns unified diffs against bundled skills.
func DiffSkillRoot(ctx context.Context, dir string, names []string, options skills.DiffOptions) ([]skills.SkillDiff, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := skills.ResolveSkillRoot(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return skills.DiffAtRoot(nil, resolved, names, options)
		}
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return skills.DiffAtRoot(root, resolved, names, options)
}

// InspectSkillRoot resolves dir to its canonical root without following symlinks
// inside managed skill directories and returns the status of every bundled skill.
func InspectSkillRoot(ctx context.Context, dir string) ([]skills.SkillStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := skills.ResolveSkillRoot(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(resolved)
	if errors.Is(err, os.ErrNotExist) {
		return skills.InspectAtRoot(nil, resolved), nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return skills.InspectAtRoot(root, resolved), nil
}
