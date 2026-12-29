package service

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// This file serves the workspaces of the Automations. Only this machine runs an Automation, so
// its Worker creates the workspace and deletes it. Each call needs the token of the Worker, which
// no process in a tab has. So such a process still cannot create a workspace.

// maxAutomationWorkspaceIDs is how many workspaces one call can ask for.
const maxAutomationWorkspaceIDs = 1000

// CreateAutomationWorkspace creates the workspace that the calling Worker identified. A repeated
// call changes nothing. The Hub stores no Worker for it: a new registration gives the same machine a
// new ID, and the owner decides about the access of every Worker of the same user anyway.
func (s *WorkerConnectorService) CreateAutomationWorkspace(ctx context.Context, req *leapmuxv1.CreateAutomationWorkspaceRequest) (*emptypb.Empty, error) {
	_, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.workspaces.create(ctx, workspaceCreation{params: store.CreateWorkspaceParams{
		ID: req.GetWorkspaceId(), OwnerUserID: owner, ForAutomation: true,
	}}); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// DeleteAutomationWorkspace deletes a workspace of an Automation of the user of the calling Worker,
// with all of its tabs. It refuses every other workspace with one answer, so the call tells nothing
// about them.
func (s *WorkerConnectorService) DeleteAutomationWorkspace(ctx context.Context, req *leapmuxv1.DeleteAutomationWorkspaceRequest) (*emptypb.Empty, error) {
	_, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.workspaces.delete(ctx, workspaceDeletion{
		workspaceID: req.GetWorkspaceId(), owner: owner,
		admit: func(tx store.Store) error {
			workspace, err := tx.Workspaces().LockForArtifactViewer(ctx, req.GetWorkspaceId())
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return wrappedConnectError(connect.CodeInternal, err)
			}
			if workspace == nil || workspace.DeletedAt != nil || !isAutomationWorkspaceOf(workspace, owner) {
				return connect.Errorf(connect.CodeNotFound, "this user has no such workspace of an Automation")
			}
			return nil
		},
	}); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// ListAutomationWorkspaces returns those of the requested workspaces that exist and that belong to an
// Automation of the user of the calling Worker.
func (s *WorkerConnectorService) ListAutomationWorkspaces(ctx context.Context, req *leapmuxv1.ListAutomationWorkspacesRequest) (*leapmuxv1.ListAutomationWorkspacesResponse, error) {
	_, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	ids := req.GetWorkspaceIds()
	if len(ids) > maxAutomationWorkspaceIDs {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "a request has at most %d workspaces, not %d", maxAutomationWorkspaceIDs, len(ids))
	}
	resp := &leapmuxv1.ListAutomationWorkspacesResponse{}
	if len(ids) == 0 {
		return resp, nil
	}
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		resp.Workspaces, err = listAutomationWorkspaces(ctx, tx, owner, ids)
		return err
	}); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("list the workspaces of the Automations: %w", err))
	}
	return resp, nil
}

func isAutomationWorkspaceOf(workspace *store.Workspace, owner userid.UserID) bool {
	return owner.Matches(workspace.OwnerUserID) && workspace.ForAutomation
}

func listAutomationWorkspaces(ctx context.Context, tx store.Store, owner userid.UserID, ids []string) ([]*leapmuxv1.AutomationWorkspace, error) {
	rows, err := tx.Workspaces().ListByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var own []string
	for i := range rows {
		if isAutomationWorkspaceOf(&rows[i], owner) {
			own = append(own, rows[i].ID)
		}
	}
	if len(own) == 0 {
		return nil, nil
	}
	active, err := tx.Workspaces().ListActive(ctx, store.ListAccessibleWorkspacesParams{UserID: owner})
	if err != nil {
		return nil, err
	}
	isActive := make(map[string]bool, len(active))
	for _, workspace := range active {
		isActive[workspace.ID] = true
	}
	tabs, err := tx.Layout().ListTabsByWorkspaces(ctx, owner, own)
	if err != nil {
		return nil, err
	}
	pinnedTabs := make(map[string][]*leapmuxv1.TabIdent)
	for _, tab := range tabs {
		if tab.Pinned {
			pinnedTabs[tab.WorkspaceID] = append(pinnedTabs[tab.WorkspaceID], &leapmuxv1.TabIdent{TabType: tab.TabType, TabId: tab.TabID})
		}
	}
	out := make([]*leapmuxv1.AutomationWorkspace, 0, len(own))
	for _, workspaceID := range own {
		state := leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
		if isActive[workspaceID] {
			state = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
		}
		out = append(out, &leapmuxv1.AutomationWorkspace{WorkspaceId: workspaceID, ArchiveState: state, PinnedTabs: pinnedTabs[workspaceID]})
	}
	return out, nil
}
