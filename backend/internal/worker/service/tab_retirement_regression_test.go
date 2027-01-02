package service

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func openRetirementFile(t *testing.T, dispatcher testRPCDispatcher, id, directory string) *leapmuxv1.TabIdent {
	t.Helper()
	method, creation := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_FILE, id, directory)
	creation.(*leapmuxv1.RegisterTabPayloadRequest).Payload.WorkingDir = directory
	writer := newTestWriter()
	dispatch(dispatcher, method, creation, writer)
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responsesSnapshot(), 1)
	return fileTabIdent(id)
}

func readCleanupWorkspace(t *testing.T, writer *testResponseWriter) *leapmuxv1.CleanupWorkspaceResponse {
	t.Helper()
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responsesSnapshot(), 1)
	response := &leapmuxv1.CleanupWorkspaceResponse{}
	require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), response))
	return response
}

// closeTabThroughRPC closes one tab the way a client does: through the real
// CloseTab RPC with a KEEP action. It returns the outcome of the close.
func closeTabThroughRPC(t *testing.T, svc *Service, dispatcher testRPCDispatcher, tab *leapmuxv1.TabIdent) *leapmuxv1.TabCloseOutcome {
	t.Helper()
	return closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP})
}

func TestTabRetirementCancellationRetriesTheExactFence(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	cfg := hub.config(openRecoveryDatabase(t, filepath.Join(directory, "lost-fence.db")), directory)
	entered := make(chan *leapmuxv1.TabPublication, 1)
	releasePublication := make(chan struct{})
	release := sync.OnceFunc(func() { close(releasePublication) })
	defer release()
	publish := cfg.PublishTab
	cfg.PublishTab = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		entered <- proto.CloneOf(publication)
		select {
		case <-releasePublication:
			return publish(ctx, publication)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	type cancellationRequest struct {
		publication *leapmuxv1.TabPublication
		mode        leapmuxv1.TabPublicationCancellationMode
	}
	var cancellations []cancellationRequest
	cancelPublication := cfg.CancelTabPublication
	cfg.CancelTabPublication = func(ctx context.Context, publication *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		cancellations = append(cancellations, cancellationRequest{publication: proto.CloneOf(publication), mode: mode})
		outcome, err := cancelPublication(ctx, publication, mode)
		if err == nil && len(cancellations) == 1 {
			assert.Equal(t, leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, outcome)
			return 0, errors.New("the committed cancellation reply was lost")
		}
		return outcome, err
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "lost-close-fence")
	intent := hub.intent("lost-fence")
	tab := fileTabIdent(intent.GetTabId())
	method, request := recoveryCreationRequest(t, tab.GetTabType(), intent, worktree.WorkingDir)
	ctx := creationOutcomeContext(t)
	creationDone := make(chan struct{})
	go func() {
		defer close(creationDone)
		dispatchRecoveryRequest(ctx, svc, dispatcher, method, request, newTestWriter())
	}()
	var descriptor *leapmuxv1.TabPublication
	select {
	case descriptor = <-entered:
	case <-ctx.Done():
		t.Fatal("the original creation did not persist before publication")
	}
	action := leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.NonAdminGrant())
	result := startCloseAs(t, dispatcher, ctx, caller, &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: action}).wait(t, svc)
	assert.Equal(t, teardownConfirmed, result.GetTeardownState())
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval())
	require.GreaterOrEqual(t, len(cancellations), 2)
	for _, call := range cancellations {
		assert.True(t, proto.Equal(descriptor, call.publication))
		assert.Equal(t, cancelUnpublished, call.mode)
	}
	row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{
		UserID: hub.owner.String(), WorkerID: svc.WorkerID, TabID: tab.GetTabId(),
	})
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
	assert.Equal(t, int64(action), row.CancelAction.Int64)
	assert.NoDirExists(t, worktree.WorkingDir)
	release()
	select {
	case <-creationDone:
	case <-ctx.Done():
		t.Fatal("the fenced creation did not finish after its publication was released")
	}
}

