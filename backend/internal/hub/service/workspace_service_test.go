package service_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/lexorank"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type nudgeRecorder struct {
	mu       sync.Mutex
	ids      []string
	accounts []string
}

func (r *nudgeRecorder) NudgeAccountStore(workerID string) {
	r.mu.Lock()
	r.accounts = append(r.accounts, workerID)
	r.mu.Unlock()
}

func (r *nudgeRecorder) NudgeReconcile(workerID string) {
	r.mu.Lock()
	r.ids = append(r.ids, workerID)
	r.mu.Unlock()
}

func (r *nudgeRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ids...)
}

func TestWorkspaceServiceDeleteWorkspaceFansOutToOwnersWorkersOnly(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	owner := storetest.SeedUser(t, st, "fanout-owner")
	stranger := storetest.SeedUser(t, st, "fanout-stranger")
	ownerWorker := storetest.SeedWorker(t, st, owner.ID)
	strangerWorker := storetest.SeedWorker(t, st, stranger.ID)
	workspaceID := storetest.SeedWorkspace(t, st, owner.ID)
	// The stranger's tab sits in the stranger's own workspace: the composite
	// workspace key refuses a row whose user does not own its workspace.
	strangerWorkspaceID := storetest.SeedWorkspace(t, st, stranger.ID)

	require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID: userid.MustNew(owner.ID), NodeID: "tile-owner", WorkspaceID: workspaceID,
		Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
		UserID: userid.MustNew(owner.ID), WorkspaceID: workspaceID, WorkerID: ownerWorker.ID,
		TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "tab-owner", TileID: "tile-owner", Position: "a0",
	}))
	require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID: userid.MustNew(stranger.ID), NodeID: "tile-stranger", WorkspaceID: strangerWorkspaceID,
		Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	require.NoError(t, st.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
		UserID: userid.MustNew(stranger.ID), WorkspaceID: strangerWorkspaceID, WorkerID: strangerWorker.ID,
		TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "tab-stranger", TileID: "tile-stranger", Position: "a1",
	}))

	svc := service.NewWorkspaceService(st, nil)
	authCtx := auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(owner.ID)})
	resp, err := svc.DeleteWorkspace(authCtx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: workspaceID})
	require.NoError(t, err)
	require.Len(t, resp.GetWorkerTabs(), 1,
		"a stranger's worker must not be swept into the owner's workspace deletion")
	assert.Equal(t, ownerWorker.ID, resp.GetWorkerTabs()[0].GetWorkerId())
	// The tabs travel with the worker, read inside the delete transaction. That
	// is what removed the caller's own pre-delete read -- and with it a race, a
	// swallowed error, and a projection subset that hid tabs entirely.
	tabs := resp.GetWorkerTabs()[0].GetTabs()
	require.Len(t, tabs, 1, "the response must list the tabs the worker has to tear down, and only those")
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, tabs[0].GetTabType())
	assert.Equal(t, "tab-owner", tabs[0].GetTabId(), "the stranger's tab is not the owner's worker's to tear down")
}

// Each machine keeps the title of a workspace, also one without a tab there, so each one
// must hear of the deletion.
func TestWorkspaceServiceDeleteWorkspaceNudgesTheAccountStoreOfEachWorker(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner, stranger := storetest.SeedUser(t, st, "nudge-owner"), storetest.SeedUser(t, st, "nudge-stranger")
	first, second := storetest.SeedWorker(t, st, owner.ID), storetest.SeedWorker(t, st, owner.ID)
	removed := storetest.SeedWorker(t, st, owner.ID)
	require.NoError(t, st.Workers().MarkDeleted(t.Context(), removed.ID))
	storetest.SeedWorker(t, st, stranger.ID)
	workspaceID := storetest.SeedWorkspace(t, st, owner.ID)
	nudges := &nudgeRecorder{}
	svc := service.NewWorkspaceService(st, nudges)

	_, err := svc.DeleteWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(stranger.ID)}), &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: workspaceID})
	require.Error(t, err)
	assert.Empty(t, nudges.accounts, "a refused deletion")
	_, err = svc.DeleteWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(owner.ID)}), &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: workspaceID})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{first.ID, second.ID}, nudges.accounts)
}

// A workspace reports its creation time as an instant, read from the stored
// row, so a client never parses a formatted string.
func TestWorkspaceService_GetWorkspace_ReportsCreatedAtAsAnInstant(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "created-at-owner")
	wsID := storetest.SeedWorkspace(t, st, owner.ID)
	row, err := st.Workspaces().GetByID(context.Background(), wsID)
	require.NoError(t, err)

	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(owner.ID)})
	got, err := svc.GetWorkspace(ctx, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: wsID})
	require.NoError(t, err)
	require.NotNil(t, got.GetWorkspace().GetCreatedAt())
	assert.True(t, got.GetWorkspace().GetCreatedAt().AsTime().Equal(row.CreatedAt),
		"created_at is the stored creation time, with no precision lost to formatting")

	listed, err := svc.ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.NoError(t, err)
	require.Len(t, listed.GetWorkspaces(), 1)
	assert.True(t, listed.GetWorkspaces()[0].GetCreatedAt().AsTime().Equal(row.CreatedAt),
		"the listing reports the same instant as the single read")
}

// A delegation bearer authenticates AS its user, so it lists exactly what that
// user owns -- no more, and no less than a session would. The workspace pin
// that used to narrow this to one id is gone; what still bounds the bearer is
// which WORKER it may reach, which this RPC does not touch.
func TestWorkspaceService_ListWorkspaces_DelegationSeesTheOwnersWorkspaces(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "alice")
	wsA := storetest.SeedWorkspace(t, st, user.ID)
	wsB := storetest.SeedWorkspace(t, st, user.ID)
	// Another user's workspace, to prove the listing is still owner-scoped.
	other := storetest.SeedUser(t, st, "bob")
	storetest.SeedWorkspace(t, st, other.ID)

	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{
		ID:         userid.MustNew(user.ID),
		Credential: auth.DelegationCredential("test-delegation", "worker-mint"),
	})

	resp, err := svc.ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.NoError(t, err)
	ids := make([]string, 0, len(resp.GetWorkspaces()))
	for _, ws := range resp.GetWorkspaces() {
		ids = append(ids, ws.GetId())
	}
	assert.ElementsMatch(t, []string{wsA, wsB}, ids,
		"a delegation bearer reads its user's workspaces, and only those")
}

func TestWorkspaceService_GetWorkspace_NonOwnerIsDenied(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "owner")
	other := storetest.SeedUser(t, st, "other")
	wsID := storetest.SeedWorkspace(t, st, owner.ID)

	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(other.ID)})

	_, err := svc.GetWorkspace(ctx, &leapmuxv1.GetWorkspaceRequest{
		WorkspaceId: wsID,
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err),
		"a non-owner must be denied access to someone else's workspace")

	// The owner still reads it.
	ownerCtx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(owner.ID)})
	resp, err := svc.GetWorkspace(ownerCtx, &leapmuxv1.GetWorkspaceRequest{
		WorkspaceId: wsID,
	})
	require.NoError(t, err)
	assert.Equal(t, wsID, resp.GetWorkspace().GetId())
}

func TestWorkspaceService_LocateTile_FindsByWorkspaceRoot(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "alice")
	ws := storetest.SeedWorkspace(t, st, user.ID)
	uid := userid.MustNew(user.ID)
	require.NoError(t, st.Layout().UpsertNode(context.Background(), store.UpsertLayoutNodeParams{
		UserID: uid, NodeID: "root-1", WorkspaceID: ws, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))

	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: uid})

	resp, err := svc.LocateTile(ctx, &leapmuxv1.LocateTileRequest{TileId: "root-1"})
	require.NoError(t, err)
	assert.Equal(t, ws, resp.GetWorkspaceId())
}

func TestWorkspaceService_LocateTile_FindsNestedNodeByWorkspaceID(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "alice")
	ws := storetest.SeedWorkspace(t, st, user.ID)
	uid := userid.MustNew(user.ID)
	for _, n := range []store.UpsertLayoutNodeParams{
		{UserID: uid, NodeID: "root-1", WorkspaceID: ws, Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT},
		{UserID: uid, NodeID: "mid-1", WorkspaceID: ws, Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT, ParentID: "root-1", Position: "a"},
		{UserID: uid, NodeID: "leaf-1", WorkspaceID: ws, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentID: "mid-1", Position: "a"},
	} {
		require.NoError(t, st.Layout().UpsertNode(context.Background(), n))
	}

	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: uid})

	resp, err := svc.LocateTile(ctx, &leapmuxv1.LocateTileRequest{TileId: "leaf-1"})
	require.NoError(t, err)
	assert.Equal(t, ws, resp.GetWorkspaceId())
}

