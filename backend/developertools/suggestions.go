package developertools

import (
	"context"
	"errors"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// ClaimSuggestion consumes the invitation only when commands or completion need attention.
// Concurrent CLI and Desktop callers share the OS account's lock.
func (h *Host) ClaimSuggestion(ctx context.Context) (bool, error) {
	a, p, err := h.destination(ctx)
	if err != nil {
		return false, err
	}
	if h.config.EphemeralRegistration {
		return false, nil
	}
	actionable, _, err := h.probeSuggestion(ctx, a)
	if err != nil || !actionable {
		return false, err
	}
	won := false
	err = h.withAdmission(ctx, p, func() error {
		return withAccountLock(ctx, a, func() error {
			actionable, state, err := h.probeSuggestion(ctx, a)
			if err != nil || !actionable {
				return err
			}
			state.Suggestions = pb.SetupSuggestion_SETUP_SUGGESTION_CONSUMED
			err = savePrivateRecord(filepath.Join(a.stateRoot(), "state.pb"), state, false)
			won = err == nil
			return err
		})
	})
	return won, err
}

func (h *Host) probeSuggestion(ctx context.Context, account Account) (bool, *pb.SetupAccountState, error) {
	if err := ctx.Err(); err != nil {
		return false, nil, err
	}
	state, err := readAccountState(account)
	if err != nil || state.Suggestions != pb.SetupSuggestion_SETUP_SUGGESTION_AVAILABLE {
		return false, state, err
	}
	scan := &inventory{account: account, path: h.searchPath(account), reply: &pb.InspectSetupResponse{}}
	h.inspectCommands(scan, state)
	if err := h.inspectFiles(ctx, scan, state); err != nil || scan.reply.HasActionableSetup {
		return scan.reply.HasActionableSetup, state, err
	}
	// The command resources have already been checked. Discover shells only
	// if the command resources do not justify an invitation.
	scan.reply.Resources = nil
	h.inspectShells(scan, state, nil)
	if err := h.inspectFiles(ctx, scan, state); err != nil {
		return false, state, err
	}
	return scan.reply.HasActionableSetup, state, nil
}

type ProfileReview struct {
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
	return ProfileReview{DestinationID: a.destinationID(), Account: a.Name, Executable: inst.Executable, ProfileID: inst.ProfileId, Scope: inst.ProfileScope, Path: path, executableIdentity: exeID, contextRevision: found.contextRevision, parentIdentity: ancestor.ancestry, fileRevision: o.revision(), leafRevision: leafRevision, Revision: digestParts(inst.ProfileId, path, ancestor.ancestry, o.revision(), leafRevision, exeID, found.contextRevision)}, nil
}

func (h *Host) ConfirmProfile(ctx context.Context, family pb.SetupShell, review ProfileReview) error {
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
		now, err := h.ReviewProfile(ctx, family, review.ProfileID, review.Path)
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
		binding := &pb.SetupInteractiveProfile{ExecutableIdentity: now.executableIdentity, ContextRevision: now.contextRevision, Shell: family, Executable: review.Executable, ProfileScope: review.Scope, AbsolutePath: review.Path, ParentIdentity: review.parentIdentity, ProfileId: review.ProfileID, LeafRevision: review.leafRevision}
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
