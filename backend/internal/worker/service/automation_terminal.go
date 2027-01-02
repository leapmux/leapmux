package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func runTabType(run *db.AutomationRun) leapmuxv1.TabType {
	if run.TerminalID != "" {
		return leapmuxv1.TabType_TAB_TYPE_TERMINAL
	}
	return leapmuxv1.TabType_TAB_TYPE_AGENT
}

// The terminal runs one command. Wait for the last output before ending
// the run so the user can inspect it as soon as the result appears.
func (svc *Service) readTerminalRun(ctx context.Context, run *db.AutomationRun) (runState, error) {
	row, err := svc.Queries.GetTerminalRunState(ctx, run.TerminalID)
	if errors.Is(err, sql.ErrNoRows) {
		if run.Status == runStarting {
			return runState{kind: runStays}, nil
		}
		return runEndsNow(runStopped, ""), nil
	}
	if err != nil {
		return runState{}, fmt.Errorf("read the terminal of a run: %w", err)
	}
	if row.ClosedAt.Valid || row.WorkspaceArchived {
		return runEndsNow(runStopped, ""), nil
	}
	state := svc.deriveTerminalStatus(&terminalRecord{ID: run.TerminalID, StartupError: row.StartupError})
	switch state.status {
	case leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED:
		return runEndsNow(runFailed, state.startupError), nil
	case leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY:
		return runState{kind: runGoesOn}, nil
	case leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED:
		if !state.outputSettled {
			return runState{kind: runStays}, nil
		}
		if state.exitCode == nil {
			return runEndsNow(runInterrupted, "LeapMux could not verify the result of the terminal command."), nil
		}
		result := runEndsNow(runFinished, "")
		if *state.exitCode != 0 {
			result = runEndsNow(runFailed, fmt.Sprintf("The terminal command exited with code %d.", *state.exitCode))
		}
		result.commandExit = sql.NullInt64{Valid: true, Int64: int64(*state.exitCode)}
		return result, nil
	default:
		return runState{kind: runStays}, nil
	}
}