func TestTabRetirementCancellationStopsAtHosted(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	tab := openRetirementFile(t, dispatcher, "hosted-fence", t.TempDir())
	_, err := svc.DB.ExecContext(t.Context(), `UPDATE tab_creations SET state = ? WHERE tab_id = ?`, creationPending, tab.GetTabId())
	require.NoError(t, err)
	var calls atomic.Int32
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		calls.Add(1)
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_HOSTED, nil
	}
	outcome := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{Tab: tab}).wait(t, svc)
	assert.Equal(t, teardownFailed, outcome.GetTeardownState())
	assert.Equal(t, "The Worker could not stop the tab's startup", outcome.GetFailureMessage())
	assert.Contains(t, outcome.GetFailureDetail(), "hosted")
	assert.EqualValues(t, 1, calls.Load())
	_, err = svc.TabPayloads.Get(t.Context(), "user-1", tab.GetTabId())
	assert.NoError(t, err)
}

func TestTabRetirementRetriesProofAndNativeSweep(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const id = "orphan-retirement"
	seedAgent(t, svc, id)
	root := &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	logs := &reconcilerLog{}
	proofReads := 0
	svc.CheckTabRetirement = func(_ context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
		proofReads++
		require.Len(t, tabs, 1)
		assert.True(t, proto.Equal(root, tabs[0]))
		switch proofReads {
		case 1:
			return nil, nil // A hosted root was omitted from the list.
		case 2:
			return nil, errors.New("the retirement proof read failed")
		default:
			return tabs, nil
		}
	}
	sweeps := 0
	svc.RetireNativeAgentTabs = func(_ context.Context, tab *leapmuxv1.TabIdent) error {
		sweeps++
		assert.True(t, proto.Equal(root, tab))
		if sweeps == 1 {
			return errors.New("the native retirement reply was lost")
		}
		return nil
	}
	list := func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		return &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: "user-1"}, nil
	}
	reconciler := NewOrphanReconciler(svc.Queries, list, OrphanReconcilerOptions{
		TabGrace: -1, BeginTabReconciliation: svc.BeginTabReconciliation,
		ResumeAgents: func([]string) {}, DrainTabTeardowns: svc.DrainPendingTabTeardowns,
		Logger: logs.logger(),
	})
	assert.True(t, reconciler.reconcileOnce(t.Context()))
	row, err := svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	assert.False(t, row.ClosedAt.Valid)
	assert.Empty(t, logs.recorded(), "a proof that omits the tab leaves it open, so the pass reports no closure")

	assert.False(t, reconciler.reconcileOnce(t.Context()), "a transient proof failure requires a prompt retry")
	row, err = svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	assert.False(t, row.ClosedAt.Valid, "a failed proof closes nothing")
	assert.Empty(t, logs.recorded(), "a failed proof leaves the tab open, so the pass reports no closure")

	assert.False(t, reconciler.reconcileOnce(t.Context()), "a newly admitted native sweep remains pending")
	assert.Empty(t, logs.recorded(), "a close whose native sweep is still pending has not completed, so the pass reports no closure")
	row, err = svc.Queries.GetAgentByID(t.Context(), id)
	require.NoError(t, err)
	assert.True(t, row.ClosedAt.Valid)
	assert.True(t, reconciler.reconcileOnce(t.Context()), "the pending sweep retries even with no live rows")
	assert.Equal(t, 2, sweeps)
}

type heldAgentSpawning struct {
	fakeRemoteIPC
	factoryEntered chan struct{}
	releaseFactory chan struct{}
	cleanupEntered chan struct{}
	releaseCleanup chan struct{}
}

func (h *heldAgentSpawning) AgentSpawning(AgentSpawnInfo) ([]string, func(), error) {
	close(h.factoryEntered)
	<-h.releaseFactory
	return nil, func() {
		close(h.cleanupEntered)
		<-h.releaseCleanup
	}, nil
}

