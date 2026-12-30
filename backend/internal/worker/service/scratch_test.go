package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	hubservice "github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/uploads"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/repopaths"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestScratchCreationRefusesZeroAndForeignOwners(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	base, err := svc.scratchBase()
	require.NoError(t, err)
	_, err = svc.loadScratchBaseToken(t.Context(), userid.UserID{}, nil)
	require.ErrorIs(t, err, errCreationOwnerMissing)
	for _, owner := range []userid.UserID{{}, userid.MustNew("another-owner")} {
		allocation, err := svc.createScratchFolder(t.Context(), owner)
		require.ErrorIs(t, err, errCreationOwnerMissing)
		require.Nil(t, allocation)
		require.NoDirExists(t, base)
	}
}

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
	req := &pb.OpenAgentRequest{Creation: creationIntent("scratch-agent"), Launch: &pb.AgentLaunch{Scratch: true}}
	a := open(req)
	require.True(t, id.IsGenerated(a.ScratchId))
	require.Equal(t, filepath.Join(pathutil.Canonicalize(svc.DataDir), "scratch", a.ScratchId), a.WorkingDir)
	require.DirExists(t, a.WorkingDir)
	require.Equal(t, a.ScratchId, open(req).ScratchId)
	require.Len(t, list(), 1)
	marker := filepath.Join(a.WorkingDir, ".saved")
	require.NoError(t, os.WriteFile(marker, []byte("retain"), 0600))
	b := open(&pb.OpenAgentRequest{Creation: creationIntent("second"), Launch: &pb.AgentLaunch{Scratch: true}})
	require.NotEqual(t, a.WorkingDir, b.WorkingDir)
	closeTabAndWait(t, svc, d, &pb.CloseTabRequest{Tab: agentTabIdent(a.Id)})
	runCleanup(t.Context(), svc.DB, svc.InputQueue, time.Now().Add(8*24*time.Hour), nil)
	_, err := svc.Queries.GetAgentByID(t.Context(), a.Id)
	require.Error(t, err)
	require.FileExists(t, marker)
	require.Len(t, list(), 2)
	reopened := open(&pb.OpenAgentRequest{Creation: creationIntent("reopen"), Launch: &pb.AgentLaunch{WorkingDir: a.WorkingDir}})
	require.Equal(t, a.ScratchId, reopened.ScratchId)
	svc.AgentStartup.WaitForInFlight()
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
	for _, kind := range []string{"empty", "hidden", "copy", "substituted", "unknown"} {
		a, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
		require.NoError(t, err)
		switch kind {
		case "hidden":
			require.NoError(t, os.WriteFile(filepath.Join(a.path, ".hidden"), nil, 0600))
		case "copy":
			require.NoError(t, replaceLaunchDirectory(a.path, a.path+"-original", scratchMetadataDir))
		case "substituted":
			require.NoError(t, moveGuardedTestDirectory(a.path, a.path+"-original", scratchMetadataDir))
			require.NoError(t, os.Mkdir(a.path, 0700))
		}
		a.finish(&creationOperation{commitAttempted: kind == "unknown"})
		if kind == "empty" {
			require.NoDirExists(t, a.path)
		} else {
			require.DirExists(t, a.path)
		}
	}
	req := &pb.OpenAgentRequest{Creation: creationIntent("lost"), Launch: &pb.AgentLaunch{Scratch: true}}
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
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("retained"), Launch: &pb.AgentLaunch{Scratch: true}}, w)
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
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("delivered-owner"), Launch: &pb.AgentLaunch{Scratch: true}}, w)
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
			dispatchWithContext(dispatcher, ctx, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent(tabID), Launch: &pb.AgentLaunch{Scratch: true}}, w)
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
		req := &pb.OpenAgentRequest{Creation: creationIntent("shared"), Launch: &pb.AgentLaunch{Scratch: true}}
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
	require.Len(t, entries, 3)
	require.FileExists(t, filepath.Join(filepath.Dir(original.GetWorkingDir()), "scratch-base-id"))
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
	dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("disk-failure"), Launch: &pb.AgentLaunch{Scratch: true}}, writer)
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
	req := &pb.OpenAgentRequest{Creation: hub.intent(tabID), Launch: &pb.AgentLaunch{Scratch: true}}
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
	token := clearScratchTmp(t, before.WorkingDir)
	require.NoError(t, old.verifyScratchFolder(ctx, hub.owner, before.ScratchID, before.WorkingDir))
	old.Shutdown()
	require.NoError(t, oldDatabase.Close())
	replaceGitDirectory(t, before.WorkingDir)

	database := openRecoveryDatabase(t, databasePath)
	var raw []byte
	require.NoError(t, database.QueryRowContext(ctx, "SELECT identity_json FROM scratch_folders WHERE owner_user_id=? AND scratch_id=?", hub.owner.String(), before.ScratchID).Scan(&raw))
	_, err = database.ExecContext(ctx, "UPDATE scratch_folders SET identity_json=? WHERE owner_user_id=? AND scratch_id=?", string(simulateRemount(t, raw, "volume", "Base", "Directory")), hub.owner.String(), before.ScratchID)
	require.NoError(t, err)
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
	default:
		require.NoError(t, fresh.verifyScratchFolder(ctx, hub.owner, before.ScratchID, before.WorkingDir))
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
		require.Equal(t, token, scratchTokenForTest(t, before.WorkingDir))
		w := newTestWriter()
		dispatchRecoveryRequest(ctx, fresh, freshDispatcher, rpc.WorkerPrivateServiceListScratchFoldersProcedure, &pb.ListScratchFoldersRequest{}, w)
		requireNoRejection(t, w)
		var list pb.ListScratchFoldersResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &list))
		require.Len(t, list.Folders, 1)
		require.Equal(t, before.ScratchID, list.Folders[0].ScratchId)

	}
	checkInventory()

	ws := hubservice.NewWorkspaceService(hub.store, nil).WithBroadcaster(hub.broadcaster)
	deleted, err := ws.DeleteWorkspace(auth.WithUser(ctx, &auth.UserInfo{ID: hub.owner}), &pb.DeleteWorkspaceRequest{WorkspaceId: hub.workspaceID})
	require.NoError(t, err)
	require.Len(t, deleted.GetWorkerTabs(), 1)
	require.Equal(t, hub.workerID, deleted.GetWorkerTabs()[0].GetWorkerId())
	require.Equal(t, tabID, deleted.GetWorkerTabs()[0].GetTabs()[0].GetTabId())
	cleanup := newTestWriter()
	dispatchRecoveryRequest(ctx, fresh, freshDispatcher, rpc.WorkerTabServiceCleanupWorkspaceProcedure, &pb.CleanupWorkspaceRequest{Tabs: deleted.GetWorkerTabs()[0].GetTabs()}, cleanup)
	result := readCleanupWorkspace(t, cleanup)
	require.Empty(t, result.GetFailedTabs())
	require.Empty(t, result.GetPendingTabs())
	runCleanup(ctx, fresh.DB, fresh.InputQueue, time.Now().Add(8*24*time.Hour), nil)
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
	allocation.close()
	old.Shutdown()
	require.NoError(t, database.Close())
	fresh, _ := newRecoveryService(t, hub.config(openRecoveryDatabase(t, dbPath), dir))
	fresh.inspectScratchInventory(t.Context())
	require.DirExists(t, allocation.path)
	inventory, err := fresh.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: hub.owner.String(), PageSize: 10})
	require.NoError(t, err)
	require.Empty(t, inventory)
}

