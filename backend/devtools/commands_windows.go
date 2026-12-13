package devtools

import (
	"crypto/sha256"
	"encoding/hex"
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

func fileSHA256(path string) (string, error) {
	f, err := setupfs.OpenRegularFile(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return imageDigest(f)
}

func sameManagedCLIEntry(a, b ManagedCLIEntry) bool {
	return samePath(a.Path, b.Path) &&
		a.LinkTarget == b.LinkTarget &&
		a.ObjectID == b.ObjectID &&
		a.SHA256 == b.SHA256 &&
		a.Retired == b.Retired
}

func imageDigest(f *os.File) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func inspectCLISource(source string) (token string, available bool, unavailableReason string) {
	if regularCommand(source) {
		if hash, _ := fileSHA256(source); hash != "" {
			return hash, true, ""
		}
	}
	return "", false, temporaryCLILocationReason
}

func isUnexecutableManagedConflict(string, string, bool) bool { return false }

func inspectManagedDestination(st *cliSpellingStatus, info os.FileInfo, entry ManagedCLIEntry, recorded bool, _, sourceHash string) (handled bool, problem string) {
	if info.Mode()&os.ModeSymlink != 0 {
		if _, err := os.Readlink(st.dest); err != nil {
			return true, cliUnreadableProblem
		}
		return false, ""
	}
	image, err := verifiedImage(st.dest)
	if err != nil {
		if externalLeapMux(st.dest) {
			st.command.State = cliExternal
			if errors.Is(err, setupfs.ErrWindowsIdentityUnsupported) {
				return true, manualCLIUninstall(st.dest)
			}
			return true, ""
		}
		return true, "LeapMux couldn’t verify this file. Check its permissions or move it aside."
	}
	if recorded && sameManagedCLIEntry(image, entry) {
		st.owned = entry
		st.command.State = cliCurrent
		if sourceHash != "" && image.SHA256 != sourceHash {
			st.command.State = cliOutdated
		}
		return true, ""
	}
	if sourceHash != "" && image.SHA256 == sourceHash {
		st.command.State = cliExternal
		return true, ""
	}
	return false, ""
}

func isWindowsLockedError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

func verifiedImage(path string) (ManagedCLIEntry, error) {
	f, err := setupfs.OpenRegularFile(path)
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

func verifiedImageWithDigest(path, digest string) (ManagedCLIEntry, error) {
	f, err := setupfs.OpenRegularFile(path)
	if err != nil {
		return ManagedCLIEntry{}, err
	}
	defer func() { _ = f.Close() }()
	id, err := setupfs.VerifiedWindowsIdentity(f)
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

func stageCLIBinaryCopy(source, tmp string) (string, error) {
	src, err := setupfs.OpenRegularFile(source)
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	h := sha256.New()
	err = execfile.CreateExclusive(tmp, 0o755, func(w io.Writer) error {
		_, err := io.Copy(io.MultiWriter(w, h), src)
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func installCLIBinary(bin, name, source string, old ManagedCLIEntry, requireVacant bool) (cliWriteResult, error) {
	return installCLIBinaryWithVerifier(bin, name, source, old, requireVacant, verifiedImageWithDigest)
}

func installCLIBinaryWithVerifier(bin, name, source string, old ManagedCLIEntry, requireVacant bool, verifyImage func(path, digest string) (ManagedCLIEntry, error)) (cliWriteResult, error) {
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return cliWriteResult{}, err
	}
	dest := filepath.Join(bin, commandFilename(name))
	tmp := filepath.Join(bin, ".leapmux-bin-"+uuid.NewString()+".tmp")
	digest, err := stageCLIBinaryCopy(source, tmp)
	if err != nil {
		return cliWriteResult{}, err
	}
	defer func() { _ = os.Remove(tmp) }()
	entry, err := verifyImage(tmp, digest)
	if errors.Is(err, setupfs.ErrWindowsIdentityUnsupported) {
		// Publish without claiming ownership on drives that lack durable file IDs.
		if requireVacant {
			return cliWriteResult{}, atomicfile.RenameNoReplace(tmp, dest)
		}
		return cliWriteResult{}, os.Rename(tmp, dest)
	}
	if err != nil {
		return cliWriteResult{}, err
	}
	entry.Path = dest
	if requireVacant {
		if err := atomicfile.RenameNoReplace(tmp, dest); err != nil {
			return cliWriteResult{}, err
		}
		return cliWriteResult{entry: entry, owned: true}, nil
	}
	err = os.Rename(tmp, dest)
	if err == nil {
		return cliWriteResult{entry: entry, owned: true}, nil
	}
	if isWindowsLockedError(err) && samePath(old.Path, dest) {
		retired, err := replaceWindowsLockedBinary(old, tmp)
		return cliWriteResult{entry: entry, owned: true, retired: retired}, err
	}
	return cliWriteResult{}, err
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

var retiredName = regexp.MustCompile(`(?i)^\.(leapmux|lmx)-old-[0-9]+(-[0-9]+)?\.exe$`)

func cleanupRetiredCLI(bin string, before []ManagedCLIEntry, state *AccountState) bool {
	count := len(state.ManagedCLIPaths)
	state.ManagedCLIPaths = slices.DeleteFunc(state.ManagedCLIPaths, func(entry ManagedCLIEntry) bool {
		if !entry.Retired || !slices.Contains(before, entry) {
			return false
		}
		if !samePath(entry.Path, filepath.Join(bin, filepath.Base(entry.Path))) || !retiredName.MatchString(filepath.Base(entry.Path)) {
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
		if samePath(replacement.Path, dest) {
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