func TestWorkspaceService_LocateTile_RejectsEmptyTileID(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "alice")
	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(user.ID)})

	_, err := svc.LocateTile(ctx, &leapmuxv1.LocateTileRequest{TileId: ""})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWorkspaceService_LocateTile_NotFoundForUnknownTile(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "alice")
	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(user.ID)})

	_, err := svc.LocateTile(ctx, &leapmuxv1.LocateTileRequest{TileId: "ghost"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestWorkspaceService_LocateTile_TransientStoreErrorIsRetryable(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	user := storetest.SeedUser(t, st, "alice")

	svc := service.NewWorkspaceService(archiveFailureStore{Store: st, failTabs: true}, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(user.ID)})

	_, err := svc.LocateTile(ctx, &leapmuxv1.LocateTileRequest{TileId: "missing"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err),
		"a transient layout store failure must be retryable Internal, not NotFound")
}

// --- SetWorkspacePinned ---
//
// An archived workspace is read-only everywhere in the app: the tab bar's `+`
// disappears, the branch menu is hidden, and `isWorkspaceMutatable` states the
// rule. Hiding the menu item is not enforcement, though -- SetWorkspacePinned is
// reachable from the CLI and from any client -- so the hub refuses it too.
//
// The user goes through service.CreateUser rather than storetest.SeedUser:
// SeedUser writes the user row alone, and a user with no sections can never
// have an archived workspace, so every assertion below would pass vacuously.
// CreateUser is the production path and seeds the defaults in the same
// transaction.
func seedUserWithSections(t *testing.T, st store.Store, username string) *store.User {
	t.Helper()
	// A literal, not `password.Hash`: nothing here verifies a password, and
	// deriving one costs an Argon2id pass over 19 MiB per call. `storetest`
	// seeds the same way.
	user, err := service.CreateUser(context.Background(), st, service.CreateUserParams{
		Username:              username,
		PasswordHash:          "hash-" + username,
		DisplayName:           username,
		FirstCredentialExempt: true,
	})
	require.NoError(t, err)
	return user
}

// The id of the seeded section of one built-in type, for `userID`.
func sectionIDOfType(t *testing.T, st store.Store, userID string, sectionType leapmuxv1.SectionType) string {
	t.Helper()
	sections, err := st.WorkspaceSections().ListByUserID(context.Background(), userid.MustNew(userID))
	require.NoError(t, err)
	for _, sec := range sections {
		if sec.SectionType == sectionType {
			return sec.ID
		}
	}
	require.FailNowf(t, "no seeded section", "type %v", sectionType)
	return ""
}

func placeWorkspaceInSection(t *testing.T, st store.Store, userID, workspaceID, sectionID string) {
	t.Helper()
	require.NoError(t, st.WorkspaceSectionItems().Set(context.Background(), store.SetWorkspaceSectionItemParams{
		UserID:      userid.MustNew(userID),
		WorkspaceID: workspaceID,
		SectionID:   sectionID,
		Position:    "n",
	}))
}

// moveWorkspaceEnv is one user with the seeded sections and
// one workspace in Workspaces that hosts tabs on two workers.
type moveWorkspaceEnv struct {
	st           store.Store
	owner        userid.UserID
	workspaceID  string
	inProgressID string
	archivedID   string
	workerA      string
	workerB      string
	nudges       *nudgeRecorder
	svc          *service.WorkspaceService
}

func newMoveWorkspaceEnv(t *testing.T, username string) moveWorkspaceEnv {
	t.Helper()
	ctx := context.Background()
	st := hubtestutil.OpenTestStore(t)
	user := seedUserWithSections(t, st, username)
	owner := userid.MustNew(user.ID)
	env := moveWorkspaceEnv{
		st:           st,
		owner:        owner,
		workspaceID:  storetest.SeedWorkspace(t, st, user.ID),
		inProgressID: sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS),
		archivedID:   sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED),
		nudges:       &nudgeRecorder{},
	}
	placeWorkspaceInSection(t, st, user.ID, env.workspaceID, env.inProgressID)

	workerA := storetest.SeedWorker(t, st, user.ID)
	workerB := storetest.SeedWorker(t, st, user.ID)
	env.workerA, env.workerB = workerA.ID, workerB.ID
	for _, tileID := range []string{"tile-a", "tile-b"} {
		require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: owner, NodeID: tileID, WorkspaceID: env.workspaceID,
			Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
	}
	for _, tab := range []store.UpsertLayoutTabParams{
		{UserID: owner, WorkspaceID: env.workspaceID, WorkerID: workerA.ID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "agent-a", TileID: "tile-a", Position: "a"},
		{UserID: owner, WorkspaceID: env.workspaceID, WorkerID: workerA.ID, TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabID: "file-a", TileID: "tile-a", Position: "b"},
		{UserID: owner, WorkspaceID: env.workspaceID, WorkerID: workerB.ID, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabID: "terminal-b", TileID: "tile-b", Position: "c"},
	} {
		require.NoError(t, st.Layout().UpsertTab(ctx, tab))
	}
	env.svc = service.NewWorkspaceService(st, env.nudges)
	return env
}

// The archive states a caller can hold for a workspace, as MoveWorkspace's
// expected_archive_state carries them.
const (
	expectActive   = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
	expectArchived = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED
)

// move asks the hub to move the env's workspace, stating `expected` as the
// archive state that the caller holds for it.
func (e moveWorkspaceEnv) move(ctx context.Context, sectionID, position string, expected leapmuxv1.WorkspaceArchiveState) error {
	_, err := e.svc.MoveWorkspace(ctx, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId: e.workspaceID, SectionId: sectionID, Position: position, ExpectedArchiveState: expected,
	})
	return err
}

func (e moveWorkspaceEnv) item(t *testing.T) *store.WorkspaceSectionItem {
	t.Helper()
	item, err := e.st.WorkspaceSectionItems().Get(context.Background(), store.GetWorkspaceSectionItemParams{UserID: e.owner, WorkspaceID: e.workspaceID})
	require.NoError(t, err)
	return item
}

func (e moveWorkspaceEnv) ownerCtx() context.Context {
	return auth.WithUser(context.Background(), &auth.UserInfo{ID: e.owner})
}

func (e moveWorkspaceEnv) bearerCtx() context.Context {
	return auth.WithUser(context.Background(), &auth.UserInfo{ID: e.owner, Credential: auth.DelegationCredential("d1", "worker-mint")})
}

// A pin refuses a close, but not a deletion. Nobody can unpin a tab of an archived
// workspace, so a refusal would make Empty Archive fail.
func TestWorkspaceService_DeleteWorkspace_ClosesPinnedTabs(t *testing.T) {
	t.Parallel()
	for _, archived := range []bool{false, true} {
		t.Run(fmt.Sprintf("archived=%t", archived), func(t *testing.T) {
			t.Parallel()
			env := newMoveWorkspaceEnv(t, "delete-pinned")
			ctx := env.ownerCtx()
			require.NoError(t, env.st.Layout().UpdateTabPinned(ctx, store.UpdateTabPinnedParams{
				UserID: env.owner, TabID: "agent-a", Pinned: true, Position: "a", UpdatedRev: 1,
			}))
			if archived {
				require.NoError(t, env.move(ctx, env.archivedID, "n", expectActive))
			}

			response, err := env.svc.DeleteWorkspace(ctx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: env.workspaceID})
			require.NoError(t, err)

			var closed []string
			for _, worker := range response.GetWorkerTabs() {
				for _, tab := range worker.GetTabs() {
					closed = append(closed, tab.GetTabId())
				}
			}
			assert.ElementsMatch(t, []string{"agent-a", "file-a", "terminal-b"}, closed)
			_, err = env.st.Layout().GetTab(ctx, env.owner, "agent-a")
			require.ErrorIs(t, err, store.ErrNotFound)
		})
	}
}

func TestWorkspaceService_DeleteWorkspace_RequireArchived(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "delete-restored")
	ctx := env.ownerCtx()
	require.NoError(t, env.move(ctx, env.archivedID, "", expectActive))
	require.NoError(t, env.move(ctx, env.inProgressID, "", expectArchived))
	before, err := env.st.UserSync().GetRev(ctx, env.owner)
	require.NoError(t, err)
	req := &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: env.workspaceID, RequireArchived: true}
	_, err = env.svc.DeleteWorkspace(ctx, req)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, env.inProgressID, env.item(t).SectionID)
	tabs, err := env.st.Layout().ListTabsByWorkspace(ctx, env.owner, env.workspaceID)
	require.NoError(t, err)
	assert.Len(t, tabs, 3)
	after, err := env.st.UserSync().GetRev(ctx, env.owner)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	require.NoError(t, env.move(ctx, env.archivedID, "", expectActive))
	resp, err := env.svc.DeleteWorkspace(ctx, req)
	require.NoError(t, err)
	assert.Len(t, resp.GetWorkerTabs(), 2)
}

func TestWorkspaceService_MoveWorkspace_StaleOrder(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"sequence", "source", "anchor", "both"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			e := newMoveWorkspaceEnv(t, "order-"+scenario)
			ctx := e.ownerCtx()
			anchor, err := e.svc.CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
			require.NoError(t, err)
			req := &leapmuxv1.MoveWorkspaceRequest{WorkspaceId: e.workspaceID, SectionId: e.inProgressID, ExpectedArchiveState: expectActive, AnchorWorkspaceId: anchor.GetWorkspace().GetId(), ClientId: "device:workspace-order", ClientSeq: 1, ExpectedPinned: new(false)}
			if scenario == "sequence" {
				req.ClientSeq, req.AfterAnchor = 2, true
				_, err = e.svc.MoveWorkspace(ctx, req)
				require.NoError(t, err)
				req.ClientSeq, req.AfterAnchor = 1, false
			} else {
				for part, ws := range map[string]string{"source": e.workspaceID, "anchor": req.AnchorWorkspaceId} {
					if part == scenario || scenario == "both" {
						_, err = e.svc.SetWorkspacePinned(ctx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: ws, Pinned: true})
						require.NoError(t, err)
					}
				}
			}
			type order struct {
				items    []store.WorkspaceSectionItem
				rev, ack uint64
			}
			read := func() order {
				t.Helper()
				items, err := e.st.WorkspaceSectionItems().ListByUser(ctx, e.owner)
				require.NoError(t, err)
				rev, err := e.st.UserSync().GetRev(ctx, e.owner)
				require.NoError(t, err)
				ack, err := e.st.UserSync().GetClientAck(ctx, e.owner, req.ClientId)
				require.NoError(t, err)
				return order{items, rev, ack}
			}
			before := read()
			_, err = e.svc.MoveWorkspace(ctx, req)
			assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
			assert.Equal(t, before, read())
		})
	}
}