func retainedScratch(t *testing.T, svc *Service) *scratchAllocation {
	t.Helper()
	a, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.NoError(t, err)
	defer a.finish(&creationOperation{persisted: true})
	require.NoError(t, svc.Queries.InsertScratchFolder(t.Context(), a.row))
	return a
}

func TestScratchMetadataLayout(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	a := retainedScratch(t, svc)
	base, baseErr := os.ReadFile(filepath.Join(filepath.Dir(a.path), "scratch-base-id"))
	token, tokenErr := os.ReadFile(filepath.Join(a.path, ".leapmux", "scratch-token"))
	require.NoError(t, errors.Join(baseErr, tokenErr))
	require.True(t, id.IsGenerated(string(base)))
	require.True(t, id.IsGenerated(string(token)))
	require.NotEqual(t, base, token)
	require.NotEqual(t, a.row.ScratchID, string(token))
	require.NotEqual(t, a.row.ScratchID, string(base))
	row, err := svc.Queries.GetScratchFolder(t.Context(), db.GetScratchFolderParams{OwnerUserID: a.row.OwnerUserID, ScratchID: a.row.ScratchID})
	require.NoError(t, err)
	data, err := json.Marshal(scratchIdentity{BaseToken: string(base), DirectoryToken: string(token)})
	require.NoError(t, err)
	require.JSONEq(t, string(data), row.IdentityJson)
	for dir, want := range map[string][]string{filepath.Dir(a.path): {"scratch-base-id", a.row.ScratchID}, a.path: {".leapmux"}, filepath.Join(a.path, ".leapmux"): {"scratch-token"}} {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		var got []string
		for _, entry := range entries {
			got = append(got, entry.Name())
			require.Zero(t, entry.Type()&os.ModeSymlink)
		}
		require.ElementsMatch(t, want, got)
	}
	require.NoDirExists(t, filepath.Join(a.path, ".git"))
	require.NoError(t, os.WriteFile(filepath.Join(a.path, ".leapmux", "scratch-token"), []byte(a.row.ScratchID), 0600))
	require.Error(t, svc.verifyScratchFolder(t.Context(), svc.RegisteredBy(), a.row.ScratchID, a.path))
	require.Empty(t, scratchPage(t, d, "").Folders)
	reopenScratchForTest(t, svc, d, a, false)
}

func TestScratchFixedTokenPath(t *testing.T) {
	t.Parallel()
	for _, location := range []string{"parent", "local"} {
		t.Run(location, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)
			parent := t.TempDir()
			svc.DataDir = filepath.Join(parent, "data")
			require.NoError(t, os.Mkdir(svc.DataDir, 0700))
			a := retainedScratch(t, svc)
			repo := parent
			if location == "local" {
				repo = a.path
			}
			run(t, repo, "git", "init")
			testutil.PinGitTestConfig(t, repo)
			verify := func() error { return svc.verifyScratchFolder(t.Context(), svc.RegisteredBy(), a.row.ScratchID, a.path) }
			readGitFiles := func() []string {
				var contents []string
				for _, name := range []string{"config", "info/exclude"} {
					raw, err := os.ReadFile(filepath.Join(repo, ".git", name))
					require.NoError(t, err)
					contents = append(contents, string(raw))
				}
				return contents
			}
			before := readGitFiles()
			require.NoError(t, verify())
			require.Len(t, scratchPage(t, d, "").Folders, 1)
			require.Equal(t, before, readGitFiles())
			if location == "local" {
				reopenScratchForTest(t, svc, d, a, true)
			}
			if location == "parent" {
				other, _ := repopaths.Dir(a.path)
				require.Equal(t, filepath.Join(pathutil.Canonicalize(parent), ".leapmux"), other)
				local := filepath.Join(a.path, ".leapmux")
				require.NoError(t, os.MkdirAll(local, 0700))
				require.NoError(t, os.MkdirAll(other, 0700))
				token := filepath.Join(local, "scratch-token")
				alternate := filepath.Join(other, "scratch-token")
				require.NoError(t, os.Rename(token, alternate))
				require.Error(t, verify())
				require.NoFileExists(t, token)
				require.Empty(t, scratchPage(t, d, "").Folders)
				require.Equal(t, before, readGitFiles())
				data, err := os.ReadFile(alternate)
				require.NoError(t, err)
				require.Equal(t, a.identity.DirectoryToken, string(data))
			}
		})
	}
}

type pausedScratchInventory struct {
	db.DBTX
	read, resume chan struct{}
	owner        string
}

func (p *pausedScratchInventory) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	rows, err := p.DBTX.QueryContext(ctx, q, args...)
	if err == nil && strings.Contains(q, "ListScratchFolders") && args[0] == p.owner {
		close(p.read)
		select {
		case <-p.resume:
		case <-ctx.Done():
		}
	}
	return rows, err
}

