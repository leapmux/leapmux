package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// The family of an Automation has each Automation that its runs created, also through other ones and on other machines.
// Each Automation has all of its creators, so every machine finds its members alone, and a client asks each machine.

// familyOf returns the members of a family on this machine, without the Automation that identifies it. That one can stand
// on another machine, or it can be gone already.
func (svc *Service) familyOf(ctx context.Context, automationID string) ([]string, error) {
	ownerID, ok := userid.OwnerFilter(svc.RegisteredBy())
	if !ok {
		return nil, nil
	}
	rows, err := svc.Queries.ListAutomationsOfOwner(ctx, db.ListAutomationsOfOwnerParams{OwnerUserID: ownerID, HubUrl: svc.sshHubScopeURL(), Deleted: workspaceDeleted})
	if err != nil {
		return nil, fmt.Errorf("list the Automations: %w", err)
	}
	var members []string
	for _, row := range rows {
		if row.ID != automationID && slices.ContainsFunc(row.Ancestors, func(creator stored.Ancestor) bool { return creator.ID == automationID }) {
			members = append(members, row.ID)
		}
	}
	return members, nil
}

// changeAutomationState pauses, resumes, or deletes an Automation, with its family when the call asks for it. A fault of one
// member holds up no other one.
//
// The Automation that identifies the family goes last. A deletion that failed for a member does not reach it, so a repeated
// call finds what is left.
func (svc *Service) changeAutomationState(ctx context.Context, caller channel.Caller, r *leapmuxv1.ChangeAutomationStateRequest) (*leapmuxv1.ChangeAutomationStateResponse, error) {
	automationID, isDeletion := r.GetAutomationId(), r.GetKind() == leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_DELETE
	author, err := svc.authorOf(ctx, caller)
	if err != nil {
		return nil, err
	}
	if isDeletion && r.GetDeleteScratch() && author.isAgent() {
		return nil, errScratchByAgent
	}
	members, err := svc.familyOf(ctx, automationID)
	if err != nil {
		return nil, err
	}
	response := &leapmuxv1.ChangeAutomationStateResponse{}
	var membersErr error
	if r.GetFamily() {
		if response.Changed, membersErr = svc.changeMembers(ctx, author, members, r.GetKind()); membersErr != nil && isDeletion {
			return nil, membersErr
		}
	}
	response.OthersGoOn = uint32(len(members)) - response.GetChanged()

	var changed bool
	changed, response.KeptFolders, err = svc.changeState(ctx, author, automationID, r.GetKind(), r.GetDeleteScratch())
	if errors.Is(err, errAutomationGone) && r.GetFamily() {
		err = nil // Another machine has it, or an earlier call deleted it.
	}
	if err = errors.Join(membersErr, err); err != nil {
		return nil, err
	}
	if changed {
		response.Changed++
	}
	return response, nil
}

// changeState pauses, resumes, or deletes one Automation. Only a deletion can keep folders.
func (svc *Service) changeState(ctx context.Context, author automationAuthor, automationID string, kind leapmuxv1.AutomationChangeKind, deleteScratch bool) (changed bool, kept []*leapmuxv1.AutomationRunFolder, err error) {
	switch kind {
	case leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_PAUSE:
		changed, err = svc.pauseFor(ctx, author, automationID)
	case leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_RESUME:
		changed, err = svc.resumeFor(ctx, author, automationID)
	case leapmuxv1.AutomationChangeKind_AUTOMATION_CHANGE_KIND_DELETE:
		kept, err = svc.deleteFor(ctx, author, automationID, deleteScratch)
		changed = err == nil
	default:
		err = errUnknownChange
	}
	return changed, kept, err
}

// changeMembers changes the members of a family at the same time, because each deletion waits for the programs of its runs.
// The scratch folders of their runs stay. It returns how many members changed.
func (svc *Service) changeMembers(ctx context.Context, author automationAuthor, members []string, kind leapmuxv1.AutomationChangeKind) (count uint32, err error) {
	changed, errs := make([]bool, len(members)), make([]error, len(members))
	var work sync.WaitGroup
	for i, member := range members {
		work.Go(func() {
			changed[i], _, errs[i] = svc.changeState(ctx, author, member, kind, false)
			if errors.Is(errs[i], errAutomationGone) {
				errs[i] = nil // Somebody deleted it meanwhile.
			}
		})
	}
	work.Wait()
	for _, one := range changed {
		if one {
			count++
		}
	}
	return count, errors.Join(errs...)
}
