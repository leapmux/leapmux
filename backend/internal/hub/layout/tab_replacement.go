package layout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// ErrTabReplacementUnavailable reports an absent source or a source with a different identity.
var ErrTabReplacementUnavailable = errors.New("the source is not a live agent on this Worker")

// ErrTabReplacementRemoteChild reports a child hosted by a different Worker.
var ErrTabReplacementRemoteChild = errors.New("move or detach the child on another Worker before replacing this agent")

// A zero tag is invalid in a protobuf message. It distinguishes the stored
// replacement result from PublishTabResponse, which uses overlapping tags.
const replacementReceiptTag byte = 0

func isReplacementReceipt(payload []byte) bool {
	return len(payload) > 0 && payload[0] == replacementReceiptTag
}

func receiptPublishedTab(payload []byte) (*leapmuxv1.TabIdent, error) {
	if isReplacementReceipt(payload) {
		var response leapmuxv1.ReplacePublishedTabResponse
		if err := proto.Unmarshal(payload[1:], &response); err != nil {
			return nil, fmt.Errorf("decode tab replacement response: %w", err)
		}
		return response.GetTab().GetTab(), nil
	}
	response, err := decodePublishTabResponse(payload)
	return response.GetPublished().GetTab(), err
}

// ValidateTabReplacement validates the immutable request before checking the receipt.
func ValidateTabReplacement(request *leapmuxv1.ReplacePublishedTabRequest) error {
	publication := request.GetPublication()
	if request.GetOldTabId() == "" || request.GetOldTabId() == publication.GetCreation().GetTabId() ||
		publication.GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT {
		return store.ErrInvalidArgument
	}
	return tabcreation.Validate(publication.GetCreation(), publication.GetTabType())
}

