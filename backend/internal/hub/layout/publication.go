package layout

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// PublicationReach checks the trusted origin of a Worker tab publication.
type PublicationReach func(context.Context, store.Store, ...string) (bool, error)

const (
	cancelAdmitted = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED
	cancelHosted   = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_HOSTED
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
func (e *Engine) PublishTab(ctx context.Context, owner userid.UserID, workerID string, request *leapmuxv1.TabPublication, reach PublicationReach) (*leapmuxv1.PublishTabResponse, error) {
	if workerID == "" || owner.IsZero() {
		return nil, errors.New("tab publication requires an owner and Worker")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return nil, err
	}

	unlock := e.lockUser(owner)
	defer unlock()

	const duplicateIDMessage = "A tab with this ID already exists."
	tabID := captured.GetCreation().GetTabId()

	var (
		finalResp *leapmuxv1.PublishTabResponse
		finalRev  uint64
		mutated   bool
	)

	err = e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		newRev, err := tx.UserSync().EnsureAndBumpRev(ctx, owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}

		finalResp = nil
		finalRev = newRev
		mutated = false

		// Permanent native lineage reservation blocks ordinary reuse forever.
		if _, err := tx.Layout().GetNativeAgentLineage(ctx, owner, tabID); err == nil {
			finalResp = tabPublicationRejection(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, duplicateIDMessage)
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		// Idempotent replay check against worker_tab_publications.
		previous, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, tabID)
		if err == nil {
			if previous.WorkerID != workerID {
				finalResp = tabPublicationRejection(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, duplicateIDMessage)
				return nil
			}
			if !bytes.Equal(hash, previous.RequestHash) {
				return errors.New("the tab ID was already used by a different creation request")
			}
			resp, decErr := decodePublishTabResponse(previous.ResponsePayload)
			if decErr != nil {
				return decErr
			}
			finalResp = resp
			return nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		rejectAndStore := func(reason leapmuxv1.LayoutCommandRejectionReason, message string) error {
			resp := tabPublicationRejection(reason, message)
			payload, mErr := proto.Marshal(resp)
			if mErr != nil {
				return fmt.Errorf("encode rejected tab publication: %w", mErr)
			}
			if err := tx.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
				WorkerTabPublicationKey: store.WorkerTabPublicationKey{UserID: owner, WorkerID: workerID, TabID: tabID},
				WorkerTabPublication:    store.WorkerTabPublication{RequestHash: hash, ResponsePayload: payload},
			}); err != nil {
				return err
			}
			finalResp = resp
			return nil
		}

		if _, err := tx.Layout().GetTab(ctx, owner, tabID); err == nil {
			return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, duplicateIDMessage)
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		// Never resurrect a previously reserved artifact viewer ID (for any tab type).
		if _, err := tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID); err == nil {
			return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE, "The Hub rejected the tab placement.")
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		// Check worker authorization.
		if e.authChecker != nil {
			allowed, err := e.authChecker.CanUseWorker(ctx, tx, workerID, owner.String())
			if err != nil {
				return err
			}
			if !allowed {
				return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF, "The Hub rejected the tab placement.")
			}
		}

		placement := captured.GetCreation().GetPlacement()
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, placement.GetWorkspaceId())
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID))) {
			return rejectAndStore(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "the destination workspace no longer exists")
		}
		if err != nil {
			return err
		}

		parentID := placement.GetParentTabId()
		if parentID != "" {
			allowed, err := e.canPublishChild(ctx, tx, owner, workerID, placement, reach)
			if err != nil {
				return err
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

		for _, upd := range resolved.positionUpdates {
			if err := tx.Layout().RepointTabsTile(ctx, store.RepointTabTileParams{
				UserID:      owner,
				TabID:       upd.tabID,
				WorkspaceID: ws.ID,
				TileID:      resolved.tileID,
				Position:    upd.position,
				UpdatedRev:  newRev,
			}); err != nil {
				return err
			}
		}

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
			UpdatedRev:       newRev,
			DisplayMode:      pres.displayMode,
			FileViewMode:     pres.fileViewMode,
			FileDiffBase:     pres.fileDiffBase,
			ArtifactViewMode: pres.artifactViewMode,
		}); err != nil {
			return err
		}

		if captured.GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
			if err := tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
				TabID:       tabID,
				WorkerID:    workerID,
				WorkspaceID: ws.ID,
			}); err != nil {
				return err
			}
		}

		tabIdent := &leapmuxv1.TabIdent{TabType: captured.GetTabType(), TabId: tabID}
		published := &leapmuxv1.PublishedTab{
			Tab:         tabIdent,
			WorkspaceId: ws.ID,
			TileId:      resolved.tileID,
			Position:    resolved.position,
			ParentTabId: parentID,
		}
		resp := &leapmuxv1.PublishTabResponse{
			Outcome: &leapmuxv1.PublishTabResponse_Published{Published: published},
		}
		payload, err := proto.Marshal(resp)
		if err != nil {
			return fmt.Errorf("encode published tab response: %w", err)
		}
		if err := tx.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
			WorkerTabPublicationKey: store.WorkerTabPublicationKey{UserID: owner, WorkerID: workerID, TabID: tabID},
			WorkerTabPublication:    store.WorkerTabPublication{RequestHash: hash, ResponsePayload: payload},
		}); err != nil {
			return err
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
			return err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), facts, ""); err != nil {
			return err
		}

		finalResp = resp
		mutated = true
		return nil
	})
	if err != nil {
		return nil, err
	}

	if mutated && e.broadcaster != nil {
		e.broadcaster.Publish(owner, syncbus.Notification{
			Rev:     finalRev,
			Domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal,
		})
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

type creationPresentation struct {
	displayMode      *leapmuxv1.TabDisplayMode
	fileViewMode     *leapmuxv1.TabFileViewMode
	fileDiffBase     *string
	artifactViewMode *leapmuxv1.TabArtifactViewMode
}

func extractCreationPresentation(pres *leapmuxv1.TabPresentation) (creationPresentation, error) {
	if pres == nil {
		return creationPresentation{}, nil
	}
	var out creationPresentation
	if pres.DisplayMode != nil {
		v := *pres.DisplayMode
		if v != leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_UNSPECIFIED {
			if v < leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_RENDER || v > leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SPLIT {
				return creationPresentation{}, errors.New("invalid display_mode")
			}
			out.displayMode = &v
		}
	}
	if pres.FileViewMode != nil {
		v := *pres.FileViewMode
		if v != leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNSPECIFIED {
			if v < leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_WORKING || v > leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_SPLIT_DIFF {
				return creationPresentation{}, errors.New("invalid file_view_mode")
			}
			out.fileViewMode = &v
		}
	}
	if pres.ArtifactViewMode != nil {
		v := *pres.ArtifactViewMode
		if v != leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_UNSPECIFIED {
			if v < leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_PREVIEW || v > leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_COMPARE {
				return creationPresentation{}, errors.New("invalid artifact_view_mode")
			}
			out.artifactViewMode = &v
		}
	}
	if pres.FileDiffBase != nil {
		v := *pres.FileDiffBase
		if strings.ContainsRune(v, '\x00') {
			return creationPresentation{}, errors.New("invalid file_diff_base")
		}
		if v != "" {
			out.fileDiffBase = &v
		}
	}
	return out, nil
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

	siblings, err := tx.Layout().ListTabsByTile(ctx, owner, tileID)
	if err != nil {
		return result, err
	}
	slices.SortFunc(siblings, func(a, b store.LayoutTab) int {
		if c := strings.Compare(a.Position, b.Position); c != 0 {
			return c
		}
		return strings.Compare(a.TabID, b.TabID)
	})

	index := 0
	switch placement.GetInsertion() {
	case leapmuxv1.TabInsertion_TAB_INSERTION_FIRST:
	case leapmuxv1.TabInsertion_TAB_INSERTION_LAST:
		index = len(siblings)
	case leapmuxv1.TabInsertion_TAB_INSERTION_BEFORE, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER:
		index = -1
		for i, tab := range siblings {
			if tab.TabID == placement.GetRelativeTabId() {
				index = i
				break
			}
		}
		if index < 0 {
			return result, errors.New("the reference tab is no longer on the destination tile")
		}
		if placement.GetInsertion() == leapmuxv1.TabInsertion_TAB_INSERTION_AFTER {
			index++
		}
	default:
		return result, fmt.Errorf("unsupported tab insertion %s", placement.GetInsertion())
	}

	lower, upper := "", ""
	if index > 0 {
		lower = siblings[index-1].Position
	}
	if index < len(siblings) {
		upper = siblings[index].Position
	}
	candidate := lexorank.Mid(lower, upper)
	if (index == 0 || candidate > lower) && (index == len(siblings) || candidate < upper) && validCreationRank(candidate) {
		result.position = candidate
		return result, nil
	}

	ranks, err := spacedCreationRanks(len(siblings) + 1)
	if err != nil {
		return result, err
	}
	result.position = ranks[index]
	for i, tab := range siblings {
		rankIndex := i
		if i >= index {
			rankIndex++
		}
		rank := ranks[rankIndex]
		if rank == tab.Position {
			continue
		}
		result.positionUpdates = append(result.positionUpdates, siblingPositionUpdate{
			tabID:    tab.TabID,
			position: rank,
		})
	}
	return result, nil
}

func validCreationRank(rank string) bool {
	if rank == "" {
		return false
	}
	for _, ch := range []byte(rank) {
		if ch < 'a' || ch > 'z' {
			return false
		}
	}
	return true
}

func spacedCreationRanks(count int) ([]string, error) {
	if count <= 0 {
		return nil, errors.New("a positive tab count is required")
	}
	width, capacity := 1, uint64(26)
	denominator := uint64(count) + 1
	for capacity/denominator < 2 {
		if capacity > math.MaxUint64/26 {
			return nil, errors.New("too many tabs to normalize their positions")
		}
		capacity *= 26
		width++
	}
	step := capacity / denominator
	ranks := make([]string, count)
	for i := range ranks {
		value := uint64(i+1) * step
		rank := make([]byte, width+1)
		rank[width] = 'n'
		for digit := width - 1; digit >= 0; digit-- {
			rank[digit] = 'a' + byte(value%26)
			value /= 26
		}
		ranks[i] = string(rank)
	}
	return ranks, nil
}

// CancelTabPublication fences an unpublished tab or retires a lost resource in
// one SQL transaction.
func (e *Engine) CancelTabPublication(ctx context.Context, owner userid.UserID, workerID string, request *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
	if workerID == "" || owner.IsZero() {
		return 0, errors.New("tab cancellation requires an owner and Worker")
	}
	switch mode {
	case leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY,
		leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT,
		leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE:
	default:
		return 0, errors.New("tab cancellation requires a valid mode")
	}
	captured, hash, err := captureTabPublication(request)
	if err != nil {
		return 0, err
	}

	unlock := e.lockUser(owner)
	defer unlock()

	tabID := captured.GetCreation().GetTabId()
	var (
		outcome  leapmuxv1.TabPublicationCancellationOutcome
		finalRev uint64
		mutated  bool
	)

	err = e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		newRev, err := tx.UserSync().EnsureAndBumpRev(ctx, owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}

		outcome = 0
		finalRev = newRev
		mutated = false

		previous, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			if mode == leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT {
				return ErrNotFound
			}
			if _, err := tx.Layout().GetTab(ctx, owner, tabID); err == nil {
				return ErrTabPublicationConflict
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if _, err := tx.Layout().GetNativeAgentLineage(ctx, owner, tabID); err == nil {
				return ErrTabPublicationConflict
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			rejected := tabPublicationRejection(leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, "Tab creation was canceled.")
			payload, mErr := proto.Marshal(rejected)
			if mErr != nil {
				return mErr
			}
			if err := tx.WorkerTabPublications().Insert(ctx, store.InsertWorkerTabPublicationParams{
				WorkerTabPublicationKey: store.WorkerTabPublicationKey{UserID: owner, WorkerID: workerID, TabID: tabID},
				WorkerTabPublication:    store.WorkerTabPublication{RequestHash: hash, ResponsePayload: payload},
			}); err != nil {
				return err
			}
			outcome = cancelAdmitted
			return nil
		}
		if err != nil {
			return err
		}
		if previous.WorkerID != workerID || !bytes.Equal(previous.RequestHash, hash) {
			return ErrTabPublicationConflict
		}
		prevResp, err := decodePublishTabResponse(previous.ResponsePayload)
		if err != nil {
			return err
		}
		if prevResp.GetRejected() != nil {
			if mode == leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_RETIRED_BY_LAYOUT {
				return ErrNotFound
			}
			outcome = cancelAdmitted
			return nil
		}
		published := prevResp.GetPublished().GetTab()
		if published.GetTabId() != tabID || published.GetTabType() != captured.GetTabType() {
			return errors.New("the stored publication does not match its creation")
		}
		artifact := captured.GetTabType() == leapmuxv1.TabType_TAB_TYPE_ARTIFACT

		current, err := tx.Layout().GetTab(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			// Already retired from layout_tabs.
			if artifact {
				if err := revokeArtifactViewerInTx(ctx, tx, owner, workerID, tabID); err != nil {
					return err
				}
			}
			outcome = cancelAdmitted
			return nil
		}
		if err != nil {
			return err
		}
		if !IsOrdinaryTab(*current) || current.TabType != published.GetTabType() || current.WorkerID != workerID {
			if artifact {
				return ErrArtifactViewerDenied
			}
			return errors.New("the publication no longer owns this tab")
		}
		if mode != leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE {
			outcome = cancelHosted
			return nil
		}

		// LOST_RESOURCE: lock workspace (+ artifact viewer), retire tab and any
		// same-worker native views, detach surviving ordinary children across all Workers.
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, current.WorkspaceID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if artifact {
			viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && viewer.WorkerID != workerID) {
				return ErrArtifactViewerDenied
			}
			if err != nil {
				return err
			}
			if !viewer.Revoked {
				if ws == nil || ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID) {
					return ErrArtifactViewerDenied
				}
				if err := tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID); err != nil {
					return err
				}
			}
		}

		stale := map[string]store.LayoutTab{tabID: *current}
		if err := retireTabsInTx(ctx, tx, owner, workerID, stale, newRev, now.UnixMilli()); err != nil {
			return err
		}
		outcome = cancelAdmitted
		mutated = true
		return nil
	})
	if err != nil {
		return 0, err
	}

	if mutated && e.broadcaster != nil {
		e.broadcaster.Publish(owner, syncbus.Notification{
			Rev:     finalRev,
			Domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal,
		})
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

	unlock := e.lockUser(owner)
	defer unlock()

	var (
		result   *leapmuxv1.PublishedTab
		finalRev uint64
		mutated  bool
	)

	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		newRev, err := tx.UserSync().EnsureAndBumpRev(ctx, owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}

		result = nil
		finalRev = newRev
		mutated = false

		root, err := tx.Layout().GetTab(ctx, owner, rootID)
		if errors.Is(err, store.ErrNotFound) {
			return errors.New("the transcript's root agent is unavailable")
		}
		if err != nil {
			return err
		}
		if !IsOrdinaryTab(*root) || root.TabType != agentType || root.WorkerID != workerID {
			return errors.New("the transcript's root agent is unavailable")
		}
		allowed, err := reach(ctx, tx, workerID)
		if err != nil {
			return err
		}
		if !allowed {
			return errors.New("the transcript's root agent is unavailable")
		}
		if e.authChecker != nil {
			canUse, err := e.authChecker.CanUseWorker(ctx, tx, workerID, owner.String())
			if err != nil {
				return err
			}
			if !canUse {
				return errors.New("the transcript's root agent is unavailable")
			}
		}

		// Refuse reuse of an ordinary publication ID or artifact viewer ID.
		if _, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, tabID); err == nil {
			return errors.New("the transcript ID is already in use")
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if _, err := tx.ArtifactViewerLifetimes().Get(ctx, owner, tabID); err == nil {
			return errors.New("the transcript ID is already in use")
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		// Permanent native lineage reservation must match (workerID, rootID).
		if lineage, err := tx.Layout().GetNativeAgentLineage(ctx, owner, tabID); err == nil {
			if lineage.WorkerID != workerID || lineage.RootAgentID != rootID {
				return errors.New("the transcript ID is already in use")
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		tabIdent := &leapmuxv1.TabIdent{TabId: tabID, TabType: agentType}
		if existing, err := tx.Layout().GetTab(ctx, owner, tabID); err == nil {
			if existing.TabType != agentType || existing.NativeRootAgentID != rootID || existing.WorkerID != workerID {
				return errors.New("the transcript ID is already in use")
			}
			result = &leapmuxv1.PublishedTab{
				Tab:         tabIdent,
				WorkspaceId: existing.WorkspaceID,
				TileId:      existing.TileID,
				Position:    existing.Position,
			}
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		placement := creation.GetPlacement()
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, placement.GetWorkspaceId())
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID))) {
			return errors.New("the destination workspace no longer exists")
		}
		if err != nil {
			return err
		}

		resolved, err := resolveCreationPlacement(ctx, tx, owner, ws, placement)
		if err != nil {
			return err
		}

		for _, upd := range resolved.positionUpdates {
			if err := tx.Layout().RepointTabsTile(ctx, store.RepointTabTileParams{
				UserID:      owner,
				TabID:       upd.tabID,
				WorkspaceID: ws.ID,
				TileID:      resolved.tileID,
				Position:    upd.position,
				UpdatedRev:  newRev,
			}); err != nil {
				return err
			}
		}

		if err := tx.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID:      owner,
			TabID:       tabID,
			WorkerID:    workerID,
			RootAgentID: rootID,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID:      owner,
			TabID:       tabID,
			WorkspaceID: ws.ID,
			TileID:      resolved.tileID,
			TabType:     agentType,
			WorkerID:    workerID,
			Position:    resolved.position,
			ParentTabID: "",
			ParentRev:   0,
			UpdatedRev:  newRev,
		}); err != nil {
			return err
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
			return err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), facts, ""); err != nil {
			return err
		}

		result = &leapmuxv1.PublishedTab{
			Tab:         tabIdent,
			WorkspaceId: ws.ID,
			TileId:      resolved.tileID,
			Position:    resolved.position,
		}
		mutated = true
		return nil
	})
	if err != nil {
		return nil, err
	}

	if mutated && e.broadcaster != nil {
		e.broadcaster.Publish(owner, syncbus.Notification{
			Rev:     finalRev,
			Domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal,
		})
	}
	return result, nil
}

