package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	hubservice "github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestScratchLifecycle(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("startup failed")
	}
	open := func(req *pb.OpenAgentRequest) *pb.AgentInfo {
		t.Helper()
		w := newTestWriter()
		dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, w)
		requireNoRejection(t, w)
		var resp pb.OpenAgentResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return resp.Agent
	}
	list := func() []*pb.ScratchFolder {
		t.Helper()
		w := newTestWriter()
		dispatch(d, rpc.WorkerPrivateServiceListScratchFoldersProcedure, &pb.ListScratchFoldersRequest{}, w)
		requireNoRejection(t, w)
		var resp pb.ListScratchFoldersResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
		return resp.Folders
	}
	require.Empty(t, list())
	req := &pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("scratch-agent")}
	a := open(req)
	require.True(t, id.IsGenerated(a.ScratchId))
	require.Equal(t, filepath.Join(pathutil.Canonicalize(svc.DataDir), "scratch", a.ScratchId), a.WorkingDir)
	require.DirExists(t, a.WorkingDir)
	require.Equal(t, a.ScratchId, open(req).ScratchId)
	require.Len(t, list(), 1)
	marker := filepath.Join(a.WorkingDir, ".saved")
	require.NoError(t, os.WriteFile(marker, []byte("retain"), 0600))
	b := open(&pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("second")})
	require.NotEqual(t, a.WorkingDir, b.WorkingDir)
	closeTabAndWait(t, svc, d, &pb.CloseTabRequest{Tab: agentTabIdent(a.Id)})
	runCleanup(t.Context(), svc.DB, svc.InputQueue, time.Now().Add(8*24*time.Hour))
	_, err := svc.Queries.GetAgentByID(t.Context(), a.Id)
	require.Error(t, err)
	require.FileExists(t, marker)
	require.Len(t, list(), 2)
	reopened := open(&pb.OpenAgentRequest{WorkingDir: a.WorkingDir, Creation: creationIntent("reopen")})
	require.Equal(t, a.ScratchId, reopened.ScratchId)
	require.NoError(t, os.Rename(a.WorkingDir, a.WorkingDir+"-moved"))
	require.NoError(t, os.Mkdir(a.WorkingDir, 0700))
	require.Error(t, svc.verifyScratchFolder(t.Context(), svc.RegisteredBy(), a.ScratchId, a.WorkingDir))
	require.Len(t, list(), 1)
}

func TestScratchRefusesUnsafeBase(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	dir := svc.DataDir
	svc.DataDir = ""
	_, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.Error(t, err)
	svc.DataDir = initRepo(t)
	_, err = svc.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.Error(t, err)
	if runtime.GOOS != "windows" {
		svc.DataDir = dir
		elsewhere := t.TempDir()
		require.NoError(t, os.Symlink(elsewhere, filepath.Join(dir, "scratch")))
		_, err = svc.createScratchFolder(t.Context(), svc.RegisteredBy())
		require.Error(t, err)
		entries, err := os.ReadDir(elsewhere)
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

func TestScratchRollbackAndIndeterminateCommit(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("offline")
	}
	for _, kind := range []string{"empty", "hidden", "substituted", "unknown"} {
		a, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
		require.NoError(t, err)
		switch kind {
		case "hidden":
			require.NoError(t, os.WriteFile(filepath.Join(a.path, ".hidden"), nil, 0600))
		case "substituted":
			require.NoError(t, os.Rename(a.path, a.path+"-original"))
			require.NoError(t, os.Mkdir(a.path, 0700))
		}
		a.finish(&creationOperation{commitAttempted: kind == "unknown"})
		if kind == "empty" {
			require.NoDirExists(t, a.path)
		} else {
			require.DirExists(t, a.path)
		}
	}
	req := &pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("lost")}
	svc.commitCreationFn = func(tx *sql.Tx) error {
		if err := tx.Commit(); err != nil {
			return err
		}
		return errors.New("commit reply lost")
	}
	w := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, w)
	require.Len(t, w.rejections(), 1)
	require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, w.rejections()[0].reason)
	row, err := svc.Queries.GetAgentByID(t.Context(), "lost")
	require.NoError(t, err)
	require.DirExists(t, row.WorkingDir)
	svc.commitCreationFn = nil
	retry := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, retry)
	requireNoRejection(t, retry)
	var reply pb.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(retry.responsesSnapshot()[0].GetPayload(), &reply))
	require.Equal(t, row.ScratchID, reply.GetAgent().GetScratchId())
	folders, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: "user-1", PageSize: 51})
	require.NoError(t, err)
	require.Len(t, folders, 1)
}

