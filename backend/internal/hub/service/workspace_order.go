package service

import (
	"context"
	"fmt"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// Resolve both neighbors under the same user lock as the move. A sidebar
// reorder changes only position. Crossing the archive boundary also changes
// membership to the destination section.
func placeBesideWorkspace(
	ctx context.Context, tx store.Store, owner userid.UserID, req *leapmuxv1.MoveWorkspaceRequest,
	destinationArchived, archiveChanged, sourcePinned bool,
) (string, string, error) {
	items, err := tx.WorkspaceSectionItems().ListByUser(ctx, owner)
	if err != nil {
		return "", "", fmt.Errorf("list workspace placements: %w", err)
	}
	sectionID := req.GetSectionId()
	peers := items[:0]
	index := -1
	for _, item := range items {
		if item.WorkspaceID == req.GetWorkspaceId() {
			if !archiveChanged {
				sectionID = item.SectionID
			}
			continue
		}
		if item.WorkspaceID == req.GetAnchorWorkspaceId() {
			index = len(peers)
		}
		peers = append(peers, item)
	}
	if index < 0 {
		return "", "", connect.Errorf(connect.CodeFailedPrecondition, "the target workspace is no longer in the list")
	}
	archived, err := tx.WorkspaceSectionItems().IsInArchivedSection(ctx, store.IsWorkspaceInArchivedSectionParams{
		UserID: owner, WorkspaceID: req.GetAnchorWorkspaceId(),
	})
	if err != nil {
		return "", "", fmt.Errorf("check target archive membership: %w", err)
	}
	if archived != destinationArchived {
		return "", "", connect.Errorf(connect.CodeFailedPrecondition, "the target workspace moved to another list")
	}
	if !archiveChanged {
		anchor, err := lockOwnedWorkspace(ctx, tx, req.GetAnchorWorkspaceId(), owner, "only the owner can arrange workspaces")
		if err != nil {
			return "", "", err
		}
		if anchor.Pinned != sourcePinned || req.ExpectedPinned != nil && req.GetExpectedPinned() != sourcePinned {
			return "", "", connect.Errorf(connect.CodeFailedPrecondition, "the workspace pin state changed")
		}
	}
	if req.GetAfterAnchor() {
		index++
	}
	positions := make([]string, len(peers))
	for i, peer := range peers {
		positions[i] = peer.Position
	}
	position, respaced, err := lexorank.InsertAt(positions, index)
	if err != nil {
		return "", "", err
	}
	// CLI moves can assign equal ranks in different sections. If there is
	// no space between two rows, preserve their visible order and leave a
	// gap at the requested index, in this same transaction.
	for i, rank := range respaced {
		if err := tx.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: owner, WorkspaceID: peers[i].WorkspaceID, SectionID: peers[i].SectionID, Position: rank,
		}); err != nil {
			return "", "", fmt.Errorf("space workspace ranks: %w", err)
		}
	}
	return sectionID, position, nil
}