func TestTabRetirementWaitsForInitialIPCCleanupAndSharesAdmission(t *testing.T) {
	t.Parallel()
	// The shared encoder allocates its channel on the first call.
	msgcodec.Compress([]byte("warm the encoder outside synctest"))
	synctest.Test(t, func(t *testing.T) {
		svc, dispatcher, _ := setupTestService(t)
		const id = "initial-ipc-retirement"
		ipc := &heldAgentSpawning{factoryEntered: make(chan struct{}), releaseFactory: make(chan struct{}), cleanupEntered: make(chan struct{}), releaseCleanup: make(chan struct{})}
		svc.ControlIPC = ipc
		ctx := creationOutcomeContext(t)
		releaseFactory := sync.OnceFunc(func() { close(ipc.releaseFactory) })
		releaseCleanup := sync.OnceFunc(func() { close(ipc.releaseCleanup) })
		defer releaseFactory()
		defer releaseCleanup()
		starts := failCreationProcessStarts(svc)
		method, request := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, id, t.TempDir())
		go dispatch(dispatcher, method, request, newTestWriter())
		select {
		case <-ipc.factoryEntered:
		case <-ctx.Done():
			t.Fatal("creation did not enter the IPC factory")
		}
		tab := &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
		paused := make(chan struct{})
		unpause := make(chan struct{})
		releaseRetirement := sync.OnceFunc(func() { close(unpause) })
		defer releaseRetirement()
		var continuations atomic.Int32
		svc.beforeAgentRetirementFn = func(string) {
			if continuations.Add(1) == 1 {
				close(paused)
				<-unpause
			}
		}
		workspaceWriter := newTestWriter()
		workspaceDone := make(chan struct{})
		go func() {
			defer close(workspaceDone)
			dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, &leapmuxv1.CleanupWorkspaceRequest{Tabs: []*leapmuxv1.TabIdent{tab}}, workspaceWriter)
		}()
		select {
		case <-paused:
		case <-ctx.Done():
			t.Fatal("workspace cleanup did not admit the retirement")
		}
		cancellations := make(chan struct{}, 1)
		svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			select {
			case cancellations <- struct{}{}:
			default:
			}
			return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
		}
		direct := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
		synctest.Wait()
		assert.Empty(t, cancellations, "the second caller must not admit a different cancellation")
		releaseRetirement()
		synctest.Wait()
		assert.Empty(t, workspaceWriter.responsesSnapshot(), "retirement must wait for the IPC factory")
		releaseFactory()
		select {
		case <-ipc.cleanupEntered:
		case <-ctx.Done():
			t.Fatal("the IPC factory did not start its cleanup")
		}
		synctest.Wait()
		assert.Empty(t, workspaceWriter.responsesSnapshot(), "retirement must wait for the late cleanup")
		releaseCleanup()
		select {
		case <-workspaceDone:
		case <-ctx.Done():
			t.Fatal("workspace retirement did not finish")
		}
		result := direct.wait(t, svc)
		response := readCleanupWorkspace(t, workspaceWriter)
		assert.Empty(t, response.GetPendingTabs())
		assert.Empty(t, response.GetFailedTabs())
		assert.Equal(t, teardownPending, result.GetTeardownState())
		assert.Zero(t, starts.Load())
		assert.EqualValues(t, 1, continuations.Load())
	})
}

func TestTabRetirementKeepsPendingAfterQueueCleanupFailure(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	const id = "queue-retirement"
	seedScheduledRetries(t, svc, id)
	ctx := t.Context()
	_, err := svc.DB.ExecContext(ctx, `CREATE TRIGGER fail_queue_retirement BEFORE DELETE ON agent_input_queue_items BEGIN SELECT RAISE(ABORT, 'queue retirement failed'); END`)
	require.NoError(t, err)
	tab := &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, &leapmuxv1.CleanupWorkspaceRequest{Tabs: []*leapmuxv1.TabIdent{tab}}, writer)
	failed := readCleanupWorkspace(t, writer).GetFailedTabs()
	require.Len(t, failed, 1)
	assert.True(t, proto.Equal(tab, failed[0]))
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: id}
	creation, err := svc.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	assert.True(t, creation.TeardownPending)
	_, err = svc.DB.ExecContext(ctx, `DROP TRIGGER fail_queue_retirement`)
	require.NoError(t, err)
	require.NoError(t, svc.DrainPendingTabTeardowns(ctx))
	creation, err = svc.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	assert.False(t, creation.TeardownPending)
	queue, err := svc.InputQueue.Snapshot(ctx, id)
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
	assert.Equal(t, "ordinary", queue.Items[0].TextPreview)
}

