package service

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/validate"
)

// WorkspaceService implements the WorkspaceServiceHandler interface.
// Layout / tab mutations now live on UserCRDT (see crdt_service.go).
// This service owns the workspace metadata table plus read-only tab
// views fed by the rendered rows of the CRDT manager's workspace_tab_owned
// index.
type WorkspaceService struct {
	store           store.Store
	registry        *crdt.Registry
	reconcileNudger workspaceReconcileNudger
}

type workspaceReconcileNudger interface {
	NudgeReconcile(workerID string)
}

// NewWorkspaceService creates a new WorkspaceService. registry is optional;
// when set, workspace lifecycle drives the CRDT outbox.
//
// There is no channel-closer dependency any more. Deleting a workspace used to
// have to tear down every E2EE channel that carried the user's
// accessible-workspace snapshot, because the snapshot was seeded at open time
// and could not shrink. A channel now carries no workspace set at all, so a
// deleted workspace leaves nothing stale on it -- the worker's own tabs are
// reaped by CleanupWorkspace and, as a backstop, the orphan reconciler.
func NewWorkspaceService(
	st store.Store,
	registry *crdt.Registry,
	reconcileNudger workspaceReconcileNudger,
) *WorkspaceService {
	return &WorkspaceService{
		store:           st,
		registry:        registry,
		reconcileNudger: reconcileNudger,
	}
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

// loadWorkspaceOr404 fetches a workspace, mapping a missing or soft-deleted row
// to NotFound and any other store error to Internal. Callers apply their own
// authorization gate (read ACL or owner check) on the returned row, so the
// not-found-vs-internal mapping has a single source of truth here.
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

// loadOwnedWorkspaceOr403 loads a workspace and enforces the owner-only access
// rule: a missing or soft-deleted row is NotFound (loadWorkspaceOr404), a
// non-owner is PermissionDenied carrying denyMsg. Access is owner-only, so a
// read handler and a write handler run the SAME check -- the only thing that
// differs is the denial message, which the caller supplies. Routing both
// through one core keeps "read access == write access" structural so the two
// cannot drift on what a non-owner sees. There is no second, delegation-scope
// guard in front of it any more: a delegation bearer authenticates as its owner
// and carries that owner's reach across every workspace they own, so ownership
// IS the whole check.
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

// refuseArchivedWorkspace refuses a mutation of a workspace that sits in the
// caller's Archived section.
//
// Hiding the menu item is not enforcement. RenameWorkspace is reachable from
// the CLI (`leapmux workspace rename`) and from any client, and an archived
// workspace is read-only everywhere else in the app: the tab bar's `+`
// disappears, the branch menu is hidden, and `isWorkspaceMutatable` states the
// rule outright.
//
// FailedPrecondition, not NotFound: the workspace is well-formed and the caller
// owns it, and only its STATE forbids the write. Folding the rule into the
// store as an anti-join -- the way the section queries carry
// `section_type = custom` -- would collapse the outcome into the existing
// `rows == 0` -> NotFound, which already means "not found or not owner".
//
// `verb` gives the message the refused operation, so this guard serves the next
// archived-workspace rule without reporting a rename that never ran. The
// sibling `requireCustomSection` takes the same parameter for the same reason.
//
// It FAILS OPEN for an unminted caller: the adapters answer `(false, nil)` when
// `userid.OwnerFilter` refuses, because binding "" would match every
// blank-owner row rather than none. That is safe only because `MustGetUser` and
// `loadOwnedWorkspaceOr403` already ran and rejected such a caller.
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

// loadOwnedWorkspaceOrNotFound loads a workspace owned by owner and collapses
// both existence-revealing codes (PermissionDenied and NotFound) into notFound
// so a non-owner cannot distinguish "exists but belongs to someone else" from
// "does not exist". Any other error passes through unchanged so transient
// Internal failures remain retryable.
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

// readWorkspaceOrNotFound loads a workspace for reading and collapses the two
// existence-revealing codes into notFound.
func readWorkspaceOrNotFound(ctx context.Context, st store.Store, workspaceID string, user *auth.UserInfo, notFound error) (*store.Workspace, error) {
	return loadOwnedWorkspaceOrNotFound(ctx, st, workspaceID, user.ID, notFound)
}

// loadWorkspaceForRead is the single loader every workspace-read handler goes
// through, so ownership is enforced in one place rather than as a per-handler
// guard a new read handler could forget.
//
// It no longer enforces a delegation WORKSPACE scope, because there is no such
// scope any more: a delegation bearer authenticates as its user and reaches
// exactly what that user owns. What still bounds a bearer is which MACHINE it
// may reach.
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
	// The receipt proves the commit even if the layout still needs to load.
	_ = s.drainLifecycleOutbox(ctx, p.OwnerUserID.String())
	return &leapmuxv1.CreateWorkspaceResponse{WorkspaceId: ws.ID}, nil
}

