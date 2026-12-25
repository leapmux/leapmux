package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
)

type pinFaultStore struct {
	store.Store
	pause      func()
	resume     chan struct{}
	failExpiry *atomic.Bool
}

func (s *pinFaultStore) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		clone := *s
		clone.Store = tx
		return fn(&clone)
	})
}

func (s *pinFaultStore) Workspaces() store.WorkspaceStore {
	return pinFaultWorkspace{s.Store.Workspaces(), s}
}

type pinFaultWorkspace struct {
	store.WorkspaceStore
	faults *pinFaultStore
}

func (s pinFaultWorkspace) ExpirePinReservationsByIDs(ctx context.Context, owner userid.UserID, workerID string, pinIDs []string, cutoff int64) (int64, error) {
	if s.faults.failExpiry.Load() {
		return 0, errors.New("expiry failed")
	}
	return s.WorkspaceStore.ExpirePinReservationsByIDs(ctx, owner, workerID, pinIDs, cutoff)
}

func (s pinFaultWorkspace) ConsumePin(ctx context.Context, p store.PinReservation) (bool, error) {
	if s.faults.pause == nil {
		return s.WorkspaceStore.ConsumePin(ctx, p)
	}
	s.faults.pause()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-s.faults.resume:
	}
	if _, err := s.WorkspaceStore.ConsumePin(ctx, p); err != nil {
		return false, err
	}
	return false, errors.New("rollback consumption")
}

