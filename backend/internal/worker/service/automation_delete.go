package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"

	"connectrpc.com/connect/v2"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// deleteAutomation is the deletion of an Automation in the state DELETING, and it returns when the deletion ended. The
// result has the scratch folders that stay. When ctx ends before, the deletion goes on.
func (svc *Service) deleteAutomation(ctx context.Context, row *db.Automation) (kept []*leapmuxv1.AutomationRunFolder, err error) {
	select {
	case result := <-svc.startDeletion(row):
		kept, _ = result.Val.([]*leapmuxv1.AutomationRunFolder)
		return kept, result.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// startDeletion begins the deletion of an Automation in the state DELETING, or joins the one that runs already. The
// shutdown of the Worker ends it and waits for it, and a pass of the next Worker does the rest.
func (svc *Service) startDeletion(row *db.Automation) <-chan singleflight.Result {
	e := svc.automations
	return e.deletions.DoChan(row.ID, func() (any, error) {
		done, ok := e.work.Begin(nil)
		if !ok {
			return nil, context.Canceled // The Worker stops.
		}
		defer done()
		kept, err := e.runDeletion(e.ctx, row)
		if err != nil && e.ctx.Err() == nil {
			slog.Warn("delete an Automation failed", "automation_id", row.ID, "error", err)
		}
		return kept, err
	})
}

// runDeletion deletes an Automation in the state DELETING. The rows stay until the last step, so after a stop in the middle,
// a repeated call finds what is left. The title in the account store goes with the workspace.
//
// Every run ends first, so nothing works in a tab or in a folder any more. The Hub then takes the workspace with each of
// its tabs, also with the pinned ones. A tab of a run in another workspace stays, and it is an ordinary tab after the last
// step.
func (e *AutomationEngine) runDeletion(ctx context.Context, row *db.Automation) (kept []*leapmuxv1.AutomationRunFolder, err error) {
	owner := e.svc.RegisteredBy()
	if err := e.endAllRuns(ctx, row.ID); err != nil {
		return nil, err
	}
	if err := e.deleteWorkspaceWithTabs(ctx, owner, row); err != nil {
		return nil, err
	}
	if err := e.awaitOpenings(ctx, row.ID); err != nil {
		return nil, err
	}
	if kept, err = e.deleteScratchOfRuns(ctx, owner, row.ID); err != nil {
		return nil, err
	}
	return kept, e.finishDeletion(ctx, row.ID)
}

// deleteWorkspaceWithTabs deletes the workspace of an Automation at the Hub, and closes the tabs that this Worker had in it.
func (e *AutomationEngine) deleteWorkspaceWithTabs(ctx context.Context, owner userid.UserID, row *db.Automation) error {
	svc := e.svc
	// Only the Hub knows which tabs stand there. After the deletion, it does not know it any more.
	listed, err := svc.tabsAtHub(ctx)
	if err != nil {
		return err
	}
	if err := svc.deleteWorkspaceAtHub(ctx, row.WorkspaceID); err != nil {
		return err
	}
	var tabs []*leapmuxv1.TabIdent
	for _, state := range listed {
		if state.GetWorkspaceId() == row.WorkspaceID {
			tabs = append(tabs, state.GetTab())
		}
	}
	failed, pending := svc.closeTabsOfDeletedWorkspace(ctx, owner, tabs)
	if len(failed)+len(pending) > 0 {
		// The reconciler of the tabs tries again. The next step asks for the tabs of the runs once more.
		slog.Warn("close the tabs of a deleted Automation did not finish yet", "automation_id", row.ID, "tabs", append(failed, pending...))
	}
	return e.closeTabsWithoutHub(ctx, owner, row.ID)
}

func (svc *Service) tabsAtHub(ctx context.Context) ([]*leapmuxv1.WorkerTabState, error) {
	attempt, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	defer cancel()
	listed, err := svc.ListOwnedTabs(attempt)
	if err != nil {
		return nil, fmt.Errorf("ask the Hub for the tabs: %w", err)
	}
	return listed.GetTabStates(), nil
}

// deleteWorkspaceAtHub deletes a workspace of an Automation at the Hub. A workspace that is gone already is no fault.
func (svc *Service) deleteWorkspaceAtHub(ctx context.Context, workspaceID string) error {
	attempt, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	defer cancel()
	if err := svc.DeleteAutomationWorkspace(attempt, workspaceID); err != nil && connect.CodeOf(err) != connect.CodeNotFound {
		return fmt.Errorf("delete the workspace at the Hub: %w", err)
	}
	return nil
}

// closeTabsWithoutHub closes each open tab of the runs that the Hub does not have. It finds the tabs that an earlier try did
// not close, also after a stop of the Worker, and a tab that the Hub never published.
func (e *AutomationEngine) closeTabsWithoutHub(ctx context.Context, owner userid.UserID, automationID string) error {
	agents, err := e.svc.Queries.ListOpenAgentIDsOfAutomation(ctx, automationID)
	if err != nil {
		return fmt.Errorf("list the open agents of an Automation: %w", err)
	}
	terminals, err := e.svc.Queries.ListOpenTerminalIDsOfAutomation(ctx, automationID)
	if err != nil {
		return fmt.Errorf("list the open terminals of an Automation: %w", err)
	}
	if len(agents)+len(terminals) == 0 {
		return nil
	}
	listed, err := e.svc.tabsAtHub(ctx)
	if err != nil {
		return err
	}
	var errs error
	for i, id := range append(agents, terminals...) {
		if slices.ContainsFunc(listed, func(state *leapmuxv1.WorkerTabState) bool { return state.GetTab().GetTabId() == id }) {
			continue // It stands in another workspace.
		}
		kind := leapmuxv1.TabType_TAB_TYPE_AGENT
		if i >= len(agents) {
			kind = leapmuxv1.TabType_TAB_TYPE_TERMINAL
		}
		_, err := e.svc.closeTabAsWorker(ctx, owner, &leapmuxv1.TabIdent{TabType: kind, TabId: id})
		errs = errors.Join(errs, err)
	}
	return errs
}

// closeTabsOfDeletedWorkspace closes the tabs of a workspace that the Hub deleted. It keeps each worktree and each branch.
// The answer has the tabs whose close failed, and the ones whose close did not end yet.
func (svc *Service) closeTabsOfDeletedWorkspace(ctx context.Context, owner userid.UserID, tabs []*leapmuxv1.TabIdent) (failed, pending []*leapmuxv1.TabIdent) {
	eligible := make([]*leapmuxv1.TabIdent, 0, len(tabs))
	for _, tab := range tabs {
		tabID := tab.GetTabId()
		if tabID == "" {
			continue
		}
		if tabcreation.IsArtifactViewerTabType(tab.GetTabType()) {
			// Inventory and workspace cleanup provide no artifact close proof.
			continue
		}
		if tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_AGENT {
			agent, err := svc.Queries.GetAgentLifecycleMeta(ctx, tabID)
			if err == nil && agent.ParentAgentID.Valid {
				continue
			}
		}
		eligible = append(eligible, tab)
	}
	for i, result := range svc.closeRetiredTabs(ctx, owner.String(), eligible) {
		switch result.GetTeardownState() {
		case teardownConfirmed:
		case teardownFailed:
			failed = append(failed, eligible[i])
		default:
			pending = append(pending, eligible[i])
		}
	}
	return failed, pending
}

// deleteScratchOfRuns deletes the scratch folders of the runs with each file in them, when the user asked for it. A folder
// that stays is in the result with its reason. The user finds it in the list of the scratch folders then.
func (e *AutomationEngine) deleteScratchOfRuns(ctx context.Context, owner userid.UserID, automationID string) (kept []*leapmuxv1.AutomationRunFolder, err error) {
	q := e.svc.Queries
	row, err := q.GetAutomation(ctx, automationID) // The user can have asked for it after the deletion began.
	if err != nil {
		return nil, fmt.Errorf("read the Automation: %w", err)
	}
	if !row.DeleteScratch {
		return nil, nil
	}
	base, err := e.svc.scratchBase()
	if err != nil {
		return nil, err
	}
	runs, err := q.ListFoldersOfAutomation(ctx, automationID)
	if err != nil {
		return nil, fmt.Errorf("list the folders of an Automation: %w", err)
	}
	for _, run := range runs {
		for _, folder := range run.Folders {
			if folder.ScratchID == "" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// A stop of the Worker does not interrupt a deletion that began.
			fate := e.deleteScratch(context.WithoutCancel(ctx), owner, folder.ScratchID)
			if fate.isGone() {
				continue
			}
			title := folder.Title
			if title == "" && !folder.IsOwn && folder.TabID != run.AgentID {
				if title, err = titleOfTab(ctx, q, folder.TabID); err != nil {
					return nil, fmt.Errorf("read the title of a tab: %w", err)
				}
			}
			kept = append(kept, &leapmuxv1.AutomationRunFolder{
				Path: filepath.Join(base, folder.ScratchID), Scratch: true, Reason: fate.reason, AgentTitle: title, DeletionFailed: fate.deletionFailed,
			})
		}
	}
	return kept, nil
}

// finishDeletion is the last step of a deletion. The open tabs of the runs become ordinary ones in the same transaction: the
// end of their run does not hold their queues back any more, so the next input or a resume starts their programs again. Each
// one keeps who stands behind it (see keepRunOfTab).
func (e *AutomationEngine) finishDeletion(ctx context.Context, automationID string) error {
	var agents []string
	if err := e.svc.inTransaction(ctx, func(tx *sql.Tx) (err error) {
		q := e.svc.Queries.WithTx(tx)
		if agents, err = q.ListOpenAgentIDsOfAutomation(ctx, automationID); err != nil {
			return fmt.Errorf("list the open agents: %w", err)
		}
		for _, agentID := range agents {
			if _, err := inputqueue.ForgetEndedRun(ctx, tx, agentID, e.svc.Clock.Now()); err != nil {
				return fmt.Errorf("release the queue of the agent %s: %w", agentID, err)
			}
			if err := keepRunOfTab(ctx, q, agentID, func(run []byte) error {
				return q.KeepRunOfAgent(ctx, db.KeepRunOfAgentParams{ID: agentID, Run: run})
			}); err != nil {
				return err
			}
		}
		terminals, err := q.ListOpenTerminalIDsOfAutomation(ctx, automationID)
		if err != nil {
			return fmt.Errorf("list the open terminals: %w", err)
		}
		for _, terminalID := range terminals {
			if err := keepRunOfTab(ctx, q, terminalID, func(run []byte) error {
				return q.KeepRunOfTerminal(ctx, db.KeepRunOfTerminalParams{ID: terminalID, Run: run})
			}); err != nil {
				return err
			}
		}
		return deleteRows(ctx, q, automationID)
	}); err != nil {
		return fmt.Errorf("delete the rows of an Automation: %w", err)
	}
	for _, agentID := range agents {
		if _, err := e.svc.InputQueue.RefreshSnapshot(bgCtx(), agentID); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Warn("publish the queue of an agent of a deleted Automation failed", "agent_id", agentID, "error", err)
		}
		e.svc.publishAgentState(bgCtx(), agentID, "", 0) // The user hears of its end again.
	}
	e.publish(automationID)
	return nil
}

// keepRunOfTab gives store what a call of a tab states about its run, before the rows of the run go. Otherwise, an agent
// could create an Automation, delete it, and keep the agent of its run, which would then decide for the first one.
func keepRunOfTab(ctx context.Context, q *db.Queries, tabID string, store func(run []byte) error) error {
	run, err := runOfTab(ctx, q, tabID)
	if err != nil || run == nil {
		return err
	}
	calling, err := callingRunOf(ctx, q, run)
	if err != nil {
		return err
	}
	encoded, err := proto.Marshal(calling)
	if err == nil {
		err = store(encoded)
	}
	if err != nil {
		return fmt.Errorf("keep the run of the tab %s: %w", tabID, err)
	}
	return nil
}
