package layout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// ErrTabPinned indicates that a live tab is pinned and cannot be closed until unpinned.
var ErrTabPinned = errors.New("tab is pinned; unpin it before closing")

// ErrWorkspaceArchived indicates that a live tab cannot be closed until its workspace is unarchived.
var ErrWorkspaceArchived = errors.New("workspace is archived; unarchive it first")

// PublicationReach checks the trusted origin of a Worker tab publication.
type PublicationReach func(context.Context, store.Store, ...string) (bool, error)

const (
	cancelAdmitted = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED
	cancelHosted   = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_HOSTED
	cancelPinned   = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_PINNED
)

func captureTabPublication(request *leapmuxv1.TabPublication) (*leapmuxv1.TabPublication, []byte, error) {
	if err := tabcreation.Validate(request.GetCreation(), request.GetTabType()); err != nil {
		return nil, nil, err
	}
	captured := proto.CloneOf(request)
	hash, err := tabcreation.Fingerprint(captured)
	if err != nil {
		return nil, nil, err
	}
	return captured, hash, nil
}

func tabPublicationRejection(reason leapmuxv1.LayoutCommandRejectionReason, message string) *leapmuxv1.PublishTabResponse {
	return &leapmuxv1.PublishTabResponse{
		Outcome: &leapmuxv1.PublishTabResponse_Rejected{
			Rejected: &leapmuxv1.RejectedTabPublication{
				Reason:  reason,
				Message: message,
			},
		},
	}
}

func decodePublishTabResponse(payload []byte) (*leapmuxv1.PublishTabResponse, error) {
	var resp leapmuxv1.PublishTabResponse
	if err := proto.Unmarshal(payload, &resp); err != nil {
		return nil, fmt.Errorf("decode tab publication response: %w", err)
	}
	return &resp, nil
}

// PublishTab commits a Worker's already-persisted resource into layout_tabs
// atomically with its durable worker_tab_publications receipt, optional
// artifact_viewer_lifetimes row, and layout_event_entries fact.
//
// A refusal has a receipt also, except the one for a workspace that is archived or
// does not exist. This state can change, so the same tab ID works later.
func (e *Engine) PublishTab(ctx context.Context, owner userid.UserID, workerID string, request *leapmuxv1.TabPublication, reach PublicationReach) (*leapmuxv1.PublishTabResponse, error) {
	if workerID == "" || owner.IsZero() {
		return nil, errors.New("tab publication requires an owner and Worker")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return nil, err
	}

	const duplicateIDMessage = "A tab with this ID already exists."
	tabID := captured.GetCreation().GetTabId()

	var finalResp *leapmuxv1.PublishTabResponse

	_, err = e.runUserLayoutTx(ctx, owner, func(tx store.Store, now time.Time, _ uint64, nextRev uint64) (layoutTxResult, error) {
		finalResp = nil

		// Permanent native lineage reservation blocks ordinary reuse forever.
		if _, err := tx.Layout().GetNativeAgentLineage(ctx, owner, tabID); err == nil {
			finalResp = tabPublicationRejection(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, duplicateIDMessage)
			return layoutTxResult{}, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		// Idempotent replay check against worker_tab_publications.
		previous, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, tabID)
		if err == nil {
			if previous.WorkerID != workerID {
				finalResp = tabPublicationRejection(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, duplicateIDMessage)
				return layoutTxResult{}, nil
			}
			if !bytes.Equal(hash, previous.RequestHash) {
				return layoutTxResult{}, ErrTabPublicationConflict
			}
			resp, decErr := decodePublishTabResponse(previous.ResponsePayload)
			if decErr != nil {
				return layoutTxResult{}, decErr
			}
			finalResp = resp
			return layoutTxResult{}, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		reject := func(reason leapmuxv1.LayoutCommandRejectionReason, message string) (layoutTxResult, error) {
			finalResp = tabPublicationRejection(reason, message)
			return layoutTxResult{}, nil
		}
		rejectAndStore := func(reason leapmuxv1.LayoutCommandRejectionReason, message string) (layoutTxResult, error) {
			resp := tabPublicationRejection(reason, message)
			payload, mErr := proto.Marshal(resp)
			if mErr != nil {
				return layoutTxResult{}, fmt.Errorf("encode rejected tab publication: %w", mErr)
			}
			if err := tx.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
				UserID: owner, WorkerID: workerID, TabID: tabID,
				RequestHash: hash, ResponsePayload: payload,
			}); err != nil {
				return layoutTxResult{}, err
			}
			finalResp = resp
			return layoutTxResult{}, nil
		}

		if _, err := tx.Layout().GetTab(ctx, owner, tabID); err == nil {
			return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, duplicateIDMessage)
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		// Never resurrect a previously reserved artifact viewer ID (for any tab type).
		if _, err := tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID); err == nil {
			return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "The Hub rejected the tab placement.")
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		// Check worker authorization.
		if e.authChecker != nil {
			allowed, err := e.authChecker.CanUseWorker(ctx, tx, workerID, owner.String())
			if err != nil {
				return layoutTxResult{}, err
			}
			if !allowed {
				return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, "The Hub rejected the tab placement.")
			}
		}

		placement := captured.GetCreation().GetPlacement()
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, placement.GetWorkspaceId())
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID))) {
			return reject(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNKNOWN_WORKSPACE, "The workspace no longer exists.")
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		// Without this check, the program of the tab would start by itself when the
		// workspace returns, perhaps days later.
		archived, err := workspaceArchived(ctx, tx, owner, ws.ID)
		if err != nil {
			return layoutTxResult{}, err
		}
		if archived {
			return reject(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, "The workspace is archived. Unarchive it first.")
		}

		parentID := placement.GetParentTabId()
		if parentID != "" {
			allowed, err := e.canPublishChild(ctx, tx, owner, workerID, placement, reach)
			if err != nil {
				return layoutTxResult{}, err
			}
			if captured.GetInitiatingAuthority() == nil || !allowed {
				return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, "The parent tab is unavailable. Choose another parent or open at the top level.")
			}
		}

		pres, err := extractCreationPresentation(captured.GetCreation().GetPresentation())
		if err != nil {
			return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, err.Error())
		}

		resolved, err := resolveCreationPlacement(ctx, tx, owner, ws, placement)
		if err != nil {
			return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, err.Error())
		}

		if err := applySiblingPositionUpdates(ctx, tx, owner, ws.ID, resolved.tileID, resolved.positionUpdates, nextRev); err != nil {
			return layoutTxResult{}, err
		}

		attentionMode := store.NormalizeTabAttentionMode(captured.GetCreation().GetAttentionMode())

		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID:           owner,
			TabID:            tabID,
			WorkspaceID:      ws.ID,
			TileID:           resolved.tileID,
			TabType:          captured.GetTabType(),
			WorkerID:         workerID,
			Position:         resolved.position,
			ParentTabID:      parentID,
			ParentRev:        0,
			UpdatedRev:       nextRev,
			DisplayMode:      pres.displayMode,
			FileViewMode:     pres.fileViewMode,
			FileDiffBase:     pres.fileDiffBase,
			ArtifactViewMode: pres.artifactViewMode,
			AttentionMode:    attentionMode,
		}); err != nil {
			return layoutTxResult{}, err
		}

		if tabcreation.IsArtifactViewerTabType(captured.GetTabType()) {
			if err := tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
				TabID:       tabID,
				WorkerID:    workerID,
				WorkspaceID: ws.ID,
			}); err != nil {
				return layoutTxResult{}, err
			}
		}

		tabIdent := &leapmuxv1.TabIdent{TabType: captured.GetTabType(), TabId: tabID}
		published := &leapmuxv1.PublishedTab{
			Tab:           tabIdent,
			WorkspaceId:   ws.ID,
			TileId:        resolved.tileID,
			Position:      resolved.position,
			ParentTabId:   parentID,
			AttentionMode: attentionMode,
		}
		resp := &leapmuxv1.PublishTabResponse{
			Outcome: &leapmuxv1.PublishTabResponse_Published{Published: published},
		}
		payload, err := proto.Marshal(resp)
		if err != nil {
			return layoutTxResult{}, fmt.Errorf("encode published tab response: %w", err)
		}
		if err := tx.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
			UserID: owner, WorkerID: workerID, TabID: tabID,
			RequestHash: hash, ResponsePayload: payload,
		}); err != nil {
			return layoutTxResult{}, err
		}

		facts, err := MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{
			TabOpenedFact(store.LayoutTab{
				TabID:       tabID,
				WorkspaceID: ws.ID,
				TileID:      resolved.tileID,
				TabType:     captured.GetTabType(),
				WorkerID:    workerID,
			}),
		})
		if err != nil {
			return layoutTxResult{}, err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), facts, ""); err != nil {
			return layoutTxResult{}, err
		}

		finalResp = resp
		return layoutTxResult{domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal}, nil
	})
	if err != nil {
		return nil, err
	}
	return finalResp, nil
}

