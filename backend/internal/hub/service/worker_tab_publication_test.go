package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
)

var errPublicationInsert = errors.New("publication receipt insert failed")

type publicationFailureStore struct {
	store.Store
	fail *atomic.Bool
}

func (s publicationFailureStore) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error { return fn(publicationFailureStore{Store: tx, fail: s.fail}) })
}

func (s publicationFailureStore) WorkerTabPublications() store.WorkerTabPublicationStore {
	return publicationFailureReceipts{WorkerTabPublicationStore: s.Store.WorkerTabPublications(), fail: s.fail}
}

type publicationFailureReceipts struct {
	store.WorkerTabPublicationStore
	fail *atomic.Bool
}

func (s publicationFailureReceipts) Insert(ctx context.Context, p store.InsertWorkerTabPublicationParams) error {
	if s.fail.Load() {
		return errPublicationInsert
	}
	return s.WorkerTabPublicationStore.Insert(ctx, p)
}

func seedPublicationRootNode(t *testing.T, st store.Store, owner userid.UserID, workspaceID string) string {
	t.Helper()
	ws, err := st.Workspaces().GetByID(t.Context(), workspaceID)
	require.NoError(t, err)
	require.NoError(t, st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
		UserID:      owner,
		NodeID:      ws.RootNodeID,
		WorkspaceID: workspaceID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	return ws.RootNodeID
}

func storedPublicationRequest(workspaceID, rootNodeID, tabID string) *leapmuxv1.TabPublication {
	return &leapmuxv1.TabPublication{
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE,
		Creation: &leapmuxv1.TabCreation{
			TabId: tabID,
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: workspaceID,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: rootNodeID},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
}

func TestWorkerTabPublication_ReceiptAndSQLCommitAtomically(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "publication-owner")
	ownerUID := userid.MustNew(owner.ID)
	worker := storetest.SeedWorker(t, st, owner.ID)
	workspace := storetest.SeedWorkspace(t, st, owner.ID)
	rootNodeID := seedPublicationRootNode(t, st, ownerUID, workspace)

	var fail atomic.Bool
	wrapped := publicationFailureStore{Store: st, fail: &fail}
	engine := layout.NewEngine(wrapped, nil, NewLayoutAuthChecker(wrapped))
	t.Cleanup(engine.Close)

	require.NoError(t, st.Layout().UpsertTab(t.Context(), store.UpsertLayoutTabParams{
		UserID: ownerUID, WorkspaceID: workspace, TileID: rootNodeID,
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabID: "sibling",
		WorkerID: worker.ID, Position: "a",
	}))

	request := storedPublicationRequest(workspace, rootNodeID, "created")
	request.Creation.Placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_FIRST

	fail.Store(true)
	response, err := engine.PublishTab(t.Context(), ownerUID, worker.ID, request, nil)
	require.ErrorIs(t, err, errPublicationInsert)
	assert.Nil(t, response)

	oldSibling, err := st.Layout().GetTab(t.Context(), ownerUID, "sibling")
	require.NoError(t, err)
	assert.Equal(t, "a", oldSibling.Position, "a failed receipt must not normalize sibling state")

	_, err = st.Layout().GetTab(t.Context(), ownerUID, "created")
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = st.WorkerTabPublications().Get(t.Context(), store.WorkerTabPublicationKey{UserID: ownerUID, WorkerID: worker.ID, TabID: "created"})
	require.ErrorIs(t, err, store.ErrNotFound)

	fail.Store(false)
	response, err = engine.PublishTab(t.Context(), ownerUID, worker.ID, request, nil)
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished())

	// A second stateless engine sharing the same SQL store replays identically.
	restarted := layout.NewEngine(st, nil, NewLayoutAuthChecker(st))
	t.Cleanup(restarted.Close)
	replay, err := restarted.PublishTab(t.Context(), ownerUID, worker.ID, request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(response, replay))
	_, err = st.Layout().GetTab(t.Context(), ownerUID, "created")
	require.NoError(t, err)
}

