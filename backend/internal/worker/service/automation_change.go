package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The changes of an Automation that a client asks for: a save, a pause, a resume, a deletion, and a restore. The engine and the pass
// over the workspaces make their own pauses and resumes without this file.

var (
	errAutomationChanged = &rpcStatusError{code: codes.Aborted, message: "This Automation changed after you looked at it, so nothing was saved. Look at it again."}
	// errDeletionGoesOn: the Automation keeps the state DELETING, and a pass over the workspaces does the rest.
	errDeletionGoesOn = &rpcStatusError{code: codes.Unavailable, message: "LeapMux deletes this Automation, but it could not finish yet. It tries again by itself."}
)

// automationAuthor is who asks for a change of an Automation. The zero value is the user.
type automationAuthor struct {
	// actor is the agent that asks.
	actor *leapmuxv1.AgentActor
	// agents has each agent behind the change: the one that asks, the ones that opened it, and the ones behind the Automation
	// run that it belongs to. The Automation keeps them, because no run of it may decide about one of them.
	agents []string
	// ancestors has the Automations whose runs led to the call, the nearest one last. A new Automation belongs to their
	// family.
	ancestors stored.Ancestors
}

func (a automationAuthor) isAgent() bool { return a.actor != nil }

func (a automationAuthor) pauseReason() leapmuxv1.AutomationPauseReason {
	if a.isAgent() {
		return leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_AGENT
	}
	return leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER
}

// authorOf returns who a call acts for.
func (svc *Service) authorOf(ctx context.Context, caller channel.Caller) (automationAuthor, error) {
	if len(caller.Agents) == 0 {
		return automationAuthor{}, nil
	}
	run, err := svc.runOfCaller(ctx, caller)
	if err != nil {
		return automationAuthor{}, err
	}
	nearest := caller.Agents[0]
	actor := &leapmuxv1.AgentActor{AgentId: nearest.ID, Provider: nearest.Provider, Title: nearest.Title, WorkspaceId: nearest.WorkspaceID}
	// Only a relayed call states the title and the workspace. An agent of a third machine has neither.
	row, err := svc.Queries.GetAgentByID(ctx, nearest.ID)
	switch {
	case err == nil:
		actor.Title, actor.WorkspaceId = row.Title, row.WorkspaceID
	case !errors.Is(err, sql.ErrNoRows):
		return automationAuthor{}, fmt.Errorf("read the agent that asks: %w", err)
	}
	author := automationAuthor{actor: actor}
	for _, agent := range caller.Agents {
		author.agents = withID(author.agents, agent.ID)
	}
	for _, id := range run.GetAgentIds() {
		author.agents = withID(author.agents, id)
	}
	for _, creator := range run.GetCreators() {
		author.ancestors = append(author.ancestors, stored.Ancestor{ID: creator.GetAutomationId(), Name: creator.GetName()})
	}
	return author, nil
}

func withID(ids []string, id string) []string {
	if slices.Contains(ids, id) {
		return ids
	}
	return append(ids, id)
}

func withIDs(ids, more []string) []string {
	for _, id := range more {
		ids = withID(ids, id)
	}
	return ids
}

// changeAutomation calls change in a transaction with the present row of an Automation. Everybody can change each Automation
// at once. The user sees each change by an agent afterwards (see setNews). An Automation in a deletion, or with only its
// entry left, does not exist here.
//
// After the commit, the caller calls automationChanged.
func (svc *Service) changeAutomation(ctx context.Context, author automationAuthor, automationID string, change func(q *db.Queries, row *db.Automation) error) error {
	return svc.changeAutomationRow(ctx, author, automationID, func(q *db.Queries, row *db.Automation) error {
		if row.WorkspaceState == workspaceDeleting || row.WorkspaceState == workspaceDeleted {
			return errAutomationGone
		}
		return change(q, row)
	})
}