func (e *Engine) canPublishChild(ctx context.Context, tx store.Store, owner userid.UserID, workerID string, placement *leapmuxv1.TabPlacement, reach PublicationReach) (bool, error) {
	if reach == nil {
		return false, nil
	}
	parent, err := tx.Layout().GetTab(ctx, owner, placement.GetParentTabId())
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !CanParentTab(*parent) || parent.WorkspaceID != placement.GetWorkspaceId() || parent.WorkerID == "" {
		return false, nil
	}
	allowed, err := reach(ctx, tx, workerID, parent.WorkerID)
	if err != nil || !allowed {
		return allowed, err
	}
	if e.authChecker == nil {
		return true, nil
	}
	return e.authChecker.CanUseWorker(ctx, tx, parent.WorkerID, owner.String())
}

func extractCreationPresentation(pres *leapmuxv1.TabPresentation) (tabPresentationFields, error) {
	if pres == nil {
		return tabPresentationFields{}, nil
	}
	return normalizeTabPresentation(
		tabPresentationFields{},
		pres.DisplayMode,
		pres.FileViewMode,
		pres.FileDiffBase,
		pres.ArtifactViewMode,
	)
}

func applySiblingPositionUpdates(
	ctx context.Context,
	tx store.Store,
	owner userid.UserID,
	workspaceID, tileID string,
	updates []siblingPositionUpdate,
	updatedRev uint64,
) error {
	for _, upd := range updates {
		if err := tx.Layout().RepointTabsTile(ctx, store.RepointTabTileParams{
			UserID:      owner,
			TabID:       upd.tabID,
			WorkspaceID: workspaceID,
			TileID:      tileID,
			Position:    upd.position,
			UpdatedRev:  updatedRev,
		}); err != nil {
			return err
		}
	}
	return nil
}

type siblingPositionUpdate struct {
	tabID    string
	position string
}

type resolvedCreationPlacement struct {
	tileID          string
	position        string
	positionUpdates []siblingPositionUpdate
}