func TestWorkerTabPublication_AuthenticatesFirstTabWithoutDelegation(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "first-tab-owner")
	ownerUID := userid.MustNew(owner.ID)
	worker, workerToken := hubtestutil.CreateTestWorker(t, st, owner.ID)
	workspace := storetest.SeedWorkspace(t, st, owner.ID)
	rootNodeID := seedPublicationRootNode(t, st, ownerUID, workspace)

	engine := layout.NewEngine(st, nil, NewLayoutAuthChecker(st))
	t.Cleanup(engine.Close)
	svc := &WorkerConnectorService{
		hasher:       hubtestutil.TestSecretHasher(),
		store:        st,
		layoutEngine: engine,
	}
	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, svc)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(4<<20))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	client := workerhub.NewConnectorClient(httpServer.Client(), httpServer.URL)

	request := storedPublicationRequest(workspace, rootNodeID, "first")
	_, err := client.PublishTab(t.Context(), &leapmuxv1.PublishTabRequest{Publication: request})
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	ctx, info := connect.NewClientContext(t.Context())
	info.RequestHeader().Set("Authorization", "Bearer "+workerToken)
	response, err := client.PublishTab(ctx, &leapmuxv1.PublishTabRequest{Publication: request})
	require.NoError(t, err)
	require.NotNil(t, response.GetPublished())
	assert.Equal(t, "first", response.GetPublished().GetTab().GetTabId())

	invalid := storedPublicationRequest(workspace, rootNodeID, "invalid ")
	_, err = client.PublishTab(ctx, &leapmuxv1.PublishTabRequest{Publication: invalid})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = st.WorkerTabPublications().Get(t.Context(), store.WorkerTabPublicationKey{UserID: ownerUID, WorkerID: worker.ID, TabID: "invalid "})
	require.ErrorIs(t, err, store.ErrNotFound)

	replay, err := client.PublishTab(ctx, &leapmuxv1.PublishTabRequest{Publication: request})
	require.NoError(t, err)
	assert.True(t, proto.Equal(response, replay))

	other := storetest.SeedUser(t, st, "foreign-publication-owner")
	foreignWorkspace := storetest.SeedWorkspace(t, st, other.ID)
	foreignRoot := seedPublicationRootNode(t, st, userid.MustNew(other.ID), foreignWorkspace)
	denied, err := client.PublishTab(ctx, &leapmuxv1.PublishTabRequest{Publication: storedPublicationRequest(foreignWorkspace, foreignRoot, "foreign")})
	require.NoError(t, err)
	require.NotNil(t, denied.GetRejected())
	_, err = st.Layout().GetTab(t.Context(), ownerUID, "foreign")
	require.ErrorIs(t, err, store.ErrNotFound)

	// CheckTabRetirement enforces batch-size cap and tab-ID validation.
	_, err = client.CheckTabRetirement(ctx, &leapmuxv1.CheckTabRetirementRequest{
		Tabs: []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: ""}},
	})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	tooMany := make([]*leapmuxv1.TabIdent, contracts.MaxArtifactBatch+1)
	for i := range tooMany {
		tooMany[i] = &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "tab-cap"}
	}
	_, err = client.CheckTabRetirement(ctx, &leapmuxv1.CheckTabRetirementRequest{Tabs: tooMany})
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// A repeat cannot repair this refusal, so the Worker must be able to tell it from a fault of the Hub.
func TestPublishTab_AnIDOfAnotherRequestIsAConflict(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	first := firstLeafPublication(f.createWorkspace(t), "one-id")
	published, err := f.call(t.Context(), first)
	require.NoError(t, err)
	require.NotNil(t, published.GetPublished(), published)

	other := firstLeafPublication(f.createWorkspace(t), "one-id")
	_, err = f.call(t.Context(), other)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), err)
	require.ErrorContains(t, err, layout.ErrTabPublicationConflict.Error())

	replayed, err := f.call(t.Context(), first)
	require.NoError(t, err)
	assert.True(t, proto.Equal(published, replayed), "the refusal changes nothing for the first request")
}

func TestCancelTabPublication_ClosedByWorkerKeepsAPinnedTab(t *testing.T) {
	t.Parallel()
	f := newPublicationLifecycleFixture(t)
	publication := firstLeafAgentPublication(f.createWorkspace(t), "old-run")
	publishFixtureTab(t, f, f.workerToken, publication)
	cancel := func(mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		response, err := f.client.CancelTabPublication(publicationConnectorContext(t.Context(), f.workerToken), &leapmuxv1.CancelTabPublicationRequest{Publication: publication, Mode: mode})
		return response.GetOutcome(), err
	}
	setPinned := func(pinned bool) {
		require.NotNil(t, f.exec(t, f.session(), "", &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_SetTabPinned{
			SetTabPinned: &leapmuxv1.SetTabPinnedCommand{Tab: &leapmuxv1.TabIdent{TabType: publication.GetTabType(), TabId: "old-run"}, Pinned: pinned},
		}}).GetCommitted())
	}
	const closedByWorker = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_CLOSED_BY_WORKER
	setPinned(true)
	outcome, err := cancel(closedByWorker)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_PINNED, outcome)
	assert.Contains(t, snapTabs(f.snapshot(t)), "old-run")

	for _, mode := range []leapmuxv1.TabPublicationCancellationMode{0, closedByWorker + 1} {
		_, err := cancel(mode)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), mode)
	}

	setPinned(false)
	outcome, err = cancel(closedByWorker)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, outcome)
	assert.NotContains(t, snapTabs(f.snapshot(t)), "old-run")
}
