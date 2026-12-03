package developertools

import (
	"context"
	"errors"
	"path/filepath"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/setupfs"
)

// ClaimSuggestion consumes the invitation only after an actionable inspection.
// Concurrent CLI and Desktop callers share the OS account's lock.
func (h *Host) ClaimSuggestion(ctx context.Context) (bool, error) {
	inventory, err := h.Inspect(ctx, nil)
	if err != nil || !inventory.HasActionableSetup || inventory.Suggestions != pb.SetupSuggestion_SETUP_SUGGESTION_AVAILABLE {
		return false, err
	}
	req := &pb.SetupIntent{DestinationId: inventory.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, SetSuggestions: pb.SetupSuggestion_SETUP_SUGGESTION_CONSUMED}
	a, p, err := h.destination(ctx)
	if err != nil {
		return false, err
	}
	s := journalStore{a, p}
	won := false
	err = h.withAdmission(ctx, p, func() error {
		return withAccountLock(ctx, a, func() error {
			state, err := readAccountState(a)
			if err != nil {
				return err
			}
			if state.Suggestions != pb.SetupSuggestion_SETUP_SUGGESTION_AVAILABLE {
				return nil
			}
			scan, err := h.newInventory(ctx, a, state)
			if err != nil {
				return err
			}
			if !scan.reply.HasActionableSetup {
				return nil
			}
			state.Suggestions = req.SetSuggestions
			err = savePrivateRecord(filepath.Join(s.account.stateRoot(), "state.pb"), state, false)
			won = err == nil
			return err
		})
	})
	return won, err
}

type ProfileReview struct {
	executableIdentity, contextRevision string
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
	if len(ancestor.remaining) != 1 {
		return ProfileReview{}, errors.New("the profile's parent directory must exist")
	}
	if !ownedProfileDirectory(ancestor.dir) {
		return ProfileReview{}, errors.New("the profile's parent directory must belong to this account and restrict other writers")
	}
	o, err := observeRegular(ctx, path, false)
	if err != nil {
		return ProfileReview{}, err
	}
	if o.missing == "" {
		file, err := setupfs.OpenEntry(ancestor.dir, filepath.Base(path), false)
		if err != nil {
			return ProfileReview{}, err
		}
		owned := ownedProfileDirectory(file)
		_ = file.Close()
		if !owned || o.identity.links != 1 {
			return ProfileReview{}, errors.New("the profile must be a single regular file owned by this account")
		}
	}
	inst := found.installation
	exeID, err := observedExecutableID(inst.Executable)
	if err != nil {
		return ProfileReview{}, err
	}
	return ProfileReview{DestinationID: a.destinationID(), Account: a.Name, Executable: inst.Executable, ProfileID: inst.ProfileId, Scope: inst.ProfileScope, Path: path, executableIdentity: exeID, contextRevision: found.contextRevision, Revision: digestParts(inst.ProfileId, path, ancestor.ancestry, o.revision(), exeID, found.contextRevision)}, nil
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
		parent, err := inspectParent(review.Path)
		if err != nil {
			return err
		}
		defer parent.close()
		state, err := readAccountState(a)
		if err != nil {
			return err
		}
		binding := &pb.SetupInteractiveProfile{ExecutableIdentity: now.executableIdentity, ContextRevision: now.contextRevision, Shell: family, Executable: review.Executable, ProfileScope: review.Scope, AbsolutePath: review.Path, ParentIdentity: parent.ancestry, ProfileId: review.ProfileID}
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