func TestScratchReplacedBaseAcrossRestart(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("no process in this test")
	}
	w := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("retained"), Scratch: true}, w)
	requireNoRejection(t, w)
	drainAllInFlight(svc)
	var reply pb.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
	folder := reply.Agent.GetWorkingDir()
	base := filepath.Dir(folder)
	require.NoError(t, os.Rename(base, base+"-old"))
	require.NoError(t, os.Mkdir(base, 0700))
	require.NoError(t, os.Rename(filepath.Join(base+"-old", filepath.Base(folder)), folder))
	orphan := filepath.Join(base, id.Generate())
	require.NoError(t, os.Mkdir(orphan, 0700))
	restarted := &Service{Config: svc.Config, Queries: svc.Queries}
	restarted.SetRegisteredBy(svc.RegisteredBy())
	restarted.inspectScratchInventory(t.Context())
	_, err := restarted.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.ErrorContains(t, err, "Scratch directory changed")
	require.Error(t, restarted.verifyScratchFolder(t.Context(), svc.RegisteredBy(), reply.Agent.GetScratchId(), folder))
	require.DirExists(t, orphan)
}

func TestScratchReplacedBaseAcrossRestartWithDeliveredIdentity(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("no process in this test")
	}
	w := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("delivered-owner"), Scratch: true}, w)
	requireNoRejection(t, w)
	drainAllInFlight(svc)
	var reply pb.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
	folder := reply.Agent.GetWorkingDir()
	base := filepath.Dir(folder)
	require.NoError(t, os.Rename(base, base+"-old"))
	require.NoError(t, os.Mkdir(base, 0o700))
	require.NoError(t, os.Rename(filepath.Join(base+"-old", filepath.Base(folder)), folder))

	cfg := svc.Config
	cfg.SeedRegisteredBy = ""
	restarted := &Service{Config: cfg, Queries: svc.Queries}
	restarted.ApplyWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: svc.RegisteredBy().String(), RegisteredByUsername: "owner"})
	_, err := restarted.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.ErrorContains(t, err, "Scratch directory changed")
}

type scratchCreationWaiter struct {
	context.Context
	waiting func()
}

func (c scratchCreationWaiter) Done() <-chan struct{} {
	c.waiting()
	return c.Context.Done()
}

func TestScratchConcurrentCreationCoalescesOnlyIdenticalAttempts(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := testutil.WallClockContext(t)
	defer drainAllInFlight(svc)
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var firstPublication sync.Once
	svc.PublishTab = func(ctx context.Context, publication *pb.TabPublication) (*pb.PublishTabResponse, error) {
		if publication.GetCreation().GetTabId() == "shared" {
			firstPublication.Do(func() { close(entered) })
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return fixturePublishTab(ctx, publication)
	}
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("no provider process")
	}
	open := func(tabID string) <-chan *testResponseWriter {
		done := make(chan *testResponseWriter, 1)
		go func() {
			w := newTestWriter()
			dispatchWithContext(dispatcher, ctx, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Scratch: true, Creation: creationIntent(tabID)}, w)
			done <- w
		}()
		return done
	}
	result := func(done <-chan *testResponseWriter) *pb.AgentInfo {
		t.Helper()
		select {
		case w := <-done:
			requireNoRejection(t, w)
			var reply pb.OpenAgentResponse
			require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
			return reply.GetAgent()
		case <-ctx.Done():
			t.Fatal("creation did not finish")
			return nil
		}
	}
	first := open("shared")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first creation did not reach publication")
	}
	retry := make(chan *testResponseWriter, 1)
	waiting := make(chan struct{})
	go func() {
		w := newTestWriter()
		req := &pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("shared")}
		waitCtx := scratchCreationWaiter{Context: ctx, waiting: sync.OnceFunc(func() { close(waiting) })}
		svc.handleOpenAgent(waitCtx, browserUserCaller(), req, w)
		retry <- w
	}()
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Fatal("the identical attempt did not join the held creation")
	}
	different := result(open("different"))
	unblock()
	original := result(first)
	identical := result(retry)
	require.Equal(t, original.GetScratchId(), identical.GetScratchId())
	require.Equal(t, original.GetWorkingDir(), identical.GetWorkingDir())
	require.NotEqual(t, original.GetScratchId(), different.GetScratchId())
	entries, err := os.ReadDir(filepath.Dir(original.GetWorkingDir()))
	require.NoError(t, err)
	require.Len(t, entries, 2)
	folders, err := svc.Queries.ListScratchFolders(ctx, db.ListScratchFoldersParams{OwnerUserID: "user-1", PageSize: 10})
	require.NoError(t, err)
	require.Len(t, folders, 2)
}

func TestScratchRejectsDiskFailureBeforePublication(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	require.NoError(t, os.WriteFile(filepath.Join(svc.DataDir, "scratch"), []byte("occupied"), 0o600))
	svc.PublishTab = func(context.Context, *pb.TabPublication) (*pb.PublishTabResponse, error) {
		panic("a failed Scratch allocation must not publish")
	}
	dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Scratch: true, Creation: creationIntent("disk-failure")}, writer)
	require.Len(t, writer.rejections(), 1)
	require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, writer.rejections()[0].reason)
	require.Zero(t, countAgentRows(t, svc))
	folders, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: "user-1", PageSize: 10})
	require.NoError(t, err)
	require.Empty(t, folders)
	contents, err := os.ReadFile(filepath.Join(svc.DataDir, "scratch"))
	require.NoError(t, err)
	require.Equal(t, "occupied", string(contents))
}

