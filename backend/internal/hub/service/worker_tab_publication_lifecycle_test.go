package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
)

var errPublicationReceiptRead = errors.New("publication receipt read failed")
var errPublicationOwnedRead = errors.New("owned tab projection read failed")

type publicationLifecycleFaults struct {
	store.Store
	failReceipt *atomic.Bool
	failOwned   *atomic.Bool
}

func (s publicationLifecycleFaults) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		wrapped := s
		wrapped.Store = tx
		return fn(wrapped)
	})
}

func (s publicationLifecycleFaults) WorkerTabPublications() store.WorkerTabPublicationStore {
	return publicationLifecycleReceipts{WorkerTabPublicationStore: s.Store.WorkerTabPublications(), fail: s.failReceipt}
}

func (s publicationLifecycleFaults) Layout() store.LayoutStore {
	return publicationLifecycleLayout{LayoutStore: s.Store.Layout(), fail: s.failOwned}
}

type publicationLifecycleLayout struct {
	store.LayoutStore
	fail *atomic.Bool
}

func (s publicationLifecycleLayout) GetTab(ctx context.Context, userID userid.UserID, tabID string) (*store.LayoutTab, error) {
	if s.fail.Load() {
		return nil, errPublicationOwnedRead
	}
	return s.LayoutStore.GetTab(ctx, userID, tabID)
}

func (s publicationLifecycleLayout) ListTabsByIDs(ctx context.Context, userID userid.UserID, tabIDs []string) ([]store.LayoutTab, error) {
	if s.fail.Load() {
		return nil, errPublicationOwnedRead
	}
	return s.LayoutStore.ListTabsByIDs(ctx, userID, tabIDs)
}

type publicationLifecycleReceipts struct {
	store.WorkerTabPublicationStore
	fail *atomic.Bool
}

func (s publicationLifecycleReceipts) Get(ctx context.Context, key store.WorkerTabPublicationKey) (*store.WorkerTabPublication, error) {
	if s.fail.Load() {
		return nil, errPublicationReceiptRead
	}
	return s.WorkerTabPublicationStore.Get(ctx, key)
}

func (s publicationLifecycleReceipts) GetByTabID(ctx context.Context, owner userid.UserID, tabID string) (*store.LocatedWorkerTabPublication, error) {
	if s.fail.Load() {
		return nil, errPublicationReceiptRead
	}
	return s.WorkerTabPublicationStore.GetByTabID(ctx, owner, tabID)
}

func (s publicationLifecycleReceipts) ListByTabIDs(ctx context.Context, owner userid.UserID, tabIDs []string) (map[string]*store.LocatedWorkerTabPublication, error) {
	if s.fail.Load() {
		return nil, errPublicationReceiptRead
	}
	return s.WorkerTabPublicationStore.ListByTabIDs(ctx, owner, tabIDs)
}

type publicationLifecycleFixture struct {
	client             leapmuxv1connect.WorkerConnectorServiceClient
	workerToken        string
	layoutSvc          *LayoutService
	engine             *layout.Engine
	broadcaster        syncbus.SyncBroadcaster
	cancelPublication  func(context.Context, *leapmuxv1.TabPublication) error
	resolvePublication func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error)
	base               store.Store
	wrapped            publicationLifecycleFaults
	owner              userid.UserID
	workerID           string
	workspaces         *WorkspaceService
	call               func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error)
	failReceipt        atomic.Bool
	failOwned          atomic.Bool
}

