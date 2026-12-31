package service

import (
	"context"
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// isQuietEnd is the rule of AgentInfo.quiet_turn_end for an agent or a terminal of an Automation run: nobody hears that
// its turn or its program ends. Only the own agent of a run can speak for the run, and only when the run started with
// notify_when_done. After an input of the user, the run is a conversation, so every end counts again.
func isQuietEnd(tabID, ownAgentID string, notifyWhenDone bool, userInputAt sqltime.SQLiteNullTime) bool {
	return !userInputAt.Valid && (tabID != ownAgentID || !notifyWhenDone)
}

// quietAgents returns the agents of rows with quiet_turn_end. A subagent is never one of them: it has no opener, and the
// app makes no sound for it.
func (svc *Service) quietAgents(ctx context.Context, rows []db.Agent) map[string]bool {
	quiet := make(map[string]bool)
	for start := 0; start < len(rows); start += privateSnapshotBatchSize {
		batch := rows[start:min(start+privateSnapshotBatchSize, len(rows))]
		ids := make([]string, 0, len(batch))
		for i := range batch {
			ids = append(ids, batch[i].ID)
		}
		runs, err := svc.Queries.ListRunsOfAgents(ctx, ids)
		if err != nil {
			// The user then hears of an end once too often, and not once too rarely.
			slog.Warn("read the Automation runs of the agents failed", "error", err)
			return nil
		}
		for _, run := range runs {
			quiet[run.TabID] = isQuietEnd(run.TabID, run.OwnAgentID, run.NotifyWhenDone, run.UserInputAt)
		}
	}
	return quiet
}

// recordTabEnd records for Needs Attention that a turn ended (COMPLETED), that a program ended (EXIT), or that a program
// did not start (ERROR), unless an Automation run keeps it from the user:
//
//   - The end is quiet (see isQuietEnd). An error is never quiet.
//   - The programs of the run are closed. The end of the run is stored before they stop, so LeapMux itself ended this
//     turn or this program. The entry of a run that failed stands at the Automation.
//
// The lock covers the look at the run. The engine stores the end of a run first, and then it takes the same lock to
// acknowledge the entry of the tab. So no entry of the same end comes afterwards.
func (svc *Service) recordTabEnd(ctx context.Context, tabType leapmuxv1.TabType, tabID string, kind leapmuxv1.TabAttentionKind, exitCode *int32) {
	if !svc.takesTabAttention(tabType, tabID, kind) {
		return
	}
	unlock := svc.lockTabAttention(tabType, tabID)
	var notify bool
	defer func() {
		unlock()
		if notify {
			svc.notifyTabAttention(tabID, kind)
		}
	}()
	ownerID := tabID
	if tabType == leapmuxv1.TabType_TAB_TYPE_AGENT {
		ownerID = svc.rootAgentIDFor(ctx, tabID)
	}
	run, err := runOfTab(ctx, svc.Queries, ownerID)
	if err != nil {
		slog.Warn("read the Automation run of a tab that ended failed", "tab_type", tabType, "tab_id", tabID, "error", err)
	}
	if run != nil && run.ReleasedAt.Valid {
		return
	}
	mayBeQuiet := kind != leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR
	if run != nil && mayBeQuiet && isQuietEnd(ownerID, run.AgentID, run.NotifyWhenDone, run.UserInputAt) {
		return
	}
	recorded := svc.recordTabAttentionLocked(ctx, tabType, tabID, kind, exitCode)
	notify = recorded && run == nil
}

// publishAgentsOfRun publishes the state of every open agent of a run. quiet_turn_end changes for all of them together,
// and nothing else is certain to publish an agent that does nothing now.
func (svc *Service) publishAgentsOfRun(ctx context.Context, runID string) {
	ids, err := svc.Queries.ListOpenAgentIDsOfRun(ctx, runID)
	if err != nil {
		slog.Warn("list the agents of a run for their state failed", "run_id", runID, "error", err)
		return
	}
	for _, id := range ids {
		svc.publishAgentState(ctx, id, "", 0)
	}
}
