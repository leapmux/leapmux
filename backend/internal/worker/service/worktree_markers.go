package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

const worktreeMarkerDirName = "leapmux"

type checkoutPaths struct{ Path, CommonDir, GitDir string }

func validAbsolutePath(path string) bool {
	return utf8.ValidString(path) && filepath.IsAbs(path) && filepath.Clean(path) == path && !strings.ContainsRune(path, 0)
}

func (p checkoutPaths) valid() bool {
	return validAbsolutePath(p.Path) && validAbsolutePath(p.CommonDir) && validAbsolutePath(p.GitDir) &&
		filepath.Dir(p.GitDir) == filepath.Join(p.CommonDir, "worktrees") && markerComponent(filepath.Base(p.GitDir))
}

func openWorktreeAdmin(common, admin string) (*markerDirectory, error) {
	if !validAbsolutePath(admin) || filepath.Dir(admin) != filepath.Join(common, "worktrees") {
		return nil, errSelectedWorktreeChanged
	}
	root, err := openMarkerDirectory(common)
	if err != nil {
		return nil, err
	}
	worktrees, err := root.openChild("worktrees")
	if err != nil {
		root.close()
		return nil, err
	}
	child, err := worktrees.openChild(filepath.Base(admin))
	if err != nil {
		worktrees.close()
		root.close()
		return nil, err
	}
	child.parents = []*markerDirectory{worktrees, root}
	return child, nil
}

func openWorktreeMarkers(admin *markerDirectory) (*markerDirectory, error) {
	return admin.openChild(worktreeMarkerDirName)
}

func ensureWorktreeMarkers(admin *markerDirectory) (*markerDirectory, error) {
	markers, err := openWorktreeMarkers(admin)
	if !errors.Is(err, os.ErrNotExist) {
		return markers, err
	}
	markers, err = admin.mkdir(worktreeMarkerDirName)
	if errors.Is(err, os.ErrExist) {
		return openWorktreeMarkers(admin)
	}
	return markers, err
}

