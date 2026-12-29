package devtools

import (
	"context"
	"errors"
	"slices"
)

// PresentCLISuggestion delivers the one-time setup invitation for the CLI
// post-command hint under the account lock. A failed delivery restores
// suggestion_claimed to false so another eligible presentation can try again.
func (h *Host) PresentCLISuggestion(ctx context.Context, deliver func() error) (bool, error) {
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
		if err := h.saveState(a, state); err != nil {
			return err
		}
		if err := deliver(); err != nil {
			state.SuggestionClaimed = false
			return errors.Join(err, h.saveState(a, state))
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
	extraDiscovery := make([]string, 0, len(sp.discovery))
	for _, dir := range sp.discovery {
		if !slices.ContainsFunc(sp.directories, func(d string) bool { return samePath(d, dir) }) {
			extraDiscovery = append(extraDiscovery, dir)
		}
	}
	existingCommands := 0
	for _, entry := range cliInsp.entries {
		command := entry.command
		if command.State == cliCurrent || command.State == cliExternal {
			existingCommands++
			continue
		}
		found := false
		for path := range sp.commandCandidates(command.Command, sp.directories) {
			if usableLeapMuxCommand(path, h.cfg.CommandSource) {
				found = true
				break
			}
		}
		if !found {
			for path := range sp.commandCandidates(command.Command, extraDiscovery) {
				if usableLeapMuxCommand(path, h.cfg.CommandSource) {
					found = true
					break
				}
			}
		}
		if found {
			existingCommands++
		}
	}
	if existingCommands >= len(cliSpellings) {
		return false, state, nil
	}
	agentsInsp := h.inspectAgentsWithOptions(ctx, a, state, false)
	if agentsInsp.installedSkills > 0 {
		return false, state, nil
	}
	return true, state, nil
}