func newPublicationLifecycleFixture(t *testing.T) *publicationLifecycleFixture {
	t.Helper()
	f := &publicationLifecycleFixture{base: hubtestutil.OpenTestStore(t)}
	owner := storetest.SeedUser(t, f.base, "publication-lifecycle-owner")
	worker, workerToken := hubtestutil.CreateTestWorker(t, f.base, owner.ID)
	f.owner, f.workerID, f.workerToken = userid.MustNew(owner.ID), worker.ID, workerToken
	f.wrapped = publicationLifecycleFaults{
		Store: f.base, failReceipt: &f.failReceipt, failOwned: &f.failOwned,
	}
	f.broadcaster = syncbus.NewMemoryBroadcaster()
	t.Cleanup(f.broadcaster.Close)
	f.engine = layout.NewEngine(f.wrapped, f.broadcaster, NewLayoutAuthChecker(f.wrapped))
	t.Cleanup(f.engine.Close)
	f.layoutSvc = NewLayoutService(f.wrapped, f.engine, nil, nil)
	f.workspaces = NewWorkspaceService(f.wrapped, nil).WithBroadcaster(f.broadcaster)
	connector := &WorkerConnectorService{
		hasher:       hubtestutil.TestSecretHasher(),
		store:        f.wrapped,
		layoutEngine: f.engine,
		broadcaster:  f.broadcaster,
	}
	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, connector)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(4<<20))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	client := workerhub.NewConnectorClient(httpServer.Client(), httpServer.URL)
	f.client = client
	authorizedContext := func(ctx context.Context) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		ctx, info := connect.NewClientContext(ctx)
		info.RequestHeader().Set("Authorization", "Bearer "+workerToken)
		return ctx, cancel
	}
	f.call = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		ctx, cancel := authorizedContext(ctx)
		defer cancel()
		return client.PublishTab(ctx, &leapmuxv1.PublishTabRequest{Publication: publication})
	}
	f.cancelPublication = func(ctx context.Context, publication *leapmuxv1.TabPublication) error {
		ctx, cancel := authorizedContext(ctx)
		defer cancel()
		_, err := client.CancelTabPublication(ctx, &leapmuxv1.CancelTabPublicationRequest{Publication: publication, Mode: leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY})
		return err
	}
	f.resolvePublication = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
		ctx, cancel := authorizedContext(ctx)
		defer cancel()
		return client.ResolveTabPublication(ctx, &leapmuxv1.ResolveTabPublicationRequest{Publication: publication})
	}
	return f
}

func (f *publicationLifecycleFixture) createWorkspace(t *testing.T) string {
	t.Helper()
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: f.owner})
	result, err := f.workspaces.CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	return result.GetWorkspace().GetId()
}

func (f *publicationLifecycleFixture) snapshot(t *testing.T) *leapmuxv1.LayoutStateSnapshot {
	t.Helper()
	resp, err := f.layoutSvc.GetLayoutSnapshot(auth.WithUser(t.Context(), f.session()), &leapmuxv1.GetLayoutSnapshotRequest{})
	require.NoError(t, err)
	return resp.GetSnapshot()
}

func (f *publicationLifecycleFixture) exec(t *testing.T, user *auth.UserInfo, key string, cmd *leapmuxv1.LayoutCommand) *leapmuxv1.LayoutCommandResult {
	t.Helper()
	if key == "" {
		key = id.Generate()
	}
	resp, err := f.layoutSvc.ExecuteLayoutCommands(auth.WithUser(t.Context(), user), &leapmuxv1.ExecuteLayoutCommandsRequest{
		ClientId: "test-client:layout",
		Commands: []*leapmuxv1.LayoutCommandEnvelope{{IdempotencyKey: key, Command: cmd}},
	})
	require.NoError(t, err)
	require.Len(t, resp.GetResults(), 1)
	return resp.GetResults()[0]
}

func (f *publicationLifecycleFixture) session() *auth.UserInfo {
	return &auth.UserInfo{ID: f.owner, Credential: auth.SessionCredential("owner-session"), Scopes: authscope.UnscopedGrant()}
}

func firstLeafPublication(workspaceID, tabID string) *leapmuxv1.TabPublication {
	return &leapmuxv1.TabPublication{
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE,
		Creation: &leapmuxv1.TabCreation{
			TabId: tabID,
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: workspaceID,
				Destination: &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
}

func publicationConnectorContext(ctx context.Context, token string) context.Context {
	ctx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+token)
	return ctx
}

func publishFixtureTab(t *testing.T, f *publicationLifecycleFixture, token string, request *leapmuxv1.TabPublication) *leapmuxv1.PublishedTab {
	t.Helper()
	result, err := f.client.PublishTab(publicationConnectorContext(t.Context(), token), &leapmuxv1.PublishTabRequest{Publication: request})
	require.NoError(t, err)
	require.NotNil(t, result.GetPublished(), result)
	return result.GetPublished()
}

func fixtureChildPublication(workspace, tabID, parentID string) *leapmuxv1.TabPublication {
	request := firstLeafPublication(workspace, tabID)
	request.Creation.Placement.ParentTabId = parentID
	request.InitiatingAuthority = &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}}
	return request
}

