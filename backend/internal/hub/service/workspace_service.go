package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/validate"
)

// WorkspaceService implements WorkspaceServiceHandler.
// Layout / tab mutations live on LayoutService (see layout_service.go).
// This service owns the workspace metadata table, atomic workspace lifecycle
// transitions with normalized layout rows, layout event journal reads, and
// read-only tab/tile lookup RPCs backed directly by store.Layout().
type WorkspaceService struct {
	store           store.Store
	reconcileNudger workspaceReconcileNudger
	broadcaster     syncbus.SyncBroadcaster
	clock           func() time.Time
}

type workspaceReconcileNudger interface {
	NudgeReconcile(workerID string)
}

// NewWorkspaceService creates a new WorkspaceService.
func NewWorkspaceService(
	st store.Store,
	reconcileNudger workspaceReconcileNudger,
) *WorkspaceService {
	return &WorkspaceService{
		store:           st,
		reconcileNudger: reconcileNudger,
		clock:           time.Now,
	}
}

// WithBroadcaster attaches a post-commit sync broadcaster to the service.
func (s *WorkspaceService) WithBroadcaster(b syncbus.SyncBroadcaster) *WorkspaceService {
	s.broadcaster = b
	return s
}

func (s *WorkspaceService) nowMillis() int64 {
	if s.clock != nil {
		return s.clock().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// workspaceToProto converts a hub DB workspace row to the proto Workspace message.
func workspaceToProto(w *store.Workspace) *leapmuxv1.Workspace {
	return &leapmuxv1.Workspace{
		Id:        w.ID,
		CreatedBy: w.OwnerUserID,
		Title:     w.Title,
		CreatedAt: timestamppb.New(w.CreatedAt),
	}
}

// workspacesToProto maps a store workspace slice to its proto slice.
func workspacesToProto(workspaces []store.Workspace) []*leapmuxv1.Workspace {
	pb := make([]*leapmuxv1.Workspace, len(workspaces))
	for i := range workspaces {
		pb[i] = workspaceToProto(&workspaces[i])
	}
	return pb
}

func loadWorkspaceOr404(ctx context.Context, st store.Store, workspaceID string) (*store.Workspace, error) {
	ws, err := st.Workspaces().GetByID(ctx, workspaceID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.Errorf(connect.CodeNotFound, "workspace not found")
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return ws, nil
}

func loadOwnedWorkspaceOr403(ctx context.Context, st store.Store, workspaceID string, userID userid.UserID, denyMsg string) (*store.Workspace, error) {
	ws, err := loadWorkspaceOr404(ctx, st, workspaceID)
	if err != nil {
		return nil, err
	}
	if !auth.IsOwner(ws, userID) {
		return nil, connect.NewError(connect.CodePermissionDenied, denyMsg)
	}
	return ws, nil
}

func loadOwnedWorkspaceOrNotFound(ctx context.Context, st store.Store, workspaceID string, owner userid.UserID, notFound error) (*store.Workspace, error) {
	ws, err := loadOwnedWorkspaceOr403(ctx, st, workspaceID, owner, "no access to workspace")
	if err != nil {
		if code := connect.CodeOf(err); code == connect.CodePermissionDenied || code == connect.CodeNotFound {
			return nil, notFound
		}
		return nil, err
	}
	return ws, nil
}

func refuseArchivedWorkspace(ctx context.Context, tx store.Store, workspaceID string, userID userid.UserID, verb string) error {
	archived, err := tx.WorkspaceSectionItems().IsInArchivedSection(ctx, store.IsWorkspaceInArchivedSectionParams{
		UserID:      userID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("check archived section: %w", err))
	}
	if archived {
		return connect.Errorf(connect.CodeFailedPrecondition, "cannot %s an archived workspace", verb)
	}
	return nil
}

func loadWorkspaceForRead(ctx context.Context, st store.Store, workspaceID string, user *auth.UserInfo) (*store.Workspace, error) {
	return loadOwnedWorkspaceOr403(ctx, st, workspaceID, user.ID, "no access to workspace")
}

// A claim conflict must leave the transaction before the caller reads the winner.
var errCreationClaimed = errors.New("workspace creation already claimed")

func (s *WorkspaceService) replayCreation(ctx context.Context, p store.WorkspaceCreationRequest) (*leapmuxv1.CreateWorkspaceResponse, error) {
	receipt, err := s.store.Workspaces().WorkspaceCreation(ctx, p.OwnerUserID, p.RequestID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if receipt.WorkspaceID == "" {
		return nil, connect.Errorf(connect.CodeNotFound, "workspace no longer exists")
	}
	ws, err := s.store.Workspaces().GetByIDIncludeDeleted(ctx, receipt.WorkspaceID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if ws == nil || ws.DeletedAt != nil || !auth.IsOwner(ws, p.OwnerUserID) {
		return nil, connect.Errorf(connect.CodeNotFound, "workspace no longer exists")
	}
	if receipt.SectionID != p.SectionID || receipt.OriginalTitle != p.OriginalTitle {
		return nil, connect.Errorf(connect.CodeAlreadyExists, "the workspace creation request has different input")
	}
	return &leapmuxv1.CreateWorkspaceResponse{WorkspaceId: ws.ID}, nil
}

func createWorkspaceInSection(ctx context.Context, tx store.Store, p store.WorkspaceCreationRequest, rootNodeID string) error {
	if p.SectionID != "" {
		section, err := requireOwnedSection(ctx, tx, p.OwnerUserID, p.SectionID)
		if err != nil {
			return err
		}
		if err := requireWorkspaceSection(section); err != nil {
			return err
		}
		if section.SectionType == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED {
			return connect.Errorf(connect.CodeFailedPrecondition, "cannot create a workspace in Archived")
		}
	}
	if err := tx.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID:          p.WorkspaceID,
		OwnerUserID: p.OwnerUserID,
		Title:       p.OriginalTitle,
		RootNodeID:  rootNodeID,
	}); err != nil {
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("create workspace: %w", err))
	}
	if p.RequestID != "" {
		if err := tx.Workspaces().SaveWorkspaceCreation(ctx, p); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return errCreationClaimed
			}
			return wrappedConnectError(connect.CodeInternal, err)
		}
	}
	if err := tx.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:      p.OwnerUserID,
		NodeID:      rootNodeID,
		WorkspaceID: p.WorkspaceID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}); err != nil {
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("create workspace root node: %w", err))
	}
	items, err := tx.WorkspaceSectionItems().ListByUser(ctx, p.OwnerUserID)
	if err != nil {
		return wrappedConnectError(connect.CodeInternal, err)
	}
	if err := tx.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID: p.OwnerUserID, WorkspaceID: p.WorkspaceID, SectionID: p.SectionID,
		Position: defaultMovePosition(items, p.WorkspaceID, p.SectionID),
	}); err != nil {
		return wrappedConnectError(connect.CodeInternal, err)
	}
	return nil
}

