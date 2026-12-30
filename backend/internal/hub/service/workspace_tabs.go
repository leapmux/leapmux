package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
)

// ListTabs reads live tabs directly from layout_tabs, filtered to the caller's
// accessible workspaces. Mutations flow through LayoutService.ExecuteLayoutCommands.
func (s *WorkspaceService) ListTabs(
	ctx context.Context,
	req *leapmuxv1.ListTabsRequest,
) (*leapmuxv1.ListTabsResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(req.GetIdPrefix()) != "" {
		var workspaceIDs []string
		if len(req.GetWorkspaceIds()) > 0 {
			workspaceIDs, err = resolveAllowedWorkspacesForUser(ctx, s.store, req.GetWorkspaceIds(), user)
			if err != nil {
				if connect.CodeOf(err) == connect.CodePermissionDenied {
					return nil, err
				}
				return nil, wrappedConnectError(connect.CodeInternal, err)
			}
			if len(workspaceIDs) == 0 {
				return &leapmuxv1.ListTabsResponse{}, nil
			}
		}
		rows, err := s.store.Layout().ListTabsByIDPrefix(ctx, store.ListLayoutTabsByIDPrefixParams{
			UserID:       user.ID,
			WorkspaceIDs: workspaceIDs,
			IDPrefix:     req.GetIdPrefix(),
		})
		if err != nil {
			return nil, storeConnectError(err, "list tabs")
		}
		return &leapmuxv1.ListTabsResponse{
			Tabs: layoutTabsToWorkspaceTabsProto(rows),
		}, nil
	}

	workspaceIDs, err := resolveAllowedWorkspacesForUser(
		ctx, s.store, req.GetWorkspaceIds(), user)
	if err != nil {
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			return nil, err
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	var pbTabs []*leapmuxv1.WorkspaceTab
	if len(workspaceIDs) > 0 {
		rows, err := s.store.Layout().ListTabsByWorkspaces(ctx, user.ID, workspaceIDs)
		if err != nil {
			return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("list tabs: %w", err))
		}
		pbTabs = layoutTabsToWorkspaceTabsProto(rows)
	}

	return &leapmuxv1.ListTabsResponse{
		Tabs: pbTabs,
	}, nil
}

// LocateTab finds a tab by (tab_type, tab_id) across all non-deleted workspaces
// owned by the authenticated user.
func (s *WorkspaceService) LocateTab(
	ctx context.Context,
	req *leapmuxv1.LocateTabRequest,
) (*leapmuxv1.LocateTabResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if req.GetTabId() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "tab_id is required")
	}
	row, err := s.locateTab(ctx, user, store.LocateLayoutTabParams{
		UserID:  user.ID,
		TabType: req.GetTabType(),
		TabID:   req.GetTabId(),
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.Errorf(connect.CodeNotFound, "tab not found in any accessible workspace")
		}
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("locate tab: %w", err))
	}
	return &leapmuxv1.LocateTabResponse{
		Tab: layoutTabToWorkspaceTabProto(row),
	}, nil
}

func (s *WorkspaceService) locateTab(ctx context.Context, user *auth.UserInfo, lookup store.LocateLayoutTabParams) (*store.LayoutTab, error) {
	ls := s.store.Layout()
	row, err := ls.LocateTab(ctx, lookup)
	if !errors.Is(err, store.ErrNotFound) {
		return row, err
	}
	agentType := leapmuxv1.TabType_TAB_TYPE_AGENT
	if lookup.TabType != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED && lookup.TabType != agentType {
		return nil, store.ErrNotFound
	}
	lookup.TabType = agentType
	const maxReplacementHops = 16
	seen := map[string]bool{lookup.TabID: true}
	var workerID string
	for range maxReplacementHops {
		// The lookup above filters by type and visibility. Any live identity at
		// this ID takes precedence over a retired mapping.
		if _, err := ls.GetTab(ctx, lookup.UserID, lookup.TabID); !errors.Is(err, store.ErrNotFound) {
			if err == nil {
				return nil, store.ErrNotFound
			}
			return nil, err
		}
		link, err := ls.GetTabReplacement(ctx, lookup.UserID, lookup.TabID)
		if err != nil {
			return nil, err
		}
		if seen[link.NewTabID] || workerID != "" && workerID != link.WorkerID {
			return nil, store.ErrNotFound
		}
		if workerID == "" {
			// All links must stay on this Worker. Apply the same reach check as
			// a channel open before exposing any successor.
			workerID = link.WorkerID
			err := NewWorkerReachAuthorizer(s.store).AuthorizeWorkerReach(ctx, user, workerID)
			if code := connect.CodeOf(err); code == connect.CodeNotFound || code == connect.CodePermissionDenied {
				return nil, store.ErrNotFound
			}
			if err != nil {
				return nil, err
			}
		}

		lookup.TabID = link.NewTabID
		seen[lookup.TabID] = true
		row, err := ls.LocateTab(ctx, lookup)
		if err == nil {
			if row.WorkerID == workerID && layout.IsOrdinaryTab(*row) {
				return row, nil
			}
			return nil, store.ErrNotFound
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	return nil, store.ErrNotFound
}

// LocateTile resolves a tile_id to its workspace_id directly via layout_nodes
// joined with non-deleted workspaces owned by the caller.
func (s *WorkspaceService) LocateTile(
	ctx context.Context,
	req *leapmuxv1.LocateTileRequest,
) (*leapmuxv1.LocateTileResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	tileID := req.GetTileId()
	if tileID == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "tile_id is required")
	}
	node, err := s.store.Layout().LocateTile(ctx, user.ID, tileID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.Errorf(connect.CodeNotFound, "tile not found in any accessible workspace")
		}
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("locate tile: %w", err))
	}
	return &leapmuxv1.LocateTileResponse{
		WorkspaceId: node.WorkspaceID,
	}, nil
}

func layoutTabsToWorkspaceTabsProto(rows []store.LayoutTab) []*leapmuxv1.WorkspaceTab {
	pbTabs := make([]*leapmuxv1.WorkspaceTab, 0, len(rows))
	for i := range rows {
		pbTabs = append(pbTabs, layoutTabToWorkspaceTabProto(&rows[i]))
	}
	return pbTabs
}

func layoutTabToWorkspaceTabProto(row *store.LayoutTab) *leapmuxv1.WorkspaceTab {
	if row == nil {
		return nil
	}
	return &leapmuxv1.WorkspaceTab{
		Tab:           &leapmuxv1.TabIdent{TabType: row.TabType, TabId: row.TabID},
		Position:      row.Position,
		TileId:        row.TileID,
		WorkerId:      row.WorkerID,
		WorkspaceId:   row.WorkspaceID,
		ParentTabId:   row.ParentTabID,
		AttentionMode: row.AttentionMode,
		Pinned:        row.Pinned,
	}
}