func snapWorkspaces(s *leapmuxv1.LayoutStateSnapshot) map[string]*leapmuxv1.WorkspaceLayoutSummary {
	out := make(map[string]*leapmuxv1.WorkspaceLayoutSummary, len(s.GetWorkspaces()))
	for _, ws := range s.GetWorkspaces() {
		out[ws.GetWorkspaceId()] = ws
	}
	return out
}

func snapNodes(s *leapmuxv1.LayoutStateSnapshot) map[string]*leapmuxv1.LayoutNodeRecord {
	out := make(map[string]*leapmuxv1.LayoutNodeRecord, len(s.GetNodes()))
	for _, n := range s.GetNodes() {
		out[n.GetNodeId()] = n
	}
	return out
}

func snapWindows(s *leapmuxv1.LayoutStateSnapshot) map[string]*leapmuxv1.LayoutFloatingWindowRecord {
	out := make(map[string]*leapmuxv1.LayoutFloatingWindowRecord, len(s.GetFloatingWindows()))
	for _, w := range s.GetFloatingWindows() {
		out[w.GetWindowId()] = w
	}
	return out
}

func snapTabs(s *leapmuxv1.LayoutStateSnapshot) map[string]*leapmuxv1.LayoutTabRecord {
	out := make(map[string]*leapmuxv1.LayoutTabRecord, len(s.GetTabs()))
	for _, tab := range s.GetTabs() {
		out[tab.GetTab().GetTabId()] = tab
	}
	return out
}

func publicationCloseGuard(published *leapmuxv1.PublishedTab, snap *leapmuxv1.LayoutStateSnapshot) *leapmuxv1.TabCloseGuard {
	tab := snapTabs(snap)[published.GetTab().GetTabId()]
	return &leapmuxv1.TabCloseGuard{
		Tab:                 published.GetTab(),
		ExpectedWorkspaceId: published.GetWorkspaceId(),
		ExpectedWorkerId:    tab.GetWorkerId(),
		ExpectedParentTabId: tab.GetParentTabId(),
		ExpectedParentRev:   tab.GetParentRev(),
	}
}

func TestWorkerTabPublication_PublishesIntoAtomicCreatedWorkspace(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	workspaceID := f.createWorkspace(t)
	request := firstLeafPublication(workspaceID, "after-workspace-create")
	response, err := f.call(t.Context(), request)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished())
	snap := f.snapshot(t)
	root := snapWorkspaces(snap)[workspaceID].GetRootNodeId()
	assert.NotEmpty(t, root)
	assert.Equal(t, root, response.GetPublished().GetTileId())
	assert.Contains(t, snapTabs(snap), request.GetCreation().GetTabId())
	_, err = f.base.WorkerTabPublications().Get(t.Context(), store.WorkerTabPublicationKey{UserID: f.owner, WorkerID: f.workerID, TabID: request.GetCreation().GetTabId()})
	require.NoError(t, err)
}

func TestWorkerTabPublication_ReplaysReceiptsAndDetectsMismatch(t *testing.T) {
	t.Parallel()
	for _, rejected := range []bool{false, true} {
		t.Run(fmt.Sprintf("rejected=%t", rejected), func(t *testing.T) {
			t.Parallel()
			f := newPublicationLifecycleFixture(t)
			workspaceID := f.createWorkspace(t)
			request := firstLeafPublication(workspaceID, "existing-receipt")
			if rejected {
				request.Creation.Placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: "missing-tile"}
			}
			original, err := f.call(t.Context(), request)
			require.NoError(t, err)
			if rejected {
				require.NotNil(t, original.GetRejected())
			} else {
				require.NotNil(t, original.GetPublished())
			}
			key := store.WorkerTabPublicationKey{UserID: f.owner, WorkerID: f.workerID, TabID: request.GetCreation().GetTabId()}
			saved, err := f.base.WorkerTabPublications().Get(t.Context(), key)
			require.NoError(t, err)

			replay, err := f.call(t.Context(), request)
			require.NoError(t, err)
			assert.True(t, proto.Equal(original, replay))

			changed := proto.CloneOf(request)
			changed.Creation.Presentation = &leapmuxv1.TabPresentation{DisplayMode: leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SOURCE.Enum()}
			mismatch, err := f.call(t.Context(), changed)
			require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
			assert.Nil(t, mismatch)
			retained, err := f.base.WorkerTabPublications().Get(t.Context(), key)
			require.NoError(t, err)
			assert.Equal(t, saved, retained)
		})
	}
}