func (s *WorkspaceService) CreateWorkspace(
	ctx context.Context,
	req *leapmuxv1.CreateWorkspaceRequest,
) (*leapmuxv1.CreateWorkspaceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := rejectDelegationBearer(user, "workspace lifecycle mutation"); err != nil {
		return nil, err
	}

	title, err := validate.SanitizeName(req.GetTitle())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, fmt.Errorf("title: %w", err))
	}
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}

	p := store.WorkspaceCreationRequest{OwnerUserID: user.ID, RequestID: req.GetRequestId(), SectionID: req.GetSectionId(), OriginalTitle: title}
	if p.RequestID != "" {
		if !id.IsGenerated(p.RequestID) {
			return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid workspace request ID")
		}
		if result, err := s.replayCreation(ctx, p); result != nil || err != nil {
			return result, err
		}
	}
	p.WorkspaceID = id.Generate()
	rootID := id.Generate()
	factPayloads, err := layout.MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{
		layout.WorkspaceLayoutFact(p.WorkspaceID, title, leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_CREATE),
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	var rev uint64
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := createWorkspaceInSection(ctx, tx, p, rootID); err != nil {
			return err
		}
		if err := layout.AppendLayoutEvents(ctx, tx.LayoutEvents(), user.ID, s.nowMillis(), factPayloads, ""); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		rev = nextRev
		return nil
	})
	if errors.Is(err, errCreationClaimed) {
		if result, lookupErr := s.replayCreation(ctx, p); result != nil || lookupErr != nil {
			return result, lookupErr
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if err != nil {
		return nil, err
	}
	domains := syncbus.DomainWorkspaces | syncbus.DomainLayout | syncbus.DomainLayoutJournal | syncbus.DomainSections
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:     rev,
		Domains: domains,
	})
	return &leapmuxv1.CreateWorkspaceResponse{WorkspaceId: p.WorkspaceID}, nil
}