// RetireNativeAgentTabs removes live native subagent layout_tabs rows for an
// exact retired ordinary root while preserving native_agent_tab_lineages.
func (e *Engine) RetireNativeAgentTabs(ctx context.Context, owner userid.UserID, workerID string, root *leapmuxv1.TabIdent) error {
	if owner.IsZero() || workerID == "" || root.GetTabType() != leapmuxv1.TabType_TAB_TYPE_AGENT || root.GetTabId() == "" {
		return errors.New("native tab retirement requires an ordinary root identity")
	}

	unlock := e.lockUser(owner)
	defer unlock()

	var (
		finalRev uint64
		mutated  bool
	)

	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		newRev, err := tx.UserSync().EnsureAndBumpRev(ctx, owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}

		finalRev = newRev
		mutated = false

		pub, err := tx.WorkerTabPublications().GetByTabID(ctx, owner, root.GetTabId())
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		pubResp, err := decodePublishTabResponse(pub.ResponsePayload)
		if err != nil {
			return err
		}
		if pub.WorkerID != workerID || !proto.Equal(root, pubResp.GetPublished().GetTab()) {
			return errors.New("the ordinary root has no retirement proof")
		}
		if _, err := tx.Layout().GetTab(ctx, owner, root.GetTabId()); err == nil {
			return errors.New("the ordinary root has no retirement proof")
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}

		lineages, err := tx.Layout().ListNativeAgentLineagesByRoot(ctx, owner, workerID, root.GetTabId())
		if err != nil {
			return err
		}
		if len(lineages) == 0 {
			return nil
		}
		lineageIDs := make([]string, len(lineages))
		for i, l := range lineages {
			lineageIDs[i] = l.TabID
		}
		liveTabs, err := tx.Layout().ListTabsByIDs(ctx, owner, lineageIDs)
		if err != nil {
			return err
		}
		var deleteIDs []string
		var facts []*leapmuxv1.LayoutEventFact
		for _, t := range liveTabs {
			if t.WorkerID == workerID && t.NativeRootAgentID == root.GetTabId() {
				deleteIDs = append(deleteIDs, t.TabID)
				facts = append(facts, TabClosedFact(t))
			}
		}
		if len(deleteIDs) == 0 {
			return nil
		}
		slices.Sort(deleteIDs)
		// Delete ONLY from layout_tabs; NEVER delete native_agent_tab_lineages.
		if err := tx.Layout().DeleteTabsByIDs(ctx, owner, deleteIDs); err != nil {
			return err
		}
		payloads, err := MarshalLayoutFacts(facts)
		if err != nil {
			return err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), payloads, ""); err != nil {
			return err
		}
		mutated = true
		return nil
	})
	if err != nil {
		return err
	}

	if mutated && e.broadcaster != nil {
		e.broadcaster.Publish(owner, syncbus.Notification{
			Rev:     finalRev,
			Domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal,
		})
	}
	return nil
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
		// Commit expiration before issuing proof so clock rollback cannot
		// revive an expired reservation.
		if err := ws.ExpirePinReservations(ctx, cutoff); err != nil {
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

	unlock := e.lockUser(owner)
	defer unlock()

	var (
		finalRev uint64
		mutated  bool
	)

	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		newRev, err := tx.UserSync().EnsureAndBumpRev(ctx, owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}

		finalRev = newRev
		mutated = false

		tab, err := tx.Layout().GetTab(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) {
			// Receipt-only close (tab already removed by inventory or earlier close).
			return revokeArtifactViewerInTx(ctx, tx, owner, workerID, tabID)
		}
		if err != nil {
			return err
		}
		if tab.TabType != leapmuxv1.TabType_TAB_TYPE_ARTIFACT || tab.WorkerID != workerID {
			return ErrArtifactViewerDenied
		}

		// Lock workspace BEFORE artifact_viewer_lifetimes (strict lock order).
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, tab.WorkspaceID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws.DeletedAt != nil || !owner.Matches(ws.OwnerUserID))) {
			return ErrArtifactViewerDenied
		}
		if err != nil {
			return err
		}

		viewer, err := tx.ArtifactViewerLifetimes().Lock(ctx, owner, tabID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && viewer.WorkerID != workerID) {
			return ErrArtifactViewerDenied
		}
		if err != nil {
			return err
		}
		if !viewer.Revoked {
			if err := tx.ArtifactViewerLifetimes().Revoke(ctx, owner, tabID); err != nil {
				return err
			}
		}

		if err := tx.Layout().DeleteTabsByIDs(ctx, owner, []string{tabID}); err != nil {
			return err
		}
		facts, err := MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{TabClosedFact(*tab)})
		if err != nil {
			return err
		}
		if err := AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, now.UnixMilli(), facts, ""); err != nil {
			return err
		}
		mutated = true
		return nil
	})
	if err != nil {
		return err
	}

	if mutated && e.broadcaster != nil {
		e.broadcaster.Publish(owner, syncbus.Notification{
			Rev:     finalRev,
			Domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal,
		})
	}
	if e.reconcileNudger != nil {
		e.reconcileNudger.NudgeReconcile(workerID)
	}
	return nil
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
	finished   bool
}