func assertLayoutHead(t *testing.T, st store.Store, owner userid.UserID) uint64 {
	t.Helper()
	head, err := st.UserSync().GetRev(t.Context(), owner)
	require.NoError(t, err)
	marker, err := st.UserSync().GetLastLayoutRev(t.Context(), owner)
	require.NoError(t, err)
	require.Positive(t, head)
	assert.Equal(t, head, marker)
	return head
}
func TestWorkspaceService_MoveWorkspace_SharedOrder(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "shared-order")
	ctx := env.ownerCtx()
	first, err := env.svc.CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	last, err := env.svc.CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)

	assertLayoutHead(t, env.st, env.owner)
	req := &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId: env.workspaceID, SectionId: env.inProgressID, ExpectedArchiveState: expectActive,
		AnchorWorkspaceId: first.GetWorkspace().GetId(), AfterAnchor: true,
	}
	_, err = env.svc.MoveWorkspace(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, env.inProgressID, env.item(t).SectionID)
	placement := func(id string) *store.WorkspaceSectionItem {
		t.Helper()
		row, err := env.st.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{UserID: env.owner, WorkspaceID: id})
		require.NoError(t, err)
		return row
	}
	a, b := placement(first.GetWorkspace().GetId()), placement(last.GetWorkspace().GetId())
	assert.Empty(t, a.SectionID)
	assert.Empty(t, b.SectionID)
	assert.Less(t, a.Position, env.item(t).Position)
	assert.Less(t, env.item(t).Position, b.Position)

	req.WorkspaceId, req.AnchorWorkspaceId = last.GetWorkspace().GetId(), first.GetWorkspace().GetId()
	req.AfterAnchor = false
	_, err = env.svc.MoveWorkspace(ctx, req)
	require.NoError(t, err)
	moved := placement(last.GetWorkspace().GetId())
	assert.Empty(t, moved.SectionID)
	assert.Less(t, moved.Position, a.Position)

	require.NoError(t, env.move(ctx, env.archivedID, "", expectActive))
	req.WorkspaceId, req.ExpectedArchiveState = env.workspaceID, expectArchived
	_, err = env.svc.MoveWorkspace(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, env.inProgressID, env.item(t).SectionID)
	assert.Less(t, moved.Position, env.item(t).Position)
	assert.Less(t, env.item(t).Position, a.Position)
}

func TestWorkspaceService_MoveWorkspace_SpacesTiedRanks(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "tied-rank")
	ctx := env.ownerCtx()
	for _, section := range []string{env.inProgressID, ""} {
		ws := storetest.SeedWorkspace(t, env.st, env.owner.String())
		require.NoError(t, env.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: env.owner, WorkspaceID: ws, SectionID: section, Position: "n",
		}))
	}
	list := func() []store.WorkspaceSectionItem {
		t.Helper()
		items, err := env.st.WorkspaceSectionItems().ListByUser(ctx, env.owner)
		require.NoError(t, err)
		return items
	}
	peers := slices.DeleteFunc(list(), func(i store.WorkspaceSectionItem) bool { return i.WorkspaceID == env.workspaceID })
	require.Len(t, peers, 2)
	_, err := env.svc.MoveWorkspace(ctx, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId: env.workspaceID, SectionId: env.inProgressID, ExpectedArchiveState: expectActive,
		AnchorWorkspaceId: peers[0].WorkspaceID, AfterAnchor: true,
	})
	require.NoError(t, err)
	items := list()
	require.Len(t, items, 3)
	assert.Equal(t, env.workspaceID, items[1].WorkspaceID)
	assert.Equal(t, peers[0].SectionID, items[0].SectionID)
	assert.Equal(t, peers[1].SectionID, items[2].SectionID)
	assert.Less(t, items[0].Position, items[1].Position)
	assert.Less(t, items[1].Position, items[2].Position)
}

// A stored rank that no rank generator can extend would put a later move in a
// wrong place, or store text that no client can read.
func TestWorkspaceService_MoveWorkspace_RefusesAMalformedRank(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "malformed-rank")
	before := env.item(t)
	for _, position := range []string{"a", "na", "N", "0", "é"} {
		err := env.move(env.ownerCtx(), env.inProgressID, position, expectActive)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "%q", position)
		assert.Equal(t, before, env.item(t), "%q", position)
	}
}

// When no valid rank fits beside a row, the move gives every row a new rank and
// keeps the visible order.
func TestWorkspaceService_MoveWorkspace_RespacesBesideAMalformedRank(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "malformed-neighbor")
	ctx := env.ownerCtx()
	neighbor := storetest.SeedWorkspace(t, env.st, env.owner.String())
	require.NoError(t, env.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID: env.owner, WorkspaceID: neighbor, SectionID: env.inProgressID, Position: "é",
	}))

	_, err := env.svc.MoveWorkspace(ctx, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId: env.workspaceID, SectionId: env.inProgressID, ExpectedArchiveState: expectActive,
		AnchorWorkspaceId: neighbor,
	})
	require.NoError(t, err)

	items, err := env.st.WorkspaceSectionItems().ListByUser(ctx, env.owner)
	require.NoError(t, err)
	order := make([]string, 0, len(items))
	for _, item := range items {
		assert.True(t, lexorank.Valid(item.Position), "%q", item.Position)
		order = append(order, item.WorkspaceID)
	}
	assert.Equal(t, []string{env.workspaceID, neighbor}, order)
}

func TestWorkspaceService_MoveWorkspace_RejectsInvalidAnchor(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "invalid-anchor")
	ctx := env.ownerCtx()
	before := env.item(t)
	for _, anchor := range []string{env.workspaceID, "missing"} {
		_, err := env.svc.MoveWorkspace(ctx, &leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId: env.workspaceID, SectionId: env.inProgressID, ExpectedArchiveState: expectActive,
			AnchorWorkspaceId: anchor,
		})
		require.Error(t, err)
		assert.Equal(t, before, env.item(t))
	}
}

// The destination section decides the archive state, and the Hub owns the
// Worker delivery, so the nudge set IS the observable: every worker hosting one
// of the workspace's tabs is told once per move that crosses the archive
// boundary, including the one that hosts only a payload-backed tab.
func TestWorkspaceService_MoveWorkspace_ArchivesAndUnarchivesByTheSectionTypeAndNudges(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-archive")
	ctx := context.Background()
	existingArchived := storetest.SeedWorkspace(t, env.st, env.owner.String())
	require.NoError(t, env.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID: env.owner, WorkspaceID: existingArchived, SectionID: env.archivedID, Position: "x",
	}))
	existingActive := storetest.SeedWorkspace(t, env.st, env.owner.String())
	require.NoError(t, env.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID: env.owner, WorkspaceID: existingActive, SectionID: env.inProgressID, Position: "y",
	}))

	require.NoError(t, env.move(env.ownerCtx(), env.archivedID, "", expectActive))
	archived := env.item(t)
	stamp := assertLayoutHead(t, env.st, env.owner)
	assert.Equal(t, stamp, archived.ArchivedLayoutRev)

	assert.Equal(t, env.archivedID, archived.SectionID, "into Archived archives the workspace")
	// The rank sorts after the destination's tail; its exact spelling carries a
	// per-workspace tie-break, so assert the ORDER rather than the literal.
	assert.Greater(t, archived.Position, "x", "an empty position appends after the destination tail")
	assert.ElementsMatch(t, []string{env.workerA, env.workerB}, env.nudges.snapshot())

	// A repeat changes no archive state, so it has nothing to deliver. It also
	// must not move the workspace again, or every repeat would reorder the
	// sidebar.
	require.NoError(t, env.move(env.ownerCtx(), env.archivedID, "", expectArchived))

	assert.Equal(t, stamp, env.item(t).ArchivedLayoutRev)
	current, err := env.st.UserSync().GetLastLayoutRev(ctx, env.owner)
	require.NoError(t, err)
	assert.Equal(t, stamp, current)
	assert.Len(t, env.nudges.snapshot(), 2, "a repeat adds no nudge")
	assert.Equal(t, archived.Position, env.item(t).Position, "a repeat keeps the workspace's rank")

	require.NoError(t, env.move(env.ownerCtx(), env.inProgressID, "", expectArchived))
	assert.Len(t, env.nudges.snapshot(), 4, "out of Archived nudges every affected Worker too")
	unarchived := env.item(t)
	assert.Zero(t, unarchived.ArchivedLayoutRev)
	assert.Greater(t, assertLayoutHead(t, env.st, env.owner), stamp)

	assert.Equal(t, env.inProgressID, unarchived.SectionID, "out of Archived unarchives the workspace")
	assert.Greater(t, unarchived.Position, "y")
}