func (s *WorkspaceService) ListWorkspaces(
	ctx context.Context,
	req *leapmuxv1.ListWorkspacesRequest,
) (*leapmuxv1.ListWorkspacesResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	workspaces, err := s.store.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
		UserID:   user.ID,
		IDPrefix: req.GetIdPrefix(),
	})
	if err != nil {
		return nil, storeConnectError(err, "list workspaces")
	}
	return &leapmuxv1.ListWorkspacesResponse{
		Workspaces: workspacesToProto(workspaces),
	}, nil
}

func (s *WorkspaceService) GetWorkspace(
	ctx context.Context,
	req *leapmuxv1.GetWorkspaceRequest,
) (*leapmuxv1.GetWorkspaceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	ws, err := loadWorkspaceForRead(ctx, s.store, req.GetWorkspaceId(), user)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.GetWorkspaceResponse{
		Workspace: workspaceToProto(ws),
	}, nil
}

func (s *WorkspaceService) RenameWorkspace(
	ctx context.Context,
	req *leapmuxv1.RenameWorkspaceRequest,
) (*leapmuxv1.RenameWorkspaceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := rejectDelegationBearer(user, "workspace lifecycle mutation"); err != nil {
		return nil, err
	}
	title, err := validate.SanitizeName(req.GetTitle())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, fmt.Errorf("title: %w", err))
	}
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}
	if user.ID.String() == "" {
		if _, err := loadOwnedWorkspaceOr403(ctx, s.store, req.GetWorkspaceId(), user.ID, "only workspace owner can modify workspace state"); err != nil {
			return nil, err
		}
	}

	factPayloads, err := layout.MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{
		layout.WorkspaceLayoutFact(req.GetWorkspaceId(), title, leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_RENAME),
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	var rev uint64
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, req.GetWorkspaceId())
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws == nil || ws.DeletedAt != nil)) {
			return connect.Errorf(connect.CodeNotFound, "workspace not found")
		}
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if !auth.IsOwner(ws, user.ID) {
			return connect.NewError(connect.CodePermissionDenied, "only workspace owner can modify workspace state")
		}
		if err := refuseArchivedWorkspace(ctx, tx, req.GetWorkspaceId(), user.ID, "rename"); err != nil {
			return err
		}
		rows, err := tx.Workspaces().Rename(ctx, store.RenameWorkspaceParams{
			Title:       title,
			ID:          req.GetWorkspaceId(),
			OwnerUserID: user.ID,
		})
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("rename workspace: %w", err))
		}
		if rows == 0 {
			return connect.Errorf(connect.CodeNotFound, "workspace not found or not owner")
		}
		if err := layout.AppendLayoutEvents(ctx, tx.LayoutEvents(), user.ID, s.nowMillis(), factPayloads, ""); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		rev = nextRev
		return nil
	})
	if err != nil {
		return nil, err
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:     rev,
		Domains: syncbus.DomainWorkspaces | syncbus.DomainLayoutJournal,
	})

	return &leapmuxv1.RenameWorkspaceResponse{}, nil
}