func TestTabRetirementDropsTheLinkAfterLegacyRemovalLookupFails(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "failed-close-lookup")
	tab := openRetirementFile(t, dispatcher, "legacy-lookup", worktree.WorkingDir)
	lookup := db.GetWorktreeForTabParams{TabType: tab.GetTabType(), TabID: tab.GetTabId(), UserID: "user-1"}
	queries := svc.Queries
	_, err := queries.GetWorktreeForTab(t.Context(), lookup)
	require.NoError(t, err)
	svc.Queries = db.New(&faultingDBTX{real: svc.DB, failSubstr: "name: GetWorktreeForTab"})
	result := closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval())
	assert.Equal(t, teardownConfirmed, result.GetTeardownState())
	_, err = queries.GetWorktreeForTab(t.Context(), lookup)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.DirExists(t, worktree.WorkingDir)
}

func TestTabRetirementRetriesCleanupAfterDefinitiveParentRejection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, dispatcher, _ := setupTestService(t)
		const id = "rejected-cleanup"
		const refusal = "The selected parent is unavailable."
		ctx := t.Context()
		var publications atomic.Int32
		svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
			publications.Add(1)
			return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{Rejected: &leapmuxv1.RejectedTabPublication{
				Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, Message: refusal,
			}}}, nil
		}
		_, err := svc.DB.ExecContext(ctx, `CREATE TABLE payload_delete_attempts (id TEXT PRIMARY KEY)`)
		require.NoError(t, err)
		_, err = svc.DB.ExecContext(ctx, `CREATE TRIGGER reject_first_payload_delete BEFORE DELETE ON worker_tab_payloads
			WHEN NOT EXISTS (SELECT 1 FROM payload_delete_attempts WHERE id = OLD.tab_id)
			BEGIN INSERT INTO payload_delete_attempts VALUES (OLD.tab_id); SELECT RAISE(FAIL, 'payload deletion failed'); END`)
		require.NoError(t, err)
		method, request := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_FILE, id, t.TempDir())
		request.(*leapmuxv1.RegisterTabPayloadRequest).Creation.Placement.ParentTabId = "missing-parent"
		writer := newTestWriter()
		dispatch(dispatcher, method, request, writer)
		require.Len(t, writer.rejections(), 1)
		assert.Equal(t, int32(codes.Aborted), writer.rejections()[0].code)
		assert.Contains(t, writer.rejections()[0].message, refusal)
		svc.creations.workers.Wait()
		_, err = svc.TabPayloads.Get(ctx, "user-1", id)
		assert.ErrorIs(t, err, ErrTabPayloadNotFound, "the rejected payload must retire without a second client request")
		assert.EqualValues(t, 1, publications.Load())
		row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: id})
		require.NoError(t, err)
		assert.Equal(t, creationRejected, row.State)
		assert.Contains(t, row.FailureMessage, refusal)
		assert.False(t, row.TeardownPending)
	})
}

func TestTabRetirementWorkspaceCleanupRequiresProofBeforeRevoking(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	tab := openRetirementFile(t, dispatcher, "workspace-before-drain", t.TempDir())
	svc.CheckTabRetirement = func(context.Context, []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) { return nil, nil }
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure, &leapmuxv1.CleanupWorkspaceRequest{Tabs: []*leapmuxv1.TabIdent{tab}}, writer)
	pending := readCleanupWorkspace(t, writer).GetPendingTabs()
	require.Len(t, pending, 1)
	assert.True(t, proto.Equal(tab, pending[0]))
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", tab.GetTabId())
	require.NoError(t, err)
}