func TestPinReservation(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	st := &pinFaultStore{Store: hubtestutil.OpenTestStore(t), failExpiry: &atomic.Bool{}}
	owner := userid.MustNew(storetest.SeedUser(t, st, "owner").ID)
	worker, token := hubtestutil.CreateTestWorker(t, st, owner.String())
	sibling := storetest.SeedWorker(t, st, owner.String())
	other := storetest.SeedUser(t, st, "other")

	wsSvc := NewWorkspaceService(st, nil)
	principal := &auth.UserInfo{ID: owner, Scopes: authscope.UnscopedGrant()}
	created, err := wsSvc.CreateWorkspace(auth.WithUser(ctx, principal), sealtest.CreateWorkspaceRequest(t, principal.ID.String(), "project"))
	require.NoError(t, err)
	ws := created.GetWorkspace().GetId()

	clock := testutil.NewQuartzMock(t)
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := layout.NewEngine(st, broadcaster, NewLayoutAuthChecker(st),
		layout.WithClock(func() time.Time { return clock.Now() }),
	)
	t.Cleanup(engine.Close)

	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, &WorkerConnectorService{
		hasher:       hubtestutil.TestSecretHasher(),
		store:        st,
		layoutEngine: engine,
		broadcaster:  broadcaster,
		clock:        clock,
	})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	client := workerhub.NewConnectorClient(httpServer.Client(), httpServer.URL)

	authorized := func() context.Context {
		c, info := connect.NewClientContext(ctx)
		info.RequestHeader().Set("Authorization", "Bearer "+token)
		return c
	}
	_, err = client.ReserveCheckoutPin(ctx, &pb.ReserveCheckoutPinRequest{})
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = client.CheckPinRetirement(ctx, &pb.CheckPinRetirementRequest{})
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	reserve := func() string {
		r, err := client.ReserveCheckoutPin(authorized(), &pb.ReserveCheckoutPinRequest{})
		require.NoError(t, err)
		require.Equal(t, owner.String(), r.GetOwnerUserId())
		require.True(t, id.IsGenerated(r.GetPinId()))
		return r.GetPinId()
	}
	check := func(ids ...string) (*pb.CheckPinRetirementResponse, error) {
		return client.CheckPinRetirement(authorized(), &pb.CheckPinRetirementRequest{PinIds: ids})
	}

	layoutSvc := NewLayoutService(st, engine, nil, nil)
	delegated := &auth.UserInfo{ID: owner, Credential: auth.DelegationCredential("delegate", sibling.ID), Scopes: authscope.DelegationCeiling()}

	exec := func(user *auth.UserInfo, key string, cmd *pb.LayoutCommand) *pb.LayoutCommandResult {
		t.Helper()
		if key == "" {
			key = id.Generate()
		}
		r, err := layoutSvc.ExecuteLayoutCommands(auth.WithUser(ctx, user), &pb.ExecuteLayoutCommandsRequest{
			ClientId: "pin-test:layout",
			Commands: []*pb.LayoutCommandEnvelope{{IdempotencyKey: key, Command: cmd}},
		})
		require.NoError(t, err)
		require.Len(t, r.GetResults(), 1)
		return r.GetResults()[0]
	}
	addCmd := func(workspaceID, workerID, pinID string) *pb.LayoutCommand {
		return &pb.LayoutCommand{
			Kind: &pb.LayoutCommand_AddCheckoutPin{
				AddCheckoutPin: &pb.AddCheckoutPinCommand{
					WorkspaceId: workspaceID,
					WorkerId:    workerID,
					PinId:       pinID,
				},
			},
		}
	}

	pin := reserve()
	for _, ids := range [][]string{{""}, {"bad"}, {pin, pin}} {
		_, err = check(ids...)
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
	for _, user := range []*auth.UserInfo{delegated, {ID: owner}, {ID: userid.MustNew(other.ID), Scopes: authscope.UnscopedGrant()}} {
		require.NotNil(t, exec(user, "", addCmd(ws, worker.ID, pin)).GetRejected())
	}
	for _, bad := range []string{"", id.Generate()} {
		require.NotNil(t, exec(principal, "", addCmd(ws, worker.ID, bad)).GetRejected())
	}
	require.NotNil(t, exec(principal, "", addCmd(id.Generate(), worker.ID, pin)).GetRejected())

	archived := id.Generate()
	require.NoError(t, st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
		ID: archived, UserID: owner, Name: "Archived", Position: "a",
		SectionType: pb.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: pb.Sidebar_SIDEBAR_LEFT,
	}))
	require.NoError(t, st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID: owner, WorkspaceID: ws, SectionID: archived, Position: "a",
	}))
	require.NotNil(t, exec(principal, "", addCmd(ws, worker.ID, pin)).GetRejected())
	require.NoError(t, st.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{UserID: owner, WorkspaceID: ws}))

	require.NotNil(t, exec(principal, "", addCmd(ws, sibling.ID, pin)).GetRejected())

	// Failed consumption rolls back cleanly so reservation remains live.
	paused := make(chan struct{})
	st.pause = sync.OnceFunc(func() { close(paused) })
	st.resume = make(chan struct{})
	failed := make(chan error, 1)
	go func() {
		_, err := layoutSvc.ExecuteLayoutCommands(auth.WithUser(ctx, principal), &pb.ExecuteLayoutCommandsRequest{
			ClientId: "pin-test:layout",
			Commands: []*pb.LayoutCommandEnvelope{{IdempotencyKey: "rollback-pin", Command: addCmd(ws, worker.ID, pin)}},
		})
		failed <- err
	}()
	select {
	case <-paused:
		close(st.resume)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Error(t, <-failed)
	st.pause = nil

	liveResp, err := check(pin)
	require.NoError(t, err)
	require.Empty(t, liveResp.GetRetiredPinIds())

	// Attach succeeds, idempotent replay with the same key succeeds, and a new
	// key reusing the consumed pin is rejected.
	attachKey := id.Generate()
	require.NotNil(t, exec(principal, attachKey, addCmd(ws, worker.ID, pin)).GetCommitted())
	require.NotNil(t, exec(principal, attachKey, addCmd(ws, worker.ID, pin)).GetCommitted())
	require.NotNil(t, exec(principal, "", addCmd(ws, worker.ID, pin)).GetRejected())

	expired := reserve()
	// Seed an expired pin belonging to another user. Neither ReserveCheckoutPin
	// nor CheckPinRetirement may sweep unrelated users' expired reservations.
	foreignPinID := id.Generate()
	foreignWorkerID := id.Generate()
	require.NoError(t, st.Workspaces().ReservePin(ctx, store.PinReservation{
		OwnerUserID: userid.MustNew(other.ID),
		WorkerID:    foreignWorkerID,
		PinID:       foreignPinID,
		ExpiresMS:   clock.Now().Add(5 * time.Minute).UnixMilli(),
	}))
	start := clock.Now()
	clock.Advance(10 * time.Minute).MustWait(ctx)
	// ReserveCheckoutPin must not sweep expired reservations across the table.
	_ = reserve()
	st.failExpiry.Store(true)
	_, err = check(expired)
	require.Error(t, err)
	st.failExpiry.Store(false)
	r, err := check(expired, pin)
	require.NoError(t, err)
	require.Equal(t, []string{expired}, r.GetRetiredPinIds())
	clock.Set(start).MustWait(ctx)
	require.NotNil(t, exec(principal, "", addCmd(ws, worker.ID, expired)).GetRejected())
	// The foreign user's pin reservation was never passed to CheckPinRetirement,
	// so rolling the clock back proves the row stayed intact until the
	// background cleanup loop reaps it.
	foreignStillPresent, err := st.Workspaces().ConsumePin(ctx, store.PinReservation{
		OwnerUserID: userid.MustNew(other.ID),
		WorkerID:    foreignWorkerID,
		PinID:       foreignPinID,
		ExpiresMS:   0,
	})
	require.NoError(t, err)
	require.True(t, foreignStillPresent, "ReserveCheckoutPin and CheckPinRetirement must not delete unrelated expired pin reservations")

	removeCmd := &pb.LayoutCommand{
		Kind: &pb.LayoutCommand_RemoveCheckoutPin{
			RemoveCheckoutPin: &pb.RemoveCheckoutPinCommand{WorkspaceId: ws, PinId: pin},
		},
	}
	require.NotNil(t, exec(delegated, "", removeCmd).GetRejected())
	require.NoError(t, st.Workers().MarkDeleted(ctx, worker.ID))
	require.NotNil(t, exec(principal, "", removeCmd).GetCommitted())

	snap, err := layoutSvc.GetLayoutSnapshot(auth.WithUser(ctx, principal), &pb.GetLayoutSnapshotRequest{})
	require.NoError(t, err)
	require.Empty(t, snapWorkspaces(snap.GetSnapshot())[ws].GetPins())
}

func TestWorkspaceMutationRefusesZeroOwner(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "real-owner")
	ws := storetest.SeedWorkspace(t, st, owner.ID, "workspace")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{})
	svc := NewWorkspaceService(st, nil)
	_, err := svc.MoveWorkspace(ctx, &pb.MoveWorkspaceRequest{
		WorkspaceId: ws, SectionId: id.Generate(),
		ExpectedArchiveState: pb.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
	})
	require.Error(t, err)
	_, err = svc.createdWorkspace(ctx, ws, userid.UserID{})
	require.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err), "a zero caller owns no workspace")
	_, err = svc.UpdateWorkspaceMeta(ctx, sealtest.NewTitleRequest(t, owner.ID, ws, "hijacked", 1))
	require.Error(t, err)
	_, err = svc.SetWorkspacePinned(ctx, &pb.SetWorkspacePinnedRequest{WorkspaceId: ws, Pinned: true})
	require.Error(t, err)
}