// A move that stays on one side of the archive boundary still places the
// workspace exactly where the caller asked, and nudges nobody: it changes no
// archive state, so no Worker has anything to apply.
func TestWorkspaceService_MoveWorkspace_SameSideSetsThePositionAndNudgesNobody(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-same-side")

	require.NoError(t, env.move(env.ownerCtx(), env.inProgressID, "q", expectActive))
	item := env.item(t)
	assert.Equal(t, env.inProgressID, item.SectionID)
	assert.Equal(t, "q", item.Position, "an explicit rank is used verbatim, so a drop keeps its place")
	assert.Empty(t, env.nudges.snapshot(), "a reorder costs no reconcile pass")

	require.NoError(t, env.move(env.ownerCtx(), env.archivedID, "q", expectActive))
	archived := env.item(t)
	head := assertLayoutHead(t, env.st, env.owner)
	require.Equal(t, head, archived.ArchivedLayoutRev)
	require.NoError(t, env.move(env.ownerCtx(), env.archivedID, "r", expectArchived))
	reordered := env.item(t)
	assert.Equal(t, "r", reordered.Position, "a reorder inside Archived moves the workspace too")
	assert.Equal(t, archived.ArchivedLayoutRev, reordered.ArchivedLayoutRev)
	layoutHead, err := env.st.UserSync().GetLastLayoutRev(t.Context(), env.owner)
	require.NoError(t, err)
	assert.Equal(t, head, layoutHead)
	assert.ElementsMatch(t, []string{env.workerA, env.workerB}, env.nudges.snapshot(), "only the move into Archived needs a reconcile pass")
}

// A move that stays on one side costs no tab read: the failing read below stays
// unreached, so the move succeeds.
func TestWorkspaceService_MoveWorkspace_SameSideReadsNoTabs(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-same-side-no-read")
	svc := service.NewWorkspaceService(archiveFailureStore{Store: env.st, failTabs: true}, env.nudges)

	_, err := svc.MoveWorkspace(env.ownerCtx(), &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId: env.workspaceID, SectionId: env.inProgressID, Position: "q", ExpectedArchiveState: expectActive,
	})
	require.NoError(t, err)
	assert.Equal(t, env.inProgressID, env.item(t).SectionID)
}

// Restoring a workspace and setting its rank are one operation.
func TestWorkspaceService_MoveWorkspace_UnarchivesAtRequestedPosition(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-unarchive-position")
	placeWorkspaceInSection(t, env.st, env.owner.String(), env.workspaceID, env.archivedID)

	require.NoError(t, env.move(env.ownerCtx(), env.inProgressID, "q", expectArchived))
	item := env.item(t)
	assert.Equal(t, env.inProgressID, item.SectionID)
	assert.Equal(t, "q", item.Position)
}

// A prompt-injectable agent holds a delegation bearer. It may reorder the
// sidebar, but crossing the archive boundary stops or resumes every process of
// the workspace, so it may not do that.
func TestWorkspaceService_MoveWorkspace_RefusesADelegationBearerOnlyAcrossTheArchiveBoundary(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-bearer")

	require.NoError(t, env.move(env.bearerCtx(), env.inProgressID, "q", expectActive), "a same-side move is allowed")
	assert.Equal(t, env.inProgressID, env.item(t).SectionID)
	assert.Empty(t, env.nudges.snapshot(), "a bearer's same-side move reaches no worker")

	err := env.move(env.bearerCtx(), env.archivedID, "", expectActive)
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Equal(t, env.inProgressID, env.item(t).SectionID, "a refused move moves nothing")
	assert.Empty(t, env.nudges.snapshot(), "a refused move nudges nobody")
}

func TestWorkspaceService_MoveWorkspace_RefusesABadDestination(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-bad-destination")
	stranger := seedUserWithSections(t, env.st, "move-bad-destination-stranger")
	strangerSection := sectionIDOfType(t, env.st, stranger.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
	filesID := sectionIDOfType(t, env.st, env.owner.String(), leapmuxv1.SectionType_SECTION_TYPE_FILES)

	for _, tc := range []struct {
		name      string
		sectionID string
		want      connect.Code
	}{
		{"an empty section id", "", connect.CodeInvalidArgument},
		{"a section that cannot hold a workspace", filesID, connect.CodeInvalidArgument},
		// NotFound, so the parameter cannot probe which section ids exist.
		{"another user's section", strangerSection, connect.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := env.move(env.ownerCtx(), tc.sectionID, "", expectActive)
			require.Error(t, err)
			assert.Equal(t, tc.want, connect.CodeOf(err))
			assert.Equal(t, env.inProgressID, env.item(t).SectionID, "a refused destination moves nothing")
		})
	}
	assert.Empty(t, env.nudges.snapshot(), "a refused move nudges nobody")
}

// No event tells other clients about a section move, so a client's sidebar can
// hold an archive state that another device already changed. The destination
// decides the archive state, so a drop from that stale sidebar would silently
// archive or unarchive the workspace, and stop or resume its processes. The
// caller therefore states the archive state it holds, and the hub refuses the
// move when the stored state differs.
func TestWorkspaceService_MoveWorkspace_RefusesAStaleArchiveState(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-stale-state")

	require.NoError(t, env.move(env.ownerCtx(), env.archivedID, "", expectActive))
	require.Equal(t, env.archivedID, env.item(t).SectionID)
	nudgesAfterArchive := len(env.nudges.snapshot())

	// A second device still shows the workspace active, and its user drops it
	// into In progress: a reorder in that device's view, an unarchive in fact.
	err := env.move(env.ownerCtx(), env.inProgressID, "q", expectActive)
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, env.archivedID, env.item(t).SectionID, "a refused move leaves the workspace archived")
	assert.Len(t, env.nudges.snapshot(), nudgesAfterArchive, "a refused move nudges nobody")

	// The same holds in the other direction: a device that still shows the
	// workspace archived cannot reorder it inside Archived after a restore.
	require.NoError(t, env.move(env.ownerCtx(), env.inProgressID, "", expectArchived))
	nudgesAfterUnarchive := len(env.nudges.snapshot())
	err = env.move(env.ownerCtx(), env.archivedID, "q", expectArchived)
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Equal(t, env.inProgressID, env.item(t).SectionID, "a refused move leaves the workspace where it was")
	assert.Len(t, env.nudges.snapshot(), nudgesAfterUnarchive, "a refused move nudges nobody")
}

// The expected archive state is required. A caller that sends none, or a value
// that is neither ACTIVE nor ARCHIVED, states nothing the hub can compare, so
// the hub refuses the request before it reads any state.
func TestWorkspaceService_MoveWorkspace_RefusesAMissingExpectedArchiveState(t *testing.T) {
	t.Parallel()
	env := newMoveWorkspaceEnv(t, "move-missing-state")

	for _, tc := range []struct {
		name     string
		expected leapmuxv1.WorkspaceArchiveState
	}{
		{"UNSPECIFIED", leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_UNSPECIFIED},
		{"a value the enum does not declare", leapmuxv1.WorkspaceArchiveState(99)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := env.move(env.ownerCtx(), env.archivedID, "", tc.expected)
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			assert.Equal(t, env.inProgressID, env.item(t).SectionID, "a refused move moves nothing")
		})
	}
	assert.Empty(t, env.nudges.snapshot(), "a refused move nudges nobody")
}

// TestWorkspaceService_MoveWorkspace_ConcurrentMovesGetDistinctRanks pins the
// rank tie-break. Two workspaces that move against the same destination tail
// must not land on the same lexorank: two items in a tie come back in
// planner-defined order, which the user sees as the sidebar reshuffling the
// whole set on every refresh. Sequencing the calls client-side does not fix it,
// because a second browser or a second device defeats that.
func TestWorkspaceService_MoveWorkspace_ConcurrentMovesGetDistinctRanks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := hubtestutil.OpenTestStore(t)
	user := seedUserWithSections(t, st, "archive-rank-owner")
	owner := userid.MustNew(user.ID)
	inProgressID := sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
	archivedID := sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)

	svc := service.NewWorkspaceService(st, &nudgeRecorder{})
	authCtx := auth.WithUser(ctx, &auth.UserInfo{ID: owner})

	// Every workspace here moves into an EMPTY destination, so all three read
	// the same tail ("") and compute their rank from it -- which is what two
	// overlapping transactions observe at READ COMMITTED, without needing real
	// concurrency to reproduce it.
	positions := make(map[string]string)
	for _, name := range []string{"ws-one", "ws-two", "ws-three"} {
		workspaceID := storetest.SeedWorkspace(t, st, user.ID)
		require.NoError(t, st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: owner, WorkspaceID: workspaceID, SectionID: inProgressID, Position: "n",
		}))
		_, err := svc.MoveWorkspace(authCtx, &leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId:          workspaceID,
			SectionId:            archivedID,
			ExpectedArchiveState: expectActive,
		})
		require.NoError(t, err)
		item, err := st.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{
			UserID: owner, WorkspaceID: workspaceID,
		})
		require.NoError(t, err)
		// Delete the row again, so the next workspace reads the same empty
		// tail this one did instead of appending after it.
		require.NoError(t, st.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{
			UserID: owner, WorkspaceID: workspaceID,
		}))
		for other, position := range positions {
			assert.NotEqual(t, position, item.Position,
				"%s and %s must not share a rank in the destination section", other, name)
		}
		positions[name] = item.Position
	}
	assert.Len(t, positions, 3)
}

func TestWorkspaceService_MoveWorkspace_RefusesForeignWorkspace(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	owner := seedUserWithSections(t, st, "archive-owner")
	stranger := seedUserWithSections(t, st, "archive-stranger")
	workspaceID := storetest.SeedWorkspace(t, st, owner.ID)
	svc := service.NewWorkspaceService(st, nil)
	ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: userid.MustNew(stranger.ID)})

	_, err := svc.MoveWorkspace(ctx, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId:          workspaceID,
		SectionId:            sectionIDOfType(t, st, stranger.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED),
		ExpectedArchiveState: expectActive,
	})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

