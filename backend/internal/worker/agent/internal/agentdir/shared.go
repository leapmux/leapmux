package agentdir

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
)

// sharedSuffix ends the name of a shared directory, `<prefix>-shared`. The sweep
// leaves it alone, because an agent directory ends with a pid and a number.
const sharedSuffix = "-shared"

// Shared creates, or finds, the one directory of spec that every agent of the
// provider shares, under the first base that can hold it. Its path stays the same
// for the life of the base, so a provider can give it to a program that keeps the
// path, such as a daemon that stores the PATH of a session.
//
// The directory is private to the user, and nothing removes it. Keep no secret in
// it: an agent's own directory holds those, because it ends with the agent.
func (d *Dirs) Shared(spec Spec) (string, error) {
	if d == nil {
		return "", errNotPrepared
	}
	if _, known := d.specs[spec.Prefix]; !known {
		return "", fmt.Errorf("the worker prepared no agent directories with the prefix %q", spec.Prefix)
	}
	var refusals []error
	for _, base := range d.bases {
		parent := parentOf(base)
		path := filepath.Join(parent, spec.Prefix+sharedSuffix)
		if err := d.ensurePrivate(parent, path); err != nil {
			slog.Warn("skip a base of the shared agent directory", "base", base, "error", err)
			refusals = append(refusals, fmt.Errorf("%s: %w", base, err))
			continue
		}
		return path, nil
	}
	return "", fmt.Errorf("no base can hold a shared agent directory: %w", errors.Join(refusals...))
}

// ensurePrivate creates path under parent, or checks the one that exists, with the
// rules of the parent itself.
func (d *Dirs) ensurePrivate(parent, path string) error {
	if err := d.ensureParent(parent); err != nil {
		return err
	}
	return d.ensureParent(path)
}