func resolveCreationPlacement(ctx context.Context, tx store.Store, owner userid.UserID, ws *store.Workspace, placement *leapmuxv1.TabPlacement) (resolvedCreationPlacement, error) {
	var result resolvedCreationPlacement
	nodes, err := tx.Layout().ListNodesByWorkspace(ctx, owner, ws.ID)
	if err != nil {
		return result, err
	}
	nodesByID := NodesByID(nodes)
	children := BuildChildrenIndex(nodes)

	tileID := placement.GetTileId()
	if placement.GetFirstLeaf() != nil {
		tileID = FirstLiveLeaf(nodesByID, children, ws.RootNodeID)
	}
	tileNode, ok := nodesByID[tileID]
	if tileID == "" || !ok || tileNode.Kind != leapmuxv1.NodeKind_NODE_KIND_LEAF {
		return result, errors.New("the destination tile is no longer available in this workspace")
	}
	result.tileID = tileID

	// The query lists the pinned tabs first, and each partition by position.
	tabs, err := tx.Layout().ListTabsByTile(ctx, owner, tileID)
	if err != nil {
		return result, err
	}
	index := 0
	switch placement.GetInsertion() {
	case leapmuxv1.TabInsertion_TAB_INSERTION_FIRST:
	case leapmuxv1.TabInsertion_TAB_INSERTION_LAST:
		index = len(tabs)
	case leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER:
		index = slices.IndexFunc(tabs, func(tab store.LayoutTab) bool {
			return tab.TabID == placement.GetRelativeTabId()
		})
		if index < 0 {
			return result, errors.New("the reference tab is no longer on the destination tile")
		}
		if placement.GetInsertion() == leapmuxv1.TabInsertion_TAB_INSERTION_AFTER {
			index++
		}
	default:
		return result, fmt.Errorf("unsupported tab insertion %s", placement.GetInsertion())
	}

	// A new tab is unpinned, so a place inside the pinned partition becomes the
	// first unpinned place.
	pinnedCount := 0
	for pinnedCount < len(tabs) && tabs[pinnedCount].Pinned {
		pinnedCount++
	}
	siblings := tabs[pinnedCount:]
	index = max(index-pinnedCount, 0)

	positions := make([]string, len(siblings))
	for i, tab := range siblings {
		positions[i] = tab.Position
	}
	position, respaced, err := lexorank.InsertAt(positions, index)
	if err != nil {
		return result, err
	}
	result.position = position
	for i, rank := range respaced {
		if rank == positions[i] {
			continue
		}
		result.positionUpdates = append(result.positionUpdates, siblingPositionUpdate{
			tabID:    siblings[i].TabID,
			position: rank,
		})
	}
	return result, nil
}

// CancelTabPublication fences an unpublished tab, or retires a hosted one in one
// SQL transaction. LOST_RESOURCE retires a pinned tab also, because its Worker does
// not have the resource any more. CLOSED_BY_WORKER keeps a pinned tab.
func (e *Engine) CancelTabPublication(ctx context.Context, owner userid.UserID, workerID string, request *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
	if workerID == "" || owner.IsZero() {
		return 0, errors.New("tab cancellation requires an owner and Worker")
	}
	switch mode {
	case leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY,
		leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT,
		leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE,
		leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_CLOSED_BY_WORKER:
	default:
		return 0, errors.New("tab cancellation requires a valid mode")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return 0, err
	}

	tabID := captured.GetCreation().GetTabId()
	var outcome leapmuxv1.TabPublicationCancellationOutcome

	_, err = e.runUserLayoutTx(ctx, owner, func(tx store.Store, now time.Time, _ uint64, nextRev uint64) (layoutTxResult, error) {
		outcome = 0

		previous, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			if mode == leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT {
				return layoutTxResult{}, ErrNotFound
			}
			if _, err := tx.Layout().GetTab(ctx, owner, tabID); err == nil {
				return layoutTxResult{}, ErrTabPublicationConflict
			} else if !errors.Is(err, store.ErrNotFound) {
				return layoutTxResult{}, err
			}
			if _, err := tx.Layout().GetNativeAgentLineage(ctx, owner, tabID); err == nil {
				return layoutTxResult{}, ErrTabPublicationConflict
			} else if !errors.Is(err, store.ErrNotFound) {
				return layoutTxResult{}, err
			}
			rejected := tabPublicationRejection(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "Tab creation was canceled.")
			payload, mErr := proto.Marshal(rejected)
			if mErr != nil {
				return layoutTxResult{}, mErr
			}
			if err := tx.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
				UserID: owner, WorkerID: workerID, TabID: tabID,
				RequestHash: hash, ResponsePayload: payload,
			}); err != nil {
				return layoutTxResult{}, err
			}
			outcome = cancelAdmitted
			return layoutTxResult{}, nil
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		if previous.WorkerID != workerID || !bytes.Equal(previous.RequestHash, hash) {
			return layoutTxResult{}, ErrTabPublicationConflict
		}
		prevResp, err := decodePublishTabResponse(previous.ResponsePayload)
		if err != nil {
			return layoutTxResult{}, err
		}
		if prevResp.GetRejected() != nil {
			if mode == leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT {
				return layoutTxResult{}, ErrNotFound
			}
			outcome = cancelAdmitted
			return layoutTxResult{}, nil
		}
		published := prevResp.GetPublished().GetTab()
		if published.GetTabId() != tabID || published.GetTabType() != captured.GetTabType() {
			return layoutTxResult{}, errors.New("the stored publication does not match its creation")
		}
		artifact := tabcreation.IsArtifactViewerTabType(captured.GetTabType())

		current, err := tx.Layout().GetTab(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			// Already retired from layout_tabs.
			if artifact {
				if err := revokeArtifactViewerInTx(ctx, tx, owner, workerID, tabID); err != nil {
					return layoutTxResult{}, err
				}
			}
			outcome = cancelAdmitted
			return layoutTxResult{}, nil
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		if !IsOrdinaryTab(*current) || current.TabType != published.GetTabType() || current.WorkerID != workerID {
			if artifact {
				return layoutTxResult{}, ErrArtifactViewerDenied
			}
			return layoutTxResult{}, errors.New("the publication no longer owns this tab")
		}
		switch mode {
		case leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE:
		case leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_CLOSED_BY_WORKER:
			blockers, err := pinnedCloseBlockers(ctx, tx, owner, []store.LayoutTab{*current})
			if err != nil {
				return layoutTxResult{}, err
			}
			if len(blockers) > 0 {
				outcome = cancelPinned
				return layoutTxResult{}, nil
			}
		default:
			outcome = cancelHosted
			return layoutTxResult{}, nil
		}

		// Lock workspace (+ artifact viewer), retire tab and any same-worker native
		// views, detach surviving ordinary children across all Workers.
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, current.WorkspaceID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}
		if artifact {
			viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && viewer.WorkerID != workerID) {
				return layoutTxResult{}, ErrArtifactViewerDenied
			}
			if err != nil {
				return layoutTxResult{}, err
			}
			if !viewer.Revoked {
				if ws == nil || ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID) {
					return layoutTxResult{}, ErrArtifactViewerDenied
				}
				if err := tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID); err != nil {
					return layoutTxResult{}, err
				}
			}
		}

		stale := map[string]store.LayoutTab{tabID: *current}
		if err := retireTabsInTx(ctx, tx, owner, workerID, stale, nextRev, now.UnixMilli()); err != nil {
			return layoutTxResult{}, err
		}
		outcome = cancelAdmitted
		return layoutTxResult{domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal}, nil
	})
	if err != nil {
		return 0, err
	}
	return outcome, nil
}

