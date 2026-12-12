package devtools

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/internal/setupfs"
	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/util/atomicfile"
	"golang.org/x/sys/windows"
)

func hasCommandExecuteAccess(string) bool { return true }

func isWindowsLockedError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

func verifiedImage(path string) (ManagedCLIEntry, error) {
	f, err := openImage(path)
	if err != nil {
		return ManagedCLIEntry{}, err
	}
	defer func() { _ = f.Close() }()
	id, err := setupfs.VerifiedWindowsIdentity(f)
	if err != nil {
		return ManagedCLIEntry{}, err
	}
	digest, err := imageDigest(f)
	if err != nil {
		return ManagedCLIEntry{}, err
	}
	return ManagedCLIEntry{Path: path, ObjectID: id.Object, SHA256: digest}, nil
}

func ownsCommand(entry ManagedCLIEntry) (bool, error) {
	if entry.ObjectID == "" || entry.SHA256 == "" {
		return false, nil
	}
	info, err := os.Lstat(entry.Path)
	if err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	image, err := verifiedImage(entry.Path)
	return err == nil && image.ObjectID == entry.ObjectID && image.SHA256 == entry.SHA256, err
}

func renameAsideWindowsLocked(old ManagedCLIEntry) (*ManagedCLIEntry, error) {
	owned, err := ownsCommand(old)
	if err != nil {
		return nil, err
	}
	if !owned {
		return nil, errors.New("the command no longer belongs to LeapMux")
	}
	stem := filepath.Base(old.Path)
	stem = stem[:len(stem)-len(filepath.Ext(stem))]
	for attempt := 0; attempt < 32; attempt++ {
		path := filepath.Join(filepath.Dir(old.Path), fmt.Sprintf(".%s-old-%d-%d.exe", stem, os.Getpid(), attempt))
		err := atomicfile.RenameNoReplace(old.Path, path)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		old.Path, old.Retired = path, true
		return &old, nil
	}
	return nil, errors.New("no free location for the running command")
}

func replaceWindowsLockedBinary(old ManagedCLIEntry, staged string) (*ManagedCLIEntry, error) {
	aside, err := renameAsideWindowsLocked(old)
	if err != nil {
		return nil, err
	}
	if err := atomicfile.RenameNoReplace(staged, old.Path); err != nil {
		if restoreErr := restoreImage(*aside, old.Path, ManagedCLIEntry{}); restoreErr != nil {
			return nil, errors.Join(err, restoreErr)
		}
		return nil, err
	}
	return aside, nil
}

func stageCLIBinaryCopy(source, tmp string) error {
	src, err := openImage(source)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	return execfile.CreateExclusive(tmp, 0o755, func(w io.Writer) error {
		_, err := io.Copy(w, src)
		return err
	})
}

func installCLIBinary(bin, name, source string, old ManagedCLIEntry, requireVacant bool) (ManagedCLIEntry, *ManagedCLIEntry, error) {
	return installCLIBinaryWithVerifier(bin, name, source, old, requireVacant, verifiedImage)
}

func installCLIBinaryWithVerifier(bin, name, source string, old ManagedCLIEntry, requireVacant bool, verifyImage func(string) (ManagedCLIEntry, error)) (ManagedCLIEntry, *ManagedCLIEntry, error) {
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return ManagedCLIEntry{}, nil, err
	}
	dest := filepath.Join(bin, commandFilename(name))
	tmp := filepath.Join(bin, ".leapmux-bin-"+uuid.NewString()+".tmp")
	if err := stageCLIBinaryCopy(source, tmp); err != nil {
		return ManagedCLIEntry{}, nil, err
	}
	defer func() { _ = os.Remove(tmp) }()
	entry, err := verifyImage(tmp)
	if errors.Is(err, setupfs.ErrWindowsIdentityUnsupported) {
		// Publish into a free slot without claiming ownership.
		return ManagedCLIEntry{}, nil, atomicfile.RenameNoReplace(tmp, dest)
	}
	if err != nil {
		return ManagedCLIEntry{}, nil, err
	}
	entry.Path = dest
	if requireVacant {
		if err := atomicfile.RenameNoReplace(tmp, dest); err != nil {
			return ManagedCLIEntry{}, nil, err
		}
		return entry, nil, nil
	}
	err = os.Rename(tmp, dest)
	if err == nil {
		return entry, nil, nil
	}
	if isWindowsLockedError(err) && old.Path == dest {
		retired, err := replaceWindowsLockedBinary(old, tmp)
		return entry, retired, err
	}
	return ManagedCLIEntry{}, nil, err
}

func removeCLIBinary(old ManagedCLIEntry) (*ManagedCLIEntry, error) {
	err := os.Remove(old.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if isWindowsLockedError(err) {
		return renameAsideWindowsLocked(old)
	}
	return nil, err
}

var retiredName = regexp.MustCompile(`^\.(leapmux|lmx)-old-[0-9]+(-[0-9]+)?\.exe$`)

func cleanupRetiredCLI(bin string, before []ManagedCLIEntry, state *AccountState) bool {
	count := len(state.ManagedCLIPaths)
	state.ManagedCLIPaths = slices.DeleteFunc(state.ManagedCLIPaths, func(entry ManagedCLIEntry) bool {
		if !entry.Retired || !slices.Contains(before, entry) {
			return false
		}
		if entry.Path != filepath.Join(bin, filepath.Base(entry.Path)) || !retiredName.MatchString(filepath.Base(entry.Path)) {
			return true
		}
		owned, err := ownsCommand(entry)
		if err != nil {
			return errors.Is(err, os.ErrNotExist) || errors.Is(err, setupfs.ErrWindowsLinkCountMismatch)
		}
		if !owned {
			return true
		}
		return os.Remove(entry.Path) == nil
	})
	return len(state.ManagedCLIPaths) != count
}

func restoreImage(aside ManagedCLIEntry, dest string, replacement ManagedCLIEntry) error {
	if ok, err := ownsCommand(aside); err == nil && ok {
		if err := atomicfile.RenameNoReplace(aside.Path, dest); err == nil {
			return nil
		}
		if replacement.Path == dest {
			if ours, err := ownsCommand(replacement); err == nil && ours && os.Rename(aside.Path, dest) == nil {
				return nil
			}
		}
	}
	return &restoreError{source: aside.Path, destination: dest, instruction: "Close the running command and move the backup to the command path."}
}

func restoreLockedCLI(before, after []ManagedCLIEntry) ([]string, error) {
	var restored []string
	var failures []error
	for _, aside := range after {
		if !aside.Retired || slices.Contains(before, aside) {
			continue
		}
		for _, old := range before {
			if !old.Retired && old.ObjectID == aside.ObjectID && old.SHA256 == aside.SHA256 {
				replacement, _ := findManagedCLIEntry(after, old.Path)
				if err := restoreImage(aside, old.Path, replacement); err != nil {
					failures = append(failures, err)
				} else {
					restored = append(restored, old.Path)
				}
				break
			}
		}
	}
	return restored, errors.Join(failures...)
}