func (s *WorkspaceService) MoveWorkspace(
	ctx context.Context,
	req *leapmuxv1.MoveWorkspaceRequest,
) (*leapmuxv1.MoveWorkspaceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	if position := req.GetPosition(); position != "" && !lexorank.Valid(position) {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "position is not a valid rank")
	}
	workspaceID := req.GetWorkspaceId()
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}
	if user.ID.String() == "" {
		if _, err := loadOwnedWorkspaceOr403(ctx, s.store, workspaceID, user.ID, "only workspace owner can move workspace"); err != nil {
			return nil, err
		}
	}
	var archiveChanged bool
	var workerIDs []string
	var rev uint64
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return err
		}
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, workspaceID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if ws == nil || ws.DeletedAt != nil {
			return connect.Errorf(connect.CodeNotFound, "workspace not found")
		}
		if !auth.IsOwner(ws, user.ID) {
			return connect.Errorf(connect.CodePermissionDenied, "only workspace owner can move workspace")
		}
		if req.GetSectionId() == "" {
			return connect.Errorf(connect.CodeInvalidArgument, "section_id is required")
		}
		expectedArchived, err := expectedArchivedState(req.GetExpectedArchiveState())
		if err != nil {
			return err
		}
		destination, err := requireOwnedSection(ctx, tx, user.ID, req.GetSectionId())
		if err != nil {
			return err
		}
		if err := requireWorkspaceSection(destination); err != nil {
			return err
		}
		currentlyArchived, err := tx.WorkspaceSectionItems().IsInArchivedSection(ctx, store.IsWorkspaceInArchivedSectionParams{
			UserID:      user.ID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return fmt.Errorf("read workspace archive state: %w", err)
		}
		if currentlyArchived != expectedArchived {
			return connect.Errorf(connect.CodeFailedPrecondition,
				"the workspace was archived or unarchived elsewhere; reload the sidebar and try again")
		}
		destinationArchived := destination.SectionType == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED
		archiveChanged = currentlyArchived != destinationArchived
		if archiveChanged {
			if err := rejectDelegationBearer(user, "workspace archive state change"); err != nil {
				return err
			}
		}
		sectionID := destination.ID
		position := req.GetPosition()
		if req.GetAnchorWorkspaceId() != "" {
			if position != "" || req.GetAnchorWorkspaceId() == workspaceID {
				return connect.Errorf(connect.CodeInvalidArgument, "a relative move requires a different workspace and no explicit position")
			}
			sectionID, position, err = placeBesideWorkspace(ctx, tx, user.ID, req, destinationArchived, archiveChanged)
			if err != nil {
				return err
			}
		} else if req.GetAfterAnchor() {
			return connect.Errorf(connect.CodeInvalidArgument, "after_anchor requires an anchor workspace")
		} else if position == "" {
			items, err := tx.WorkspaceSectionItems().ListByUser(ctx, user.ID)
			if err != nil {
				return fmt.Errorf("list workspace section items: %w", err)
			}
			position = defaultMovePosition(items, workspaceID, sectionID)
		}
		if err := tx.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID:      user.ID,
			WorkspaceID: workspaceID,
			SectionID:   sectionID,
			Position:    position,
		}); err != nil {
			return fmt.Errorf("move workspace: %w", err)
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return err
		}
		rev = nextRev
		if !archiveChanged {
			workerIDs = nil
			return nil
		}

		tabs, err := tx.Layout().ListTabsByWorkspace(ctx, user.ID, workspaceID)
		if err != nil {
			return fmt.Errorf("list workspace tabs: %w", err)
		}
		workerIDs = distinctLayoutWorkerIDs(tabs)
		return nil
	})
	if err != nil {
		if connectErr, ok := errors.AsType[*connect.Error](err); ok {
			return nil, connectErr
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:     rev,
		Domains: syncbus.DomainWorkspaces | syncbus.DomainSections,
	})
	if s.reconcileNudger != nil {
		for _, workerID := range workerIDs {
			s.reconcileNudger.NudgeReconcile(workerID)
		}
	}
	return &leapmuxv1.MoveWorkspaceResponse{}, nil
}

