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
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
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

// workspaceToProto converts a hub DB workspace row to the proto Workspace message. The
// archive state is not part of the row: the section of a workspace decides it.
func workspaceToProto(w *store.Workspace, archived bool) *leapmuxv1.Workspace {
	state := leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
	if archived {
		state = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
	}
	return &leapmuxv1.Workspace{
		Id:           w.ID,
		CreatedBy:    w.OwnerUserID,
		SealedMeta:   w.SealedMeta,
		Pinned:       w.Pinned,
		ArchiveState: state,
		CreatedAt:    timestamppb.New(w.CreatedAt),
		Revision:     w.Revision,
	}
}

// workspacesToProto maps workspaces that all have the same archive state.
func workspacesToProto(workspaces []store.Workspace, archived bool) []*leapmuxv1.Workspace {
	pb := make([]*leapmuxv1.Workspace, len(workspaces))
	for i := range workspaces {
		pb[i] = workspaceToProto(&workspaces[i], archived)
	}
	return pb
}

// workspaceWithArchiveState converts one row and reads its archive state from st.
func workspaceWithArchiveState(ctx context.Context, st store.Store, w *store.Workspace, owner userid.UserID) (*leapmuxv1.Workspace, error) {
	archived, err := st.WorkspaceSectionItems().IsInArchivedSection(ctx, store.IsWorkspaceInArchivedSectionParams{UserID: owner, WorkspaceID: w.ID})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("read workspace archive state: %w", err))
	}
	return workspaceToProto(w, archived), nil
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

// workspaceLifecycleCaller returns the user of a call that creates, changes or deletes a
// workspace. A process in a tab must not make such a call.
func workspaceLifecycleCaller(ctx context.Context) (*auth.UserInfo, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := rejectDelegationBearer(user, "workspace lifecycle mutation"); err != nil {
		return nil, err
	}
	return user, nil
}

// A conflicting insert must leave the transaction before the caller reads the winner,
// because PostgreSQL refuses every statement after it.
var errWorkspaceIDTaken = errors.New("the workspace ID is taken")

// createdWorkspace returns the workspace that an earlier call created with workspaceID,
// or nil when no row has this ID. A deleted workspace and a workspace of another user
// keep their ID.
func (s *WorkspaceService) createdWorkspace(ctx context.Context, workspaceID string, owner userid.UserID) (*leapmuxv1.Workspace, error) {
	existing, err := s.store.Workspaces().GetByIDIncludeDeleted(ctx, workspaceID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if existing.DeletedAt != nil || !auth.IsOwner(existing, owner) {
		return nil, connect.Errorf(connect.CodeAlreadyExists, "the workspace ID is already in use")
	}
	return workspaceWithArchiveState(ctx, s.store, existing, owner)
}

func createWorkspaceInSection(ctx context.Context, tx store.Store, p store.CreateWorkspaceParams, sectionID string) error {
	if sectionID != "" {
		section, err := requireOwnedSection(ctx, tx, p.OwnerUserID, sectionID)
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
	if err := tx.Workspaces().Create(ctx, p); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return errWorkspaceIDTaken
		}
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("create workspace: %w", err))
	}
	if err := tx.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:      p.OwnerUserID,
		NodeID:      p.RootNodeID,
		WorkspaceID: p.ID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}); err != nil {
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("create workspace root node: %w", err))
	}
	items, err := tx.WorkspaceSectionItems().ListByUser(ctx, p.OwnerUserID)
	if err != nil {
		return wrappedConnectError(connect.CodeInternal, err)
	}
	if err := tx.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID: p.OwnerUserID, WorkspaceID: p.ID, SectionID: sectionID,
		Position: defaultMovePosition(items, p.ID, sectionID),
	}); err != nil {
		return wrappedConnectError(connect.CodeInternal, err)
	}
	return nil
}

