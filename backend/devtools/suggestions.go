package devtools

import (
	"context"
	"errors"
)

// ClaimSuggestion consumes the one-time setup invitation only when neither
// capability is configured and no previous claim or setup has occurred.
func (h *Host) ClaimSuggestion(ctx context.Context) (bool, error) {
	return h.presentSuggestion(ctx, true, func() error { return nil })
}

// PresentSuggestion delivers the one-time setup invitation under the account
// lock. A failed delivery restores suggestion_claimed to false so another
// eligible presentation can try again.
func (h *Host) PresentSuggestion(ctx context.Context, deliver func() error) (bool, error) {
	return h.presentSuggestion(ctx, false, deliver)
}

func (h *Host) presentSuggestion(ctx context.Context, desktop bool, deliver func() error) (bool, error) {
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
	if eligible, _, err := h.suggestionEligible(ctx, a, desktop); err != nil || !eligible {
		return false, err
	}
	won := false
	err = withAccountLock(ctx, a, func() error {
		eligible, state, err := h.suggestionEligible(ctx, a, desktop)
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

func (h *Host) suggestionEligible(ctx context.Context, a Account, desktop bool) (bool, AccountState, error) {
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
	if desktop && (len(state.ManagedCLIPaths) > 0 || len(state.Shells) > 0 || len(state.toWorkerState().Enabled) > 0) {
		return false, state, nil
	}
	existingCommands := 0
	for _, entry := range cliInsp.entries {
		command := entry.command
		if desktop && command.State != cliMissing {
			return false, state, nil
		}
		if command.State == cliCurrent || command.State == cliExternal {
			existingCommands++
			continue
		}
		for path := range sp.commandCandidates(command.Command, sp.discovery) {
			if usableLeapMuxCommand(path, h.cfg.CommandSource) {
				existingCommands++
				break
			}
		}
	}
	if existingCommands >= len(cliSpellings) || desktop && existingCommands > 0 {
		return false, state, nil
	}
	agentsInsp := h.inspectAgents(ctx, a, state)
	if agentsInsp.status.InstalledSkills > 0 || desktop && (agentsInsp.anyInstalled || len(agentsInsp.status.Notes) > 0) {
		return false, state, nil
	}
	return true, state, nil
}