// ResolveTabPublication reads current hosting state for an existing publication
// receipt without modifying layout or receipts.
func (e *Engine) ResolveTabPublication(ctx context.Context, owner userid.UserID, workerID string, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
	if workerID == "" || owner.IsZero() {
		return nil, errors.New("tab resolution requires an owner and Worker")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return nil, err
	}
	tabID := captured.GetCreation().GetTabId()

	var response *leapmuxv1.ResolveTabPublicationResponse
	err = e.store.RunInTransaction(ctx, func(tx store.Store) error {
		pub, err := tx.WorkerTabPublications().Get(ctx, store.WorkerTabPublicationKey{
			UserID:   owner,
			WorkerID: workerID,
			TabID:    tabID,
		})
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(pub.RequestHash, hash) {
			return errors.New("the tab ID belongs to a different creation request")
		}
		receiptResp, err := decodePublishTabResponse(pub.ResponsePayload)
		if err != nil {
			return err
		}
		resp := &leapmuxv1.ResolveTabPublicationResponse{
			Receipt:  receiptResp,
			Presence: leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_ABSENT,
		}
		if receiptResp.GetPublished() == nil {
			response = resp
			return nil
		}
		tab, err := tx.Layout().GetTab(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			response = resp
			return nil
		}
		if err != nil {
			return err
		}
		if tab.WorkerID != workerID || tab.TabType != captured.GetTabType() {
			resp.Presence = leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_REASSIGNED
			response = resp
			return nil
		}
		owned, err := tx.Layout().GetOwnedTabState(ctx, owner, workerID, tabID)
		if errors.Is(err, store.ErrNotFound) {
			response = resp
			return nil
		}
		if err != nil {
			return err
		}
		switch owned.ArchiveState {
		case leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
			leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED:
		default:
			return errors.New("the hosted tab has no valid archive state")
		}
		resp.Presence = leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED
		resp.ArchiveState = owned.ArchiveState
		response = resp
		return nil
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

// CheckTabRetirement returns only published identities that belong to
// (owner, workerID) and have no live row in layout_tabs.
func (e *Engine) CheckTabRetirement(ctx context.Context, owner userid.UserID, workerID string, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
	if workerID == "" || owner.IsZero() {
		return nil, errors.New("tab retirement requires an owner and Worker")
	}
	if len(tabs) == 0 {
		return nil, nil
	}
	type tabKey struct {
		tabType leapmuxv1.TabType
		tabID   string
	}
	uniqueTabs := make([]*leapmuxv1.TabIdent, 0, len(tabs))
	seenTab := make(map[tabKey]struct{}, len(tabs))
	uniqueIDs := make([]string, 0, len(tabs))
	seenID := make(map[string]struct{}, len(tabs))
	for _, tab := range tabs {
		tid := tab.GetTabId()
		if tid == "" {
			continue
		}
		k := tabKey{tabType: tab.GetTabType(), tabID: tid}
		if _, dup := seenTab[k]; dup {
			continue
		}
		seenTab[k] = struct{}{}
		uniqueTabs = append(uniqueTabs, tab)
		if _, dup := seenID[tid]; !dup {
			seenID[tid] = struct{}{}
			uniqueIDs = append(uniqueIDs, tid)
		}
	}
	if len(uniqueIDs) == 0 {
		return nil, nil
	}

	var retired []*leapmuxv1.TabIdent
	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		receipts, err := tx.WorkerTabPublications().ListByTabIDs(ctx, owner, uniqueIDs)
		if err != nil {
			return err
		}
		matchedTabs := make([]*leapmuxv1.TabIdent, 0, len(uniqueTabs))
		matchedIDs := make([]string, 0, len(uniqueTabs))
		matchedSeen := make(map[string]struct{}, len(uniqueTabs))
		for _, tab := range uniqueTabs {
			pub := receipts[tab.GetTabId()]
			if pub == nil || pub.WorkerID != workerID {
				continue
			}
			resp, err := decodePublishTabResponse(pub.ResponsePayload)
			if err != nil {
				return err
			}
			if !proto.Equal(tab, resp.GetPublished().GetTab()) {
				continue
			}
			matchedTabs = append(matchedTabs, tab)
			if _, dup := matchedSeen[tab.GetTabId()]; !dup {
				matchedSeen[tab.GetTabId()] = struct{}{}
				matchedIDs = append(matchedIDs, tab.GetTabId())
			}
		}
		if len(matchedIDs) == 0 {
			retired = nil
			return nil
		}
		liveRows, err := tx.Layout().ListTabsByIDs(ctx, owner, matchedIDs)
		if err != nil {
			return err
		}
		liveSet := make(map[string]struct{}, len(liveRows))
		for _, r := range liveRows {
			liveSet[r.TabID] = struct{}{}
		}
		out := make([]*leapmuxv1.TabIdent, 0, len(matchedTabs))
		for _, tab := range matchedTabs {
			if _, alive := liveSet[tab.GetTabId()]; !alive {
				out = append(out, proto.CloneOf(tab))
			}
		}
		retired = out
		return nil
	})
	if err != nil {
		return nil, err
	}
	return retired, nil
}

// PlaceNativeAgentTab admits a verified native subagent transcript under its
// live ordinary root agent, preserving permanent lineage rows in
// native_agent_tab_lineages.
func (e *Engine) PlaceNativeAgentTab(ctx context.Context, owner userid.UserID, workerID string, request *leapmuxv1.PlaceNativeAgentTabRequest, reach PublicationReach) (*leapmuxv1.PublishedTab, error) {
	creation := request.GetCreation()
	agentType := leapmuxv1.TabType_TAB_TYPE_AGENT
	if err := tabcreation.Validate(creation, agentType); err != nil {
		return nil, err
	}
	rootID := request.GetRootAgentId()
	tabID := creation.GetTabId()
	if workerID == "" || owner.IsZero() || rootID == "" || rootID == tabID ||
		creation.GetPlacement().GetParentTabId() != "" || reach == nil || request.GetInitiatingAuthority() == nil {
		return nil, errors.New("the native transcript placement is invalid")
	}

	var result *leapmuxv1.PublishedTab

	_, err := e.runUserLayoutTx(ctx, owner, func(tx store.Store, now time.Time, _ uint64, nextRev uint64) (layoutTxResult, error) {
		result = nil

		root, err := tx.Layout().GetTab(ctx, owner, rootID)
		if errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, errors.New("the transcript's root agent is unavailable")
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		if !IsOrdinaryTab(*root) || root.TabType != agentType || root.WorkerID != workerID {
			return layoutTxResult{}, errors.New("the transcript's root agent is unavailable")
		}
		allowed, err := reach(ctx, tx, workerID)
		if err != nil {
			return layoutTxResult{}, err
		}
		if !allowed {
			return layoutTxResult{}, errors.New("the transcript's root agent is unavailable")
		}
		if e.authChecker != nil {
			canUse, err := e.authChecker.CanUseWorker(ctx, tx, workerID, owner.String())
			if err != nil {
				return layoutTxResult{}, err
			}
			if !canUse {
				return layoutTxResult{}, errors.New("the transcript's root agent is unavailable")
			}
		}

		// Refuse reuse of an ordinary publication ID or artifact viewer ID.
		if _, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, tabID); err == nil {
			return layoutTxResult{}, errors.New("the transcript ID is already in use")
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}
		if _, err := tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID); err == nil {
			return layoutTxResult{}, errors.New("the transcript ID is already in use")
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		// Permanent native lineage reservation must match (workerID, rootID).
		if lineage, err := tx.Layout().GetNativeAgentLineage(ctx, owner, tabID); err == nil {
			if lineage.WorkerID != workerID || lineage.RootAgentID != rootID {
				return layoutTxResult{}, errors.New("the transcript ID is already in use")
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		tabIdent := &leapmuxv1.TabIdent{TabId: tabID, TabType: agentType}
		if existing, err := tx.Layout().GetTab(ctx, owner, tabID); err == nil {
			if existing.TabType != agentType || existing.NativeRootAgentID != rootID || existing.WorkerID != workerID {
				return layoutTxResult{}, errors.New("the transcript ID is already in use")
			}
			result = &leapmuxv1.PublishedTab{
				Tab:           tabIdent,
				WorkspaceId:   existing.WorkspaceID,
				TileId:        existing.TileID,
				Position:      existing.Position,
				AttentionMode: existing.AttentionMode,
			}
			return layoutTxResult{}, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		placement := creation.GetPlacement()
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, placement.GetWorkspaceId())
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID))) {
			return layoutTxResult{}, errors.New("the destination workspace no longer exists")
		}
		if err != nil {
			return layoutTxResult{}, err
		}

		resolved, err := resolveCreationPlacement(ctx, tx, owner, ws, placement)
		if err != nil {
			return layoutTxResult{}, err
		}

		if err := applySiblingPositionUpdates(ctx, tx, owner, ws.ID, resolved.tileID, resolved.positionUpdates, nextRev); err != nil {
			return layoutTxResult{}, err
		}

		if err := tx.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID:      owner,
			TabID:       tabID,
			WorkerID:    workerID,
			RootAgentID: rootID,
		}); err != nil {
			return layoutTxResult{}, err
		}
		attentionMode := store.NormalizeTabAttentionMode(creation.GetAttentionMode())
		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID:        owner,
			TabID:         tabID,
			WorkspaceID:   ws.ID,
			TileID:        resolved.tileID,
			TabType:       agentType,
			WorkerID:      workerID,
			Position:      resolved.position,
			ParentTabID:   "",
			ParentRev:     0,
			UpdatedRev:    nextRev,
			AttentionMode: attentionMode,
		}); err != nil {
			return layoutTxResult{}, err
		}

		facts, err := MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{
			TabOpenedFact(store.LayoutTab{
				TabID:       tabID,
				WorkspaceID: ws.ID,
				TileID:      resolved.tileID,
				TabType:     agentType,
				WorkerID:    workerID,
			}),
		})
		if err != nil {
			return layoutTxResult{}, err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), facts, ""); err != nil {
			return layoutTxResult{}, err
		}

		result = &leapmuxv1.PublishedTab{
			Tab:           tabIdent,
			WorkspaceId:   ws.ID,
			TileId:        resolved.tileID,
			Position:      resolved.position,
			AttentionMode: attentionMode,
		}
		return layoutTxResult{domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal}, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// RetireNativeAgentTabs removes live native subagent layout_tabs rows for an
