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
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type pinFaultStore struct {
	store.Store
	pause       func()
	resume      chan struct{}
	failExpiry  *atomic.Bool
	afterCommit *atomic.Pointer[func()]
}

func (s *pinFaultStore) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	err := s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		clone := *s
		clone.Store = tx
		return fn(&clone)
	})
	if err == nil {
		if hook := s.afterCommit.Swap(nil); hook != nil {
			(*hook)()
		}
	}
	return err
}
func (s *pinFaultStore) Workspaces() store.WorkspaceStore {
	return pinFaultWorkspace{s.Store.Workspaces(), s}
}

type pinFaultWorkspace struct {
	store.WorkspaceStore
	faults *pinFaultStore
}

func (s pinFaultWorkspace) ExpirePinReservations(ctx context.Context, cutoff int64) error {
	if s.faults.failExpiry.Load() {
		return errors.New("expiry failed")
	}
	return s.WorkspaceStore.ExpirePinReservations(ctx, cutoff)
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

// pinRetirementArrival signals when the manager reaches its writer queue.
type pinRetirementArrival struct {
	context.Context
	arrived func()
}

func (c pinRetirementArrival) Done() <-chan struct{} {
	c.arrived()
	return c.Context.Done()
}

func TestPinReservation(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	st := &pinFaultStore{Store: hubtestutil.OpenTestStore(t), failExpiry: &atomic.Bool{}, afterCommit: &atomic.Pointer[func()]{}}
	owner := userid.MustNew(storetest.SeedUser(t, st, "owner").ID)
	worker, token := hubtestutil.CreateTestWorker(t, st, owner.String())
	sibling := storetest.SeedWorker(t, st, owner.String())
	other := storetest.SeedUser(t, st, "other")
	ws := storetest.SeedWorkspace(t, st, owner.String(), "project")
	clock := testutil.NewQuartzMock(t)
	now := func() time.Time { return clock.Now() }
	registry := crdt.NewRegistry(func(ctx context.Context, u userid.UserID) (*crdt.Manager, error) {
		mgr := crdt.NewManager(u, NewCRDTJournalWithClock(st, clock), NewCRDTAuthChecker(st), nil, now)
		return mgr, mgr.Bootstrap(ctx)
	}, nil)
	t.Cleanup(func() { registry.Shutdown(time.Second) })
	mgr, err := registry.Get(ctx, owner.String())
	require.NoError(t, err)
	seedPublicationWorkspace(t, mgr, ws)
	server := connect.NewServer()
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(server, &WorkerConnectorService{hasher: hubtestutil.TestSecretHasher(), store: st, crdtRegistry: registry, clock: clock})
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
	service := NewCRDTService(st, registry, nil, nil)
	principal := &auth.UserInfo{ID: owner, Scopes: authscope.UnscopedGrant()}
	delegated := &auth.UserInfo{ID: owner, Credential: auth.DelegationCredential("delegate", sibling.ID), Scopes: authscope.DelegationCeiling()}
	submit := func(user *auth.UserInfo, batch *pb.OpBatch) *pb.BatchResult {
		t.Helper()
		r, err := service.SubmitOps(auth.WithUser(ctx, user), &pb.SubmitOpsRequest{Batches: []*pb.OpBatch{proto.CloneOf(batch)}})
		require.NoError(t, err)
		return r.GetResults()[0]
	}
	add := func(pin string) *pb.OpBatch {
		return &pb.OpBatch{BatchId: id.Generate(), Epoch: mgr.State().CurrentEpoch, Ops: []*pb.CrdtOp{{OpId: id.Generate(), Body: &pb.CrdtOp_AddCheckoutPin{AddCheckoutPin: &pb.AddCheckoutPinOp{WorkspaceId: ws, WorkerId: worker.ID, PinId: pin}}}}}
	}
	pin := reserve()
	batch := add(pin)
	for _, ids := range [][]string{{""}, {"bad"}, {pin, pin}} {
		_, err = check(ids...)
		require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	}
	for _, user := range []*auth.UserInfo{delegated, {ID: owner}, {ID: userid.MustNew(other.ID), Scopes: authscope.UnscopedGrant()}} {
		require.NotNil(t, submit(user, batch).GetRejected())
	}
	for _, bad := range []string{"", id.Generate()} {
		require.NotNil(t, submit(principal, add(bad)).GetRejected())
	}
	missing := add(pin)
	missing.Ops[0].GetAddCheckoutPin().WorkspaceId = id.Generate()
	require.NotNil(t, submit(principal, missing).GetRejected())
	archived := id.Generate()
	require.NoError(t, st.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{ID: archived, UserID: owner, Name: "Archived", Position: "a", SectionType: pb.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: pb.Sidebar_SIDEBAR_LEFT}))
	require.NoError(t, st.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{UserID: owner, WorkspaceID: ws, SectionID: archived, Position: "a"}))
	require.NotNil(t, submit(principal, batch).GetRejected())
	require.NoError(t, st.WorkspaceSectionItems().Delete(ctx, store.DeleteWorkspaceSectionItemParams{UserID: owner, WorkspaceID: ws}))
	wrong := add(pin)
	wrong.Ops[0].GetAddCheckoutPin().WorkerId = sibling.ID
	require.NotNil(t, submit(principal, wrong).GetRejected())
	mixed := add(pin)
	mixed.Ops = append(mixed.Ops, &pb.CrdtOp{OpId: id.Generate(), Body: &pb.CrdtOp_TombstoneNode{TombstoneNode: &pb.TombstoneNodeOp{NodeId: "root"}}})
	require.NotNil(t, submit(principal, mixed).GetRejected())
	unknown := add(pin)
	unknown.Ops[0].GetAddCheckoutPin().ProtoReflect().SetUnknown([]byte{0x78, 1})
	require.NotNil(t, submit(principal, unknown).GetRejected())
	type retirementResult struct {
		retired []string
		err     error
	}
	raceRetirement := func(release func()) <-chan retirementResult {
		t.Helper()
		arrived := make(chan struct{})
		proof := make(chan retirementResult, 1)
		go func() {
			readCtx := pinRetirementArrival{Context: ctx, arrived: sync.OnceFunc(func() { close(arrived) })}
			ids := []string{pin}
			retired, err := mgr.CheckPinRetirement(readCtx, worker.ID, ids, func() ([]string, error) {
				live, err := st.Workspaces().LivePinReservations(ctx, owner, worker.ID, ids, clock.Now().UnixMilli())
				if err == nil && len(live) == 0 && mgr.State().Workspaces[ws].Pins[pin] == nil {
					return nil, errors.New("reservation was read after commit and before state publication")
				}
				return live, err
			})
			proof <- retirementResult{retired: retired, err: err}
		}()
		select {
		case <-arrived:
			release()
		case result := <-proof:
			release()
			t.Fatalf("retirement completed before entering the writer queue: %+v", result)
		case <-ctx.Done():
			release()
			t.Fatal(ctx.Err())
		}
		return proof
	}
	submitAttachment := func() <-chan error {
		result := make(chan error, 1)
		go func() {
			response, err := service.SubmitOps(auth.WithUser(ctx, principal), &pb.SubmitOpsRequest{Batches: []*pb.OpBatch{proto.CloneOf(batch)}})
			if err == nil && response.GetResults()[0].GetCommitted() == nil {
				err = errors.New("attachment was rejected")
			}
			result <- err
		}()
		return result
	}
	waitPaused := func(paused <-chan struct{}) {
		t.Helper()
		select {
		case <-paused:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	requireLive := func(proof <-chan retirementResult) {
		t.Helper()
		select {
		case result := <-proof:
			require.NoError(t, result.err)
			require.Empty(t, result.retired)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	paused := make(chan struct{})
	// The store runs each transaction twice, including the failed rehearsal.
	st.pause = sync.OnceFunc(func() { close(paused) })
	st.resume = make(chan struct{})
	failed := submitAttachment()
	waitPaused(paused)
	proof := raceRetirement(func() { close(st.resume) })
	require.Error(t, <-failed)
	requireLive(proof)
	st.pause = nil

	committed, publish := make(chan struct{}), make(chan struct{})
	pausePublication := func() {
		close(committed)
		select {
		case <-publish:
		case <-ctx.Done():
		}
	}
	st.afterCommit.Store(&pausePublication)
	attached := submitAttachment()
	waitPaused(committed)
	proof = raceRetirement(func() { close(publish) })
	require.NoError(t, <-attached)
	requireLive(proof)
	require.NotNil(t, submit(principal, batch).GetCommitted())
	require.NotNil(t, submit(delegated, batch).GetRejected())
	require.NotNil(t, submit(principal, add(pin)).GetRejected())
	expired := reserve()
	start := clock.Now()
	clock.Advance(10 * time.Minute).MustWait(ctx)
	st.failExpiry.Store(true)
	_, err = check(expired)
	require.Error(t, err)
	st.failExpiry.Store(false)
	r, err := check(expired, pin)
	require.NoError(t, err)
	require.Equal(t, []string{expired}, r.GetRetiredPinIds())
	clock.Set(start).MustWait(ctx)
	require.NotNil(t, submit(principal, add(expired)).GetRejected())
	remove := &pb.OpBatch{BatchId: id.Generate(), Epoch: batch.Epoch, Ops: []*pb.CrdtOp{{OpId: id.Generate(), Body: &pb.CrdtOp_RemoveCheckoutPin{RemoveCheckoutPin: &pb.RemoveCheckoutPinOp{WorkspaceId: ws, PinId: pin}}}}}
	require.NotNil(t, submit(delegated, remove).GetRejected())
	require.NoError(t, st.Workers().MarkDeleted(ctx, worker.ID))
	require.NotNil(t, submit(principal, remove).GetCommitted())
	require.Empty(t, mgr.Materialized(crdt.SubscriberFilter{}).Workspaces[ws].Pins)
}

func TestWorkspaceMutationRefusesZeroOwner(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := storetest.SeedUser(t, st, "real-owner")
	ws := storetest.SeedWorkspace(t, st, owner.ID, "workspace")
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{})
	svc := NewWorkspaceService(st, nil, nil)
	_, err := svc.MoveWorkspace(ctx, &pb.MoveWorkspaceRequest{WorkspaceId: ws, SectionId: id.Generate(), ExpectedArchiveState: pb.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE})
	require.Error(t, err)
	_, err = svc.replayCreation(ctx, store.WorkspaceCreationRequest{RequestID: id.Generate()})
	require.Error(t, err)
	op := &pb.CrdtOp{Body: &pb.CrdtOp_RemoveCheckoutPin{RemoveCheckoutPin: &pb.RemoveCheckoutPinOp{WorkspaceId: ws, PinId: id.Generate()}}}
	err = st.RunInTransaction(ctx, func(tx store.Store) error {
		return (&crdtJournal{store: st}).acceptPinEdit(ctx, tx, userid.UserID{}, op)
	})
	require.ErrorIs(t, err, crdt.ErrPinUnavailable)
}
