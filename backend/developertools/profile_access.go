package developertools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
	"google.golang.org/protobuf/proto"
)

type startupEntryIdentity struct {
	key, directoryID  string
	unverifiedAliases bool
}

type entryNameRule uint8

const (
	entryNamesUnverified entryNameRule = iota
	entryNamesExact
	entryNamesFolded
	entryNamesLinuxUnicodeFolded
	entryNamesASCIIFolded
	entryNamesASCIIUnverified
)

var errStartupEntryUnverified = errors.New("setup could not verify whether the startup filenames share an entry in this directory")

func startupEntryKey(path string, file observedFile) startupEntryIdentity {
	parent, err := inspectParent(path)
	if err != nil {
		return startupEntryIdentity{}
	}
	defer parent.close()
	rule := startupEntryNameRule(parent.dir)
	entry := startupEntryIdentity{directoryID: parent.objectID}
	if file.ancestor == "" || file.ancestor == parent.ancestry {
		entry.key = startupEntryKeyWithRule(parent, rule)
	}
	// With an unreadable XFS comparison mode, ASCII letters need review.
	// Other characters compare exactly in either XFS mode.
	entry.unverifiedAliases = entry.key == "" && rule != entryNamesASCIIUnverified
	return entry
}

func startupParentEntryKey(parent *inspectedParent) string {
	return startupEntryKeyWithRule(parent, startupEntryNameRule(parent.dir))
}

func startupEntryKeyWithRule(parent *inspectedParent, rule entryNameRule) string {
	parts := make([]string, 0, 2+len(parent.remaining))
	parts = append(parts, "startup-entry", parent.objectID)
	for _, name := range parent.remaining {
		normalized, ok := rule.normalize(name)
		if !ok {
			return ""
		}
		parts = append(parts, normalized)
	}
	return digestParts(parts...)
}