func TestScratchOwnerTransition(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hub := newRecoveryPublicationHub(t)
	svc, _ := newRecoveryService(t, hub.config(openRecoveryDatabase(t, filepath.Join(dir, "worker.db")), dir))
	first := retainedScratch(t, svc)
	base := filepath.Dir(first.path)
	require.NoError(t, os.Rename(base, base+"-old"))
	next := &Service{Config: svc.Config, Queries: svc.Queries}
	next.SetRegisteredBy(svc.RegisteredBy())
	next.ApplyWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: "new-owner"})
	second := retainedScratch(t, next)
	paused := &pausedScratchInventory{DBTX: svc.DB, owner: first.row.OwnerUserID, read: make(chan struct{}), resume: make(chan struct{})}
	fresh := &Service{Config: svc.Config, Queries: db.New(paused)}
	fresh.SetRegisteredBy(svc.RegisteredBy())
	ctx := testutil.WallClockContext(t)
	done := make(chan struct{})
	go func() { defer close(done); fresh.inspectScratchInventory(ctx) }()
	select {
	case <-paused.read:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	fresh.ApplyWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: second.row.OwnerUserID})
	close(paused.resume)
	<-done
	third, err := fresh.createScratchFolder(ctx, fresh.RegisteredBy())
	require.NoError(t, err)
	third.finish(&creationOperation{})
	require.NoError(t, fresh.verifyScratchFolder(ctx, fresh.RegisteredBy(), second.row.ScratchID, second.path))
	require.Error(t, fresh.verifyScratchFolder(ctx, fresh.RegisteredBy(), first.row.ScratchID, first.path))
	// A warm cache for the previous owner cannot resolve a conflict.
	before, err := os.ReadDir(base)
	require.NoError(t, err)
	for _, source := range []*scratchAllocation{first, second} {
		row := source.row
		row.OwnerUserID = "conflict"
		row.ScratchID = id.Generate()
		require.NoError(t, svc.Queries.InsertScratchFolder(ctx, row))
	}
	fresh.ApplyWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: "conflict"})
	_, err = fresh.createScratchFolder(ctx, fresh.RegisteredBy())
	require.ErrorIs(t, err, errScratchBaseChanged)
	after, err := os.ReadDir(base)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func scratchTokenForTest(t *testing.T, path string) string {
	t.Helper()
	token, err := os.ReadFile(filepath.Join(path, ".leapmux", "scratch-token"))
	require.NoError(t, err)
	require.True(t, id.IsGenerated(string(token)))
	return string(token)
}

func clearScratchTmp(t *testing.T, dir string) string {
	t.Helper()
	token := scratchTokenForTest(t, dir)
	tmp := filepath.Join(dir, ".leapmux", "tmp")
	require.NoError(t, os.MkdirAll(tmp, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "brief.md"), nil, 0600))
	require.NoError(t, os.RemoveAll(tmp))
	require.NoDirExists(t, tmp)
	require.Equal(t, token, scratchTokenForTest(t, dir))
	return token
}

func TestScratchSharedMetadata(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	a := retainedScratch(t, svc)
	createTestAgentIn(t, svc.Queries, a.path, "writer", "Agent Olivia")
	content := []byte("# Experiment\n")
	updatePlanHelper(t, svc.Output, "writer", "Experiment", content)
	batch := func() uploads.Batch {
		b, err := uploads.PlanBatch(a.path, []uploads.File{{Leaf: "notes.txt", Data: []byte("notes")}})
		require.NoError(t, err)
		require.NoError(t, b.Write())
		return b
	}
	first, second := batch(), batch()
	metadata := filepath.Join(a.path, ".leapmux")
	ledger := filepath.Join(metadata, "ledgers", "run.md")
	hidden := filepath.Join(metadata, ".hidden")
	require.NoError(t, os.Mkdir(filepath.Dir(ledger), 0700))
	require.NoError(t, os.WriteFile(ledger, []byte("ledger"), 0600))
	require.NoError(t, os.WriteFile(hidden, []byte("hidden"), 0600))
	clearScratchTmp(t, a.path)
	require.NoError(t, first.Remove())
	require.NoDirExists(t, first.Dir())
	for path, want := range map[string]string{planPath(a.path, "experiment.md"): string(content), second.Paths()[0]: "notes", ledger: "ledger", hidden: "hidden", filepath.Join(metadata, "scratch-token"): a.identity.DirectoryToken} {
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
	closeTabAndWait(t, svc, d, &pb.CloseTabRequest{Tab: agentTabIdent("writer")})
	require.Len(t, scratchPage(t, d, "").Folders, 1)
	reopenScratchForTest(t, svc, d, a, true)
}

func reopenScratchForTest(t *testing.T, svc *Service, d testRPCDispatcher, a *scratchAllocation, allowed bool) {
	t.Helper()
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("no process in this fixture")
	}
	w := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Creation: creationIntent("reopen"), Launch: &pb.AgentLaunch{WorkingDir: a.path}}, w)
	svc.AgentStartup.WaitForInFlight()
	if !allowed {
		require.NotEmpty(t, w.rejections())
		return
	}
	requireNoRejection(t, w)
	row, err := svc.Queries.GetAgentByID(t.Context(), "reopen")
	require.NoError(t, err)
	require.Equal(t, a.row.ScratchID, row.ScratchID)
}

func scratchPage(t *testing.T, d testRPCDispatcher, after string) *pb.ListScratchFoldersResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, rpc.WorkerPrivateServiceListScratchFoldersProcedure, &pb.ListScratchFoldersRequest{AfterId: after}, w)
	requireNoRejection(t, w)
	var response pb.ListScratchFoldersResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &response))
	return &response
}