type archiveFailureStore struct {
	store.Store
	failMove bool
	failTabs bool
	failAck  bool
}

func (s archiveFailureStore) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		s.Store = tx
		return fn(s)
	})
}

func (s archiveFailureStore) WorkspaceSectionItems() store.WorkspaceSectionItemStore {
	return archiveFailureSectionItems{WorkspaceSectionItemStore: s.Store.WorkspaceSectionItems(), fail: s.failMove}
}

func (s archiveFailureStore) Layout() store.LayoutStore {
	return archiveFailureLayout{LayoutStore: s.Store.Layout(), fail: s.failTabs}
}

type archiveFailureSectionItems struct {
	store.WorkspaceSectionItemStore
	fail bool
}

func (s archiveFailureSectionItems) Set(ctx context.Context, p store.SetWorkspaceSectionItemParams) error {
	if s.fail {
		return errors.New("forced section move failure")
	}
	return s.WorkspaceSectionItemStore.Set(ctx, p)
}

type archiveFailureLayout struct {
	store.LayoutStore
	fail bool
}

func (s archiveFailureLayout) ListTabsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]store.LayoutTab, error) {
	if s.fail {
		return nil, errors.New("forced tab read failure")
	}
	return s.LayoutStore.ListTabsByWorkspace(ctx, userID, workspaceID)
}

func (s archiveFailureLayout) LocateTile(ctx context.Context, userID userid.UserID, tileID string) (*store.LayoutNode, error) {
	if s.fail {
		return nil, errors.New("forced tile read failure")
	}
	return s.LayoutStore.LocateTile(ctx, userID, tileID)
}

func TestWorkspaceService_MoveWorkspace_RollsBackTransactionFailures(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name     string
		username string
		failMove bool
		failTabs bool
	}{
		{name: "section move", username: "section-move", failMove: true},
		{name: "tab read", username: "tab-read", failTabs: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			base := hubtestutil.OpenTestStore(t)
			user := seedUserWithSections(t, base, "archive-failure-"+testCase.username)
			owner := userid.MustNew(user.ID)
			workspaceID := storetest.SeedWorkspace(t, base, user.ID)
			inProgressID := sectionIDOfType(t, base, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
			placeWorkspaceInSection(t, base, user.ID, workspaceID, inProgressID)
			nudges := &nudgeRecorder{}
			svc := service.NewWorkspaceService(archiveFailureStore{
				Store: base, failMove: testCase.failMove, failTabs: testCase.failTabs,
			}, nudges)
			ctx := auth.WithUser(context.Background(), &auth.UserInfo{ID: owner})

			_, err := svc.MoveWorkspace(ctx, &leapmuxv1.MoveWorkspaceRequest{
				WorkspaceId:          workspaceID,
				SectionId:            sectionIDOfType(t, base, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED),
				ExpectedArchiveState: expectActive,
			})
			require.Error(t, err)
			assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
			item, getErr := base.WorkspaceSectionItems().Get(context.Background(), store.GetWorkspaceSectionItemParams{
				UserID: owner, WorkspaceID: workspaceID,
			})
			require.NoError(t, getErr)
			assert.Equal(t, inProgressID, item.SectionID)
			assert.Empty(t, nudges.snapshot())
		})
	}
}

// An UNPLACED workspace is not archived. A workspace created by the CLI has no
// section item until the client files it, and the sidebar shows it under In
// progress; refusing the pin there would break the ordinary case.
func TestWorkspaceService_SetWorkspacePinned_ChangesAnUnplacedWorkspace(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	user := seedUserWithSections(t, st, "rename-unplaced")
	workspaceID := storetest.SeedWorkspace(t, st, user.ID)

	svc := service.NewWorkspaceService(st, nil)
	authCtx := auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(user.ID)})
	_, err := svc.SetWorkspacePinned(authCtx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: workspaceID, Pinned: true})
	require.NoError(t, err)

	ws, err := st.Workspaces().GetByID(ctx, workspaceID)
	require.NoError(t, err)
	assert.True(t, ws.Pinned)
}

// Unarchiving is a MoveWorkspace, which stays unguarded by design -- archive
// and unarchive are the same call, distinguished only by the section id. A
// workspace moved back out accepts a pin again.
func TestWorkspaceService_SetWorkspacePinned_AllowedAgainAfterUnarchive(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	user := seedUserWithSections(t, st, "rename-unarchived")
	workspaceID := storetest.SeedWorkspace(t, st, user.ID)
	placeWorkspaceInSection(t, st, user.ID, workspaceID,
		sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED))
	placeWorkspaceInSection(t, st, user.ID, workspaceID,
		sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS))

	svc := service.NewWorkspaceService(st, nil)
	authCtx := auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(user.ID)})
	_, err := svc.SetWorkspacePinned(authCtx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: workspaceID, Pinned: true})
	require.NoError(t, err)

	ws, err := st.Workspaces().GetByID(ctx, workspaceID)
	require.NoError(t, err)
	assert.True(t, ws.Pinned)
}

// Another user cannot archive the caller's workspace, so the caller's own
// workspace still accepts a pin: the composite placement key refuses a second
// user's placement of it outright.
func TestWorkspaceService_SetWorkspacePinned_AnotherUserCannotArchiveTheWorkspace(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	owner := seedUserWithSections(t, st, "rename-owner")
	other := seedUserWithSections(t, st, "rename-other")
	workspaceID := storetest.SeedWorkspace(t, st, owner.ID)
	placeWorkspaceInSection(t, st, owner.ID, workspaceID,
		sectionIDOfType(t, st, owner.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS))
	// The OTHER user tries to file the same workspace id into THEIR archive.
	require.Error(t, st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID:      userid.MustNew(other.ID),
		WorkspaceID: workspaceID,
		SectionID:   sectionIDOfType(t, st, other.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED),
		Position:    "n",
	}), "a placement of another user's workspace must not be storable")

	svc := service.NewWorkspaceService(st, nil)
	authCtx := auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(owner.ID)})
	_, err := svc.SetWorkspacePinned(authCtx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: workspaceID, Pinned: true})
	require.NoError(t, err)

	ws, err := st.Workspaces().GetByID(ctx, workspaceID)
	require.NoError(t, err)
	assert.True(t, ws.Pinned)
}

// Archive then delete is a normal flow, and Delete stays unguarded.
func TestWorkspaceService_DeleteWorkspace_StillWorksOnAnArchivedWorkspace(t *testing.T) {
	t.Parallel()

	st := hubtestutil.OpenTestStore(t)
	ctx := context.Background()
	user := seedUserWithSections(t, st, "delete-archived")
	workspaceID := storetest.SeedWorkspace(t, st, user.ID)
	placeWorkspaceInSection(t, st, user.ID, workspaceID,
		sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED))

	svc := service.NewWorkspaceService(st, nil)
	authCtx := auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(user.ID)})
	_, err := svc.DeleteWorkspace(authCtx, &leapmuxv1.DeleteWorkspaceRequest{
		WorkspaceId: workspaceID,
	})
	require.NoError(t, err)

	_, getErr := st.Workspaces().GetByID(ctx, workspaceID)
	require.ErrorIs(t, getErr, store.ErrNotFound)

	// The placement goes with it. A section item states where a workspace sits,
	// so one for a workspace that no longer exists states nothing. The delete is
	// a SOFT delete, so the ON DELETE CASCADE on workspace_id never fires and
	// the row would otherwise stay for the life of the account.
	_, itemErr := st.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{
		UserID:      userid.MustNew(user.ID),
		WorkspaceID: workspaceID,
	})
	require.ErrorIs(t, itemErr, store.ErrNotFound)
}

func TestWorkspaceDeletionRevokesAViewerOmittedFromTheTabIndex(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx := t.Context()
	owner := userid.MustNew(storetest.SeedUser(t, st, "persisted-viewer-owner").ID)
	worker := storetest.SeedWorker(t, st, owner.String())
	workspace := storetest.SeedWorkspace(t, st, owner.String())
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		_, err := store.LockArtifactViewerWorkspaces(ctx, tx, owner, []string{workspace})
		if err != nil {
			return err
		}
		return tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
			TabID: "omitted-viewer", WorkerID: worker.ID, WorkspaceID: workspace,
		})
	}))

	nudge := &nudgeRecorder{}
	svc := service.NewWorkspaceService(st, nudge)
	response, err := svc.DeleteWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: owner}), &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: workspace})
	require.NoError(t, err)
	require.Empty(t, response.GetWorkerTabs())
	proved, err := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, []string{"omitted-viewer"})
	require.NoError(t, err)
	require.Equal(t, []string{"omitted-viewer"}, proved)
	require.Equal(t, []string{worker.ID}, nudge.snapshot())
}