func (rule entryNameRule) normalize(name string) (string, bool) {
	switch rule {
	case entryNamesExact:
		return name, true
	case entryNamesFolded:
		return strings.ToLower(name), true
	case entryNamesLinuxUnicodeFolded:
		// The filesystem chooses the Unicode encoding and version. ASCII
		// folds the same way in each supported encoding.
		for i := 0; i < len(name); i++ {
			if name[i] > 127 {
				return "", false
			}
		}
		return strings.ToLower(name), true
	case entryNamesASCIIFolded:
		normalized := []byte(name)
		for i, character := range normalized {
			if character >= 'A' && character <= 'Z' {
				normalized[i] += 'a' - 'A'
			}
		}
		return string(normalized), true
	case entryNamesASCIIUnverified:
		return name, !strings.ContainsAny(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
	default:
		return "", false
	}
}

// A confirmed profile already has an existing reviewed parent. An
// unconfirmed profile can use the exact directories this operation created.
func startupPathsThroughCreatedParent(paths []*pb.SetupProfilePath, before, after string) ([]*pb.SetupProfilePath, bool) {
	if before == "" || before == after {
		return paths, false
	}
	current := paths
	changed := false
	for i, path := range paths {
		if path.GetParentIdentity() != before || path.GetConfirmedLeafRevision() != "" {
			continue
		}
		if !changed {
			current = slices.Clone(paths)
			changed = true
		}
		current[i] = proto.CloneOf(path)
		current[i].ParentIdentity = after
	}
	return current, changed
}

func ownedProfileDirectory(file *os.File) bool {
	return checkProfileOwnership(file) == nil
}

func profileWritable(path string, file observedFile) bool {
	if file.mode.Perm()&0o222 == 0 {
		return false
	}
	parent, err := inspectParent(path)
	if err != nil {
		return false
	}
	defer parent.close()
	return len(parent.remaining) == 1 && parent.ancestry == file.ancestor &&
		canWriteProfileEntry(parent.dir, parent.remaining[0])
}

// readManualProfile opens a regular file for an informational diff. The
// operating system can compare these open handles within the request even
// when the filesystem cannot supply an identity that survives a restart.
func readManualProfile(ctx context.Context, path string) ([]byte, error) {
	var ancestry []os.FileInfo
	parent, err := walkSetupParent(path, func(dir *os.File, _ int) error {
		info, err := dir.Stat()
		if err == nil {
			ancestry = append(ancestry, info)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	defer parent.close()
	if len(parent.remaining) != 1 {
		return nil, os.ErrNotExist
	}
	file, err := setupfs.OpenEntry(parent.dir, parent.remaining[0], false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("the startup file is not a regular file")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	content, err := readSetupText(file, before.Size())
	if err != nil {
		return nil, err
	}
	current, err := walkSetupParent(path, func(dir *os.File, _ int) error {
		info, err := dir.Stat()
		if err != nil {
			return err
		}
		if len(ancestry) == 0 || !os.SameFile(ancestry[0], info) {
			return ErrReviewChanged
		}
		ancestry = ancestry[1:]
		return nil
	})
	if err != nil {
		return nil, err
	}
	defer current.close()
	if len(ancestry) != 0 || len(current.remaining) != 1 {
		return nil, ErrReviewChanged
	}
	live, err := setupfs.OpenEntry(current.dir, current.remaining[0], false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = live.Close() }()
	after, err := live.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() ||
		before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return nil, ErrReviewChanged
	}
	return content, ctx.Err()
}

type profileLeafEvidence struct {
	objectID        string
	access          string
	bindingRevision string
}

func (leaf profileLeafEvidence) matches(file observedFile) bool {
	return leaf.objectID == file.identity.object && leaf.access == file.access
}

// confirmedProfileLeaf records identity and protections. In-place content
// edits leave the binding valid and are reviewed by the file planner.
func confirmedProfileLeaf(parent *inspectedParent) (profileLeafEvidence, error) {
	if len(parent.remaining) != 1 || !ownedProfileDirectory(parent.dir) {
		return profileLeafEvidence{}, errors.New("the profile's parent directory must exist, belong to this account and restrict other writers")
	}
	file, err := setupfs.OpenEntry(parent.dir, parent.remaining[0], false)
	if errors.Is(err, os.ErrNotExist) {
		return profileLeafEvidence{bindingRevision: digestParts("confirmed-profile-absent")}, nil
	}
	if err != nil {
		return profileLeafEvidence{}, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return profileLeafEvidence{}, err
	}
	identity, err := inspectIdentity(file)
	if err != nil {
		return profileLeafEvidence{}, err
	}
	if !info.Mode().IsRegular() || identity.links != 1 || !ownedProfileDirectory(file) {
		return profileLeafEvidence{}, errors.New("the profile must be a single regular file owned by this account")
	}
	metadata, err := readMetadata(file)
	if err != nil {
		return profileLeafEvidence{}, err
	}
	access, err := metadataFingerprint(metadata)
	if err != nil {
		return profileLeafEvidence{}, err
	}
	metadata.ModifiedNanos = 0
	protection, err := metadataFingerprint(metadata)
	if err != nil {
		return profileLeafEvidence{}, err
	}
	return profileLeafEvidence{
		objectID: identity.object, access: access, bindingRevision: digestParts("confirmed-profile-leaf", identity.object, protection),
	}, nil
}

func reviewedProfileLeaf(ctx context.Context, parent *inspectedParent) (observedFile, string, error) {
	leaf, err := confirmedProfileLeaf(parent)
	if err != nil {
		return observedFile{}, "", err
	}
	before, err := readEntry(ctx, parent, false)
	if err != nil {
		return observedFile{}, "", err
	}
	if !leaf.matches(before) {
		return observedFile{}, "", ErrReviewChanged
	}
	return before, leaf.bindingRevision, nil
}

func profileBindingMatches(binding *pb.SetupInteractiveProfile, observed *observedFile) bool {
	parent, err := openReviewedDirectory(binding.AbsolutePath, binding.ParentIdentity)
	if err != nil {
		return false
	}
	defer parent.parent.close()
	leaf, err := confirmedProfileLeaf(parent.parent)
	return err == nil && binding.LeafRevision == leaf.bindingRevision &&
		(observed == nil || observed.ancestor == binding.ParentIdentity && leaf.matches(*observed)) && parent.check() == nil
}

func advanceConfirmedProfiles(ctx context.Context, state *pb.SetupAccountState, step *pb.SetupJournalStep) error {
	for _, path := range step.ProfilePaths {
		if path.ConfirmedLeafRevision == "" {
			continue
		}
		for _, binding := range state.GetConfirmedProfiles() {
			if binding.AbsolutePath != path.Path || binding.ParentIdentity != path.ParentIdentity || binding.LeafRevision != path.ConfirmedLeafRevision {
				continue
			}
			parent, err := openReviewedDirectory(path.Path, path.ParentIdentity)
			if err != nil {
				return err
			}
			current, leafRevision, err := reviewedProfileLeaf(ctx, parent.parent)
			if err == nil {
				err = parent.check()
			}
			parent.parent.close()
			if err != nil {
				return err
			}
			if step.StagedProfileAccess == "" || !newContentMatches(current, step) {
				return ErrReviewChanged
			}
			binding.LeafRevision = leafRevision
		}
	}
	return nil
}

type ProfileReview struct {
	shellFamily                         pb.SetupShell
	executableIdentity, contextRevision string
	parentIdentity                      string
	fileRevision, leafRevision          string
	DestinationID                       string
	Account                             string
	Executable                          string
	ProfileID                           string
	Scope                               string
	Path                                string
	Revision                            string
}

func (h *Host) ReviewProfile(ctx context.Context, family pb.SetupShell, id, path string) (ProfileReview, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return ProfileReview{}, err
	}
	if p.Kind != "local" {
		return ProfileReview{}, errors.New("confirm the interactive profile in its local OS account")
	}
	if !filepath.IsAbs(path) || path != filepath.Clean(path) {
		return ProfileReview{}, errors.New("the profile path must be absolute and clean")
	}
	state, err := readAccountState(a)
	if err != nil {
		return ProfileReview{}, err
	}
	scan, err := h.newInventory(ctx, a, state)
	if err != nil {
		return ProfileReview{}, err
	}
	var found *shellProfile
	for i := range scan.profiles {
		shell := &scan.profiles[i]
		if shell.installation.Shell != family || id != "" && id != shell.installation.ProfileId {
			continue
		}
		if found != nil {
			return ProfileReview{}, errors.New("select a profile ID from this destination's shell inventory")
		}
		found = shell
	}
	if found == nil {
		return ProfileReview{}, errors.New("no matching shell installation")
	}
	ancestor, err := inspectParent(path)
	if err != nil {
		return ProfileReview{}, err
	}
	defer ancestor.close()
	o, leafRevision, err := reviewedProfileLeaf(ctx, ancestor)
	if err != nil {
		return ProfileReview{}, err
	}
	directory := &reviewedDirectory{path: path, parent: ancestor}
	if err := directory.check(); err != nil {
		return ProfileReview{}, err
	}
	inst := found.installation
	exeID, err := observedExecutableID(inst.Executable)
	if err != nil {
		return ProfileReview{}, err
	}
	return ProfileReview{shellFamily: inst.Shell, DestinationID: a.destinationID(), Account: a.Name, Executable: inst.Executable, ProfileID: inst.ProfileId, Scope: inst.ProfileScope, Path: path, executableIdentity: exeID, contextRevision: found.contextRevision, parentIdentity: ancestor.ancestry, fileRevision: o.revision(), leafRevision: leafRevision, Revision: digestParts(inst.ProfileId, path, ancestor.ancestry, o.revision(), leafRevision, exeID, found.contextRevision)}, nil
}

func (h *Host) ConfirmProfile(ctx context.Context, review ProfileReview) error {
	a, p, err := h.destination(ctx)
	if err != nil {
		return err
	}
	if p.Kind != "local" {
		return errors.New("profile confirmation is local only")
	}
	if a.destinationID() != review.DestinationID {
		return ErrReviewChanged
	}
	return withAccountLock(ctx, a, func() error {
		now, err := h.ReviewProfile(ctx, review.shellFamily, review.ProfileID, review.Path)
		if err != nil {
			return err
		}
		if now != review {
			return ErrReviewChanged
		}
		if h.afterProfileReview != nil {
			h.afterProfileReview(review.Path)
		}
		parent, err := openReviewedDirectory(review.Path, review.parentIdentity)
		if err != nil {
			return errors.Join(ErrReviewChanged, err)
		}
		defer parent.parent.close()
		file, leafRevision, err := reviewedProfileLeaf(ctx, parent.parent)
		if err != nil || file.revision() != review.fileRevision || leafRevision != review.leafRevision {
			return errors.Join(ErrReviewChanged, err)
		}
		if err := parent.check(); err != nil {
			return err
		}
		state, err := readAccountState(a)
		if err != nil {
			return err
		}
		binding := &pb.SetupInteractiveProfile{ExecutableIdentity: now.executableIdentity, ContextRevision: now.contextRevision, Shell: now.shellFamily, Executable: review.Executable, ProfileScope: review.Scope, AbsolutePath: review.Path, ParentIdentity: review.parentIdentity, ProfileId: review.ProfileID, LeafRevision: review.leafRevision}
		for i, b := range state.ConfirmedProfiles {
			if b.ProfileId == review.ProfileID {
				state.ConfirmedProfiles[i] = binding
				return savePrivateRecord(filepath.Join(a.stateRoot(), "state.pb"), state, false)
			}
		}
		state.ConfirmedProfiles = append(state.ConfirmedProfiles, binding)
		return savePrivateRecord(filepath.Join(a.stateRoot(), "state.pb"), state, false)
	})
}