func TestScratchMarkerSafety(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"missing base", "missing marker", "swapped", "malformed", "token link", "metadata file", "metadata sibling", "metadata external", "different", "base link", "child link", "restored", "conflict", "query failure", "unmarked"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)
			a := retainedScratch(t, svc)
			base := filepath.Dir(a.path)
			meta := filepath.Join(a.path, ".leapmux")
			marker := filepath.Join(meta, "scratch-token")
			user := svc.RegisteredBy()
			require.Error(t, svc.verifyScratchFolder(t.Context(), user, "bad", a.path))
			require.Error(t, svc.verifyScratchFolder(t.Context(), userid.MustNew("other"), a.row.ScratchID, a.path))
			link := func(path string, relative bool) {
				original := path + "-real"
				require.NoError(t, os.Rename(path, original))
				target := filepath.Join(t.TempDir(), "external")
				if relative {
					target = filepath.Base(original)
				} else {
					info, err := os.Stat(original)
					require.NoError(t, err)
					if info.IsDir() {
						require.NoError(t, os.CopyFS(target, os.DirFS(original)))
					} else {
						require.NoError(t, os.WriteFile(target, []byte(a.identity.DirectoryToken), 0600))
					}
				}
				if err := os.Symlink(target, path); err != nil {
					t.Skip(err)
				}
			}
			switch kind {
			case "missing base":
				require.NoError(t, os.Rename(base, base+"-old"))
			case "unmarked":
				require.NoError(t, os.Remove(filepath.Join(base, "scratch-base-id")))
			case "missing marker":
				require.NoError(t, os.Remove(marker))
			case "swapped":
				require.NoError(t, os.WriteFile(marker, []byte(a.identity.BaseToken), 0600))
			case "malformed":
				require.NoError(t, os.WriteFile(marker, []byte("invalid"), 0600))
			case "token link":
				link(marker, false)
			case "metadata sibling":
				link(meta, true)
			case "metadata external":
				link(meta, false)
			case "base link":
				link(base, false)
			case "child link":
				link(a.path, true)
			case "metadata file":
				require.NoError(t, os.Rename(meta, meta+"-old"))
				require.NoError(t, os.WriteFile(meta, nil, 0600))
			case "different":
				require.NoError(t, os.Rename(meta, meta+"-old"))
				require.NoError(t, os.Mkdir(meta, 0700))
				require.NoError(t, os.WriteFile(marker, []byte(id.Generate()), 0600))
			case "restored":
				replaceGitDirectory(t, base)
				require.NoError(t, svc.verifyScratchFolder(t.Context(), user, a.row.ScratchID, a.path))
				reopenScratchForTest(t, svc, d, a, true)
				return
			case "conflict", "query failure":
				fresh := &Service{Config: svc.Config, Queries: svc.Queries}
				fresh.SetRegisteredBy(user)
				if kind == "conflict" {
					row := a.row
					row.ScratchID = id.Generate()
					row.IdentityJson = strings.Replace(row.IdentityJson, a.identity.BaseToken, id.Generate(), 1)
					require.NoError(t, svc.Queries.InsertScratchFolder(t.Context(), row))
				} else {
					fresh.Queries = db.New(&faultingDBTX{real: svc.DB, failSubstr: "ListScratchFolders"})
				}
				fresh.inspectScratchInventory(t.Context())
				_, err := fresh.createScratchFolder(t.Context(), user)
				require.Error(t, err)
				return
			}
			require.Error(t, svc.verifyScratchFolder(t.Context(), user, a.row.ScratchID, a.path))
			require.Empty(t, scratchPage(t, d, "").Folders)
			reopenScratchForTest(t, svc, d, a, false)
			if kind == "missing base" || kind == "unmarked" || kind == "base link" {
				_, err := svc.createScratchFolder(t.Context(), user)
				require.Error(t, err)
			}
		})
	}
}

func TestScratchConcurrentBaseAndPagination(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			a, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
			if err != nil {
				t.Error(err)
				return
			}
			defer a.close()
			if err := svc.Queries.InsertScratchFolder(t.Context(), a.row); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for range 45 {
		retainedScratch(t, svc)
	}
	rows, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: svc.RegisteredBy().String(), PageSize: 52})
	require.NoError(t, err)
	require.Len(t, rows, 51)
	base, err := svc.scratchBase()
	require.NoError(t, err)
	seen := map[string]bool{}
	for i, row := range rows {
		var identity scratchIdentity
		require.NoError(t, json.Unmarshal([]byte(row.IdentityJson), &identity))
		require.Equal(t, svc.scratchBaseToken, identity.BaseToken)
		require.False(t, seen[identity.DirectoryToken])
		seen[identity.DirectoryToken] = true
		if i < 50 {
			require.NoError(t, os.Remove(filepath.Join(base, row.ScratchID, ".leapmux", "scratch-token")))
		}
	}
	orphan := filepath.Join(base, "orphan")
	require.NoError(t, os.WriteFile(orphan, []byte("keep"), 0600))
	svc.inspectScratchInventory(t.Context())
	data, err := os.ReadFile(orphan)
	require.NoError(t, err)
	require.Equal(t, "keep", string(data))
	first := scratchPage(t, d, "")
	require.Empty(t, first.Folders)
	require.Equal(t, rows[49].ScratchID, first.NextAfterId)
	last := scratchPage(t, d, first.NextAfterId)
	require.Len(t, last.Folders, 1)
	require.Equal(t, rows[50].ScratchID, last.Folders[0].ScratchId)
	require.Empty(t, last.NextAfterId)
}

func TestScratchMetadataPublication(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"competitor", "swap", "mkdir", "create marker", "sync file", "sync data", "sync base", "sync metadata", "sync child", "sync final base"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" && (phase == "swap" || strings.HasPrefix(phase, "sync")) {
				t.Skip("Windows uses write-through moves and pinned directory handles")
			}
			svc, _, _ := setupTestService(t)
			base, err := svc.scratchBase()
			require.NoError(t, err)
			failed := false
			var substitute string
			baseSyncs := 0
			hooks := &markerHooks{before: func(operation, path string) error {
				leaf := filepath.Base(path)
				if operation == "sync directory" && path == base {
					baseSyncs++
				}
				if phase == "competitor" && operation == "mkdir" && leaf == ".leapmux" {
					failed = true
					substitute = path
					return os.Mkdir(path, 0700)
				}
				if phase == "swap" && operation == "create marker" && leaf == "scratch-token" {
					failed = true
					substitute = filepath.Dir(path)
					if err := os.Rename(substitute, substitute+"-moved"); err != nil {
						return err
					}
					return os.Mkdir(substitute, 0700)
				}
				if operation == phase && (leaf == ".leapmux" || leaf == "scratch-token") || operation == "sync directory" && (phase == "sync data" && path == filepath.Dir(base) ||
					phase == "sync base" && baseSyncs == 1 && path == base ||
					phase == "sync metadata" && leaf == ".leapmux" ||
					phase == "sync child" && id.IsGenerated(leaf) ||
					phase == "sync final base" && path == base && baseSyncs == 2) {
					failed = true
					return errors.New("injected publication failure")
				}
				return nil
			}}
			_, err = svc.createScratchWithHooks(t.Context(), svc.RegisteredBy(), hooks)
			require.Error(t, err)
			require.True(t, failed)
			if substitute != "" {
				require.DirExists(t, substitute)
				require.NoFileExists(t, filepath.Join(substitute, "scratch-token"))
			}
			rows, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: svc.RegisteredBy().String(), PageSize: 1})
			require.NoError(t, err)
			require.Empty(t, rows)
			require.Zero(t, countAgentRows(t, svc))
		})
	}
}