func TestWorkerTabPublication_ReceiptReadFailureDoesNotWriteState(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	workspaceID := f.createWorkspace(t)
	f.failReceipt.Store(true)
	request := firstLeafPublication(workspaceID, "receipt-read-failure")
	_, err := f.call(t.Context(), request)
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	assert.NotContains(t, snapTabs(f.snapshot(t)), request.GetCreation().GetTabId())
	f.failReceipt.Store(false)
	_, err = f.base.WorkerTabPublications().Get(t.Context(), store.WorkerTabPublicationKey{UserID: f.owner, WorkerID: f.workerID, TabID: request.GetCreation().GetTabId()})
	require.ErrorIs(t, err, store.ErrNotFound)

	result, err := f.call(t.Context(), request)
	require.NoError(t, err)
	require.NotNil(t, result.GetPublished())
}

func TestWorkerTabPublication_ConcurrentPublishesAssignDistinctPositions(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	workspaceID := f.createWorkspace(t)
	type outcome struct {
		response *leapmuxv1.PublishTabResponse
		err      error
	}
	results := make(chan outcome, 2)
	var callers sync.WaitGroup
	start := make(chan struct{})
	for _, tabID := range []string{"concurrent-first", "concurrent-second"} {
		callers.Go(func() {
			<-start
			response, err := f.call(t.Context(), firstLeafPublication(workspaceID, tabID))
			results <- outcome{response, err}
		})
	}
	close(start)
	callers.Wait()
	close(results)
	positions := make(map[string]bool)
	for result := range results {
		require.NoError(t, result.err)
		require.NotNil(t, result.response.GetPublished())
		positions[result.response.GetPublished().GetPosition()] = true
	}
	assert.Len(t, positions, 2)
	snap := f.snapshot(t)
	for _, tabID := range []string{"concurrent-first", "concurrent-second"} {
		assert.Contains(t, snapTabs(snap), tabID)
		_, err := f.base.WorkerTabPublications().Get(t.Context(), store.WorkerTabPublicationKey{UserID: f.owner, WorkerID: f.workerID, TabID: tabID})
		require.NoError(t, err)
	}
}

func TestWorkspaceDeletionSnapshotExcludesNativeTranscripts(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	rootWorkspace := f.createWorkspace(t)
	rootRequest := firstLeafPublication(rootWorkspace, "native-root")
	rootRequest.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	root := publishFixtureTab(t, f, f.workerToken, rootRequest)
	deletedWorkspace := f.createWorkspace(t)
	file := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(deletedWorkspace, "owned-file"))
	native, err := f.client.PlaceNativeAgentTab(publicationConnectorContext(t.Context(), f.workerToken), &leapmuxv1.PlaceNativeAgentTabRequest{
		Creation:            firstLeafPublication(deletedWorkspace, "native-view").GetCreation(),
		RootAgentId:         root.GetTab().GetTabId(),
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
	})
	require.NoError(t, err)
	require.NotNil(t, native.GetTab())

	tabs, err := f.base.Layout().ListTabsByWorkspace(t.Context(), f.owner, deletedWorkspace)
	require.NoError(t, err)
	require.Len(t, tabs, 2)

	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: f.owner})
	result, err := f.workspaces.DeleteWorkspace(ctx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: deletedWorkspace})
	require.NoError(t, err)
	require.Len(t, result.GetWorkerTabs(), 1)
	assert.Equal(t, f.workerID, result.GetWorkerTabs()[0].GetWorkerId())
	cleanup := result.GetWorkerTabs()[0].GetTabs()
	if assert.Len(t, cleanup, 1) {
		assert.True(t, proto.Equal(file.GetTab(), cleanup[0]))
	}
	snap := f.snapshot(t)
	assert.Contains(t, snapTabs(snap), root.GetTab().GetTabId())
	assert.NotContains(t, snapTabs(snap), native.GetTab().GetTabId())
}

