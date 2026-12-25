package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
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
	svc, _, _ := setupTestService(t)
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
	requireScratchRefusal(t, awaitScratchDeletion(t, deleteScratch(svc, agentCaller, otherID)), codePermissionDenied, "an agent cannot delete")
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