// DeleteWorkspace locks the workspace and checks its owner itself. A zero
// caller owns nothing and another user owns none of this workspace, so both
// must be refused before the deletion revokes a viewer or touches a row.
func TestDeleteWorkspaceRefusesZeroAndForeignCallers(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx := t.Context()
	owner := storetest.SeedUser(t, st, "delete-guard-owner")
	stranger := storetest.SeedUser(t, st, "delete-guard-stranger")
	workspaceID := storetest.SeedWorkspace(t, st, owner.ID)
	svc := service.NewWorkspaceService(st, nil)

	for _, caller := range []userid.UserID{{}, userid.MustNew(stranger.ID)} {
		_, err := svc.DeleteWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: caller}), &leapmuxv1.DeleteWorkspaceRequest{
			WorkspaceId: workspaceID,
		})
		require.Error(t, err)
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		_, err = st.Workspaces().GetByID(ctx, workspaceID)
		require.NoError(t, err, "a refused deletion must leave the workspace in place")
	}

	// Control: the owner deletes it, so the refusals above are about the caller.
	_, err := svc.DeleteWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: userid.MustNew(owner.ID)}), &leapmuxv1.DeleteWorkspaceRequest{
		WorkspaceId: workspaceID,
	})
	require.NoError(t, err)
	_, err = st.Workspaces().GetByID(ctx, workspaceID)
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestCreateWorkspaceRepeatsReturnTheSameWorkspace(t *testing.T) {
	t.Parallel()
	e := newMoveWorkspaceEnv(t, "creation")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: e.owner})
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	notes, unsubscribe := broadcaster.Subscribe(t.Context(), e.owner, false)
	t.Cleanup(unsubscribe)
	svc := service.NewWorkspaceService(e.st, nil).WithBroadcaster(broadcaster)
	req := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()}
	req.SectionId, req.Pinned = e.inProgressID, true

	type result struct {
		response *leapmuxv1.CreateWorkspaceResponse
		err      error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			response, err := svc.CreateWorkspace(ctx, req)
			results <- result{response, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	workspace := first.response.GetWorkspace()
	require.True(t, proto.Equal(workspace, second.response.GetWorkspace()), "both calls return the one workspace")
	assert.Equal(t, req.GetWorkspaceId(), workspace.GetId())
	assert.Equal(t, e.owner.String(), workspace.GetCreatedBy())
	assert.NotEqual(t, first.response.GetCreated(), second.response.GetCreated(), "only one of the calls created it")
	assert.True(t, workspace.GetPinned())
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, workspace.GetArchiveState())
	<-notes
	select {
	case note := <-notes:
		t.Fatalf("a repeated create changes nothing, so it must not notify: %+v", note)
	default:
	}

	items, err := e.st.WorkspaceSectionItems().ListByUser(ctx, e.owner)
	require.NoError(t, err)
	require.Len(t, items, 2)
	item, err := e.st.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{UserID: e.owner, WorkspaceID: workspace.GetId()})
	require.NoError(t, err)
	assert.Equal(t, e.inProgressID, item.SectionID)
	assert.NotEmpty(t, item.Position)
	row, err := e.st.Workspaces().GetByID(ctx, workspace.GetId())
	require.NoError(t, err)
	require.NotEmpty(t, row.RootNodeID)
	nodes, err := e.st.Layout().ListNodesByWorkspaces(ctx, e.owner, []string{workspace.GetId()})
	require.NoError(t, err)
	require.Len(t, nodes, 1)
	assert.Equal(t, row.RootNodeID, nodes[0].NodeID)
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, nodes[0].Kind)

	// The answer of a late repeat shows what happened since, so the client can tell
	// that the user already works in the workspace.
	placeWorkspaceInSection(t, e.st, e.owner.String(), workspace.GetId(), e.archivedID)
	late, err := svc.CreateWorkspace(ctx, req)
	require.NoError(t, err)
	assert.False(t, late.GetCreated())
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, late.GetWorkspace().GetArchiveState())

	_, err = svc.DeleteWorkspace(ctx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: workspace.GetId()})
	require.NoError(t, err)
	_, err = svc.CreateWorkspace(ctx, req)
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err), "a deleted workspace keeps its ID")
	list, err := svc.ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetWorkspaces(), 1)
	assert.Equal(t, e.workspaceID, list.GetWorkspaces()[0].GetId())
}

func TestCreateWorkspaceRefusesTheIDOfAnotherUser(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner, other := storetest.SeedUser(t, st, "id-owner"), storetest.SeedUser(t, st, "id-other")
	svc := service.NewWorkspaceService(st, nil)
	req := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()}
	_, err := svc.CreateWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(owner.ID)}), req)
	require.NoError(t, err)
	response, err := svc.CreateWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(other.ID)}), req)
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	require.Nil(t, response, "the refusal shows nothing of the workspace")
}

func TestWorkspaceCreationRefusalAndAtomicRootCreation(t *testing.T) {
	t.Parallel()
	e := newMoveWorkspaceEnv(t, "refusal")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: e.owner})
	other := seedUserWithSections(t, e.st, "other")
	foreign := sectionIDOfType(t, e.st, other.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
	files := sectionIDOfType(t, e.st, e.owner.String(), leapmuxv1.SectionType_SECTION_TYPE_FILES)
	for _, tc := range []struct {
		section, workspaceID string
		code                 connect.Code
	}{
		{"", "", connect.CodeInvalidArgument}, {"", "bad", connect.CodeInvalidArgument}, {"", strings.Repeat("_", 48), connect.CodeInvalidArgument},
		{foreign, id.Generate(), connect.CodeNotFound}, {"missing", id.Generate(), connect.CodeNotFound},
		{files, id.Generate(), connect.CodeInvalidArgument}, {e.archivedID, id.Generate(), connect.CodeFailedPrecondition},
	} {
		req := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()}
		req.WorkspaceId, req.SectionId = tc.workspaceID, tc.section
		_, err := e.svc.CreateWorkspace(ctx, req)
		require.Equal(t, tc.code, connect.CodeOf(err), "%+v", tc)
	}
	req := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()}
	req.SectionId = e.inProgressID
	failed := service.NewWorkspaceService(archiveFailureStore{Store: e.st, failMove: true}, nil)
	_, err := failed.CreateWorkspace(ctx, req)
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	_, err = e.st.Workspaces().GetByIDIncludeDeleted(ctx, req.GetWorkspaceId())
	require.ErrorIs(t, err, store.ErrNotFound, "a failed creation keeps no ID")
	list, err := e.svc.ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.NoError(t, err)
	require.Len(t, list.GetWorkspaces(), 1)

	created, err := e.svc.CreateWorkspace(ctx, req)
	require.NoError(t, err)
	row, err := e.st.Workspaces().GetByID(ctx, created.GetWorkspace().GetId())
	require.NoError(t, err)
	require.NotEmpty(t, row.RootNodeID)
}

func TestSetWorkspacePinned(t *testing.T) {
	t.Parallel()
	e := newMoveWorkspaceEnv(t, "pinned")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: e.owner})
	pinned := func() bool {
		got, err := e.svc.GetWorkspace(ctx, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: e.workspaceID})
		require.NoError(t, err)
		return got.GetWorkspace().GetPinned()
	}
	for _, want := range []bool{true, true, false, false} {
		_, err := e.svc.SetWorkspacePinned(ctx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: e.workspaceID, Pinned: want})
		require.NoError(t, err)
		assert.Equal(t, want, pinned())
	}
	stranger := userid.MustNew(storetest.SeedUser(t, e.st, "pin-stranger").ID)
	_, err := e.svc.SetWorkspacePinned(auth.WithUser(t.Context(), &auth.UserInfo{ID: stranger}), &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: e.workspaceID, Pinned: true})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = e.svc.SetWorkspacePinned(ctx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: "missing", Pinned: true})
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	placeWorkspaceInSection(t, e.st, e.owner.String(), e.workspaceID, e.archivedID)
	_, err = e.svc.SetWorkspacePinned(ctx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: e.workspaceID, Pinned: true})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	require.ErrorContains(t, err, "cannot pin an archived workspace")
	assert.False(t, pinned())
}

func TestWorkspaceLifecycleRefusesADelegationToken(t *testing.T) {
	t.Parallel()
	e := newMoveWorkspaceEnv(t, "delegation")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: e.owner, Credential: auth.DelegationCredential("test-delegation", "worker-mint")})
	for name, call := range map[string]func() error{
		"CreateWorkspace": func() error {
			_, err := e.svc.CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
			return err
		},
		"SetWorkspacePinned": func() error {
			_, err := e.svc.SetWorkspacePinned(ctx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: e.workspaceID, Pinned: true})
			return err
		},
		"DeleteWorkspace": func() error {
			_, err := e.svc.DeleteWorkspace(ctx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: e.workspaceID})
			return err
		},
		"MoveWorkspace across the archive boundary": func() error { return e.move(ctx, e.archivedID, "", expectActive) },
	} {
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(call()), name)
	}
}