func TestWorkerTabPublication_RejectsDeletedWorkspace(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: f.owner})
	target, err := f.workspaces.CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	_, err = f.workspaces.DeleteWorkspace(ctx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: target.GetWorkspace().GetId()})
	require.NoError(t, err)
	request := firstLeafPublication(target.GetWorkspace().GetId(), "denied-after-sql-delete")
	response, err := f.call(t.Context(), request)
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNKNOWN_WORKSPACE, response.GetRejected().GetReason())
	assert.NotContains(t, snapTabs(f.snapshot(t)), request.GetCreation().GetTabId())
}

func TestWorkerTabPublication_PreservesArchivedWorkspaceState(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: f.owner})
	target, err := f.workspaces.CreateWorkspace(ctx, &leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	request := firstLeafPublication(target.GetWorkspace().GetId(), "published-before-the-archive")
	response, err := f.call(t.Context(), request)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished())
	archiveID := id.Generate()
	require.NoError(t, f.base.WorkspaceSections().Create(t.Context(), store.CreateWorkspaceSectionParams{
		ID:          archiveID,
		UserID:      f.owner,
		Name:        "Archived",
		Position:    "z",
		SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
	}))
	_, err = f.workspaces.MoveWorkspace(ctx, &leapmuxv1.MoveWorkspaceRequest{
		WorkspaceId: target.GetWorkspace().GetId(), SectionId: archiveID, Position: "n",
		ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
	})
	require.NoError(t, err)
	resolved, err := f.engine.ResolveTabPublication(t.Context(), f.owner, f.workerID, request)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, resolved.GetArchiveState())
	proof, err := f.client.CheckTabRetirement(publicationConnectorContext(t.Context(), f.workerToken), &leapmuxv1.CheckTabRetirementRequest{
		Tabs: []*leapmuxv1.TabIdent{response.GetPublished().GetTab()},
	})
	require.NoError(t, err)
	require.Empty(t, proof.GetRetiredTabs(), "an archived tab stays hosted")
}

func TestWorkerTabPublication_RPCEnvelopesPreserveReceiptIdentity(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	workspaceID := f.createWorkspace(t)
	publication := firstLeafPublication(workspaceID, "shared-publication-descriptor")
	published, err := f.call(t.Context(), publication)
	require.NoError(t, err)
	require.NotNil(t, published.GetPublished())
	resolved, err := f.resolvePublication(t.Context(), publication)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED, resolved.GetPresence())
	assert.True(t, proto.Equal(published, resolved.GetReceipt()))
	require.NoError(t, f.cancelPublication(t.Context(), publication))
	resolved, err = f.resolvePublication(t.Context(), publication)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabPublicationPresence_TAB_PUBLICATION_PRESENCE_HOSTED, resolved.GetPresence())
	require.True(t, proto.Equal(published, resolved.GetReceipt()))
	replayed, err := f.call(t.Context(), publication)
	require.NoError(t, err)
	assert.True(t, proto.Equal(resolved.GetReceipt(), replayed))
	assert.Contains(t, snapTabs(f.snapshot(t)), publication.GetCreation().GetTabId())
}

func TestWorkerTabCancellationRejectsConflictingReceiptDefinitively(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	req := firstLeafPublication(ws, "existing-tab")
	accepted, err := f.call(t.Context(), req)
	require.NoError(t, err)
	require.NotNil(t, accepted.GetPublished())

	_, otherToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	otherCtx := publicationConnectorContext(t.Context(), otherToken)
	_, err = f.client.CancelTabPublication(otherCtx, &leapmuxv1.CancelTabPublicationRequest{
		Publication: req, Mode: leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE,
	})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	changed := proto.CloneOf(req)
	changed.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_FIRST
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(f.cancelPublication(t.Context(), changed)))
	f.failReceipt.Store(true)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(f.cancelPublication(t.Context(), req)))
	f.failReceipt.Store(false)
	again, err := f.call(t.Context(), req)
	require.NoError(t, err)
	assert.True(t, proto.Equal(accepted, again))
	assert.Contains(t, snapTabs(f.snapshot(t)), req.GetCreation().GetTabId())
}