func readGitPointer(parent *markerDirectory, name, prefix string) (string, error) {
	f, err := parent.openMarker(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := regularfile.ReadAll(f, regularfile.ConfigLimit)
	if err != nil {
		return "", err
	}
	raw, ok := strings.CutPrefix(strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r"), prefix)
	if !ok || raw == "" || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\r\n\x00") {
		return "", errSelectedWorktreeChanged
	}
	path := filepath.FromSlash(raw)
	if !filepath.IsAbs(path) {
		path = parent.path + string(filepath.Separator) + path
	}
	return path, nil
}

func verifyGitDirectoryPointer(parent *markerDirectory, name, prefix, expected string) error {
	target, err := readGitPointer(parent, name, prefix)
	if err != nil {
		return errors.Join(errSelectedWorktreeChanged, err)
	}
	native, err := nativeDirectory(target)
	if err != nil || native != expected {
		return errors.Join(errSelectedWorktreeChanged, err)
	}
	return nil
}

// Verify the checkout, its backlink and the common repository before writing
// into a Git-supplied directory. Git can redirect commondir without moving
// any of the directories that the caller holds.
func (p checkoutPaths) openAdmin() (*markerDirectory, error) {
	if !p.valid() {
		return nil, errSelectedWorktreeChanged
	}
	top, err := openMarkerDirectory(p.Path)
	if err != nil {
		return nil, err
	}
	defer top.close()
	if err := verifyGitDirectoryPointer(top, ".git", "gitdir: ", p.GitDir); err != nil {
		return nil, err
	}
	admin, err := openWorktreeAdmin(p.CommonDir, p.GitDir)
	if err != nil {
		return nil, err
	}
	if err := verifyGitDirectoryPointer(admin, "commondir", "", p.CommonDir); err != nil {
		admin.close()
		return nil, err
	}
	if err := verifyGitBacklink(admin, top); err != nil {
		admin.close()
		return nil, errors.Join(errSelectedWorktreeChanged, err)
	}
	return admin, nil
}

func verifyGitBacklink(admin, checkout *markerDirectory) error {
	backlink, err := readGitPointer(admin, "gitdir", "")
	if err != nil {
		return err
	}
	parent, leaf := filepath.Split(backlink)
	nativeParent, err := nativeDirectory(parent)
	if err != nil {
		return err
	}
	if nativeParent != checkout.path {
		return errSelectedWorktreeChanged
	}
	file, err := checkout.openMarker(leaf)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	path, err := gitutil.DirectoryFilePath(file)
	if err != nil {
		return err
	}
	if path != filepath.Join(checkout.path, ".git") {
		return errSelectedWorktreeChanged
	}
	return nil
}

func verifiedWorktreePaths(info *gitPathInfo) (checkoutPaths, error) {
	if info == nil || !info.IsWorktree {
		return checkoutPaths{}, errSelectedWorktreeChanged
	}
	paths := checkoutPaths{Path: info.TopLevel, CommonDir: info.CommonDir, GitDir: info.GitDir}
	admin, err := paths.openAdmin()
	if err != nil {
		return checkoutPaths{}, errors.Join(errSelectedWorktreeChanged, err)
	}
	admin.close()
	return paths, nil
}

// Enrollment may reuse a concurrent writer's complete registration. A
// freshly added worktree and each removal require exclusive publication.
func publishWorktreeMarker(admin *markerDirectory, name, token string, enroll bool) (string, error) {
	markers, err := ensureWorktreeMarkers(admin)
	if err != nil {
		return "", err
	}
	defer markers.close()
	if enroll {
		winner, err := readDirectoryMarker(markers, name)
		if err == nil {
			token = winner
		} else if errors.Is(err, os.ErrNotExist) {
			err = createDirectoryMarker(markers, name, token)
			if markerCollisionOnly(err) {
				token, err = readDirectoryMarker(markers, name)
			}
		}
		if err != nil {
			return "", err
		}
		// Another writer may still be between publication and its durability barriers.
		if err = markers.sync(); err != nil {
			return "", err
		}
	} else if err = createDirectoryMarker(markers, name, token); err != nil {
		return "", err
	}
	if err = admin.sync(); err != nil {
		return "", err
	}
	if err = admin.verify(); err != nil {
		return "", err
	}
	actual, err := readDirectoryMarker(markers, name)
	if err != nil || actual != token {
		return "", errors.Join(errInvalidMarker, err)
	}
	return token, nil
}

// A publication collision can share an error with failed staging cleanup.
func markerCollisionOnly(err error) bool {
	type joinedError interface {
		error
		Unwrap() []error
	}
	if joined, ok := errors.AsType[joinedError](err); ok {
		causes := joined.Unwrap()
		return len(causes) == 1 && markerCollisionOnly(causes[0])
	}
	return errors.Is(err, os.ErrExist)
}

func verifyWorktreeRegistration(paths checkoutPaths, token string) error {
	return verifyWorktreeRegistrationWithMarkers(paths, token, openWorktreeMarkers)
}

func verifyWorktreeRegistrationWithMarkers(paths checkoutPaths, token string, openMarkers func(*markerDirectory) (*markerDirectory, error)) error {
	if !id.IsGenerated(token) {
		return errSelectedWorktreeChanged
	}
	actual, err := readWorktreeRegistration(paths, openMarkers)
	if err != nil || actual != token {
		return errors.Join(errSelectedWorktreeChanged, err)
	}
	return nil
}

func readWorktreeRegistration(paths checkoutPaths, openMarkers func(*markerDirectory) (*markerDirectory, error)) (string, error) {
	admin, err := paths.openAdmin()
	if err != nil {
		return "", err
	}
	defer admin.close()
	markers, err := openMarkers(admin)
	if err != nil {
		return "", err
	}
	defer markers.close()
	return readDirectoryMarker(markers, worktreeRegistrationMarker)
}

func verifyWorktreeRegistrationMarker(markers *markerDirectory, token string) error {
	actual, err := readDirectoryMarker(markers, worktreeRegistrationMarker)
	if err != nil || actual != token {
		return errors.Join(errSelectedWorktreeChanged, err)
	}
	return nil
}