// BeginWorkerTabInventory snapshots current layout_tabs for (owner, workerID)
// before publishing the Worker's connection.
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
	return &WorkerTabInventorySnapshot{
		owner:      owner,
		workerID:   workerID,
		candidates: candidates,
	}, nil
}

// RecordHostedTabs removes Worker-reported tabs from the stale candidate set.
func (s *WorkerTabInventorySnapshot) RecordHostedTabs(tabs []*leapmuxv1.TabIdent) {
	for _, tab := range tabs {
		if cand, ok := s.candidates[tab.GetTabId()]; ok && cand.TabType == tab.GetTabType() {
			delete(s.candidates, tab.GetTabId())
		}
	}
}

// FinishWorkerTabInventory rechecks remaining candidates inside a transaction,
// retiring only tabs whose (TabType, WorkerID, UpdatedRev) still match the
// admission snapshot. Surviving ordinary children across ALL Workers are
// detached first; artifact_viewer_lifetimes are NEVER revoked here because
// inventory absence carries no close proof.
func (e *Engine) FinishWorkerTabInventory(ctx context.Context, snapshot *WorkerTabInventorySnapshot) error {
	if snapshot == nil || snapshot.owner.IsZero() || snapshot.workerID == "" {
		return errors.New("worker inventory snapshot is invalid")
	}
	if snapshot.finished {
		return errors.New("worker inventory already finished")
	}
	snapshot.finished = true
	if len(snapshot.candidates) == 0 {
		return nil
	}

	unlock := e.lockUser(snapshot.owner)
	defer unlock()

	var (
		finalRev uint64
		mutated  bool
	)

	err := e.store.RunInTransaction(ctx, func(tx store.Store) error {
		now := e.clock()
		newRev, err := tx.UserSync().EnsureAndBumpRev(ctx, snapshot.owner)
		if err != nil {
			return fmt.Errorf("lock user sync head: %w", err)
		}

		finalRev = newRev
		mutated = false

		currentRows, err := tx.Layout().ListOwnedTabsByWorker(ctx, snapshot.owner, snapshot.workerID)
		if err != nil {
			return err
		}
		stale := make(map[string]store.LayoutTab)
		for _, r := range currentRows {
			cand, ok := snapshot.candidates[r.TabID]
			if ok && r.TabType == cand.TabType && r.WorkerID == snapshot.workerID && r.UpdatedRev == cand.UpdatedRev {
				stale[r.TabID] = r.LayoutTab
			}
		}
		if len(stale) == 0 {
			return nil
		}
		// Cascade-include live native subagent views on the same Worker whose
		// ordinary root is stale.
		for _, r := range currentRows {
			if r.NativeRootAgentID != "" && r.WorkerID == snapshot.workerID {
				if root, ok := stale[r.NativeRootAgentID]; ok && IsOrdinaryTab(root) {
					stale[r.TabID] = r.LayoutTab
				}
			}
		}
		if err := retireTabsInTx(ctx, tx, snapshot.owner, snapshot.workerID, stale, newRev, now.UnixMilli()); err != nil {
			return err
		}
		mutated = true
		return nil
	})
	if err != nil {
		return err
	}

	if mutated && e.broadcaster != nil {
		e.broadcaster.Publish(snapshot.owner, syncbus.Notification{
			Rev:     finalRev,
			Domains: syncbus.DomainLayout | syncbus.DomainLayoutJournal,
		})
	}
	return nil
}