func TestWorkerTabRetirementChecksExactOwnerWorkerAndType(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	accepted, err := f.call(t.Context(), firstLeafPublication(ws, "repair-candidate"))
	require.NoError(t, err)
	tab := accepted.GetPublished().GetTab()
	require.NotNil(t, tab)

	check := func() (*leapmuxv1.CheckTabRetirementResponse, error) {
		return f.client.CheckTabRetirement(publicationConnectorContext(t.Context(), f.workerToken),
			&leapmuxv1.CheckTabRetirementRequest{Tabs: []*leapmuxv1.TabIdent{tab}})
	}
	hosted, err := check()
	require.NoError(t, err)
	require.Empty(t, hosted.GetRetiredTabs())

	f.failOwned.Store(true)
	_, err = check()
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	require.ErrorContains(t, err, errPublicationOwnedRead.Error())
	f.failOwned.Store(false)

	_, otherWorkerToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())

	// Close the tab via LayoutService so it is retired.
	result := f.exec(t, f.session(), "retire-exact-candidate", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{
			CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{tab}},
		},
	})
	require.NotNil(t, result.GetCommitted(), result)
	retired, err := check()
	require.NoError(t, err)
	require.Len(t, retired.GetRetiredTabs(), 1)
	assert.True(t, proto.Equal(tab, retired.GetRetiredTabs()[0]))

	wrongType := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: tab.GetTabId()}
	unknown := &leapmuxv1.TabIdent{TabType: tab.GetTabType(), TabId: "unknown"}
	refused, err := f.client.CheckTabRetirement(publicationConnectorContext(t.Context(), f.workerToken),
		&leapmuxv1.CheckTabRetirementRequest{Tabs: []*leapmuxv1.TabIdent{wrongType, unknown}})
	require.NoError(t, err)
	require.Empty(t, refused.GetRetiredTabs())
	refused, err = f.client.CheckTabRetirement(publicationConnectorContext(t.Context(), otherWorkerToken),
		&leapmuxv1.CheckTabRetirementRequest{Tabs: []*leapmuxv1.TabIdent{tab}})
	require.NoError(t, err)
	require.Empty(t, refused.GetRetiredTabs())

	foreign := storetest.SeedUser(t, f.base, "retirement-other-owner")
	_, foreignToken := hubtestutil.CreateTestWorker(t, f.base, foreign.ID)
	foreignWorkspace, err := f.workspaces.CreateWorkspace(auth.WithUser(t.Context(), &auth.UserInfo{ID: userid.MustNew(foreign.ID)}),
		&leapmuxv1.CreateWorkspaceRequest{WorkspaceId: id.Generate()})
	require.NoError(t, err)
	publishFixtureTab(t, f, foreignToken, firstLeafPublication(foreignWorkspace.GetWorkspace().GetId(), tab.GetTabId()))
	refused, err = f.client.CheckTabRetirement(publicationConnectorContext(t.Context(), foreignToken),
		&leapmuxv1.CheckTabRetirementRequest{Tabs: []*leapmuxv1.TabIdent{tab}})
	require.NoError(t, err)
	require.Empty(t, refused.GetRetiredTabs(), "the foreign owner's colliding ID is still hosted")
}