// ReplacePublishedTab retires the source in the same layout transaction that
// opens its successor at the current source position and records the result.
func (e *Engine) ReplacePublishedTab(ctx context.Context, owner userid.UserID, workerID string, request *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
	if owner.IsZero() || workerID == "" {
		return nil, store.ErrInvalidArgument
	}
	if err := ValidateTabReplacement(request); err != nil {
		return nil, err
	}
	request = proto.CloneOf(request)
	hash, err := tabcreation.Fingerprint(request)
	if err != nil {
		return nil, err
	}
	newID := request.GetPublication().GetCreation().GetTabId()
	oldID := request.GetOldTabId()
	key := store.WorkerTabPublicationKey{UserID: owner, WorkerID: workerID, TabID: newID}

	var response *leapmuxv1.ReplacePublishedTabResponse
	_, err = e.runUserLayoutTx(ctx, owner, func(tx store.Store, now time.Time, _ uint64, rev uint64) (layoutTxResult, error) {
		previous, err := tx.WorkerTabPublications().Get(ctx, key)
		if err == nil {
			if !isReplacementReceipt(previous.ResponsePayload) || !bytes.Equal(previous.RequestHash, hash) {
				return layoutTxResult{}, ErrTabPublicationConflict
			}
			response = &leapmuxv1.ReplacePublishedTabResponse{}
			if err := proto.Unmarshal(previous.ResponsePayload[1:], response); err != nil {
				return layoutTxResult{}, fmt.Errorf("decode tab replacement response: %w", err)
			}
			return layoutTxResult{}, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}
		ls := tx.Layout()
		source, err := ls.GetTab(ctx, owner, oldID)
		if errors.Is(err, store.ErrNotFound) ||
			(err == nil && (!IsOrdinaryTab(*source) || source.TabType != leapmuxv1.TabType_TAB_TYPE_AGENT || source.WorkerID != workerID)) {
			return layoutTxResult{}, ErrTabReplacementUnavailable
		}
		if err != nil {
			return layoutTxResult{}, err
		}

		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, source.WorkspaceID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID))) {
			return layoutTxResult{}, ErrTabReplacementUnavailable
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		archived, err := workspaceArchived(ctx, tx, owner, ws.ID)
		if err != nil {
			return layoutTxResult{}, err
		}
		if archived {
			return layoutTxResult{}, ErrWorkspaceArchived
		}

		if err := checkReplacementID(ctx, tx, owner, newID); err != nil {
			return layoutTxResult{}, err
		}
		children, err := ls.ListTabsByParentIDs(ctx, owner, []string{oldID})
		if err != nil {
			return layoutTxResult{}, err
		}
		children = slices.DeleteFunc(children, func(tab store.LayoutTab) bool { return !IsOrdinaryTab(tab) })
		for _, child := range children {
			if child.WorkerID != workerID {
				return layoutTxResult{}, ErrTabReplacementRemoteChild
			}
		}
		views, err := ls.ListNativeViewsByRoots(ctx, owner, workerID, []string{oldID})
		if err != nil {
			return layoutTxResult{}, err
		}
		for _, view := range views {
			if view.Pinned {
				return layoutTxResult{}, ErrTabPinned
			}
		}

		newTab := *source
		newTab.TabID, newTab.UpdatedRev = newID, rev
		newTabIdent := &leapmuxv1.TabIdent{TabType: newTab.TabType, TabId: newID}
		response = &leapmuxv1.ReplacePublishedTabResponse{
			Tab: &leapmuxv1.PublishedTab{
				Tab: newTabIdent, WorkspaceId: newTab.WorkspaceID, TileId: newTab.TileID,
				Position: newTab.Position, ParentTabId: newTab.ParentTabID, AttentionMode: newTab.AttentionMode,
			},
			ReparentedChildren: uint32(len(children)),
		}
		payload, err := proto.MarshalOptions{}.MarshalAppend([]byte{replacementReceiptTag}, response)
		if err != nil {
			return layoutTxResult{}, fmt.Errorf("encode tab replacement response: %w", err)
		}
		receipt := store.WorkerTabPublication{RequestHash: hash, ResponsePayload: payload}
		if err := tx.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
			WorkerTabPublicationKey: key,
			WorkerTabPublication:    receipt,
		}); err != nil {
			return layoutTxResult{}, err
		}
		if err := ls.InsertTabReplacement(ctx, owner, oldID, newID, workerID); err != nil {
			return layoutTxResult{}, err
		}

		closeIDs := make([]string, 0, len(views)+1)
		closeIDs = append(closeIDs, oldID)
		facts := make([]*leapmuxv1.LayoutEventFact, 0, len(views)+2)
		facts = append(facts, tabReplacedFact(*source, newTabIdent))
		for _, view := range views {
			closeIDs = append(closeIDs, view.TabID)
			facts = append(facts, TabClosedFact(view))
		}
		if err := ls.DeleteTabsByIDs(ctx, owner, closeIDs); err != nil {
			return layoutTxResult{}, err
		}
		if err := ls.UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: owner, TabID: newID, WorkspaceID: newTab.WorkspaceID, TileID: newTab.TileID,
			TabType: newTab.TabType, WorkerID: workerID, Position: newTab.Position, ParentTabID: newTab.ParentTabID,
			ParentRev: newTab.ParentRev, UpdatedRev: rev, AttentionMode: newTab.AttentionMode, Pinned: newTab.Pinned,
			DisplayMode: newTab.DisplayMode, FileViewMode: newTab.FileViewMode, FileDiffBase: newTab.FileDiffBase,
			ArtifactViewMode: newTab.ArtifactViewMode,
		}); err != nil {
			return layoutTxResult{}, err
		}
		for _, child := range children {
			if err := ls.UpdateTabParent(ctx, store.UpdateTabParentParams{
				UserID: owner, TabID: child.TabID, ParentTabID: newID, UpdatedRev: rev,
			}); err != nil {
				return layoutTxResult{}, err
			}
		}

		facts = append(facts, TabOpenedFact(newTab))
		entries, err := MarshalLayoutFacts(facts)
		if err != nil {
			return layoutTxResult{}, err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), entries, ""); err != nil {
			return layoutTxResult{}, err
		}
		return layoutTxResult{domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal}, nil
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

func checkReplacementID(ctx context.Context, tx store.Store, owner userid.UserID, tabID string) error {
	if _, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, tabID); !errors.Is(err, store.ErrNotFound) {
		if err == nil {
			return ErrTabPublicationConflict
		}
		return err
	}
	if _, err := tx.Layout().GetTab(ctx, owner, tabID); !errors.Is(err, store.ErrNotFound) {
		if err == nil {
			return ErrTabPublicationConflict
		}
		return err
	}
	if _, err := tx.Layout().GetNativeAgentLineage(ctx, owner, tabID); !errors.Is(err, store.ErrNotFound) {
		if err == nil {
			return ErrTabPublicationConflict
		}
		return err
	}
	if _, err := tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID); !errors.Is(err, store.ErrNotFound) {
		if err == nil {
			return ErrTabPublicationConflict
		}
		return err
	}
	if _, err := tx.Layout().GetTabReplacement(ctx, owner, tabID); !errors.Is(err, store.ErrNotFound) {
		if err == nil {
			return ErrTabPublicationConflict
		}
		return err
	}
	return nil
}