// exact retired ordinary root while preserving native_agent_tab_lineages.
//
// It removes a pinned view also. The root is already closed, so no agent can serve
// the view, and a refusal would make the Worker retry without end. A close of the
// root refuses while it has a pinned view, so this case needs another cause: the
// user deleted the workspace of the root, or pinned the view after the root closed.
func (e *Engine) RetireNativeAgentTabs(ctx context.Context, owner userid.UserID, workerID string, root *leapmuxv1.TabIdent) error {
	if owner.IsZero() || workerID == "" || root.GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT || root.GetTabId() == "" {
		return errors.New("native tab retirement requires an ordinary root identity")
	}

	_, err := e.runUserLayoutTx(ctx, owner, func(tx store.Store, now time.Time, _ uint64, _ uint64) (layoutTxResult, error) {
		pub, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, root.GetTabId())
		if errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, ErrNotFound
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		pubResp, err := decodePublishTabResponse(pub.ResponsePayload)
		if err != nil {
			return layoutTxResult{}, err
		}
		if pub.WorkerID != workerID || !proto.Equal(root, pubResp.GetPublished().GetTab()) {
			return layoutTxResult{}, errors.New("the ordinary root has no retirement proof")
		}
		if _, err := tx.Layout().GetTab(ctx, owner, root.GetTabId()); err == nil {
			return layoutTxResult{}, errors.New("the ordinary root has no retirement proof")
		} else if !errors.Is(err, store.ErrNotFound) {
			return layoutTxResult{}, err
		}

		views, err := tx.Layout().ListNativeViewsByRoots(ctx, owner, workerID, []string{root.GetTabId()})
		if err != nil {
			return layoutTxResult{}, err
		}
		if len(views) == 0 {
			return layoutTxResult{}, nil
		}
		deleteIDs := make([]string, 0, len(views))
		facts := make([]*leapmuxv1.LayoutEventFact, 0, len(views))
		for _, view := range views {
			deleteIDs = append(deleteIDs, view.TabID)
			facts = append(facts, TabClosedFact(view))
		}
		// Delete ONLY from layout_tabs; NEVER delete native_agent_tab_lineages.
		if err := tx.Layout().DeleteTabsByIDs(ctx, owner, deleteIDs); err != nil {
			return layoutTxResult{}, err
		}
		payloads, err := MarshalLayoutFacts(facts)
		if err != nil {
			return layoutTxResult{}, err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), payloads, ""); err != nil {
			return layoutTxResult{}, err
		}
		return layoutTxResult{domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal}, nil
	})
	return err
}