func createWorkspaceInSection(ctx context.Context, tx store.Store, p store.WorkspaceCreationRequest) error {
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
	if err := tx.Workspaces().Create(ctx, store.CreateWorkspaceParams{ID: p.WorkspaceID, OwnerUserID: p.OwnerUserID, Title: p.OriginalTitle}); err != nil {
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
	if p.SectionID == "" {
		return nil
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

	// Home the workspace under the caller's own user tenancy. The CRDT
	// manager / lifecycle outbox are keyed by user.ID, so every create
	// lands in the caller's UserCRDT namespace.
	userID := user.ID.String()

	title, err := validate.SanitizeName(req.GetTitle())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, fmt.Errorf("title: %w", err))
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
	_, err = s.runLifecycleMutation(ctx, lifecycleMutation{
		OpType: crdt.LifecycleOpCreate,
		Fn: func(tx store.Store) (string, crdt.LifecyclePayload, []*leapmuxv1.CrdtOp, error) {
			if err := createWorkspaceInSection(ctx, tx, p); err != nil {
				return "", crdt.LifecyclePayload{}, nil, err
			}
			return userID, crdt.LifecyclePayload{OpType: crdt.LifecycleOpCreate, WorkspaceID: p.WorkspaceID, Title: title, RootNodeID: rootID}, buildSeedRootOps(p.WorkspaceID, rootID), nil
		},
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
	// Owner-only listing: every workspace the authenticated user owns.
	// A delegation bearer sees the same list -- it authenticates AS the owner,
	// and the axis that still bounds it is which WORKER it may reach, not which
	// workspace it may read.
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

	if _, err := s.runLifecycleMutation(ctx, lifecycleMutation{
		OpType: crdt.LifecycleOpRename,
		Fn: func(tx store.Store) (string, crdt.LifecyclePayload, []*leapmuxv1.CrdtOp, error) {
			ws, err := loadOwnedWorkspaceOr403(ctx, tx, req.GetWorkspaceId(), user.ID, "only workspace owner can modify workspace state")
			if err != nil {
				return "", crdt.LifecyclePayload{}, nil, err
			}
			// Inside the same transaction as the write, so the guard and the
			// rename commit or abort together -- an archive landing between a
			// check outside and the update would otherwise slip through. It is
			// a read, so it is safe under storetest.NewDoubleRunStore.
			if err := refuseArchivedWorkspace(ctx, tx, req.GetWorkspaceId(), user.ID, "rename"); err != nil {
				return "", crdt.LifecyclePayload{}, nil, err
			}
			rows, err := tx.Workspaces().Rename(ctx, store.RenameWorkspaceParams{
				Title:       title,
				ID:          req.GetWorkspaceId(),
				OwnerUserID: user.ID,
			})
			if err != nil {
				return "", crdt.LifecyclePayload{}, nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("rename workspace: %w", err))
			}
			if rows == 0 {
				return "", crdt.LifecyclePayload{}, nil, connect.Errorf(connect.CodeNotFound, "workspace not found or not owner")
			}
			return ws.OwnerUserID, crdt.LifecyclePayload{
				OpType:      crdt.LifecycleOpRename,
				WorkspaceID: req.GetWorkspaceId(),
				NewTitle:    title,
			}, nil, nil
		},
	}); err != nil {
		return nil, err
	}

	return &leapmuxv1.RenameWorkspaceResponse{}, nil
}

// MoveWorkspace puts a workspace in a section at a position. A move that crosses
// the archive boundary also nudges every Worker that hosts one of its tabs.
//
// The destination section decides the archive state: the Archived section
// archives the workspace, any other workspace section makes it active. One RPC
// for both, so "Move to <custom section>" on an archived workspace is ONE
// transaction -- the workspace never rests in In progress because a second
// call failed, and it lands at the position the user dropped it at.
//
// The caller states the archive state it holds for the workspace
// (expected_archive_state), and the move is refused with FailedPrecondition
// when the stored state differs. An archive event can arrive late. Without this
// check a drop from a stale sidebar would silently
// archive or unarchive the workspace, and stop or resume its processes.
//
// The nudge IS the delivery. The Worker applies the Hub's authoritative state
// through the same code its reconcile pass uses, so a client-side fan-out over
// the tab list would be a second path to the same effect -- one that exists
// only while a browser session is open, and that a move from any other client
// would skip.
//
// A move that stays on one side of the archive boundary nudges nobody. It changes
// no archive state, so a Worker has nothing to apply, and a sidebar reorder costs
// no tab read and no reconcile pass. A delegation bearer can make only such a
// move, so its moves reach no Worker. A repeated move needs no nudge either:
// every way to miss a nudge -- a Worker offline, a refused control frame, a
// closed stream -- ends in a reconnect, and each reconnect runs a reconcile
// pass. The nudge is therefore best-effort by contract, and the Worker's UPDATE
// changes a row only when the flag differs.
func (s *WorkspaceService) MoveWorkspace(
	ctx context.Context,
	req *leapmuxv1.MoveWorkspaceRequest,
) (*leapmuxv1.MoveWorkspaceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	workspaceID := req.GetWorkspaceId()
	var archiveChanged bool
	var workerIDs []string
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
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
		// The client may still be refreshing the sidebar. The destination
		// decides the archive state, so a move from a stale view would archive
		// or unarchive the workspace without the user asking for it.
		if currentlyArchived != expectedArchived {
			return connect.Errorf(connect.CodeFailedPrecondition,
				"the workspace was archived or unarchived elsewhere; reload the sidebar and try again")
		}
		destinationArchived := destination.SectionType == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED
		// Crossing the archive boundary stops or resumes every process of the
		// workspace, which is a lifecycle change a delegation bearer may not
		// make. A move that stays on one side only reorders the sidebar.
		archiveChanged = currentlyArchived != destinationArchived
		if archiveChanged {
			if err := rejectDelegationBearer(user, "workspace archive state change"); err != nil {
				return err
			}
		}
		position := req.GetPosition()
		if position == "" {
			items, err := tx.WorkspaceSectionItems().ListByUser(ctx, user.ID)
			if err != nil {
				return fmt.Errorf("list workspace section items: %w", err)
			}
			position = defaultMovePosition(items, workspaceID, destination.ID)
		}
		if err := tx.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID:      user.ID,
			WorkspaceID: workspaceID,
			SectionID:   destination.ID,
			Position:    position,
		}); err != nil {
			return fmt.Errorf("move workspace: %w", err)
		}
		if !archiveChanged {
			return nil
		}

		tabs, err := tx.WorkspaceTabIndex().ListOwnedTabsByWorkspace(ctx, store.ListOwnedTabsByWorkspaceParams{
			UserID:      user.ID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return fmt.Errorf("list workspace tabs: %w", err)
		}
		workerIDs = distinctWorkerIDs(tabs)
		return nil
	})
	if err != nil {
		var connectErr *connect.Error
		if errors.As(err, &connectErr) {
			return nil, connectErr
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	if archiveChanged {
		s.registry.BroadcastWorkspaceArchiveChanged(user.ID.String(), workspaceID)
	}
	if s.reconcileNudger != nil {
		for _, workerID := range workerIDs {
			s.reconcileNudger.NudgeReconcile(workerID)
		}
	}
	return &leapmuxv1.MoveWorkspaceResponse{}, nil
}

// expectedArchivedState reads MoveWorkspaceRequest.expected_archive_state as
// "the caller holds the workspace archived". Only ACTIVE and ARCHIVED state
// something the hub can compare with the stored state, so any other value is
// refused with InvalidArgument.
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

// defaultMovePosition answers where a move with no position puts the workspace.
// A workspace that already sits in the destination keeps its rank, so repeating
// a move does not reorder the sidebar. Any other workspace is appended after the
// destination's tail.
func defaultMovePosition(items []store.WorkspaceSectionItem, workspaceID, destinationID string) string {
	for _, item := range items {
		if item.WorkspaceID == workspaceID && item.SectionID == destinationID {
			return item.Position
		}
	}
	return appendPositionAfter(lastPositionInSection(items, destinationID), workspaceID)
}

// distinctWorkerIDs reduces a workspace's owned tabs to the workers that host
// them, in first-seen order so the nudges go out deterministically.
func distinctWorkerIDs(tabs []store.OwnedTabRef) []string {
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

	var workerTabs []*leapmuxv1.WorkerTabs
	var revokedViewers []store.ArtifactViewerLifetime
	lifecyclePending, err := s.runLifecycleMutation(ctx, lifecycleMutation{
		OpType: crdt.LifecycleOpDelete,
		Fn: func(tx store.Store) (string, crdt.LifecyclePayload, []*leapmuxv1.CrdtOp, error) {
			ws, err := tx.Workspaces().LockForArtifactViewer(ctx, workspaceID)
			if errors.Is(err, store.ErrNotFound) || err == nil && !liveArtifactWorkspace(ws) {
				return "", crdt.LifecyclePayload{}, nil, connect.Errorf(connect.CodeNotFound, "workspace not found")
			}
			if err != nil {
				return "", crdt.LifecyclePayload{}, nil, wrappedConnectError(connect.CodeInternal, err)
			}
			if !auth.IsOwner(ws, user.ID) {
				return "", crdt.LifecyclePayload{}, nil, connect.Errorf(connect.CodePermissionDenied, "only workspace owner can modify workspace state")
			}
			revokedViewers, err = tx.ArtifactViewerLifetimes().RevokeWorkspace(ctx, user.ID, workspaceID)
			if err != nil {
				return "", crdt.LifecyclePayload{}, nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("revoke workspace artifact viewers: %w", err))
			}
			// The fan-out is scoped to the deleting owner. The composite
			// workspace key already makes every row of this workspace the
			// owner's, and binding the owner keeps the read owner-scoped by
			// its own WHERE clause.
			//
			// The canonical layout supplies both the Worker and tab ID for teardown.
			// Read it within the workspace lock so a new placement cannot escape
			// the deletion. The ownership check above proves user.ID is the owner
			// used by this read and by SoftDelete below.
			tabs, err := tx.WorkspaceTabIndex().ListOwnedTabsByWorkspace(ctx, store.ListOwnedTabsByWorkspaceParams{
				UserID:      user.ID,
				WorkspaceID: workspaceID,
			})
			if err != nil {
				return "", crdt.LifecyclePayload{}, nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("list workspace tabs: %w", err))
			}
			workerTabs = groupWorkspaceCleanupTabs(tabs)
			rows, err := tx.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{
				ID:          workspaceID,
				OwnerUserID: user.ID,
			})
			if err != nil {
				return "", crdt.LifecyclePayload{}, nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace: %w", err))
			}
			if rows == 0 {
				return "", crdt.LifecyclePayload{}, nil, connect.Errorf(connect.CodeNotFound, "workspace not found or not owner")
			}
			// Drop the sidebar placement in the SAME transaction. A section item
			// states where a workspace sits, so one for a workspace that no
			// longer exists states nothing, and this is what the ON DELETE
			// CASCADE on workspace_id would do if the delete were a hard one.
			//
			// ListWorkspaceSectionItemsByUser already excludes a soft-deleted
			// workspace, so a row left here changes nothing a reader sees. It
			// still must go: it is dead data that no path ever collects, and a
			// second source of truth for which section holds a workspace.
			if err := tx.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{
				UserID:      user.ID,
				WorkspaceID: workspaceID,
			}); err != nil {
				return "", crdt.LifecyclePayload{}, nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("delete workspace section item: %w", err))
			}
			return ws.OwnerUserID, crdt.LifecyclePayload{
				OpType:      crdt.LifecycleOpDelete,
				WorkspaceID: workspaceID,
			}, nil, nil
		},
	})
	if err != nil {
		return nil, err
	}
	if s.reconcileNudger != nil {
		nudged := make(map[string]bool)
		for _, viewer := range revokedViewers {
			if !nudged[viewer.WorkerID] {
				nudged[viewer.WorkerID] = true
				s.reconcileNudger.NudgeReconcile(viewer.WorkerID)
			}
		}
	}
	return &leapmuxv1.DeleteWorkspaceResponse{
		WorkerTabs:       workerTabs,
		LifecyclePending: lifecyclePending,
	}, nil
}