func TestScratchRollbackAndIndeterminateCommitPreservesOtherEntries(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"plans", "uploads", "ledgers", "tmp", ".hidden", "empty", "changed", "copy metadata", "metadata link", "token link", "late upload", "late sibling", "replace metadata", "replace child", "sync metadata", "sync child", "uncertain"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			a, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
			require.NoError(t, err)
			meta := filepath.Join(a.path, ".leapmux")
			marker := filepath.Join(meta, "scratch-token")
			token := a.identity.DirectoryToken
			var extra string
			defer func() {
				if a.childGuard != nil {
					a.close()
				}
			}()
			switch kind {
			case "copy metadata":
				replaceGitDirectory(t, meta)
			case "changed":
				token = id.Generate()
				require.NoError(t, os.WriteFile(marker, []byte(token), 0600))
			case "metadata link", "token link":
				path := marker
				if kind == "metadata link" {
					path = meta
				}
				require.NoError(t, os.Rename(path, path+"-old"))
				if err := os.Symlink(path+"-old", path); err != nil {
					t.Skip(err)
				}
			case "empty":
				extra = filepath.Join(meta, "unknown")
				require.NoError(t, os.Mkdir(extra, 0700))
			case "uncertain":
			case "late upload", "late sibling", "replace metadata", "replace child", "sync metadata", "sync child":
				a.base.hooks = &markerHooks{before: func(op, path string) error {
					if op == "remove directory" {
						if kind == "late upload" && path == meta || kind == "late sibling" && path == a.path {
							extra = filepath.Join(path, "late")
							return os.WriteFile(extra, []byte("keep"), 0600)
						}
						if kind == "replace metadata" && path == meta || kind == "replace child" && path == a.path {
							if err := os.Rename(path, path+"-moved"); err != nil {
								return err
							}
							extra = path
							return os.WriteFile(path, []byte("keep"), 0600)
						}
					}
					if op == "sync directory" && (kind == "sync metadata" && path == meta || kind == "sync child" && path == a.path) {
						return errors.New("injected cleanup failure")
					}
					return nil
				}}
			default:
				extra = filepath.Join(meta, kind, "file")
				require.NoError(t, os.MkdirAll(filepath.Dir(extra), 0700))
				require.NoError(t, os.WriteFile(extra, []byte("keep"), 0600))
			}
			a.finish(&creationOperation{commitAttempted: kind == "uncertain"})
			if kind != "replace child" {
				require.DirExists(t, a.path)
			}
			if kind == "empty" {
				require.DirExists(t, extra)
			} else if extra != "" {
				got, err := os.ReadFile(extra)
				require.NoError(t, err)
				require.Equal(t, "keep", string(got))
			}
			if strings.HasPrefix(kind, "late") || strings.HasPrefix(kind, "sync") || strings.HasPrefix(kind, "replace") {
				require.NoFileExists(t, marker)
			} else {
				require.Equal(t, token, scratchTokenForTest(t, a.path))
			}
		})
	}
}

func TestScratchMarkerSafetyRedirectedSibling(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	a, b := retainedScratch(t, svc), retainedScratch(t, svc)
	require.NoError(t, os.Rename(a.path, a.path+"-moved"))
	if err := os.Symlink(b.path, a.path); err != nil {
		t.Skip(err)
	}
	require.Error(t, svc.verifyScratchFolder(t.Context(), svc.RegisteredBy(), a.row.ScratchID, a.path))
	require.Len(t, scratchPage(t, d, "").Folders, 1)
	reopenScratchForTest(t, svc, d, a, false)
}

func TestScratchMarkerSafetyRestoredOwner(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "worker.db")
	database := openRecoveryDatabase(t, path)
	old, _ := newRecoveryService(t, hub.config(database, dir))
	saved := retainedScratch(t, old)
	old.Shutdown()
	require.NoError(t, database.Close())
	replaceGitDirectory(t, filepath.Dir(saved.path))
	cfg := hub.config(openRecoveryDatabase(t, path), dir)
	cfg.SeedRegisteredBy = ""
	fresh, _ := newRecoveryService(t, cfg)
	fresh.ApplyWorkerIdentity(&pb.WorkerIdentity{RegisteredBy: hub.owner.String()})
	require.NoError(t, fresh.verifyScratchFolder(t.Context(), hub.owner, saved.row.ScratchID, saved.path))
	require.Equal(t, saved.identity.DirectoryToken, scratchTokenForTest(t, saved.path))
	require.Equal(t, saved.identity.BaseToken, fresh.scratchBaseToken)
}

func openScratchTerminal(t *testing.T, d testRPCDispatcher, tabID string) *pb.OpenTerminalResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, rpc.WorkerTerminalServiceOpenTerminalProcedure, &pb.OpenTerminalRequest{Scratch: true, Target: &pb.OpenTerminalRequest_Creation{Creation: creationIntent(tabID)}}, w)
	requireNoRejection(t, w)
	var resp pb.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
	return &resp
}

func withoutTerminalProcess(svc *Service) {
	svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		return nil
	}
}

func TestScratchTerminal(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	started := make(chan terminal.Options, 4)
	svc.startTerminalFn = func(_ context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
		started <- opts
		return nil
	}
	first := openScratchTerminal(t, d, "scratch-terminal")
	require.True(t, id.IsGenerated(first.GetScratchId()))
	require.Equal(t, filepath.Join(pathutil.Canonicalize(svc.DataDir), "scratch", first.GetScratchId()), first.GetWorkingDir())
	info, err := os.Stat(first.GetWorkingDir())
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}
	select {
	case opts := <-started:
		require.Equal(t, first.GetWorkingDir(), opts.WorkingDir)
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the terminal did not start")
	}
	row, err := svc.Queries.GetTerminal(t.Context(), "scratch-terminal")
	require.NoError(t, err)
	require.Equal(t, first.GetScratchId(), row.ScratchID)
	require.Equal(t, first.GetWorkingDir(), row.WorkingDir)

	again := openScratchTerminal(t, d, "scratch-terminal")
	require.Equal(t, first.GetScratchId(), again.GetScratchId(), "a repeated request returns the same folder")
	require.Equal(t, first.GetWorkingDir(), again.GetWorkingDir())
	folders, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: "user-1", PageSize: 10})
	require.NoError(t, err)
	require.Len(t, folders, 1)

	list := newTestWriter()
	dispatch(d, rpc.WorkerTerminalServiceListTerminalsProcedure, &pb.ListTerminalsRequest{TabIds: []string{"scratch-terminal"}}, list)
	requireNoRejection(t, list)
	var listed pb.ListTerminalsResponse
	require.NoError(t, proto.Unmarshal(list.responsesSnapshot()[0].GetPayload(), &listed))
	require.Len(t, listed.GetTerminals(), 1)
	require.Equal(t, first.GetScratchId(), listed.GetTerminals()[0].GetScratchId())
	record, err := svc.terminalCatalog().get(t.Context(), "scratch-terminal")
	require.NoError(t, err)
	require.Equal(t, first.GetScratchId(), svc.terminalStateLevel(&record, 1).GetScratchId())

	// A terminal that starts in a kept scratch folder belongs to it also.
	kept := newTestWriter()
	dispatch(d, rpc.WorkerTerminalServiceOpenTerminalProcedure, &pb.OpenTerminalRequest{WorkingDir: first.GetWorkingDir(), Target: &pb.OpenTerminalRequest_Creation{Creation: creationIntent("kept")}}, kept)
	requireNoRejection(t, kept)
	var reopened pb.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(kept.responsesSnapshot()[0].GetPayload(), &reopened))
	require.Equal(t, first.GetScratchId(), reopened.GetScratchId())
	other := newTestWriter()
	elsewhere := t.TempDir()
	dispatch(d, rpc.WorkerTerminalServiceOpenTerminalProcedure, &pb.OpenTerminalRequest{WorkingDir: elsewhere, Target: &pb.OpenTerminalRequest_Creation{Creation: creationIntent("elsewhere")}}, other)
	requireNoRejection(t, other)
	var plain pb.OpenTerminalResponse
	require.NoError(t, proto.Unmarshal(other.responsesSnapshot()[0].GetPayload(), &plain))
	require.Empty(t, plain.GetScratchId())
	require.NotEmpty(t, plain.GetWorkingDir())
}

