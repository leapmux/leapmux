package service

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// errDeletionNotOver: an agent deletes the Automation now, and its entry stands in Needs Attention already.
var errDeletionNotOver = &rpcStatusError{code: codes.Unavailable, message: "LeapMux still deletes this Automation, so nobody can restore it yet. Try again in a moment."}

// restoreAutomation gives back a version that a change by an agent replaced: its values and its state. It is a save of these
// values, with the checks of each save. A run that works goes on with the version of its start.
//
// The user looked at the versions and decided, so a restore by the user ends the entry and deletes them. A restore by an
// agent is one more change.
func (svc *Service) restoreAutomation(ctx context.Context, author automationAuthor, r *leapmuxv1.RestoreAutomationRequest) (saveResult, error) {
	row, err := svc.shownAutomation(ctx, svc.Queries, r.GetAutomationId())
	switch {
	case err != nil:
		return saveResult{}, err
	case row.WorkspaceState == workspaceDeleting && row.News != nil:
		return saveResult{}, errDeletionNotOver
	case row.WorkspaceState == workspaceDeleting:
		return saveResult{}, errAutomationGone
	case uint64(row.Revision) != r.GetExpectedRevision():
		return saveResult{}, errAutomationChanged
	case row.WorkspaceState == workspaceDeleted && !svc.hubConnected():
		return saveResult{}, errNoHubForCreation
	}
	number := cmp.Or(r.GetVersion(), 1)
	replaced, err := svc.Queries.GetReplacedAutomationSpec(ctx, db.GetReplacedAutomationSpecParams{AutomationID: row.ID, Older: int64(number) - 1})
	if errors.Is(err, sql.ErrNoRows) {
		return saveResult{}, &rpcStatusError{code: codes.NotFound, message: fmt.Sprintf("This Automation has no earlier version with the number %d.", number)}
	}
	if err != nil {
		return saveResult{}, fmt.Errorf("read an earlier version of an Automation: %w", err)
	}
	version, err := versionBefore(&replaced).decode()
	if err != nil {
		return saveResult{}, err
	}
	present, err := decodeAutomationSpec(row)
	if err != nil {
		return saveResult{}, err
	}
	spec, faults, err := svc.prepareAutomationSpec(ctx, version.Spec, present, false)
	if err != nil || len(faults) > 0 {
		return saveResult{faults: faults}, err
	}
	if row.WorkspaceState == workspaceDeleted {
		return svc.reviveAutomation(ctx, author, &row, spec, replaced.WasPaused)
	}

	changesPause := replaced.WasPaused != versionOf(&row).isPaused
	if err := svc.storeAutomationSpec(ctx, author, &row, present, spec, func(q *db.Queries) (err error) {
		switch {
		case changesPause && replaced.WasPaused:
			_, err = pauseAutomation(ctx, q, row.ID, author.pauseReason(), svc.Clock.Now())
		case changesPause:
			_, err = svc.automations.resumeAutomation(ctx, q, row.ID)
		}
		if err != nil || author.isAgent() {
			return err
		}
		return endNews(ctx, q, row.ID)
	}); err != nil {
		return saveResult{}, err
	}
	if changesPause && replaced.WasPaused {
		err = svc.automations.finishPause(ctx, row.ID)
	} else if changesPause {
		svc.finishResume(row.ID)
	}
	if err != nil {
		return saveResult{}, err
	}
	return svc.savedAutomation(ctx, row.ID, false)
}

// reviveAutomation gives a deleted Automation back in its row, with a new workspace. Its old runs are gone, and each event
// starts as in a new Automation. The agents behind it stay, and so does its place in the family.
func (svc *Service) reviveAutomation(ctx context.Context, author automationAuthor, deleted *db.Automation, spec *leapmuxv1.AutomationSpec, isPaused bool) (saveResult, error) {
	encoded, err := proto.Marshal(spec)
	if err != nil {
		return saveResult{}, fmt.Errorf("encode an Automation: %w", err)
	}
	var reason *leapmuxv1.AutomationPauseReason
	if isPaused {
		reason = new(author.pauseReason())
	}
	if err := svc.changeAutomationRow(ctx, author, deleted.ID, func(q *db.Queries, row *db.Automation) error {
		revived, err := q.ReviveAutomation(ctx, db.ReviveAutomationParams{
			ID: row.ID, Deleted: workspaceDeleted, ExpectedRevision: deleted.Revision, WorkspaceID: id.Generate(), Creating: workspaceCreating,
			Spec: encoded, Agents: withIDs(row.Agents, author.agents), PauseReason: reason, At: sqltime.NewSQLiteTime(svc.Clock.Now()),
		})
		if err != nil {
			return fmt.Errorf("give a deleted Automation back: %w", err)
		}
		if revived == 0 {
			return errAutomationChanged
		}
		if err := svc.automations.applySpec(ctx, q, row.ID, nil, spec); err != nil || author.isAgent() {
			return err
		}
		return endNews(ctx, q, row.ID)
	}); err != nil {
		return saveResult{}, err
	}
	svc.automations.forgetRepository(spec.GetLaunch())
	svc.automations.automationChanged(deleted.ID)
	return svc.savedAutomation(ctx, deleted.ID, true)
}
