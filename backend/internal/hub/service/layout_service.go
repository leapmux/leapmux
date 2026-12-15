package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// LayoutService implements LayoutServiceHandler directly over the stateless
// SQL-backed layout.Engine. Real-time streaming lives in ws_userevents.go.
type LayoutService struct {
	store      store.Store
	engine     *layout.Engine
	logger     *slog.Logger
	scopeCache *auth.DelegationScopeCache
}

// NewLayoutService constructs a LayoutService backed by st and engine.
// scopeCache may be nil in tests; production passes the instance shared with
// WorkerManagementService so worker deregistration evicts cached scopes.
func NewLayoutService(st store.Store, engine *layout.Engine, logger *slog.Logger, scopeCache *auth.DelegationScopeCache) *LayoutService {
	if logger == nil {
		logger = slog.Default()
	}
	if scopeCache == nil {
		scopeCache = auth.NewDelegationScopeCache(st)
	}
	return &LayoutService{
		store:      st,
		engine:     engine,
		logger:     logger,
		scopeCache: scopeCache,
	}
}

// ExecuteLayoutCommands validates the caller's scopes and delegation bounds
// and executes the command batch atomically in layout.Engine.
func (s *LayoutService) ExecuteLayoutCommands(
	ctx context.Context,
	req *leapmuxv1.ExecuteLayoutCommandsRequest,
) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	workerScope, err := s.scopeCache.Resolve(ctx, user)
	if err != nil {
		if errors.Is(err, auth.ErrDelegationMinterUnknown) {
			return nil, wrappedConnectError(connect.CodePermissionDenied, err)
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	var workerRetired func(context.Context, store.Store, string) (bool, error)
	if user.Credential.SessionID() != "" || user.Credential.APITokenID() != "" || user.SoloAuthenticated() {
		workerRetired = s.tabWorkerRetired
	}
	tabCloseScopeAllowed := func(tabType leapmuxv1.TabType) bool {
		return user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ) &&
			user.Scopes.Allows(authscope.TabCloseScope(tabType))
	}

	resp, err := s.engine.ExecuteCommands(ctx, layout.ExecuteInput{
		Owner:                user.ID,
		PrincipalID:          user.ID.String(),
		ClientID:             req.GetClientId(),
		Commands:             req.GetCommands(),
		WorkerScope:          submitWorkerBound(user, workerScope),
		CanEditCheckoutPins:  !user.Credential.IsDelegation() && user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE),
		WorkerRetired:        workerRetired,
		TabCloseScopeAllowed: tabCloseScopeAllowed,
		ArtifactViewers:      newServiceArtifactViewerAdapter(canCloseArtifactViewers(user)),
	})
	if err != nil {
		if errors.Is(err, layout.ErrInvalidArgument) {
			return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return resp, nil
}

// GetLayoutSnapshot returns a one-shot SQL snapshot of the caller's authorized
// workspaces. Explicit workspace_ids outside the ACL are silently dropped.
func (s *LayoutService) GetLayoutSnapshot(
	ctx context.Context,
	req *leapmuxv1.GetLayoutSnapshotRequest,
) (*leapmuxv1.GetLayoutSnapshotResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	allowed, err := resolveAllowedWorkspacesForUser(ctx, s.store, req.GetWorkspaceIds(), user)
	if err != nil {
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			return nil, err
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	snap, err := s.engine.GetSnapshot(ctx, user.ID, allowed)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("read layout snapshot: %w", err))
	}
	return &leapmuxv1.GetLayoutSnapshotResponse{
		Snapshot:           snap,
		SubscriberClientId: presenceClientID(user),
	}, nil
}

// UpdatePresence records an ephemeral active-client heartbeat for a workspace.
func (s *LayoutService) UpdatePresence(
	ctx context.Context,
	req *leapmuxv1.UpdatePresenceRequest,
) (*leapmuxv1.UpdatePresenceResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	allowed, err := auth.WorkspaceCanAccess(ctx, s.store, req.GetWorkspaceId(), user.ID)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("authorize presence workspace: %w", err))
	}
	if !allowed {
		return nil, connect.Errorf(connect.CodePermissionDenied, "workspace access denied")
	}
	s.engine.Presence().Heartbeat(user.ID, req.GetWorkspaceId(), presenceClientID(user))
	return &leapmuxv1.UpdatePresenceResponse{}, nil
}

// CloseArtifactViewer unconditionally checks direct-owner artifact:write and
// workspace:write access before revoking an artifact viewer lifetime.
func (s *LayoutService) CloseArtifactViewer(
	ctx context.Context,
	req *leapmuxv1.CloseArtifactViewerRequest,
) (*leapmuxv1.CloseArtifactViewerResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if !canCloseArtifactViewers(user) {
		return nil, connect.Errorf(connect.CodePermissionDenied, "artifact viewer close requires direct owner access")
	}
	if err := s.engine.CloseArtifactViewer(ctx, user.ID, req.GetWorkerId(), req.GetTabId()); err != nil {
		if errors.Is(err, layout.ErrArtifactViewerDenied) {
			return nil, wrappedConnectError(connect.CodePermissionDenied, err)
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.CloseArtifactViewerResponse{}, nil
}

func canCloseArtifactViewers(user *auth.UserInfo) bool {
	return !user.Credential.IsDelegation() && user.Scopes.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE) &&
		user.Scopes.Allows(leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE)
}

func (s *LayoutService) tabWorkerRetired(ctx context.Context, tx store.Store, workerID string) (bool, error) {
	if workerID == "" {
		return false, nil
	}
	st := tx
	if st == nil {
		st = s.store
	}
	_, err := st.Workers().GetByID(ctx, workerID)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	return false, err
}

// presenceClientID derives the hub-side identity for an authenticated user.
// Cookie sessions distinguish each browser tab, bearer tokens fall back to
// their credential principal key, and user ID is the last-resort fallback.
func presenceClientID(user *auth.UserInfo) string {
	if user == nil {
		return ""
	}
	if principal := user.Credential.PrincipalKey(); principal != "" {
		return principal
	}
	return "user:" + user.ID.String()
}

// ResolveAllowedWorkspacesForTest exposes resolveAllowedWorkspaces to external tests.
func ResolveAllowedWorkspacesForTest(ctx context.Context, st store.Store, requested []string, userID userid.UserID) ([]string, error) {
	return resolveAllowedWorkspaces(ctx, st, requested, userID)
}

func resolveAllowedWorkspacesForUser(ctx context.Context, st store.Store, requested []string, user *auth.UserInfo) ([]string, error) {
	if user == nil {
		return nil, fmt.Errorf("not authenticated")
	}
	return resolveAllowedWorkspaces(ctx, st, requested, user.ID)
}

func resolveAllowedWorkspaces(ctx context.Context, st store.Store, requested []string, userID userid.UserID) ([]string, error) {
	if userID.IsZero() {
		return nil, connect.Errorf(connect.CodePermissionDenied,
			"list accessible workspaces: user id required")
	}
	if len(requested) == 0 {
		workspaces, err := st.Workspaces().ListAccessible(ctx, store.ListAccessibleWorkspacesParams{
			UserID: userID,
		})
		if err != nil {
			return nil, fmt.Errorf("list accessible workspaces: %w", err)
		}
		out := make([]string, 0, len(workspaces))
		for _, w := range workspaces {
			out = append(out, w.ID)
		}
		return out, nil
	}
	return auth.WorkspacesReadableByUser(ctx, st, userID, requested)
}
