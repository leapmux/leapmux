package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The workspace of an Automation stands at the Hub, and its title stands in the account store. This Worker creates both.
// The user can archive or delete the workspace while the Worker is offline, and a stop of the Worker or a lost answer can
// leave a creation or a deletion in the middle. So at each connection and at each sign of the Hub, one pass brings the
// rows and the Hub together.

const automationWorkspacesTag = "automation-workspaces"

// automationWorkspacesRetry is when the next pass comes after one that failed or that left something to do.
const automationWorkspacesRetry = time.Minute

// TriggerAutomationWorkspaces asks for a pass over the workspaces of the Automations. It never blocks.
func (svc *Service) TriggerAutomationWorkspaces() { signal(svc.automationWorkspaces) }

// StartAutomationWorkspaceLoop starts the goroutine of these passes. The returned channel closes when it ended.
func (svc *Service) StartAutomationWorkspaceLoop(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		var timer *quartz.Timer
		stop := func() {
			if timer != nil {
				timer.Stop(automationWorkspacesTag)
				timer = nil
			}
		}
		defer stop()
		for {
			var retry <-chan time.Time
			if timer != nil {
				retry = timer.C
			}
			select {
			case <-ctx.Done():
				return
			case <-svc.automationWorkspaces:
			case <-retry:
			}
			stop()
			again, err := svc.syncAutomationWorkspaces(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Warn("bring the workspaces of the Automations and the Hub together failed", "error", err)
			}
			if again || err != nil {
				timer = svc.Clock.NewTimer(automationWorkspacesRetry, automationWorkspacesTag)
			}
		}
	}()
	return done
}

// syncAutomationWorkspaces is one pass:
//
//   - A workspace that the Hub does not have yet gets created, and one of a deletion gets deleted.
//   - The Automation of an archived or of a missing workspace pauses, and the pause of the archive ends when the workspace
//     returns. Only a workspace that existed before the question to the Hub can be missing, because a save can create one
//     at the same time.
//   - The title and the machine in the account store follow the Automation.
//
// A fault of one Automation holds up no other one. The pass waits for no deletion, because the programs of the runs can
// take minutes to stop. It returns true while an Automation is in the state DELETING, so the next pass begins the deletion
// again when it failed.
func (svc *Service) syncAutomationWorkspaces(ctx context.Context) (again bool, err error) {
	ownerID, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok || !svc.hubConnected() {
		return false, nil // The next connection asks for a pass.
	}
	rows, err := svc.Queries.ListAutomationsOfOwner(ctx, db.ListAutomationsOfOwnerParams{OwnerUserID: ownerID, HubUrl: svc.sshHubScopeURL(), Deleted: workspaceDeleted})
	if err != nil {
		return false, fmt.Errorf("list the Automations: %w", err)
	}
	var ready []string
	for i := range rows {
		if rows[i].WorkspaceState == workspaceReady {
			ready = append(ready, rows[i].WorkspaceID)
		}
	}
	existing := make(map[string]*leapmuxv1.AutomationWorkspace, len(ready))
	if len(ready) > 0 {
		ctx, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
		listed, err := svc.ListAutomationWorkspaces(ctx, ready)
		cancel()
		if err != nil {
			return false, fmt.Errorf("ask the Hub for the workspaces: %w", err)
		}
		for _, workspace := range listed {
			existing[workspace.GetWorkspaceId()] = workspace
		}
	}
	var errs error
	for i := range rows {
		row := &rows[i]
		var err error
		switch workspace := existing[row.WorkspaceID]; {
		case row.WorkspaceState == workspaceCreating:
			var writeAgain bool
			writeAgain, err = svc.createWorkspaceOf(ctx, row)
			again = again || writeAgain
		case row.WorkspaceState == workspaceDeleting:
			svc.startDeletion(row)
			again = true
		case workspace == nil:
			err = svc.pauseForWorkspace(ctx, row, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED)
		case workspace.GetArchiveState() == leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED:
			err = svc.pauseForWorkspace(ctx, row, pausedByArchive)
		default:
			pauseErr := svc.endPauseOfArchive(ctx, row)
			writeAgain, writeErr := svc.writeWorkspaceInfoOf(ctx, row)
			again = again || writeAgain
			err = errors.Join(pauseErr, writeErr)
		}
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("the workspace of the Automation %s: %w", row.ID, err))
		}
	}
	return again, errs
}