func TestScratchTerminalRefusesEveryOtherSource(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	withoutTerminalProcess(svc)
	for name, req := range map[string]*pb.OpenTerminalRequest{
		"quake":           {Target: &pb.OpenTerminalRequest_Quake{Quake: &pb.QuakeTerminalTarget{}}},
		"working_dir":     {WorkingDir: t.TempDir()},
		"shell_start_dir": {ShellStartDir: t.TempDir()},
		"git_setup":       {GitSetup: &pb.GitSetup{}},
		"checkout_pin_id": {CheckoutPinId: "pin"},
	} {
		req.Scratch = true
		if req.GetQuake() == nil {
			req.Target = &pb.OpenTerminalRequest_Creation{Creation: creationIntent("refused-" + name)}
		}
		w := newTestWriter()
		dispatch(d, rpc.WorkerTerminalServiceOpenTerminalProcedure, req, w)
		require.Len(t, w.rejections(), 1, name)
		require.Equal(t, codeInvalidArgument, w.rejections()[0].code, name)
	}
	folders, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: "user-1", PageSize: 10})
	require.NoError(t, err)
	require.Empty(t, folders)
	require.NoDirExists(t, filepath.Join(svc.DataDir, "scratch"))
}

func TestScratchTerminalRemovesTheFolderWhenTheCreationFails(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	withoutTerminalProcess(svc)
	svc.commitCreationFn = func(tx *sql.Tx) error {
		_ = tx.Rollback()
		return errors.New("disk full")
	}
	w := newTestWriter()
	dispatch(d, rpc.WorkerTerminalServiceOpenTerminalProcedure, &pb.OpenTerminalRequest{Scratch: true, Target: &pb.OpenTerminalRequest_Creation{Creation: creationIntent("rolled-back")}}, w)
	require.NotEmpty(t, w.rejections())
	_, err := svc.Queries.GetTerminal(t.Context(), "rolled-back")
	require.ErrorIs(t, err, sql.ErrNoRows)
	folders, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: "user-1", PageSize: 10})
	require.NoError(t, err)
	require.Empty(t, folders)
}

// deleteScratch calls DeleteScratchFolder on its own goroutine and returns its writer when
// the call answered.
func deleteScratch(svc *Service, caller channel.Caller, scratchID string) <-chan *testResponseWriter {
	done := make(chan *testResponseWriter, 1)
	go func() {
		w := newTestWriter()
		svc.deleteScratchFolder(bgCtx(), caller, &pb.DeleteScratchFolderRequest{ScratchId: scratchID}, w)
		done <- w
	}()
	return done
}

func awaitScratchDeletion(t *testing.T, done <-chan *testResponseWriter) *testResponseWriter {
	t.Helper()
	select {
	case w := <-done:
		return w
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("DeleteScratchFolder did not answer")
		return nil
	}
}

// awaitScratchPolls lets a waiting deletion poll until it answers, and returns the answer.
func awaitScratchPolls(t *testing.T, ctx context.Context, clock *quartz.Mock, trap *quartz.Trap, done <-chan *testResponseWriter) *testResponseWriter {
	t.Helper()
	polls := make(chan *quartz.Call)
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			call, err := trap.Wait(stop)
			if err != nil {
				return
			}
			polls <- call
		}
	}()
	for {
		select {
		case call := <-polls:
			releasePoll(ctx, clock, call)
		case w := <-done:
			return w
		case <-ctx.Done():
			t.Fatal("DeleteScratchFolder did not answer")
		}
	}
}

func requireScratchRefusal(t *testing.T, w *testResponseWriter, code int32, message string) {
	t.Helper()
	require.Empty(t, w.responsesSnapshot())
	require.Len(t, w.rejections(), 1)
	require.Equal(t, code, w.rejections()[0].code, w.rejections()[0].message)
	require.Contains(t, w.rejections()[0].message, message)
}

func newScratchFolder(t *testing.T, svc *Service) (scratchID, path string) {
	t.Helper()
	allocation, err := svc.createScratchFolder(t.Context(), svc.RegisteredBy())
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertScratchFolder(t.Context(), allocation.row))
	allocation.finish(&creationOperation{persisted: true})
	return allocation.row.ScratchID, allocation.path
}