func expectedArchivedState(state leapmuxv1.WorkspaceArchiveState) (bool, error) {
	switch state {
	case leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE:
		return false, nil
	case leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED:
		return true, nil
	default:
		return false, connect.Errorf(connect.CodeInvalidArgument, "expected_archive_state must be ACTIVE or ARCHIVED")
	}
}

func defaultMovePosition(items []store.WorkspaceSectionItem, workspaceID, destinationID string) string {
	for _, item := range items {
		if item.WorkspaceID == workspaceID && item.SectionID == destinationID {
			return item.Position
		}
	}
	last := ""
	if len(items) > 0 {
		last = items[len(items)-1].Position
	}
	return appendPositionAfter(last, workspaceID)
}

func distinctLayoutWorkerIDs(tabs []store.LayoutTab) []string {
	seen := make(map[string]struct{}, len(tabs))
	out := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		if tab.WorkerID == "" {
			continue
		}
		if _, dup := seen[tab.WorkerID]; dup {
			continue
		}
		seen[tab.WorkerID] = struct{}{}
		out = append(out, tab.WorkerID)
	}
	return out
}

func (s *WorkspaceService) DeleteWorkspace(
	ctx context.Context,
	req *leapmuxv1.DeleteWorkspaceRequest,
) (*leapmuxv1.DeleteWorkspaceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := rejectDelegationBearer(user, "workspace lifecycle mutation"); err != nil {
		return nil, err
	}
	workspaceID := req.GetWorkspaceId()
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}
	if user.ID.String() == "" {
		if _, err := loadOwnedWorkspaceOr403(ctx, s.store, workspaceID, user.ID, "only workspace owner can modify workspace state"); err != nil {
			return nil, err
		}
	}

	var workerTabs []*leapmuxv1.WorkerTabs
	var revokedViewers []store.ArtifactViewerLifetime
	var rev uint64
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		ws, err := tx.Workspaces().LockForArtifactViewer(ctx, workspaceID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (ws == nil || ws.DeletedAt != nil)) {
			return connect.Errorf(connect.CodeNotFound, "workspace not found")
		}
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if !auth.IsOwner(ws, user.ID) {
			return connect.Errorf(connect.CodePermissionDenied, "only workspace owner can modify workspace state")
		}
		if req.GetRequireArchived() {
			archived, err := tx.WorkspaceSectionItems().IsInArchivedSection(ctx, store.IsWorkspaceInArchivedSectionParams{
				UserID: user.ID, WorkspaceID: workspaceID,
			})
			if err != nil {
				return wrappedConnectError(connect.CodeInternal, fmt.Errorf("check archive membership: %w", err))
			}
			if !archived {
				return connect.Errorf(connect.CodeFailedPrecondition, "the workspace is no longer archived")
			}
		}
		revokedViewers, err = tx.ArtifactViewerLifetimes().RevokeWorkspace(ctx, user.ID, workspaceID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("revoke workspace artifact viewers: %w", err))
		}
		tabs, err := tx.Layout().ListTabsByWorkspace(ctx, user.ID, workspaceID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("list workspace tabs: %w", err))
		}
		workerTabs = groupWorkspaceCleanupTabs(tabs)

		// Soft-delete does not fire ON DELETE CASCADE, so explicitly delete all
		// child layout rows in FK order: pins -> tabs -> floating windows -> nodes.
		if err := tx.Layout().DeleteCheckoutPinsByWorkspace(ctx, user.ID, workspaceID); err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace checkout pins: %w", err))
		}
		if err := tx.Layout().DeleteTabsByWorkspace(ctx, user.ID, workspaceID); err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace tabs: %w", err))
		}
		if err := tx.Layout().DeleteFloatingWindowsByWorkspace(ctx, user.ID, workspaceID); err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace floating windows: %w", err))
		}
		if err := tx.Layout().DeleteNodesByWorkspace(ctx, user.ID, workspaceID); err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace layout nodes: %w", err))
		}

		rows, err := tx.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
			ID:          workspaceID,
			OwnerUserID: user.ID,
		})
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace: %w", err))
		}
		if rows == 0 {
			return connect.Errorf(connect.CodeNotFound, "workspace not found or not owner")
		}
		if err := tx.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{
			UserID:      user.ID,
			WorkspaceID: workspaceID,
		}); err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace section item: %w", err))
		}

		facts := make([]*leapmuxv1.LayoutEventFact, 0, len(tabs)+1)
		sortedTabs := slices.Clone(tabs)
		slices.SortFunc(sortedTabs, func(a, b store.LayoutTab) int {
			return cmp.Compare(a.TabID, b.TabID)
		})
		for _, t := range sortedTabs {
			facts = append(facts, layout.TabClosedFact(t))
		}
		facts = append(facts, layout.WorkspaceLayoutFact(workspaceID, "", leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_DELETE))
		payloads, err := layout.MarshalLayoutFacts(facts)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := layout.AppendLayoutEvents(ctx, tx.LayoutEvents(), user.ID, s.nowMillis(), payloads, workspaceID); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		rev = nextRev
		return nil
	})
	if err != nil {
		return nil, err
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:     rev,
		Domains: syncbus.DomainWorkspaces | syncbus.DomainSections | syncbus.DomainLayout | syncbus.DomainLayoutJournal,
	})
	if s.reconcileNudger != nil {
		nudged := make(map[string]bool)
		for _, viewer := range revokedViewers {
			if viewer.WorkerID != "" && !nudged[viewer.WorkerID] {
				nudged[viewer.WorkerID] = true
				s.reconcileNudger.NudgeReconcile(viewer.WorkerID)
			}
		}
		for _, wt := range workerTabs {
			if wt.GetWorkerId() != "" && !nudged[wt.GetWorkerId()] {
				nudged[wt.GetWorkerId()] = true
				s.reconcileNudger.NudgeReconcile(wt.GetWorkerId())
			}
		}
	}
	return &leapmuxv1.DeleteWorkspaceResponse{
		WorkerTabs: workerTabs,
	}, nil
}