// createWorkspaceOf creates the workspace of an Automation at the Hub, stores that it is ready, and writes its title. A
// repeated call does the rest. After an error, the row stays CREATING, and the next pass tries again.
func (svc *Service) createWorkspaceOf(ctx context.Context, row *db.Automation) (again bool, err error) {
	attempt, cancel := context.WithTimeout(ctx, svc.creationAttemptTimeout())
	err = svc.CreateAutomationWorkspace(attempt, row.WorkspaceID)
	cancel()
	// The user deleted the workspace after an earlier attempt whose answer was lost. It never comes back with this ID.
	gone := connect.CodeOf(err) == connect.CodeAlreadyExists
	if err != nil && !gone {
		return false, fmt.Errorf("create it at the Hub: %w", err)
	}
	stored, err := svc.Queries.SetAutomationWorkspace(ctx, db.SetAutomationWorkspaceParams{
		ID: row.ID, WorkspaceID: row.WorkspaceID, State: workspaceReady, OldWorkspaceID: row.WorkspaceID, OldState: workspaceCreating,
	})
	if err != nil {
		return false, fmt.Errorf("store that it exists: %w", err)
	}
	if stored == 0 {
		// Another call stored it, or somebody deleted/revived the Automation during the call to the Hub.
		// The deletion can have come before the workspace, and nobody else would delete it then.
		present, err := svc.Queries.GetAutomation(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (present.WorkspaceState == workspaceDeleting || present.WorkspaceState == workspaceDeleted || present.WorkspaceID != row.WorkspaceID) {
			return false, svc.deleteWorkspaceAtHub(ctx, row.WorkspaceID)
		}
		if err != nil {
			return false, fmt.Errorf("read the Automation again: %w", err)
		}
	}
	if gone {
		return false, svc.pauseForWorkspace(ctx, row, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED)
	}
	svc.automations.publish(row.ID)
	return svc.writeWorkspaceInfoOf(ctx, row)
}

// pauseForWorkspace pauses an Automation whose workspace is archived or gone.
func (svc *Service) pauseForWorkspace(ctx context.Context, seen *db.Automation, reason leapmuxv1.AutomationPauseReason) error {
	paused := false
	if err := svc.whenUnchanged(ctx, seen, func(q *db.Queries) (err error) {
		paused, err = pauseAutomation(ctx, q, seen.ID, reason, svc.Clock.Now())
		return err
	}); err != nil || !paused {
		return err
	}
	return svc.automations.finishPause(ctx, seen.ID)
}

// endPauseOfArchive ends the pause that LeapMux made because the workspace was in the archive. Each other pause stays.
func (svc *Service) endPauseOfArchive(ctx context.Context, seen *db.Automation) error {
	if seen.PauseReason == nil || *seen.PauseReason != pausedByArchive {
		return nil
	}
	resumed := false
	if err := svc.whenUnchanged(ctx, seen, func(q *db.Queries) error {
		resumed = true
		return svc.automations.resumeAfterArchive(ctx, q, seen)
	}); err != nil || !resumed {
		return err
	}
	svc.automations.automationChanged(seen.ID)
	return nil
}

// whenUnchanged calls change in a transaction when the Automation is still as it was before the question to the Hub. seen
// is the row from then. Otherwise the answer can be too old: the user can have restored the workspace and resumed the
// Automation, or it can have another workspace. The next pass or the next run then finds the present state.
func (svc *Service) whenUnchanged(ctx context.Context, seen *db.Automation, change func(q *db.Queries) error) error {
	return svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		row, err := q.GetAutomation(ctx, seen.ID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (row.Revision != seen.Revision || row.WorkspaceState != workspaceReady) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the Automation: %w", err)
		}
		return change(q)
	})
}

// writeWorkspaceInfoOf writes the title of an Automation, its ID, and this machine as the title of its workspace, when the
// account store has something else. A new registration gives this machine another ID, for example.
//
// A machine that cannot write now is no fault: it has no copy yet, or it lost the connection. The next pass tries again.
func (svc *Service) writeWorkspaceInfoOf(ctx context.Context, row *db.Automation) (again bool, err error) {
	spec, err := decodeAutomationSpec(*row)
	if err != nil {
		return false, err
	}
	objectID := seal.WorkspaceObjectPrefix + row.WorkspaceID
	info := &leapmuxv1.WorkspaceInfo{Title: spec.GetName(), AutomationId: row.ID, AutomationWorkerId: svc.WorkerID}
	isWritten := func(view accountstore.View) bool {
		v := workspaceInfoViewOf(view, row.WorkspaceID)
		return v != nil && v.GetInfo().GetTitle() == info.GetTitle() &&
			v.GetInfo().GetAutomationId() == info.GetAutomationId() && v.GetInfo().GetAutomationWorkerId() == info.GetAutomationWorkerId()
	}
	view, err := svc.AccountStore.View(ctx)
	if err == nil && !isWritten(view) {
		_, err = svc.AccountStore.Change(ctx, id.Generate(), func(view accountstore.View) ([]*leapmuxv1.StoredObject, error) {
			switch {
			case view.IsDeleted(objectID):
				return nil, accountstore.ErrWorkspaceGone
			case isWritten(view):
				return nil, nil
			}
			return []*leapmuxv1.StoredObject{{ObjectId: objectID, ChangedBy: changedByUser(), Body: &leapmuxv1.StoredObject_Workspace{Workspace: info}}}, nil
		})
	}
	if errors.Is(err, accountstore.ErrWorkspaceGone) {
		slog.Debug("the title of an Automation waits", "automation_id", row.ID, "reason", err)
		return false, nil
	}
	for _, later := range []error{accountstore.ErrOffline, accountstore.ErrNoOwner, accountstore.ErrWaitsForCopy, accountstore.ErrUnknownResult} {
		if errors.Is(err, later) {
			slog.Debug("the title of an Automation waits", "automation_id", row.ID, "reason", err)
			return true, nil
		}
	}
	if err != nil {
		return false, fmt.Errorf("write its title: %w", err)
	}
	return false, nil
}