func requireNoScratchRow(t *testing.T, svc *Service, scratchID string) {
	t.Helper()
	_, err := svc.Queries.GetScratchFolder(t.Context(), db.GetScratchFolderParams{OwnerUserID: "user-1", ScratchID: scratchID})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestDeleteScratchFolder(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	owner := channel.LocalAgentCaller(svc.RegisteredBy())
	scratchID, path := newScratchFolder(t, svc)
	otherID, otherPath := newScratchFolder(t, svc)
	require.NoError(t, os.MkdirAll(filepath.Join(path, "src", ".hidden"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(path, "src", ".hidden", "file"), []byte("x"), 0o600))
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte("keep"), 0o600))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(path, "link")))
	}

	w := awaitScratchDeletion(t, deleteScratch(svc, owner, scratchID))
	requireNoRejection(t, w)
	require.NoDirExists(t, path)
	requireNoScratchRow(t, svc, scratchID)
	require.FileExists(t, outside, "the deletion must not follow a link out of the folder")
	require.DirExists(t, otherPath)

	requireScratchRefusal(t, awaitScratchDeletion(t, deleteScratch(svc, owner, scratchID)), codeNotFound, "does not exist")
	requireScratchRefusal(t, awaitScratchDeletion(t, deleteScratch(svc, owner, "../../etc")), codeInvalidArgument, "invalid")

	agentCaller := owner
	agentCaller.Agents = []channel.CallingAgent{{ID: "agent-1"}}
	agentErrs := callAs(t, d, agentCaller, rpc.WorkerPrivateServiceDeleteScratchFolderProcedure, &pb.DeleteScratchFolderRequest{ScratchId: otherID})
	require.Len(t, agentErrs, 1)
	require.Equal(t, codePermissionDenied, agentErrs[0].code)
	require.Contains(t, agentErrs[0].message, "an agent cannot delete")
	require.DirExists(t, otherPath)

	require.NoError(t, os.RemoveAll(otherPath))
	requireNoRejection(t, awaitScratchDeletion(t, deleteScratch(svc, owner, otherID)))
	requireNoScratchRow(t, svc, otherID)
}

func TestDeleteScratchFolderRefusesAReplacedFolder(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := channel.LocalAgentCaller(svc.RegisteredBy())
	for _, kind := range []string{"directory", "symlink"} {
		if kind == "symlink" && runtime.GOOS == "windows" {
			continue
		}
		scratchID, path := newScratchFolder(t, svc)
		require.NoError(t, os.Rename(path, path+"-moved"))
		target := t.TempDir()
		marker := filepath.Join(target, "marker")
		if kind == "symlink" {
			require.NoError(t, os.Symlink(target, path))
		} else {
			require.NoError(t, os.Mkdir(path, 0o700))
			marker = filepath.Join(path, "marker")
		}
		require.NoError(t, os.WriteFile(marker, nil, 0o600))
		requireScratchRefusal(t, awaitScratchDeletion(t, deleteScratch(svc, owner, scratchID)), codeFailedPrecondition, "moved or was replaced")
		require.FileExists(t, marker, kind)
		_, err := svc.Queries.GetScratchFolder(t.Context(), db.GetScratchFolderParams{OwnerUserID: "user-1", ScratchID: scratchID})
		require.NoError(t, err, kind)
	}
}

func TestDeleteScratchFolderRefusesAFolderThatATabUses(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := channel.LocalAgentCaller(svc.RegisteredBy())
	uses := map[string]func(tabID, path string){
		"an agent": func(tabID, path string) { createAgentForPath(t, svc, tabID, path) },
		"a terminal in a subfolder": func(tabID, path string) {
			require.NoError(t, os.MkdirAll(filepath.Join(path, "sub"), 0o700))
			createTerminalForPath(t, svc, tabID, filepath.Join(path, "sub"))
		},
		"an archived agent": func(tabID, path string) {
			createAgentForPath(t, svc, tabID, path)
			_, err := svc.DB.ExecContext(t.Context(), `UPDATE agents SET workspace_archived = 1 WHERE id = ?`, tabID)
			require.NoError(t, err)
		},
		"an additional directory": func(tabID, path string) {
			createAgentForPath(t, svc, tabID, t.TempDir())
			dirs, err := json.Marshal([]string{path})
			require.NoError(t, err)
			_, err = svc.Queries.SetAgentDirectories(t.Context(), db.SetAgentDirectoriesParams{ID: tabID, AdditionalDirs: string(dirs)})
			require.NoError(t, err)
		},
	}
	if runtime.GOOS != "windows" {
		uses["a terminal in a link to the folder"] = func(tabID, path string) {
			link := filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(path, link))
			createTerminalForPath(t, svc, tabID, link)
		}
	}
	for name, open := range uses {
		scratchID, path := newScratchFolder(t, svc)
		open("tab-"+scratchID, path)
		registerQuakeShell(t, svc, "quake-"+scratchID, path)
		requireScratchRefusal(t, awaitScratchDeletion(t, deleteScratch(svc, owner, scratchID)), codeFailedPrecondition, scratchInUseBlock)
		require.DirExists(t, path, name)
		require.True(t, svc.QuakeTerminals.Has("quake-"+scratchID), "%s: a refusal closes no shell", name)
	}
}

// A linked worktree stands outside the folder, but its commits are in the repository inside.
func TestDeleteScratchFolderRefusesTheRepositoryOfALiveTab(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := channel.LocalAgentCaller(svc.RegisteredBy())
	scratchID, path := newScratchFolder(t, svc)
	repo := filepath.Join(path, "project")
	require.NoError(t, os.Rename(initRepo(t), repo))
	worktree := filepath.Join(t.TempDir(), "feat")
	run(t, repo, "git", "worktree", "add", "-b", "feat", worktree)
	// A tab in a plain folder and one in a folder that is gone have no repository to lose.
	createTerminalForPath(t, svc, "plain", t.TempDir())
	createTerminalForPath(t, svc, "gone", filepath.Join(t.TempDir(), "gone"))
	createTerminalForPath(t, svc, "worktree", worktree)

	requireScratchRefusal(t, awaitScratchDeletion(t, deleteScratch(svc, owner, scratchID)), codeFailedPrecondition, scratchRepositoryInUseBlock)
	require.DirExists(t, filepath.Join(repo, ".git"))

	_, err := svc.Queries.CloseTerminal(t.Context(), "worktree")
	require.NoError(t, err)
	requireNoRejection(t, awaitScratchDeletion(t, deleteScratch(svc, owner, scratchID)))
	require.NoDirExists(t, path)
}

