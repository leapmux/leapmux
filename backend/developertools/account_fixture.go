//go:build setup_e2e

package developertools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The acceptance binary refuses setup until the launcher supplies a synthetic
// account. It never consults the host account database, even on probe failure.
func nativeAccount(context.Context) (Account, error) {
	root := os.Getenv("LEAPMUX_SETUP_TEST_ROOT")
	home := os.Getenv("LEAPMUX_SETUP_TEST_HOME")
	id := os.Getenv("LEAPMUX_SETUP_TEST_ACCOUNT")
	if root == "" || home == "" || id == "" || !filepath.IsAbs(root) || !filepath.IsAbs(home) {
		return Account{}, errors.New("the setup acceptance account is missing")
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Account{}, err
	}
	actual, err := filepath.EvalSymlinks(home)
	if err != nil {
		return Account{}, err
	}
	if !samePath(canonical, root) || !samePath(actual, home) || !underFixtureRoot(canonical, actual) {
		return Account{}, errors.New("the setup acceptance home is outside its private run")
	}
	for _, key := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "ZDOTDIR", "CLAUDE_CONFIG_DIR"} {
		if path := os.Getenv(key); path != "" {
			if err := validateFixturePath(canonical, path); err != nil {
				return Account{}, fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	for _, path := range filepath.SplitList(os.Getenv("BASH_COMPLETION_USER_DIR")) {
		if err := validateFixturePath(canonical, path); err != nil {
			return Account{}, err
		}
	}
	return Account{ID: id, Name: id, Home: actual, InstallationID: digestParts("fixture", root, id), LocalData: filepath.Join(actual, "localdata"), RoamingData: filepath.Join(actual, "roaming"), Documents: filepath.Join(actual, "Documents")}, nil
}

func underFixtureRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel) && rel != "."
}
func validateFixturePath(root, path string) error {
	if !filepath.IsAbs(path) || !underFixtureRoot(root, path) {
		return errors.New("the path is outside the setup acceptance run")
	}
	// Resolve each existing ancestor. A read-only probe must catch a redirect
	// even when the proposed leaf does not yet exist.
	for cur := path; !samePath(cur, root); cur = filepath.Dir(cur) {
		if _, err := os.Lstat(cur); err == nil {
			actual, err := filepath.EvalSymlinks(cur)
			if err != nil || !underFixtureRoot(root, actual) {
				return errors.New("the setup path redirects outside the acceptance run")
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func systemCommandDir(a Account, _ func(string) string) string {
	return filepath.Join(a.Home, "system", "bin")
}
func validateDestinationPath(_ Account, path string) error {
	return validateFixturePath(os.Getenv("LEAPMUX_SETUP_TEST_ROOT"), path)
}

// FixtureRoots returns the actual destination paths used by this build.
func FixtureRoots(ctx context.Context) ([]string, error) {
	h := New(Config{})
	a, _, err := h.destination(ctx)
	if err != nil {
		return nil, err
	}
	paths := []string{a.Home, a.stateRoot(), filepath.Join(a.stateRoot(), "account.lock"), filepath.Join(a.stateRoot(), "backups")}
	if d := os.Getenv("LEAPMUX_SETUP_TEST_DATA_DIR"); d != "" {
		paths = append(paths, d)
	}
	r, err := h.Inspect(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, o := range r.Options {
		paths = append(paths, o.ResolvedPaths...)
	}
	for _, p := range r.InstalledShells {
		if p.InteractiveProfile != "" {
			paths = append(paths, p.InteractiveProfile)
		}
	}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return nil, errors.New("the fixture resolved an empty destination")
		}
		if err := validateDestinationPath(a, path); err != nil {
			return nil, err
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

func fixtureCommandSource(program string) bool {
	root := os.Getenv("LEAPMUX_SETUP_TEST_ROOT")
	return root != "" && validateFixturePath(root, program) == nil
}

// The fixture must not report an unrelated CLI installed on the test machine
// as either of the synthetic account's command winners.
func commandPathInScope(dir string) bool {
	if validateFixturePath(os.Getenv("LEAPMUX_SETUP_TEST_ROOT"), dir) == nil {
		return true
	}
	for _, name := range []string{"leapmux", "lmx"} {
		if _, err := os.Lstat(filepath.Join(dir, commandFilename(name))); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}