// changeAutomationRow is changeAutomation for a change that decides itself about each state of the workspace. Every change of
// a caller comes here, so no change by an agent stays without its entry.
func (svc *Service) changeAutomationRow(ctx context.Context, author automationAuthor, automationID string, change func(q *db.Queries, row *db.Automation) error) error {
	return svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		row, err := svc.shownAutomation(ctx, q, automationID)
		if err != nil {
			return err
		}
		before := row
		if err := change(q, &row); err != nil || !author.isAgent() {
			return err
		}
		after, err := q.GetAutomation(ctx, automationID)
		if err != nil {
			return fmt.Errorf("read the changed Automation: %w", err)
		}
		return svc.setNews(ctx, q, author.actor, &before, &after)
	})
}

// pauseFor pauses an Automation because somebody asked for it, and reports whether it was active, or paused only because its
// workspace is in the archive. A run that works goes on.
func (svc *Service) pauseFor(ctx context.Context, author automationAuthor, automationID string) (paused bool, err error) {
	if err := svc.changeAutomation(ctx, author, automationID, func(q *db.Queries, _ *db.Automation) (err error) {
		paused, err = pauseAutomation(ctx, q, automationID, author.pauseReason(), svc.Clock.Now())
		return err
	}); err != nil || !paused {
		return false, err
	}
	return true, svc.automations.finishPause(ctx, automationID)
}

// resumeFor resumes an Automation because somebody asked for it, and reports whether it was paused.
func (svc *Service) resumeFor(ctx context.Context, author automationAuthor, automationID string) (resumed bool, err error) {
	if err := svc.changeAutomation(ctx, author, automationID, func(q *db.Queries, _ *db.Automation) (err error) {
		resumed, err = svc.automations.resumeAutomation(ctx, q, automationID)
		return err
	}); err != nil || !resumed {
		return false, err
	}
	svc.finishResume(automationID)
	return true, nil
}

// finishResume does what follows a resume after its commit. An Automation whose workspace the user deleted gets a new one.
func (svc *Service) finishResume(automationID string) {
	svc.automations.automationChanged(automationID)
	svc.TriggerAutomationWorkspaces()
}

// deleteFor deletes an Automation with its workspace, its runs, and their tabs, and returns when it is gone. With
// deleteScratch, the scratch folders of the runs go also, and the result has the ones that stay. When ctx ends before, the
// deletion goes on, and a repeated call joins it. After a fault, such as a lost answer of the Hub, it also goes on, and the
// caller gets errDeletionGoesOn.
//
// After a deletion by an agent, the entry of the Automation stays in Needs Attention. The row says so already in the state
// DELETING, so a stop of the Worker in the middle loses nothing. A deletion by the user ends the entry, also the one that an
// agent left.
func (svc *Service) deleteFor(ctx context.Context, author automationAuthor, automationID string, deleteScratch bool) (kept []*leapmuxv1.AutomationRunFolder, err error) {
	var row db.Automation
	if err := svc.changeAutomationRow(ctx, author, automationID, func(q *db.Queries, present *db.Automation) error {
		if present.WorkspaceState == workspaceDeleted && author.isAgent() {
			return errAutomationGone
		}
		row = *present
		if err := q.BeginAutomationDeletion(ctx, db.BeginAutomationDeletionParams{
			ID: automationID, Deleting: workspaceDeleting, DeleteScratch: deleteScratch, At: sqltime.NewSQLiteTime(svc.Clock.Now()),
		}); err != nil {
			return fmt.Errorf("begin the deletion of an Automation: %w", err)
		}
		if author.isAgent() {
			return nil
		}
		return endNews(ctx, q, automationID)
	}); err != nil {
		return nil, err
	}
	svc.automations.automationChanged(automationID)
	if kept, err = svc.deleteAutomation(ctx, &row); err != nil && ctx.Err() == nil {
		svc.TriggerAutomationWorkspaces()
		return nil, errDeletionGoesOn
	}
	return kept, err
}

func encodeAgentActor(actor *leapmuxv1.AgentActor) ([]byte, error) {
	if actor == nil {
		return nil, nil
	}
	return proto.Marshal(actor)
}