func TestTabRetirementRetriesUnlinkWithoutRepeatingRemoval(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "retirement-link")
	tab := openRetirementFile(t, dispatcher, "remove-failed-link", worktree.WorkingDir)
	survivor := openRetirementFile(t, dispatcher, "survivor", worktree.WorkingDir)
	aliasPath := filepath.Join(worktree.WorkingDir, "remove-failed-link.txt")
	before, err := svc.TabPayloads.Get(t.Context(), "user-1", tab.GetTabId())
	require.NoError(t, err)
	assert.Equal(t, aliasPath, before.GetFile().GetFilePath())
	_, err = svc.DB.ExecContext(t.Context(), `CREATE TRIGGER fail_tab_unlink BEFORE DELETE ON worktree_tabs BEGIN SELECT RAISE(ABORT, 'unlink failed'); END`)
	require.NoError(t, err)
	result := closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
	assert.Equal(t, teardownFailed, result.GetTeardownState())
	_, err = svc.TabPayloads.Get(t.Context(), "user-1", tab.GetTabId())
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tab.GetTabId()}
	pending, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	require.True(t, pending.TeardownPending)
	var retained leapmuxv1.TabPayload
	require.NoError(t, proto.Unmarshal(pending.TeardownPayload, &retained))
	assert.Equal(t, aliasPath, retained.GetFile().GetFilePath())
	assert.Equal(t, worktree.WorkingDir, retained.GetWorkingDir())
	_, err = svc.DB.ExecContext(t.Context(), `DROP TRIGGER fail_tab_unlink`)
	require.NoError(t, err)
	require.NoError(t, svc.DrainPendingTabTeardowns(t.Context()))
	confirmed, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	assert.False(t, confirmed.TeardownPending)
	assert.Empty(t, confirmed.TeardownPayload)
	_, err = svc.Queries.GetWorktreeForTab(t.Context(), db.GetWorktreeForTabParams{TabType: tab.GetTabType(), TabID: tab.GetTabId(), UserID: "user-1"})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = svc.Queries.GetWorktreeForTab(t.Context(), db.GetWorktreeForTabParams{TabType: survivor.GetTabType(), TabID: survivor.GetTabId(), UserID: "user-1"})
	assert.NoError(t, err)
	assert.DirExists(t, worktree.WorkingDir)
}

func TestTabRetirementWaitsForTheAgentExitCallbackAfterStartup(t *testing.T) {
	t.Parallel()
	// The shared encoder allocates its channel on the first call.
	msgcodec.Compress([]byte("warm the encoder outside synctest"))
	synctest.Test(t, func(t *testing.T) {
		svc, dispatcher, _ := setupTestService(t)
		const id = "callback-retirement"
		provider := newNativeRestartProbeAgent(id)
		svc.startAgentFn = func(ctx context.Context, options agent.Options, sink agent.ProviderServices) (map[string]string, error) {
			return svc.Agents.StartAgentWith(ctx, options, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				return provider, nil
			})
		}
		exiting := make(chan string, 1)
		releaseExit := make(chan struct{})
		release := sync.OnceFunc(func() { close(releaseExit) })
		defer release()
		svc.Agents.SetOnExit(func(exit agent.ProcessExit) {
			exiting <- exit.AgentID
			<-releaseExit
		})
		method, request := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, id, t.TempDir())
		started := newTestWriter()
		dispatch(dispatcher, method, request, started)
		require.Empty(t, started.rejections())
		svc.AgentStartup.WaitForInFlight()
		require.Nil(t, svc.AgentStartup.creationCheckpointDone(id))
		require.True(t, svc.Agents.HasAgent(id))
		tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id}
		closing := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{Tab: tab})
		ctx := creationOutcomeContext(t)
		select {
		case actual := <-exiting:
			assert.Equal(t, id, actual)
		case <-ctx.Done():
			t.Fatal("the process did not reach its exit callback")
		}
		synctest.Wait()
		assert.False(t, closing.finished(svc), "a finished startup claim does not prove exit cleanup")
		release()
		assert.Equal(t, teardownConfirmed, closing.wait(t, svc).GetTeardownState(), "retirement did not finish after the exit callback")
	})
}

func TestTabRetirementReReadAfterProofClassifiesMissingMismatchAndTransientErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		second   func(first db.TabCreation) (db.TabCreation, error)
		expected retirementDisposition
	}{
		{
			name:     "deleted row is excluded",
			second:   func(db.TabCreation) (db.TabCreation, error) { return db.TabCreation{}, sql.ErrNoRows },
			expected: retirementExcluded,
		},
		{
			name: "tab type mismatch is excluded",
			second: func(first db.TabCreation) (db.TabCreation, error) {
				first.TabType = int64(leapmuxv1.TabType_TAB_TYPE_FILE)
				return first, nil
			},
			expected: retirementExcluded,
		},
		{
			name: "concurrent cancellation still defers retirement",
			second: func(first db.TabCreation) (db.TabCreation, error) {
				first.State = creationCancelRequested
				return first, nil
			},
			expected: retirementDeferred,
		},
		{
			name:     "transient read error retries",
			second:   func(db.TabCreation) (db.TabCreation, error) { return db.TabCreation{}, errors.New("busy") },
			expected: retirementRetry,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			const id = "reread-after-proof"
			seedAgent(t, svc, id)
			tab := &leapmuxv1.TabIdent{TabId: id, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
			baseRead := svc.readTabCreationIdentityFn
			var reads atomic.Int32
			svc.readTabCreationIdentityFn = func(ctx context.Context, params db.GetTabCreationParams) (db.TabCreation, error) {
				row, err := baseRead(ctx, params)
				if err != nil {
					return row, err
				}
				if reads.Add(1) == 2 {
					return tc.second(row)
				}
				return row, nil
			}
			var checkCalled atomic.Bool
			svc.CheckTabRetirement = func(_ context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
				checkCalled.Store(true)
				return tabs, nil
			}
			_, disposition := svc.closeRetiredTabWithPreproof(t.Context(), "user-1", tab, worktreeCloseChoice{}, nil, requireHubRetirement, false)
			assert.True(t, checkCalled.Load())
			assert.Equal(t, tc.expected, disposition)
		})
	}
}