func TestWorkerRetiresOnlyNativeTranscriptsOfTheExactRetiredRoot(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	roots := make([]*leapmuxv1.TabIdent, 0, 2)
	for _, rootID := range []string{"retiring-root", "retained-root"} {
		req := firstLeafPublication(ws, rootID)
		req.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
		roots = append(roots, publishFixtureTab(t, f, f.workerToken, req).GetTab())
	}
	makeNativeRequest := func(viewID, rootID string) *leapmuxv1.PlaceNativeAgentTabRequest {
		return &leapmuxv1.PlaceNativeAgentTabRequest{
			Creation:            firstLeafPublication(ws, viewID).GetCreation(),
			RootAgentId:         rootID,
			InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
		}
	}
	ctx := publicationConnectorContext(t.Context(), f.workerToken)
	reviveRequest := makeNativeRequest("closed-view", roots[0].GetTabId())
	view, err := f.client.PlaceNativeAgentTab(ctx, reviveRequest)
	require.NoError(t, err)
	reopen := f.exec(t, f.session(), "close-native-before-root", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{
			CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{view.GetTab()}},
		},
	})
	require.NotNil(t, reopen.GetCommitted(), reopen)
	activeReq := makeNativeRequest("active-view", roots[0].GetTabId())
	activeView, err := f.client.PlaceNativeAgentTab(ctx, activeReq)
	require.NoError(t, err)
	// Idempotent same-root replay while live returns the exact existing placement.
	replayedActiveView, err := f.client.PlaceNativeAgentTab(ctx, activeReq)
	require.NoError(t, err)
	assert.True(t, proto.Equal(activeView, replayedActiveView), "same-root PlaceNativeAgentTab replay must return existing placement")
	keepView, err := f.client.PlaceNativeAgentTab(ctx, makeNativeRequest("retained-view", roots[1].GetTabId()))
	require.NoError(t, err)

	closed := f.exec(t, f.session(), "close-ordinary-root", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_CloseTabs{
			CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{roots[0]}},
		},
	})
	require.NotNil(t, closed.GetCommitted(), closed)
	require.Contains(t, snapTabs(f.snapshot(t)), activeView.GetTab().GetTabId())
	for range 2 {
		_, err := f.client.RetireNativeAgentTabs(ctx, &leapmuxv1.RetireNativeAgentTabsRequest{RetiredRoot: roots[0]})
		require.NoError(t, err)
	}
	tabs := snapTabs(f.snapshot(t))
	assert.NotContains(t, tabs, activeView.GetTab().GetTabId())
	assert.Contains(t, tabs, keepView.GetTab().GetTabId())

	// native_agent_tab_lineages permanently retains retired native tab IDs.
	lineage, err := f.base.Layout().GetNativeAgentLineage(t.Context(), f.owner, activeView.GetTab().GetTabId())
	require.NoError(t, err)
	assert.Equal(t, f.workerID, lineage.WorkerID)
	assert.Equal(t, roots[0].GetTabId(), lineage.RootAgentID)

	for _, delayed := range []*leapmuxv1.PlaceNativeAgentTabRequest{reviveRequest, makeNativeRequest("new-late-view", roots[0].GetTabId())} {
		_, err := f.client.PlaceNativeAgentTab(ctx, delayed)
		require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.NotContains(t, snapTabs(f.snapshot(t)), delayed.GetCreation().GetTabId())
	}

	// Hijack attempt: reusing the retired tab_id under a different live root on the same worker must fail.
	_, err = f.client.PlaceNativeAgentTab(ctx, makeNativeRequest("active-view", roots[1].GetTabId()))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.NotContains(t, snapTabs(f.snapshot(t)), "active-view")

	// Cross-worker hijack attempt: reusing the retired tab_id under a live root on a second worker must fail.
	_, otherWorkerToken := hubtestutil.CreateTestWorker(t, f.base, f.owner.String())
	otherRootReq := firstLeafPublication(ws, "other-worker-root")
	otherRootReq.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	otherRoot := publishFixtureTab(t, f, otherWorkerToken, otherRootReq).GetTab()
	_, err = f.client.PlaceNativeAgentTab(
		publicationConnectorContext(t.Context(), otherWorkerToken),
		makeNativeRequest("active-view", otherRoot.GetTabId()),
	)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.NotContains(t, snapTabs(f.snapshot(t)), "active-view")
}

// The retirement does not ask for a pin: the root is already gone, so a refusal
// would leave a dead view and make the Worker retry without end.
func TestWorkerRetiresPinnedNativeTranscript(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	req := firstLeafPublication(ws, "pinned-view-root")
	req.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	root := publishFixtureTab(t, f, f.workerToken, req).GetTab()
	ctx := publicationConnectorContext(t.Context(), f.workerToken)
	view, err := f.client.PlaceNativeAgentTab(ctx, &leapmuxv1.PlaceNativeAgentTabRequest{
		Creation:            firstLeafPublication(ws, "pinned-view").GetCreation(),
		RootAgentId:         root.GetTabId(),
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
	})
	require.NoError(t, err)
	closeRoot := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTabs{
		CloseTabs: &leapmuxv1.CloseTabsCommand{Tabs: []*leapmuxv1.TabIdent{root}},
	}}
	pinView := &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SetTabPinned{
		SetTabPinned: &leapmuxv1.SetTabPinnedCommand{Tab: view.GetTab(), Pinned: true},
	}}

	closed := f.exec(t, f.session(), "close-root", closeRoot)
	require.NotNil(t, closed.GetCommitted(), closed)
	pinned := f.exec(t, f.session(), "pin-orphaned-view", pinView)
	require.NotNil(t, pinned.GetCommitted(), pinned)

	_, err = f.client.RetireNativeAgentTabs(ctx, &leapmuxv1.RetireNativeAgentTabsRequest{RetiredRoot: root})
	require.NoError(t, err)
	assert.NotContains(t, snapTabs(f.snapshot(t)), view.GetTab().GetTabId())
}