// CheckPinRetirement expires overdue pin reservations and returns the subset of
// ids absent from both live reservations and workspace_checkout_pins.
func (e *Engine) CheckPinRetirement(ctx context.Context, owner userid.UserID, workerID string, ids []string) ([]string, error) {
	if owner.IsZero() || workerID == "" || len(ids) == 0 {
		return nil, nil
	}
	var retired []string
	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		cutoff := e.clock().UnixMilli()
		ws := tx.Workspaces()
		// Commit expiration for the queried pins before issuing proof so clock
		// rollback cannot revive an expired reservation. Scoping the delete to
		// (owner, workerID, ids) keeps the request transaction bounded to this
		// batch rather than sweeping unrelated users' reservations.
		if _, err := ws.ExpirePinReservationsByIDs(ctx, owner, workerID, ids, cutoff); err != nil {
			return err
		}
		liveRes, err := ws.LivePinReservations(ctx, owner, workerID, ids, cutoff)
		if err != nil {
			return err
		}
		livePins, err := tx.Layout().ListCheckoutPinsByWorkerAndIDs(ctx, owner, workerID, ids)
		if err != nil {
			return err
		}
		active := make(map[string]bool, len(liveRes)+len(livePins))
		for _, pid := range liveRes {
			active[pid] = true
		}
		for _, pin := range livePins {
			active[pin.PinID] = true
		}
		out := make([]string, 0, len(ids))
		for _, pid := range ids {
			if !active[pid] {
				out = append(out, pid)
			}
		}
		retired = out
		return nil
	})
	if err != nil {
		return nil, err
	}
	return retired, nil
}