// retireTabsInTx cascades same-worker native views for any ordinary roots in
// stale, detaches ALL surviving ordinary children across every Worker, deletes
// stale rows from layout_tabs, and appends sorted TabClosedFacts.
func retireTabsInTx(ctx context.Context, tx store.Store, owner userid.UserID, workerID string, stale map[string]store.LayoutTab, newRev uint64, observedMS int64) error {
	if len(stale) == 0 {
		return nil
	}
	ls := tx.Layout()

	// Find any live native subagent tabs under ordinary roots in stale on workerID.
	for _, tab := range stale {
		if !IsOrdinaryTab(tab) || tab.TabType != leapmuxv1.TabType_TAB_TYPE_AGENT {
			continue
		}
		lineages, err := ls.ListNativeAgentLineagesByRoot(ctx, owner, workerID, tab.TabID)
		if err != nil {
			return err
		}
		if len(lineages) == 0 {
			continue
		}
		lineageIDs := make([]string, len(lineages))
		for i, l := range lineages {
			lineageIDs[i] = l.TabID
		}
		nativeRows, err := ls.ListTabsByIDs(ctx, owner, lineageIDs)
		if err != nil {
			return err
		}
		for _, nr := range nativeRows {
			if nr.WorkerID == workerID && nr.NativeRootAgentID == tab.TabID {
				stale[nr.TabID] = nr
			}
		}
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
	slices.SortFunc(facts, func(a, b *leapmuxv1.LayoutEventFact) int {
		return cmp.Compare(a.GetTab().GetTab().GetTabId(), b.GetTab().GetTab().GetTabId())
	})
	payloads, err := MarshalLayoutFacts(facts)
	if err != nil {
		return err
	}
	return AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, observedMS, payloads, "")
}
