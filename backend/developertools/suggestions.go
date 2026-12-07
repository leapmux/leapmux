package developertools

import (
	"context"
	"errors"
)

// ClaimSuggestion consumes the one-time setup invitation only when neither
// capability is configured and no previous claim or setup has occurred.
func (h *Host) ClaimSuggestion(ctx context.Context) (bool, error) {
	return h.PresentSuggestion(ctx, func() error { return nil })
}

// PresentSuggestion delivers the one-time setup invitation under the account
// lock. A failed delivery restores suggestion_claimed to false so another
// eligible presentation can try again.
func (h *Host) PresentSuggestion(ctx context.Context, deliver func() error) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if h.cfg.Ephemeral {
		return false, nil
	}
	a, err := h.resolveAccount(ctx)
	if err != nil {
		return false, err
	}
	if eligible, _, err := h.suggestionEligible(ctx, a); err != nil || !eligible {
		return false, err
	}
	won := false
	err = withAccountLock(ctx, a, func() error {
		eligible, state, err := h.suggestionEligible(ctx, a)
		if err != nil || !eligible {
			return err
		}
		state.SuggestionClaimed = true
		if err := saveAccountState(a, state); err != nil {
			return err
		}
		if err := deliver(); err != nil {
			state.SuggestionClaimed = false
			return errors.Join(err, saveAccountState(a, state))
		}
		won = true
		return nil
	})
	return won, err
}

func (h *Host) suggestionEligible(ctx context.Context, a Account) (bool, AccountState, error) {
	if err := ctx.Err(); err != nil {
		return false, AccountState{}, err
	}
	state, err := readAccountState(a)
	if err != nil {
		return false, AccountState{}, err
	}
	if state.SuggestionClaimed || state.TerminalEnabled || state.AgentsEnabled {
		return false, state, nil
	}
	sp := h.searchPath(a)
	cliInsp := h.inspectCLI(a, state, sp)
	if cliInsp.installedCount >= len(cliSpellings) {
		return false, state, nil
	}
	agentsInsp := h.inspectAgents(ctx, a, state)
	if agentsInsp.anyInstalled {
		return false, state, nil
	}
	return true, state, nil
}