// CloseArtifactViewer revokes an artifact viewer lifetime and removes its live
// layout_tabs row (if still present) in one SQL transaction.
func (e *Engine) CloseArtifactViewer(ctx context.Context, owner userid.UserID, workerID, tabID string) error {
	if owner.IsZero() || workerID == "" || tabID == "" {
		return ErrArtifactViewerDenied
	}

	_, err := e.runUserLayoutTx(ctx, owner, func(tx store.Store, now time.Time, _ uint64, _ uint64) (layoutTxResult, error) {
		tab, err := tx.Layout().GetTab(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			// Receipt-only close (tab already removed by inventory or earlier close).
			if err := revokeArtifactViewerInTx(ctx, tx, owner, workerID, tabID); err != nil {
				return layoutTxResult{}, err
			}
			return layoutTxResult{nudgedWorkers: []string{workerID}}, nil
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		if !tabcreation.IsArtifactViewerTabType(tab.TabType) || tab.WorkerID != workerID {
			return layoutTxResult{}, ErrArtifactViewerDenied
		}

		// Lock workspace BEFORE artifact_viewer_lifetimes (strict lock order).
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, tab.WorkspaceID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID))) {
			return layoutTxResult{}, ErrArtifactViewerDenied
		}
		if err != nil {
			return layoutTxResult{}, err
		}

		viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && viewer.WorkerID != workerID) {
			return layoutTxResult{}, ErrArtifactViewerDenied
		}
		if err != nil {
			return layoutTxResult{}, err
		}
		// The archive check comes before the pin check, because nobody can unpin a tab
		// of an archived workspace.
		archived, err := workspaceArchived(ctx, tx, owner, tab.WorkspaceID)
		if err != nil {
			return layoutTxResult{}, err
		}
		if archived {
			return layoutTxResult{}, ErrWorkspaceArchived
		}
		if tab.Pinned {
			return layoutTxResult{}, ErrTabPinned
		}
		if !viewer.Revoked {
			if err := tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID); err != nil {
				return layoutTxResult{}, err
			}
		}

		if err := tx.Layout().DeleteTabsByIDs(ctx, owner, []string{tabID}); err != nil {
			return layoutTxResult{}, err
		}
		facts, err := MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{TabClosedFact(*tab)})
		if err != nil {
			return layoutTxResult{}, err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), facts, ""); err != nil {
			return layoutTxResult{}, err
		}
		return layoutTxResult{
			domains:       syncbus.DomainLayout | syncbus.DomainLayoutJournal,
			nudgedWorkers: []string{workerID},
		}, nil
	})
	return err
}

func revokeArtifactViewerInTx(ctx context.Context, tx store.Store, owner userid.UserID, workerID, tabID string) error {
	hint, err := tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if hint.WorkerID != workerID {
		return ErrArtifactViewerDenied
	}
	if hint.Revoked {
		return nil
	}
	ws, err := tx.Workspaces().LockForArtifactViewer(ctx, hint.WorkspaceID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !owner.Matches(ws.OwnerUserID)) {
		return ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrArtifactViewerDenied
	}
	if err != nil {
		return err
	}
	if viewer.WorkerID != workerID {
		return ErrArtifactViewerDenied
	}
	if viewer.Revoked {
		return nil
	}
	if ws.DeletedAt != nil {
		return ErrArtifactViewerDenied
	}
	return tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID)
}

// WorkerTabInventoryCandidate holds the admission-time identity and revision
// of one tab hosted on a connecting Worker.
type WorkerTabInventoryCandidate struct {
	TabType    leapmuxv1.TabType
	UpdatedRev uint64
}

// WorkerTabInventorySnapshot captures admission-time tab candidates before a
// Worker connection is registered. Any tab opened, moved, modified, or
// recreated after admission acquires a higher updated_rev and survives.
type WorkerTabInventorySnapshot struct {
	owner      userid.UserID
	workerID   string
	candidates map[string]WorkerTabInventoryCandidate
	// retiredReceipts holds the tab ID of each publication receipt that had no
	// live tab at admission. The Hub refuses to publish a tab ID again while its
	// receipt exists, so none of these tabs can become live before the
	// inventory ends. A publication after admission is not in the set.
	retiredReceipts map[string]struct{}
	finished        bool
}

// BeginWorkerTabInventory snapshots the current layout_tabs and the receipts of
// closed tabs for (owner, workerID) before publishing the Worker's connection.
func (e *Engine) BeginWorkerTabInventory(ctx context.Context, owner userid.UserID, workerID string) (*WorkerTabInventorySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if owner.IsZero() || workerID == "" {
		return nil, errors.New("worker inventory requires an owner and worker ID")
	}
	rows, err := e.store.Layout().ListOwnedTabsByWorker(ctx, owner, workerID)
	if err != nil {
		return nil, err
	}
	candidates := make(map[string]WorkerTabInventoryCandidate, len(rows))
	for _, r := range rows {
		candidates[r.TabID] = WorkerTabInventoryCandidate{
			TabType:    r.TabType,
			UpdatedRev: r.UpdatedRev,
		}
	}
	retired, err := e.store.WorkerTabPublications().ListRetiredTabIDs(ctx, owner, workerID)
	if err != nil {
		return nil, err
	}
	retiredReceipts := make(map[string]struct{}, len(retired))
	for _, tabID := range retired {
		retiredReceipts[tabID] = struct{}{}
	}
	return &WorkerTabInventorySnapshot{
		owner:           owner,
		workerID:        workerID,
		candidates:      candidates,
		retiredReceipts: retiredReceipts,
	}, nil
}