func TestArchivedWorkspacesHaveTheirOwnList(t *testing.T) {
	t.Parallel()
	e := newMoveWorkspaceEnv(t, "archive-list")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: e.owner})
	var archived []string
	for range 3 {
		workspaceID := storetest.SeedWorkspace(t, e.st, e.owner.String())
		require.NoError(t, e.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: e.owner, WorkspaceID: workspaceID, SectionID: e.archivedID, Position: string(rune('a' + len(archived))),
		}))
		archived = append(archived, workspaceID)
	}
	active, err := e.svc.ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.NoError(t, err)
	require.Len(t, active.GetWorkspaces(), 1)
	assert.Equal(t, e.workspaceID, active.GetWorkspaces()[0].GetId())
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, active.GetWorkspaces()[0].GetArchiveState())

	var got []string
	page := &leapmuxv1.PageRequest{Limit: 2}
	for {
		resp, err := e.svc.ListArchivedWorkspaces(ctx, &leapmuxv1.ListArchivedWorkspacesRequest{Page: page})
		require.NoError(t, err)
		for _, workspace := range resp.GetWorkspaces() {
			got = append(got, workspace.GetId())
			assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, workspace.GetArchiveState())
		}
		if resp.GetPage().GetNextCursor() == "" {
			break
		}
		page.Cursor = resp.GetPage().GetNextCursor()
	}
	assert.Equal(t, archived, got)
	resp, err := e.svc.GetWorkspace(ctx, &leapmuxv1.GetWorkspaceRequest{WorkspaceId: archived[0]})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, resp.GetWorkspace().GetArchiveState())
	_, err = e.svc.ListArchivedWorkspaces(ctx, &leapmuxv1.ListArchivedWorkspacesRequest{Page: &leapmuxv1.PageRequest{Cursor: "bad"}})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestWorkspaceArchiveEvent(t *testing.T) {
	t.Parallel()
	e := newMoveWorkspaceEnv(t, "event")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: e.owner})
	e.workspaceID = storetest.SeedWorkspace(t, e.st, e.owner.String())
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	ownerCh, ownerUnsub := broadcaster.Subscribe(ctx, e.owner, false)
	t.Cleanup(ownerUnsub)
	strangerID := userid.MustNew(storetest.SeedUser(t, e.st, "other").ID)
	strangerCh, strangerUnsub := broadcaster.Subscribe(ctx, strangerID, false)
	t.Cleanup(strangerUnsub)

	e.svc = service.NewWorkspaceService(archiveFailureStore{Store: e.st, failTabs: true}, nil).WithBroadcaster(broadcaster)
	require.Error(t, e.move(ctx, e.archivedID, "", expectActive))
	select {
	case n := <-ownerCh:
		t.Fatalf("failed move must not publish notification: %+v", n)
	default:
	}

	e.svc = service.NewWorkspaceService(e.st, nil).WithBroadcaster(broadcaster)
	require.NoError(t, e.move(ctx, e.archivedID, "", expectActive))
	note := <-ownerCh
	assert.NotZero(t, note.Domains&syncbus.DomainWorkspaces)
	assert.NotZero(t, note.Domains&syncbus.DomainSections)
	assert.NotZero(t, note.Domains&syncbus.DomainLayout, "the layout snapshot holds the active workspaces only")

	require.NoError(t, e.move(ctx, e.inProgressID, "", expectArchived))
	note = <-ownerCh
	assert.NotZero(t, note.Domains&syncbus.DomainWorkspaces)
	assert.NotZero(t, note.Domains&syncbus.DomainSections)
	assert.NotZero(t, note.Domains&syncbus.DomainLayout, "the layout snapshot holds the active workspaces only")

	require.NoError(t, e.move(ctx, e.inProgressID, "z", expectActive))
	note = <-ownerCh
	assert.Zero(t, note.Domains&syncbus.DomainLayout, "a reorder changes no layout")

	select {
	case n := <-strangerCh:
		t.Fatalf("stranger must not receive owner workspace notifications: %+v", n)
	default:
	}
}

func TestWorkspaceService_AtomicLifecycleAndSoftDeleteCleanup(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	ctx := t.Context()

	user := seedUserWithSections(t, st, "atomic-lifecycle-owner")
	owner := userid.MustNew(user.ID)
	inProgressID := sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
	archivedID := sectionIDOfType(t, st, user.ID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED)
	worker1 := storetest.SeedWorker(t, st, user.ID)
	worker2 := storetest.SeedWorker(t, st, user.ID)

	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	ownerCh, unsub := broadcaster.Subscribe(ctx, owner, false)
	t.Cleanup(unsub)

	nudge := &nudgeRecorder{}
	svc := service.NewWorkspaceService(st, nudge).WithBroadcaster(broadcaster)
	ownerCtx := auth.WithUser(ctx, &auth.UserInfo{ID: owner})

	// CreateWorkspace is idempotent by its workspace_id, and it seeds the root LEAF
	// atomically.
	createReq := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()}
	createReq.SectionId = inProgressID
	created, err := svc.CreateWorkspace(ownerCtx, createReq)
	require.NoError(t, err)
	wsID := created.GetWorkspace().GetId()
	require.NotEmpty(t, wsID)

	replayed, err := svc.CreateWorkspace(ownerCtx, createReq)
	require.NoError(t, err)
	assert.Equal(t, wsID, replayed.GetWorkspace().GetId())

	wsRow, err := st.Workspaces().GetByID(ctx, wsID)
	require.NoError(t, err)
	require.NotEmpty(t, wsRow.RootNodeID)
	rootNode, err := st.Layout().GetNode(ctx, owner, wsRow.RootNodeID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, rootNode.Kind)
	assert.Equal(t, wsID, rootNode.WorkspaceID)

	createNote := <-ownerCh
	assert.NotZero(t, createNote.Domains&syncbus.DomainWorkspaces)
	assert.NotZero(t, createNote.Domains&syncbus.DomainLayout)
	assert.NotZero(t, createNote.Domains&syncbus.DomainLayoutJournal)

	// SetWorkspacePinned succeeds on an active workspace.
	_, err = svc.SetWorkspacePinned(ownerCtx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: wsID, Pinned: true})
	require.NoError(t, err)
	assert.Equal(t, syncbus.DomainWorkspaces, (<-ownerCh).Domains)

	// MoveWorkspace rejects stale expected_archive_state, succeeds with matching state.
	_, err = svc.MoveWorkspace(ownerCtx, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId:          wsID,
		SectionId:            archivedID,
		ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
	})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	_, err = svc.MoveWorkspace(ownerCtx, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId:          wsID,
		SectionId:            archivedID,
		ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
	})
	require.NoError(t, err)
	<-ownerCh

	// SetWorkspacePinned refuses an archived workspace.
	_, err = svc.SetWorkspacePinned(ownerCtx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: wsID})
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	// Create a sibling workspace with rows in all four layout tables to verify
	// DeleteWorkspace does not delete rows belonging to other workspaces.
	siblingReq := &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()}
	siblingReq.SectionId = inProgressID
	siblingResp, err := svc.CreateWorkspace(ownerCtx, siblingReq)
	require.NoError(t, err)
	siblingWSID := siblingResp.GetWorkspace().GetId()
	siblingRow, err := st.Workspaces().GetByID(ctx, siblingWSID)
	require.NoError(t, err)
	<-ownerCh

	// Seed live layout_nodes, layout_floating_windows, layout_tabs,
	// workspace_checkout_pins, and artifact_viewer_lifetimes for wsID and sibling.
	splitDir := leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL
	ratios := "[0.5,0.5]"
	leftTileID := id.Generate()
	rightTileID := id.Generate()
	floatRootID := id.Generate()
	floatWinID := id.Generate()
	agentTabID := id.Generate()
	termTabID := id.Generate()
	artTabID := id.Generate()
	nativeTabID := id.Generate()
	pinID := id.Generate()

	sibFloatRootID := id.Generate()
	sibFloatWinID := id.Generate()
	sibTabID := id.Generate()
	sibPinID := id.Generate()

	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		// Primary workspace nodes: root SPLIT -> leftTile + rightTile, plus floating root LEAF.
		if err := tx.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: owner, NodeID: wsRow.RootNodeID, WorkspaceID: wsID,
			Kind: leapmuxv1.NodeKind_NODE_KIND_SPLIT, Direction: &splitDir, RatiosJSON: &ratios,
		}); err != nil {
			return err
		}
		for _, child := range []struct{ id, pos string }{{leftTileID, "a"}, {rightTileID, "b"}} {
			if err := tx.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
				UserID: owner, NodeID: child.id, WorkspaceID: wsID,
				Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF, ParentID: wsRow.RootNodeID, Position: child.pos,
			}); err != nil {
				return err
			}
		}
		if err := tx.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: owner, NodeID: floatRootID, WorkspaceID: wsID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID: owner, WindowID: floatWinID, WorkspaceID: wsID, RootNodeID: floatRootID,
			X: 10, Y: 20, Width: 640, Height: 420, Opacity: 1.0,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: owner, TabID: agentTabID, WorkspaceID: wsID, TileID: leftTileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker1.ID, Position: "a", UpdatedRev: 1,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: owner, TabID: termTabID, WorkspaceID: wsID, TileID: floatRootID,
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, WorkerID: worker2.ID, Position: "a", UpdatedRev: 1,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: owner, TabID: artTabID, WorkspaceID: wsID, TileID: rightTileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, WorkerID: worker2.ID, Position: "a", UpdatedRev: 1,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertNativeAgentLineage(ctx, store.UpsertNativeAgentLineageParams{
			UserID: owner, TabID: nativeTabID, WorkerID: worker1.ID, RootAgentID: agentTabID,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: owner, TabID: nativeTabID, WorkspaceID: wsID, TileID: leftTileID,
			TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, WorkerID: worker1.ID, Position: "b", UpdatedRev: 1,
		}); err != nil {
			return err
		}
		if err := tx.ArtifactViewerLifetimes().Create(ctx, owner, store.ArtifactViewerLifetime{
			TabID: artTabID, WorkerID: worker2.ID, WorkspaceID: wsID,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertCheckoutPin(ctx, store.UpsertCheckoutPinParams{
			UserID: owner, WorkspaceID: wsID, PinID: pinID, WorkerID: worker1.ID, CreatedAt: time.Now().UTC(),
		}); err != nil {
			return err
		}

		for _, ws := range []string{wsID, siblingWSID} {
			if err := tx.Layout().MarkLocationsArranged(ctx, owner, ws); err != nil {
				return err
			}
			if err := tx.Layout().InsertLocationRank(ctx, store.LocationRank{UserID: owner, WorkspaceID: ws, WorkerID: worker1.ID, LocationID: make([]byte, 32)}); err != nil {
				return err
			}
		}
		// Sibling workspace rows that must survive wsID deletion untouched.
		if err := tx.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: owner, NodeID: sibFloatRootID, WorkspaceID: siblingWSID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertFloatingWindow(ctx, store.UpsertLayoutFloatingWindowParams{
			UserID: owner, WindowID: sibFloatWinID, WorkspaceID: siblingWSID, RootNodeID: sibFloatRootID,
			X: 0, Y: 0, Width: 500, Height: 400, Opacity: 1.0,
		}); err != nil {
			return err
		}
		if err := tx.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
			UserID: owner, TabID: sibTabID, WorkspaceID: siblingWSID, TileID: siblingRow.RootNodeID,
			TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, WorkerID: worker1.ID, Position: "a", UpdatedRev: 1,
		}); err != nil {
			return err
		}
		return tx.Layout().UpsertCheckoutPin(ctx, store.UpsertCheckoutPinParams{
			UserID: owner, WorkspaceID: siblingWSID, PinID: sibPinID, WorkerID: worker1.ID, CreatedAt: time.Now().UTC(),
		})
	}))

	// DeleteWorkspace atomically returns worker_tabs, revokes
	// artifact_viewer_lifetimes, sets deleted_at, and deletes all child
	// rows from the normalized layout tables.
	delResp, err := svc.DeleteWorkspace(ownerCtx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: wsID})
	require.NoError(t, err)

	ranks, err := st.Layout().ListLocationRanksByWorkspaces(ctx, owner, []string{wsID, siblingWSID})
	require.NoError(t, err)
	require.Len(t, ranks, 1)
	assert.Equal(t, siblingWSID, ranks[0].WorkspaceID)
	assertLayoutHead(t, st, owner)
	// Collect returned worker_tabs by worker_id and verify native subagent tab is excluded.
	gotTabsByWorker := make(map[string]map[string]leapmuxv1.TabType)
	for _, wt := range delResp.GetWorkerTabs() {
		tabs := make(map[string]leapmuxv1.TabType, len(wt.GetTabs()))
		for _, tab := range wt.GetTabs() {
			tabs[tab.GetTabId()] = tab.GetTabType()
		}
		gotTabsByWorker[wt.GetWorkerId()] = tabs
	}
	assert.Equal(t, map[string]map[string]leapmuxv1.TabType{
		worker1.ID: {agentTabID: leapmuxv1.TabType_TAB_TYPE_AGENT},
		worker2.ID: {
			termTabID: leapmuxv1.TabType_TAB_TYPE_TERMINAL,
			artTabID:  leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		},
	}, gotTabsByWorker)

	// Workspace row is soft-deleted (deleted_at set) and section item removed.
	_, err = st.Workspaces().GetByID(ctx, wsID)
	require.ErrorIs(t, err, store.ErrNotFound)
	deletedRow, err := st.Workspaces().GetByIDIncludeDeleted(ctx, wsID)
	require.NoError(t, err)
	require.NotNil(t, deletedRow.DeletedAt)
	_, err = st.WorkspaceSectionItems().Get(ctx, store.GetWorkspaceSectionItemParams{UserID: owner, WorkspaceID: wsID})
	require.ErrorIs(t, err, store.ErrNotFound)

	// Artifact viewer lifetime revoked and both workers nudged.
	revoked, err := st.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker2.ID, []string{artTabID})
	require.NoError(t, err)
	assert.Equal(t, []string{artTabID}, revoked)
	assert.ElementsMatch(t, []string{worker1.ID, worker2.ID}, nudge.snapshot())

	// All four normalized layout tables must have zero rows left for wsID.
	pins, err := st.Layout().ListCheckoutPinsByWorkspace(ctx, owner, wsID)
	require.NoError(t, err)
	assert.Empty(t, pins, "workspace_checkout_pins must be explicitly deleted on soft-delete")

	tabs, err := st.Layout().ListTabsByWorkspace(ctx, owner, wsID)
	require.NoError(t, err)
	assert.Empty(t, tabs, "layout_tabs must be explicitly deleted on soft-delete")

	floating, err := st.Layout().ListFloatingWindowsByWorkspace(ctx, owner, wsID)
	require.NoError(t, err)
	assert.Empty(t, floating, "layout_floating_windows must be explicitly deleted on soft-delete")

	nodes, err := st.Layout().ListNodesByWorkspace(ctx, owner, wsID)
	require.NoError(t, err)
	assert.Empty(t, nodes, "layout_nodes must be explicitly deleted on soft-delete")

	// Sibling workspace's layout rows remain untouched.
	sibPins, err := st.Layout().ListCheckoutPinsByWorkspace(ctx, owner, siblingWSID)
	require.NoError(t, err)
	assert.Len(t, sibPins, 1)
	sibTabs, err := st.Layout().ListTabsByWorkspace(ctx, owner, siblingWSID)
	require.NoError(t, err)
	assert.Len(t, sibTabs, 1)
	sibFloating, err := st.Layout().ListFloatingWindowsByWorkspace(ctx, owner, siblingWSID)
	require.NoError(t, err)
	assert.Len(t, sibFloating, 1)
	sibNodes, err := st.Layout().ListNodesByWorkspace(ctx, owner, siblingWSID)
	require.NoError(t, err)
	assert.Len(t, sibNodes, 2)
}