func TestDeleteScratchFolderWaitsForEachTeardown(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	svc, d, _ := setupTestService(t, withClock(clock))
	trap := clock.Trap().NewTimer(reviewedRemovalPollTag)
	t.Cleanup(trap.Close)
	owner := channel.LocalAgentCaller(svc.RegisteredBy())
	waitOnce := func(done <-chan *testResponseWriter) {
		t.Helper()
		releasePoll(ctx, clock, trap.MustWait(ctx))
		require.Empty(t, done)
	}

	// An agent that still stops.
	scratchID, path := newScratchFolder(t, svc)
	createAgentForPath(t, svc, "stopping", path)
	entered, release := holdAgentRetirement(t, svc)
	closing := startClose(t, d, t.Context(), &pb.CloseTabRequest{Tab: agentTabIdent("stopping")})
	awaitSignal(t, entered, "the close did not reach the retirement hook")
	done := deleteScratch(svc, owner, scratchID)
	waitOnce(done)
	require.DirExists(t, path)
	release()
	closing.wait(t, svc)
	requireNoRejection(t, awaitScratchPolls(t, ctx, clock, trap, done))
	require.NoDirExists(t, path)

	// A quake terminal that no tab uses, and whose shell still stops.
	scratchID, path = newScratchFolder(t, svc)
	registerQuakeShell(t, svc, "quake", path)
	registry := &svc.TerminalStartup.startupCore
	entry := registry.begin("quake", func() {})
	require.NotNil(t, entry)
	finish := sync.OnceFunc(func() { registry.finishEntry(entry) })
	t.Cleanup(finish)
	done = deleteScratch(svc, owner, scratchID)
	waitOnce(done)
	require.DirExists(t, path)
	finish()
	requireNoRejection(t, awaitScratchPolls(t, ctx, clock, trap, done))
	require.NoDirExists(t, path)
	require.False(t, svc.QuakeTerminals.Has("quake"))
}

// A process that never stops still has the folder open, so the folder stays, and the user reads why.
func TestDeleteScratchFolderRefusesAfterATeardownThatNeverEnds(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	svc, _, _ := setupTestService(t, withClock(clock))
	trap := clock.Trap().NewTimer(reviewedRemovalPollTag)
	t.Cleanup(trap.Close)
	owner := channel.LocalAgentCaller(svc.RegisteredBy())
	scratchID, path := newScratchFolder(t, svc)
	registerQuakeShell(t, svc, "stuck", path)
	registry := &svc.TerminalStartup.startupCore
	entry := registry.begin("stuck", func() {})
	require.NotNil(t, entry)
	finish := sync.OnceFunc(func() { registry.finishEntry(entry) })
	t.Cleanup(finish)

	answer := awaitScratchPolls(t, ctx, clock, trap, deleteScratch(svc, owner, scratchID))
	requireScratchRefusal(t, answer, codeFailedPrecondition, scratchStoppingBlock)
	require.DirExists(t, path)

	finish()
	requireNoRejection(t, awaitScratchPolls(t, ctx, clock, trap, deleteScratch(svc, owner, scratchID)))
	require.NoDirExists(t, path)
}

// A tab that opens while the deletion runs either finishes first, and keeps the folder, or
// finds no folder.
func TestDeleteScratchFolderExcludesATabThatOpensNow(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := channel.LocalAgentCaller(svc.RegisteredBy())
	scratchID, path := newScratchFolder(t, svc)
	atLock, proceed := make(chan struct{}), make(chan struct{})
	svc.worktreeLifecycle.beforeRemovalAdmissionFn = sync.OnceFunc(func() {
		close(atLock)
		<-proceed
	})
	done := deleteScratch(svc, owner, scratchID)
	awaitSignal(t, atLock, "the deletion did not reach the lock")
	releaseAdmission, err := svc.worktreeLifecycle.admit(path)
	require.NoError(t, err)
	close(proceed)
	createAgentForPath(t, svc, "opened-now", path)
	releaseAdmission()
	requireScratchRefusal(t, awaitScratchDeletion(t, done), codeFailedPrecondition, scratchInUseBlock)
	require.DirExists(t, path)
}

// A caller inside the Worker, such as a cleanup, decides by the cause whether it tries again.
func TestRemoveScratch_SaysWhyAFolderStays(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	owner := svc.RegisteredBy()
	inUse := func(err error, message string) {
		t.Helper()
		cause, ok := errors.AsType[*folderInUseError](err)
		require.True(t, ok, "%v", err)
		require.Equal(t, message, cause.Error())
	}

	scratchID, path := newScratchFolder(t, svc)
	createAgentForPath(t, svc, "agent", path)
	inUse(svc.removeScratch(ctx, owner, scratchID), scratchInUseBlock)

	// The repository of a worktree in the folder. Its tab stands outside of the folder.
	repositoryID, repositoryPath := newScratchFolder(t, svc)
	repo := filepath.Join(repositoryPath, "project")
	require.NoError(t, os.Rename(initRepo(t), repo))
	worktree := filepath.Join(t.TempDir(), "feat")
	run(t, repo, "git", "worktree", "add", "-b", "feat", worktree)
	createTerminalForPath(t, svc, "worktree", worktree)
	inUse(svc.removeScratch(ctx, owner, repositoryID), scratchRepositoryInUseBlock)

	// removeUnusedScratch does not wait for the shell that stops, as removeScratch does.
	stoppingID, stoppingPath := newScratchFolder(t, svc)
	registerQuakeShell(t, svc, "quake", stoppingPath)
	entry := svc.TerminalStartup.begin("quake", func() {})
	require.NotNil(t, entry)
	folder, err := svc.readScratchFolder(ctx, owner, stoppingID)
	require.NoError(t, err)
	inUse(svc.removeUnusedScratch(ctx, folder, (*os.Root).RemoveAll), scratchStoppingBlock)
	require.DirExists(t, stoppingPath)
	svc.TerminalStartup.finishEntry(entry)

	_, err = svc.Queries.CloseAgent(ctx, "agent")
	require.NoError(t, err)
	require.NoError(t, svc.removeScratch(ctx, owner, scratchID))
	require.NoDirExists(t, path)
	requireNoScratchRow(t, svc, scratchID)
	require.ErrorIs(t, svc.removeScratch(ctx, owner, scratchID), errScratchGone)

	movedID, movedPath := newScratchFolder(t, svc)
	require.NoError(t, os.Rename(movedPath, movedPath+"-moved"))
	require.NoError(t, os.Mkdir(movedPath, 0o700))
	require.ErrorIs(t, svc.removeScratch(ctx, owner, movedID), errScratchReplaced)

	status, ok := errors.AsType[*rpcStatusError](svc.removeScratch(ctx, userid.UserID{}, movedID))
	require.True(t, ok)
	require.Equal(t, codes.PermissionDenied, status.code)
	require.ErrorIs(t, svc.removeScratch(ctx, userid.MustNew("another-owner"), movedID), errScratchGone, "an owner finds only the own folders")
}