// appendPositionAfter returns a rank that sorts after last and that no OTHER
// workspace can mint, by suffixing a deterministic tie-break derived from
// workspaceID.
//
// lexorank.After alone is not enough here. It answers last+"n" for everybody,
// and this transaction reads `last` and writes the new rank at READ COMMITTED
// -- so two unarchives that overlap both read the same tail and both store the
// identical rank. Two items in a tie come back in planner-defined order, which
// the user sees as the sidebar reshuffling the whole set on every refresh. The
// suffix makes the collision impossible instead of relying on the caller to
// serialize, which only the one client loop does today and which a second
// browser or a second device defeats.
//
// The tie-break appends to the rank rather than replacing it, so ordering
// against every existing item is unchanged; it decides only the order BETWEEN
// two workspaces that raced into the same slot, and it decides it the same way
// on every read.
func appendPositionAfter(last, workspaceID string) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz"
	// FNV-1a over the workspace id, rendered in the rank alphabet. A hash
	// rather than the raw id, because a rank may hold only [a-z].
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
	// The LAST character skips 'a'. lexorank pads a short rank with 'a' before
	// it compares (see padRight), so a rank ending in 'a' ties with the same
	// rank without it -- which is the collision this function exists to remove.
	suffix[len(suffix)-1] = alphabet[1+uint32(suffix[len(suffix)-1]-'a')%uint32(len(alphabet)-1)]
	return lexorank.After(last) + string(suffix[:])
}

// groupWorkspaceCleanupTabs groups ordinary tabs by their host Worker.
// The owned index already orders the rows by Worker and tab ID.
// Virtual transcripts share their root agent's runtime and have no separate
// teardown. Tabs with no host also have no Worker cleanup.
func groupWorkspaceCleanupTabs(tabs []store.OwnedTabRef) []*leapmuxv1.WorkerTabs {
	var out []*leapmuxv1.WorkerTabs
	byWorker := make(map[string]*leapmuxv1.WorkerTabs, len(tabs))
	for _, t := range tabs {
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