func TestWorkerTabPublication_RelativeAndLeafExpectations(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	ws := f.createWorkspace(t)
	root := snapWorkspaces(f.snapshot(t))[ws].RootNodeId
	split := func(a, b string) *leapmuxv1.LayoutCommandCommitted {
		result := f.exec(t, f.session(), id.Generate(), &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SplitTile{SplitTile: &leapmuxv1.SplitTileCommand{
			TileId: root, ChildAId: a, ChildBId: b, Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL,
		}}})
		require.NotNil(t, result.GetCommitted())
		return result.GetCommitted()
	}
	collapse := func(tile string) uint64 {
		result := f.exec(t, f.session(), id.Generate(), &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTile{CloseTile: &leapmuxv1.CloseTileCommand{
			TileId: tile, ExpectedWorkspaceId: &ws, EnforceExpectedPhysicalTabs: true,
		}}})
		require.NotNil(t, result.GetCommitted())
		return result.GetCommitted().Rev
	}
	split("a", "b")
	old := collapse("a")
	split("c", "d")
	current := collapse("d")
	anchor := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(ws, "present-anchor"))
	launcher := publishFixtureTab(t, f, f.workerToken, firstLeafPublication(ws, "removed-launcher"))
	launchSnapshot := f.snapshot(t)
	require.Contains(t, snapTabs(launchSnapshot), launcher.GetTab().TabId)
	closed := f.exec(t, f.session(), id.Generate(), &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTabs{CloseTabs: &leapmuxv1.CloseTabsCommand{
		Tabs: []*leapmuxv1.TabIdent{launcher.GetTab()},
	}}})
	require.NotNil(t, closed.GetCommitted(), closed.GetRejected())
	require.NotContains(t, snapTabs(f.snapshot(t)), launcher.GetTab().TabId)
	for _, prefer := range []bool{true, false} {
		for _, scenario := range []string{"reference", "parent", "tile", "stale leaf", "current leaf"} {
			request := firstLeafPublication(ws, id.Generate())
			p := request.Creation.Placement
			p.PreferRelativeTab = prefer
			p.RelativeTabId = anchor.GetTab().TabId
			p.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_AFTER
			p.Destination = &leapmuxv1.TabPlacement_TileId{TileId: root}
			switch scenario {
			case "reference":
				p.RelativeTabId = launcher.GetTab().TabId
			case "parent":
				p.ParentTabId = "absent"
			case "tile":
				p.Destination = &leapmuxv1.TabPlacement_TileId{TileId: "absent"}
			case "stale leaf":
				p.ExpectedLeafRev = &old
			case "current leaf":
				p.ExpectedLeafRev = &current
			}
			before := f.snapshot(t)
			response, err := f.call(t.Context(), request)
			require.NoError(t, err)
			after := f.snapshot(t)
			if (prefer && scenario == "reference") || scenario == "current leaf" {
				require.NotNil(t, response.GetPublished(), response.GetRejected())
				assert.Equal(t, root, response.GetPublished().TileId)
				assert.Equal(t, after.Rev, snapTabs(after)[request.Creation.TabId].CreatedRev)
				assert.Greater(t, response.GetPublished().Position, anchor.Position)
				if scenario == "reference" {
					for _, prev := range before.Tabs {
						if prev.WorkspaceId == ws {
							assert.Greater(t, response.GetPublished().Position, prev.Position)
						}
					}
				}
			} else {
				require.NotNil(t, response.GetRejected())
				if scenario == "stale leaf" {
					assert.Contains(t, response.GetRejected().Message, "destination tile changed")
				}
				assert.True(t, proto.Equal(before, after))
			}
			again, err := f.call(t.Context(), request)
			require.NoError(t, err)
			assert.True(t, proto.Equal(response, again))
			assert.True(t, proto.Equal(after, f.snapshot(t)))
		}
	}
}
