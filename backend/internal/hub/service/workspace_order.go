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
	destinationArchived, archiveChanged bool,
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
	if req.GetAfterAnchor() {
		index++
	}
	var lower, upper string
	if index > 0 {
		lower = peers[index-1].Position
	}
	if index < len(peers) {
		upper = peers[index].Position
	}
	position := lexorank.Mid(lower, upper)
	if lower < position && (upper == "" || position < upper) {
		return sectionID, position, nil
	}

	// CLI moves can assign equal ranks in different sections. If there is
	// no space between two rows, preserve their visible order and leave a
	// gap at the requested index, in this same transaction.
	ranks, err := lexorank.Spaced(len(peers) + 1)
	if err != nil {
		return "", "", err
	}
	for i, peer := range peers {
		slot := i
		if i >= index {
			slot++
		}
		if err := tx.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: owner, WorkspaceID: peer.WorkspaceID, SectionID: peer.SectionID, Position: ranks[slot],
		}); err != nil {
			return "", "", fmt.Errorf("space workspace ranks: %w", err)
		}
	}
	return sectionID, ranks[index], nil
}