// RecordHostedTabs removes Worker-reported tabs from the stale candidate set,
// and keeps their receipts.
func (s *WorkerTabInventorySnapshot) RecordHostedTabs(tabs []*leapmuxv1.TabIdent) {
	for _, tab := range tabs {
		if cand, ok := s.candidates[tab.GetTabId()]; ok && cand.TabType == tab.GetTabType() {
			delete(s.candidates, tab.GetTabId())
		}
		delete(s.retiredReceipts, tab.GetTabId())
	}
}

// RecordClosingTabs keeps the receipts of the tabs whose close the Worker did
// not finish yet. It leaves these tabs in the stale candidate set, because the
// Worker does not host them any more.
func (s *WorkerTabInventorySnapshot) RecordClosingTabs(tabs []*leapmuxv1.TabIdent) {
	for _, tab := range tabs {
		delete(s.retiredReceipts, tab.GetTabId())
	}
}

// FinishWorkerTabInventory rechecks remaining candidates inside a transaction,
// retiring only tabs whose (TabType, WorkerID, UpdatedRev) still match the
// admission snapshot. Surviving ordinary children across ALL Workers are
// detached first; artifact_viewer_lifetimes are NEVER revoked here because
// inventory absence carries no close proof.
//
// It also deletes the receipts that the Worker no longer needs: those of the
// tabs that were closed at admission and that the Worker reported neither as
// hosted nor as closing. Until then a receipt proves the retirement to the
// Worker (CheckTabRetirement, RetireNativeAgentTabs) and answers a repeated
// publication (PublishTab).
func (e *Engine) FinishWorkerTabInventory(ctx context.Context, snapshot *WorkerTabInventorySnapshot) error {
	if snapshot == nil || snapshot.owner.IsZero() || snapshot.workerID == "" {
		return errors.New("worker inventory snapshot is invalid")
	}
	if snapshot.finished {
		return errors.New("worker inventory already finished")
	}
	snapshot.finished = true
	if len(snapshot.candidates) == 0 && len(snapshot.retiredReceipts) == 0 {
		return nil
	}
	finishedReceipts := slices.Sorted(maps.Keys(snapshot.retiredReceipts))

	_, err := e.runUserLayoutTx(ctx, snapshot.owner, func(tx store.Store, now time.Time, _ uint64, nextRev uint64) (layoutTxResult, error) {
		if err := tx.WorkerTabPublications().DeleteRetired(ctx, snapshot.owner, snapshot.workerID, finishedReceipts); err != nil {
			return layoutTxResult{}, err
		}
		if len(snapshot.candidates) == 0 {
			return layoutTxResult{}, nil
		}
		currentRows, err := tx.Layout().ListOwnedTabsByWorker(ctx, snapshot.owner, snapshot.workerID)
		if err != nil {
			return layoutTxResult{}, err
		}
		stale := make(map[string]store.LayoutTab)
		for _, r := range currentRows {
			cand, ok := snapshot.candidates[r.TabID]
			if ok && r.TabType == cand.TabType && r.WorkerID == snapshot.workerID && r.UpdatedRev == cand.UpdatedRev {
				stale[r.TabID] = r.LayoutTab
			}
		}
		if len(stale) == 0 {
			return layoutTxResult{}, nil
		}
		if err := retireTabsInTx(ctx, tx, snapshot.owner, snapshot.workerID, stale, nextRev, now.UnixMilli()); err != nil {
			return layoutTxResult{}, err
		}
		return layoutTxResult{domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal}, nil
	})
	return err
}

// retireTabsInTx cascades same-worker native views for any ordinary roots in
// stale, detaches ALL surviving ordinary children across every Worker, deletes
// stale rows from layout_tabs, and appends sorted TabClosedFacts.
//
// It retires a pinned tab also. A pin refuses a close command, but the Worker of a
// lost tab no longer has its resource, so the tab could never load again. A caller
// that must keep a pinned tab asks pinnedCloseBlockers first.
func retireTabsInTx(ctx context.Context, tx store.Store, owner userid.UserID, workerID string, stale map[string]store.LayoutTab, newRev uint64, observedMS int64) error {
	if len(stale) == 0 {
		return nil
	}
	ls := tx.Layout()

	views, err := ls.ListNativeViewsByRoots(ctx, owner, workerID, slices.Collect(maps.Keys(stale)))
	if err != nil {
		return err
	}
	for _, view := range views {
		stale[view.TabID] = view
	}

	staleIDs := make([]string, 0, len(stale))
	for tid := range stale {
		staleIDs = append(staleIDs, tid)
	}
	slices.Sort(staleIDs)

	// Detach ALL surviving ordinary children across every Worker BEFORE deleting.
	if _, err := ls.DetachTabsByParentIDs(ctx, store.DetachTabsByParentIDsParams{
		UserID:       owner,
		ParentTabIDs: staleIDs,
		UpdatedRev:   newRev,
	}); err != nil {
		return err
	}

	if err := ls.DeleteTabsByIDs(ctx, owner, staleIDs); err != nil {
		return err
	}

	facts := make([]*leapmuxv1.LayoutEventFact, 0, len(staleIDs))
	for _, tid := range staleIDs {
		facts = append(facts, TabClosedFact(stale[tid]))
	}
	payloads, err := MarshalLayoutFacts(facts)
	if err != nil {
		return err
	}
	return AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, observedMS, payloads, "")
}