// CreateWorkspace creates the workspace that the client identified. The client
// generates the ID, because the seal of the title binds it. A repeated call with the ID
// returns the workspace of the first call and changes nothing.
func (s *WorkspaceService) CreateWorkspace(
	ctx context.Context,
	req *leapmuxv1.CreateWorkspaceRequest,
) (*leapmuxv1.CreateWorkspaceResponse, error) {
	user, err := workspaceLifecycleCaller(ctx)
	if err != nil {
		return nil, err
	}
	workspaceID := req.GetWorkspaceId()
	if !id.IsGenerated(workspaceID) {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid workspace ID")
	}
	if err := seal.ValidateWorkspaceMetaHeader(req.GetSealedMeta()); err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}
	if existing, err := s.createdWorkspace(ctx, workspaceID, user.ID); err != nil {
		return nil, err
	} else if existing != nil {
		return &leapmuxv1.CreateWorkspaceResponse{Workspace: existing}, nil
	}

	factPayloads, err := layout.MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{
		layout.WorkspaceLayoutFact(workspaceID, leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_CREATE),
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	params := store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: user.ID,
		SealedMeta:  req.GetSealedMeta(),
		Pinned:      req.GetPinned(),
		RootNodeID:  id.Generate(),
	}
	var rev uint64
	var created *leapmuxv1.Workspace
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := createWorkspaceInSection(ctx, tx, params, req.GetSectionId()); err != nil {
			return err
		}
		if err := layout.AppendLayoutEvents(ctx, tx.LayoutEvents(), user.ID, s.nowMillis(), factPayloads, ""); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, clientID, clientSeq); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		row, err := tx.Workspaces().GetByID(ctx, workspaceID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		created = workspaceToProto(row, false)
		rev = nextRev
		return nil
	})
	if errors.Is(err, errWorkspaceIDTaken) {
		existing, lookupErr := s.createdWorkspace(ctx, workspaceID, user.ID)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if existing != nil {
			return &leapmuxv1.CreateWorkspaceResponse{Workspace: existing}, nil
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if err != nil {
		return nil, err
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{
		Rev:     rev,
		Domains: syncbus.DomainWorkspaces | syncbus.DomainLayout | syncbus.DomainLayoutJournal | syncbus.DomainSections,
	})
	return &leapmuxv1.CreateWorkspaceResponse{Workspace: created}, nil
}

// ListWorkspaces returns the active workspaces, newest first.
func (s *WorkspaceService) ListWorkspaces(
	ctx context.Context,
	req *leapmuxv1.ListWorkspacesRequest,
) (*leapmuxv1.ListWorkspacesResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	workspaces, err := s.store.Workspaces().ListActive(ctx, store.ListAccessibleWorkspacesParams{
		UserID:   user.ID,
		IDPrefix: req.GetIdPrefix(),
	})
	if err != nil {
		return nil, storeConnectError(err, "list workspaces")
	}
	return &leapmuxv1.ListWorkspacesResponse{
		Workspaces: workspacesToProto(workspaces, false),
	}, nil
}

// ListArchivedWorkspaces returns one page of the archived workspaces, in the order of
// the sidebar.
func (s *WorkspaceService) ListArchivedWorkspaces(
	ctx context.Context,
	req *leapmuxv1.ListArchivedWorkspacesRequest,
) (*leapmuxv1.ListArchivedWorkspacesResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	page, err := s.store.Workspaces().ListArchived(ctx, store.ListArchivedWorkspacesParams{
		UserID:     user.ID,
		IDPrefix:   req.GetIdPrefix(),
		PageParams: pageParams(req.GetPage()),
	})
	if err != nil {
		return nil, storeConnectError(err, "list archived workspaces")
	}
	return &leapmuxv1.ListArchivedWorkspacesResponse{
		Workspaces: workspacesToProto(page.Rows, true),
		Page:       pageResponse(page.NextCursor),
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
	workspace, err := workspaceWithArchiveState(ctx, s.store, ws, user.ID)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.GetWorkspaceResponse{Workspace: workspace}, nil
}

// lockOwnedWorkspace locks a live workspace of the caller inside a transaction. denyMsg
// is the refusal for a workspace of another user.
func lockOwnedWorkspace(ctx context.Context, tx store.Store, workspaceID string, userID userid.UserID, denyMsg string) (*store.Workspace, error) {
	workspace, err := tx.Workspaces().LockForArtifactViewer(ctx, workspaceID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if workspace == nil || workspace.DeletedAt != nil {
		return nil, connect.Errorf(connect.CodeNotFound, "workspace not found")
	}
	if !auth.IsOwner(workspace, userID) {
		return nil, connect.NewError(connect.CodePermissionDenied, denyMsg)
	}
	return workspace, nil
}

const denyWorkspaceStateChange = "only workspace owner can modify workspace state"

// workspaceChange is one change of an active workspace that its owner makes.
type workspaceChange struct {
	workspaceID string
	clientID    string
	clientSeq   uint64
	// verb completes "cannot <verb> an archived workspace".
	verb string
	// facts are the layout journal entries of the change.
	facts   []*leapmuxv1.LayoutEventFact
	domains syncbus.DomainMask
	apply   func(ctx context.Context, tx store.Store) error
}

// changeActiveWorkspace applies one change under the lock of the user and of the
// workspace, and returns the workspace after it. An archived workspace refuses each
// change.
func (s *WorkspaceService) changeActiveWorkspace(ctx context.Context, user *auth.UserInfo, c workspaceChange) (*leapmuxv1.Workspace, error) {
	if err := validateSyncClientMeta(c.clientID, c.clientSeq); err != nil {
		return nil, err
	}
	if user.ID.String() == "" {
		if _, err := loadOwnedWorkspaceOr403(ctx, s.store, c.workspaceID, user.ID, denyWorkspaceStateChange); err != nil {
			return nil, err
		}
	}
	factPayloads, err := layout.MarshalLayoutFacts(c.facts)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	var rev uint64
	var changed *leapmuxv1.Workspace
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, user.ID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if _, err := lockOwnedWorkspace(ctx, tx, c.workspaceID, user.ID, denyWorkspaceStateChange); err != nil {
			return err
		}
		if err := refuseArchivedWorkspace(ctx, tx, c.workspaceID, user.ID, c.verb); err != nil {
			return err
		}
		if err := c.apply(ctx, tx); err != nil {
			return err
		}
		if len(factPayloads) > 0 {
			if err := layout.AppendLayoutEvents(ctx, tx.LayoutEvents(), user.ID, s.nowMillis(), factPayloads, ""); err != nil {
				return wrappedConnectError(connect.CodeInternal, err)
			}
		}
		if err := upsertSyncClientAck(ctx, tx, user.ID, c.clientID, c.clientSeq); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		row, err := tx.Workspaces().GetByID(ctx, c.workspaceID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		changed = workspaceToProto(row, false)
		rev = nextRev
		return nil
	})
	if err != nil {
		return nil, err
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{Rev: rev, Domains: c.domains})
	return changed, nil
}

// UpdateWorkspaceMeta replaces the sealed metadata of a workspace. Two clients can seal
// at the same time, and the Hub cannot merge two envelopes, so the client states the
// revision that it saw.
func (s *WorkspaceService) UpdateWorkspaceMeta(
	ctx context.Context,
	req *leapmuxv1.UpdateWorkspaceMetaRequest,
) (*leapmuxv1.UpdateWorkspaceMetaResponse, error) {
	user, err := workspaceLifecycleCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := seal.ValidateWorkspaceMetaHeader(req.GetSealedMeta()); err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}
	workspace, err := s.changeActiveWorkspace(ctx, user, workspaceChange{
		workspaceID: req.GetWorkspaceId(),
		clientID:    req.GetClientId(),
		clientSeq:   req.GetClientSeq(),
		verb:        "rename",
		facts: []*leapmuxv1.LayoutEventFact{
			layout.WorkspaceLayoutFact(req.GetWorkspaceId(), leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_RENAME),
		},
		domains: syncbus.DomainWorkspaces | syncbus.DomainLayoutJournal,
		apply: func(ctx context.Context, tx store.Store) error {
			rows, err := tx.Workspaces().UpdateMeta(ctx, store.UpdateWorkspaceMetaParams{
				ID:               req.GetWorkspaceId(),
				OwnerUserID:      user.ID,
				SealedMeta:       req.GetSealedMeta(),
				ExpectedRevision: req.GetExpectedRevision(),
			})
			if err != nil {
				return wrappedConnectError(connect.CodeInternal, fmt.Errorf("update workspace metadata: %w", err))
			}
			// The caller holds the lock of the live workspace, so only the revision can
			// differ.
			if rows == 0 {
				return connect.Errorf(connect.CodeAborted, "the workspace was renamed elsewhere; reload it and try again")
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.UpdateWorkspaceMetaResponse{Workspace: workspace}, nil
}

func (s *WorkspaceService) SetWorkspacePinned(
	ctx context.Context,
	req *leapmuxv1.SetWorkspacePinnedRequest,
) (*leapmuxv1.SetWorkspacePinnedResponse, error) {
	user, err := workspaceLifecycleCaller(ctx)
	if err != nil {
		return nil, err
	}
	verb := "unpin"
	if req.GetPinned() {
		verb = "pin"
	}
	if _, err := s.changeActiveWorkspace(ctx, user, workspaceChange{
		workspaceID: req.GetWorkspaceId(),
		clientID:    req.GetClientId(),
		clientSeq:   req.GetClientSeq(),
		verb:        verb,
		domains:     syncbus.DomainWorkspaces,
		apply: func(ctx context.Context, tx store.Store) error {
			// The number of rows says nothing new: changeActiveWorkspace found the workspace.
			if _, err := tx.Workspaces().SetPinned(ctx, store.SetWorkspacePinnedParams{
				ID: req.GetWorkspaceId(), OwnerUserID: user.ID, Pinned: req.GetPinned(),
			}); err != nil {
				return wrappedConnectError(connect.CodeInternal, fmt.Errorf("%s workspace: %w", verb, err))
			}
			return nil
		},
	}); err != nil {
		return nil, err
	}
	return &leapmuxv1.SetWorkspacePinnedResponse{}, nil
}

func (s *WorkspaceService) MoveWorkspace(
	ctx context.Context,
	req *leapmuxv1.MoveWorkspaceRequest,
) (*leapmuxv1.MoveWorkspaceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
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
		if _, err := lockOwnedWorkspace(ctx, tx, workspaceID, user.ID, "only workspace owner can move workspace"); err != nil {
			return err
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

	domains := syncbus.DomainWorkspaces | syncbus.DomainSections
	if archiveChanged {
		// The layout snapshot of a client holds the active workspaces only, so a move
		// across the archive boundary changes the layout also.
		domains |= syncbus.DomainLayout
	}
	publishSync(s.broadcaster, user.ID, syncbus.Notification{Rev: rev, Domains: domains})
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
	user, err := workspaceLifecycleCaller(ctx)
	if err != nil {
		return nil, err
	}
	workspaceID := req.GetWorkspaceId()
	clientID := req.GetClientId()
	clientSeq := req.GetClientSeq()
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}
	if user.ID.String() == "" {
		if _, err := loadOwnedWorkspaceOr403(ctx, s.store, workspaceID, user.ID, denyWorkspaceStateChange); err != nil {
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
		if _, err := lockOwnedWorkspace(ctx, tx, workspaceID, user.ID, denyWorkspaceStateChange); err != nil {
			return err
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
		facts = append(facts, layout.WorkspaceLayoutFact(workspaceID, leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_DELETE))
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
