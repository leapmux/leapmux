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
	return h.PresentSuggestion(ctx, func() error { return nil })
}

// PresentSuggestion delivers the invitation under the account lock. A failed
// delivery leaves it available for another eligible presentation.
func (h *Host) PresentSuggestion(ctx context.Context, deliver func() error) (bool, error) {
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
			path := filepath.Join(a.stateRoot(), "state.pb")
			state.Suggestions = pb.SetupSuggestion_SETUP_SUGGESTION_CONSUMED
			if err := savePrivateRecord(path, state, false); err != nil {
				return err
			}
			if err := deliver(); err != nil {
				state.Suggestions = pb.SetupSuggestion_SETUP_SUGGESTION_AVAILABLE
				return errors.Join(err, savePrivateRecord(path, state, false))
			}
			won = true
			return nil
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