type failingOrderAck struct{ store.UserSyncStore }

func (failingOrderAck) GetClientAck(context.Context, userid.UserID, string) (uint64, error) {
	return 0, errors.New("failed to read the order acknowledgment")
}
func (s archiveFailureStore) UserSync() store.UserSyncStore {
	if s.failAck {
		return failingOrderAck{s.Store.UserSync()}
	}
	return s.Store.UserSync()
}

func TestWorkspaceService_MoveWorkspace_RelativeGuards(t *testing.T) {
	t.Parallel()
	e := newMoveWorkspaceEnv(t, "order-guards")
	ctx := e.ownerCtx()
	anchor := storetest.SeedWorkspace(t, e.st, e.owner.String())
	placeWorkspaceInSection(t, e.st, e.owner.String(), anchor, e.inProgressID)
	req := &leapmuxv1.MoveWorkspaceRequest{WorkspaceId: e.workspaceID, SectionId: e.inProgressID, ExpectedArchiveState: expectActive, AnchorWorkspaceId: anchor}
	move := func(code connect.Code) {
		t.Helper()
		_, err := e.svc.MoveWorkspace(ctx, req)
		if code == 0 {
			require.NoError(t, err)
		} else {
			require.Equal(t, code, connect.CodeOf(err))
		}
	}
	move(0)
	req.ClientId, req.ClientSeq = "first", 2
	move(connect.CodeInvalidArgument)
	req.ExpectedPinned = new(false)
	move(0)
	move(connect.CodeFailedPrecondition)
	req.ClientSeq = 3
	move(0)
	req.ClientId, req.ClientSeq = "second", 1
	move(0)
	req.ClientId, req.ClientSeq, req.ExpectedPinned = "", 0, nil
	for _, ws := range []string{anchor, e.workspaceID} {
		_, err := e.svc.SetWorkspacePinned(ctx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: ws, Pinned: true})
		require.NoError(t, err)
		if ws == anchor {
			move(connect.CodeFailedPrecondition)
		}
	}
	move(0)
	req.ExpectedPinned = new(true)
	req.ClientId, req.ClientSeq = "first", 4
	move(0)
	for _, ws := range []string{anchor, e.workspaceID} {
		_, err := e.svc.SetWorkspacePinned(ctx, &leapmuxv1.SetWorkspacePinnedRequest{WorkspaceId: ws})
		require.NoError(t, err)
	}
	req.ClientSeq++
	move(connect.CodeFailedPrecondition)
	for _, ws := range []string{anchor, storetest.SeedWorkspace(t, e.st, e.owner.String())} {
		require.NoError(t, e.st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
			UserID: e.owner, WorkspaceID: ws, SectionID: e.inProgressID, Position: "n",
		}))
	}
	bus := syncbus.NewMemoryBroadcaster()
	t.Cleanup(bus.Close)
	notifications, unsubscribe := bus.Subscribe(t.Context(), e.owner, false)
	t.Cleanup(unsubscribe)
	e.svc = service.NewWorkspaceService(archiveFailureStore{Store: e.st, failAck: true}, nil).WithBroadcaster(bus)
	req.ExpectedPinned = new(false)
	items, err := e.st.WorkspaceSectionItems().ListByUser(ctx, e.owner)
	require.NoError(t, err)
	head, err := e.st.UserSync().GetRev(ctx, e.owner)
	require.NoError(t, err)
	ack, err := e.st.UserSync().GetClientAck(ctx, e.owner, req.ClientId)
	require.NoError(t, err)
	require.Equal(t, uint64(4), ack)
	_, err = e.svc.MoveWorkspace(ctx, req)
	require.ErrorContains(t, err, "order acknowledgment")
	after, err := e.st.WorkspaceSectionItems().ListByUser(ctx, e.owner)
	require.NoError(t, err)
	assert.Equal(t, items, after)
	actualHead, err := e.st.UserSync().GetRev(ctx, e.owner)
	require.NoError(t, err)
	assert.Equal(t, head, actualHead)
	actualAck, err := e.st.UserSync().GetClientAck(ctx, e.owner, req.ClientId)
	require.NoError(t, err)
	assert.Equal(t, ack, actualAck)
	select {
	case note := <-notifications:
		require.Failf(t, "the refused move published", "%+v", note)
	default:
	}
}