// The startup of a tab runs beside its close, and it can move the creation forward while the close waits for the proof of
// the Hub. The proof holds for the tab in each of these states, so only the state after the proof decides.
func TestTabRetirementReReadAfterProofAppliesTheCurrentState(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		before, after int64
		expected      retirementDisposition
	}{
		{name: "a published startup that commits still closes", before: creationPublished, after: creationCommitted, expected: retirementComplete},
		{name: "a pending creation that publishes still closes", before: creationPending, after: creationPublished, expected: retirementComplete},
		{name: "a new cancellation defers", before: creationPublished, after: creationCancelRequested, expected: retirementDeferred},
		{name: "a rejected creation is excluded", before: creationPending, after: creationRejected, expected: retirementExcluded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			const id = "state-after-proof"
			seedAgent(t, svc, id)
			tab := agentTabIdent(id)
			// The first read of the fixture inserts the creation of the agent.
			_, err := svc.readTabCreationIdentity(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: id})
			require.NoError(t, err)
			setState := func(state int64) {
				_, err := svc.DB.ExecContext(t.Context(), "UPDATE tab_creations SET state = ? WHERE tab_id = ?", state, id)
				require.NoError(t, err)
			}
			setState(tc.before)
			svc.readTabCreationIdentityFn = nil
			svc.CheckTabRetirement = func(_ context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
				setState(tc.after)
				return tabs, nil
			}
			result, disposition := svc.closeRetiredTabIf(t.Context(), "user-1", tab, worktreeCloseChoice{}, nil, requireHubRetirement)
			assert.Equal(t, tc.expected, disposition, "%s", result.GetFailureMessage())
		})
	}
}

func TestTabRetirementAcceptsStartupCompletionDuringProof(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	dir := t.TempDir()
	cfg := hub.config(openRecoveryDatabase(t, filepath.Join(dir, "worker.db")), dir)
	svc, _ := newRecoveryService(t, cfg)
	const kind = leapmuxv1.TabType_TAB_TYPE_AGENT
	intent := hub.intent("finishing-startup")
	_, request := recoveryCreationRequest(t, kind, intent, dir)
	seedRecoveryCreation(t, svc, recoveryCreationSeed{
		request: request, publication: &leapmuxv1.TabPublication{Creation: intent, TabType: kind},
		runtime: &agentCreationRuntime{}, state: creationPublished,
		write: func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
			return q.CreateAgent(ctx, db.CreateAgentParams{
				ID: intent.GetTabId(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				WorkingDir: dir, WorkspaceID: hub.workspaceID,
			})
		},
	})
	svc.CheckTabRetirement = func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
		changed, err := svc.Queries.CompletePublishedTabCreation(ctx, db.CompletePublishedTabCreationParams{
			UserID: hub.owner.String(), WorkerID: svc.WorkerID, TabID: intent.GetTabId(),
			State: creationCommitted, State_2: creationPublished,
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)
		return cfg.CheckTabRetirement(ctx, tabs)
	}
	tab := &leapmuxv1.TabIdent{TabId: intent.GetTabId(), TabType: kind}
	pinned, err := svc.closeTabAsWorker(t.Context(), hub.owner, tab)
	require.NoError(t, err)
	require.False(t, pinned)
	row, err := svc.Queries.GetAgentByID(t.Context(), tab.GetTabId())
	require.NoError(t, err)
	require.True(t, row.ClosedAt.Valid)
	require.NotContains(t, hub.tabs(t), tab.GetTabId())
}