func appendPositionAfter(last, workspaceID string) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz"
	var h uint32 = 2166136261
	for i := 0; i < len(workspaceID); i++ {
		h ^= uint32(workspaceID[i])
		h *= 16777619
	}
	var suffix [6]byte
	for i := range suffix {
		suffix[i] = alphabet[h%uint32(len(alphabet))]
		h /= uint32(len(alphabet))
	}
	suffix[len(suffix)-1] = alphabet[1+uint32(suffix[len(suffix)-1]-'a')%uint32(len(alphabet)-1)]
	// Advance the first available letter and discard the previous suffix.
	// Copying the whole rank here adds seven bytes to every successive row.
	for i := range len(last) {
		if last[i] >= 'a' && last[i] < 'z' {
			return last[:i] + string(last[i]+1) + string(suffix[:])
		}
	}
	return lexorank.After(last) + string(suffix[:])
}

// groupWorkspaceCleanupTabs groups ordinary tabs by their host Worker in
// deterministic (worker_id, tab_id) order. Virtual native subagent transcripts
// share their root agent's runtime and need no separate teardown.
func groupWorkspaceCleanupTabs(tabs []store.LayoutTab) []*leapmuxv1.WorkerTabs {
	sorted := slices.Clone(tabs)
	slices.SortFunc(sorted, func(a, b store.LayoutTab) int {
		if c := cmp.Compare(a.WorkerID, b.WorkerID); c != 0 {
			return c
		}
		return cmp.Compare(a.TabID, b.TabID)
	})
	var out []*leapmuxv1.WorkerTabs
	byWorker := make(map[string]*leapmuxv1.WorkerTabs, len(sorted))
	for _, t := range sorted {
		if t.WorkerID == "" || t.NativeRootAgentID != "" {
			continue
		}
		wt, ok := byWorker[t.WorkerID]
		if !ok {
			wt = &leapmuxv1.WorkerTabs{WorkerId: t.WorkerID}
			byWorker[t.WorkerID] = wt
			out = append(out, wt)
		}
		wt.Tabs = append(wt.Tabs, &leapmuxv1.TabIdent{TabType: t.TabType, TabId: t.TabID})
	}
	return out
}