func TestScratchRestartAndWorkspaceRetention(t *testing.T) {
	t.Parallel()
	ctx := creationOutcomeContext(t)
	hub := newRecoveryPublicationHub(t)
	dir := t.TempDir()
	databasePath := filepath.Join(dir, "worker.db")
	oldDatabase := openRecoveryDatabase(t, databasePath)
	old, dispatcher := newRecoveryService(t, hub.config(oldDatabase, dir))
	const tabID = "published-empty-scratch"
	req := &pb.OpenAgentRequest{Scratch: true, Creation: hub.intent(tabID)}
	old.commitCreationFn = func(tx *sql.Tx) error {
		if err := tx.Commit(); err != nil {
			return err
		}
		return errors.New("lost Scratch commit reply")
	}
	lost := newTestWriter()
	dispatchRecoveryRequest(ctx, old, dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, req, lost)
	require.Len(t, lost.rejections(), 1)
	require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, lost.rejections()[0].reason)
	before, err := old.Queries.GetAgentByID(ctx, tabID)
	require.NoError(t, err)
	old.Shutdown()
	require.NoError(t, oldDatabase.Close())

	database := openRecoveryDatabase(t, databasePath)
	fresh, freshDispatcher := newRecoveryService(t, hub.config(database, dir))
	started := make(chan agent.Options, 1)
	fresh.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		started <- opts
		return nil, errors.New("the startup failed after publication")
	}
	retry := newTestWriter()
	dispatchRecoveryRequest(ctx, fresh, freshDispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, req, retry)
	requireNoRejection(t, retry)
	fresh.AgentStartup.WaitForInFlight()
	var opts agent.Options
	select {
	case opts = <-started:
	case <-ctx.Done():
		t.Fatal("recovered Scratch did not reach launch")
	}
	require.Equal(t, before.WorkingDir, opts.WorkingDir)
	require.Equal(t, before.ScratchID, opts.ScratchID)
	checkInventory := func() {
		t.Helper()
		folders, err := fresh.Queries.ListScratchFolders(ctx, db.ListScratchFoldersParams{OwnerUserID: hub.owner.String(), PageSize: 10})
		require.NoError(t, err)
		require.Len(t, folders, 1)
		require.Equal(t, before.ScratchID, folders[0].ScratchID)
		children, err := os.ReadDir(filepath.Dir(before.WorkingDir))
		require.NoError(t, err)
		require.Len(t, children, 1)
		require.Equal(t, before.ScratchID, children[0].Name())
		files, err := os.ReadDir(before.WorkingDir)
		require.NoError(t, err)
		require.Empty(t, files)
	}
	checkInventory()

	ws := hubservice.NewWorkspaceService(hub.store, nil).WithBroadcaster(hub.broadcaster)
	deleted, err := ws.DeleteWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: hub.owner}), &pb.DeleteWorkspaceRequest{WorkspaceId: hub.workspaceID})
	require.NoError(t, err)
	require.False(t, deleted.GetLifecyclePending())
	require.Len(t, deleted.GetWorkerTabs(), 1)
	require.Equal(t, hub.workerID, deleted.GetWorkerTabs()[0].GetWorkerId())
	require.Equal(t, tabID, deleted.GetWorkerTabs()[0].GetTabs()[0].GetTabId())
	cleanup := newTestWriter()
	dispatchRecoveryRequest(ctx, fresh, freshDispatcher, rpc.WorkerTabServiceCleanupWorkspaceProcedure, &pb.CleanupWorkspaceRequest{Tabs: deleted.GetWorkerTabs()[0].GetTabs()}, cleanup)
	result := readCleanupWorkspace(t, cleanup)
	require.Empty(t, result.GetFailedTabs())
	require.Empty(t, result.GetPendingTabs())
	runCleanup(ctx, fresh.DB, fresh.InputQueue, time.Now().Add(8*24*time.Hour))
	_, err = fresh.Queries.GetAgentByID(ctx, tabID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	checkInventory()
}

func TestScratchKeepsAnIncompleteAllocationAcrossRestart(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "worker.db")
	database := openRecoveryDatabase(t, dbPath)
	old, _ := newRecoveryService(t, hub.config(database, dir))
	allocation, err := old.createScratchFolder(t.Context(), hub.owner)
	require.NoError(t, err)
	// An interruption after mkdir leaves the folder without an ownership row.
	require.NoError(t, allocation.base.Close())
	old.Shutdown()
	require.NoError(t, database.Close())
	fresh, _ := newRecoveryService(t, hub.config(openRecoveryDatabase(t, dbPath), dir))
	fresh.inspectScratchInventory(t.Context())
	require.DirExists(t, allocation.path)
	inventory, err := fresh.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: hub.owner.String(), PageSize: 10})
	require.NoError(t, err)
	require.Empty(t, inventory)
}
