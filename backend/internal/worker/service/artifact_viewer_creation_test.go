package service

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func publishViewerFixture(t *testing.T, svc *Service) *leapmuxv1.ArtifactAddress {
	t.Helper()
	const agentID, launchID = "artifact-publisher", "ipc-launch"
	seedArtifactAgent(t, svc, agentID)
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.UpdateSessionID("artifact-session")
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)
	require.True(t, svc.agentCleanups.registerResource(agentID, controlIPCResource{launchID: launchID}))
	caller := channel.LocalIPCCaller(svc.RegisteredBy())
	caller.SourceTabID, caller.SourceTabType, caller.ControlLaunchID = agentID, leapmuxv1.TabType_TAB_TYPE_AGENT, launchID
	publication, err := svc.publishArtifactRevision(t.Context(), caller, &leapmuxv1.PublishArtifactRequest{
		RequestId: "report", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, Title: "Report", Source: []byte{0, 255},
	}, nil)
	require.NoError(t, err)
	return testArtifactAddress(publication)
}

// viewerTestKind is one kind of artifact viewer. Both kinds pin saved data through
// their tab, so each guarantee about that pin holds for both.
type viewerTestKind struct {
	name    string
	tabType leapmuxv1.TabType
	// open returns a payload that opens saved data of the owner.
	open func(t *testing.T, svc *Service) *leapmuxv1.TabPayload
	// read reads the saved data through the pin of the stored payload.
	read func(t *testing.T, svc *Service, payload *leapmuxv1.TabPayload) error
	// pinnedTab returns the tab that the stored payload refers to.
	pinnedTab func(payload *leapmuxv1.TabPayload) string
}

var viewerTestKinds = []viewerTestKind{
	{
		name: "artifact", tabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
		open: func(t *testing.T, svc *Service) *leapmuxv1.TabPayload {
			return &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{Artifact: publishViewerFixture(t, svc)}}
		},
		read: func(t *testing.T, svc *Service, payload *leapmuxv1.TabPayload) error {
			body, err := svc.getArtifact(t.Context(), artifactTestCaller(t, svc), &leapmuxv1.GetArtifactRequest{
				Address: payload.GetArtifact(), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
			}, nil)
			if err == nil {
				require.Equal(t, []byte{0, 255}, body.GetChunk())
			}
			return err
		},
		pinnedTab: func(payload *leapmuxv1.TabPayload) string { return payload.GetArtifact().GetSource().GetTabId() },
	},
	{
		name: "artifact group", tabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
		open: func(t *testing.T, svc *Service) *leapmuxv1.TabPayload {
			response, err := svc.publishArtifactGroup(t.Context(), artifactTestCaller(t, svc), groupBatchRequest(&leapmuxv1.ArtifactGroupBatch{
				RequestId: "viewer-group", Title: "Report", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")},
			}), nil)
			require.NoError(t, err)
			return &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_ArtifactGroup{ArtifactGroup: libraryGroup(response.GetGroup().GetGroupId())}}
		},
		read: func(t *testing.T, svc *Service, payload *leapmuxv1.TabPayload) error {
			tree, err := svc.getArtifactGroupTree(t.Context(), artifactTestCaller(t, svc), &leapmuxv1.GetArtifactGroupTreeRequest{Address: payload.GetArtifactGroup()}, nil)
			if err == nil {
				require.Equal(t, []string{"a.md"}, nodePaths(tree.GetNodes()))
			}
			return err
		},
		pinnedTab: func(payload *leapmuxv1.TabPayload) string { return payload.GetArtifactGroup().GetSource().GetTabId() },
	},
}

func artifactViewerCreation(intent *leapmuxv1.TabCreation, address *leapmuxv1.ArtifactAddress) *leapmuxv1.RegisterTabPayloadRequest {
	return &leapmuxv1.RegisterTabPayloadRequest{
		Creation: intent,
		Payload:  &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{Artifact: address}},
	}
}

func TestArtifactViewerCreationRecoversAfterDisconnectAndWorkerRestart(t *testing.T) {
	t.Parallel()
	for _, kind := range viewerTestKinds {
		for _, published := range []bool{false, true} {
			name := kind.name + " offline before publication"
			if published {
				name = kind.name + " lost acknowledgement"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				testViewerCreationRecovers(t, kind, published)
			})
		}
	}
}

func testViewerCreationRecovers(t *testing.T, kind viewerTestKind, published bool) {
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "worker.db")
	database := openRecoveryDatabase(t, path)
	cfg := hub.config(database, directory)
	attempted := make(chan string, 2)
	cfg.PublishTab = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		if published && publication.GetTabType() == kind.tabType {
			result, err := hub.engine.PublishTab(ctx, hub.owner, hub.workerID, publication, nil)
			if err != nil || result.GetPublished() == nil {
				return result, err
			}
		}
		select {
		case attempted <- publication.GetCreation().GetTabId():
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	const tabID = "viewer"
	request := &leapmuxv1.RegisterTabPayloadRequest{Creation: hub.intent(tabID), Payload: kind.open(t, svc)}
	data, err := proto.Marshal(request)
	require.NoError(t, err)
	owner := artifactTestCaller(t, svc)
	writer, done := newTestWriter(), make(chan struct{})
	go func() {
		defer close(done)
		dispatcher.DispatchWith(t.Context(), owner, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, Payload: data,
		}, writer)
	}()
	ctx := creationOutcomeContext(t)
	select {
	case id := <-attempted:
		require.Equal(t, tabID, id)
	case <-done:
		t.Fatalf("creation ended before publication: %v", writer.rejections())
	case <-ctx.Done():
		t.Fatal("publication did not start")
	}

	// Persist an unrelated creation before dropping the connection.
	const otherID = "unrelated-terminal"
	method, other := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, hub.intent(otherID), directory)
	otherDone := make(chan struct{})
	go func() {
		defer close(otherDone)
		dispatchRecoveryRequest(ctx, svc, dispatcher, method, other, newTestWriter())
	}()
	select {
	case id := <-attempted:
		require.Equal(t, otherID, id)
	case <-otherDone:
		t.Fatal("the unrelated creation stopped before publication")
	case <-ctx.Done():
		t.Fatal("the unrelated creation did not reach publication")
	}

	svc.Shutdown()
	<-done
	<-otherDone
	require.NoError(t, database.Close())
	freshDatabase := openRecoveryDatabase(t, path)
	fresh, _ := newRecoveryService(t, hub.config(freshDatabase, directory))
	// Give the post-restart recovery phase its own wall-clock budget so
	// slow pre-restart shutdown and SQLite migration under parallel CI
	// load cannot starve ResolvePendingTabCreations.
	ctx = creationOutcomeContext(t)
	key := db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: tabID}
	row, err := fresh.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	require.Equal(t, creationPending, row.State)

	// Hold the proof request in flight while the unrelated creation
	// converges. When the proof request fails, it cannot release a pin.
	proofCtx, stopProofs := context.WithCancel(ctx)
	defer stopProofs()
	checking, finishProof := make(chan []string, 1), make(chan struct{})
	_, proofDone := fresh.StartArtifactViewerReconciler(proofCtx, func(ctx context.Context, ids []string, _ func(*leapmuxv1.CheckArtifactViewerRevocationsResponse) error) error {
		select {
		case checking <- ids:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-finishProof:
			return errors.New("the proof service is unavailable")
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	select {
	case ids := <-checking:
		require.Equal(t, []string{tabID}, ids)
	case <-ctx.Done():
		t.Fatal("the proof request did not start")
	}
	starts := failCreationProcessStarts(fresh)
	require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
	fresh.TerminalStartup.WaitForInFlight()
	require.EqualValues(t, 1, starts.Load())
	require.Contains(t, hub.tabs(t), otherID)
	close(finishProof)
	stopProofs()
	<-proofDone
	require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
	row, err = fresh.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	require.Equal(t, creationCommitted, row.State)
	require.Contains(t, hub.tabs(t), tabID)

	payload, err := fresh.TabPayloads.Get(ctx, hub.owner.String(), tabID)
	require.NoError(t, err)
	require.Equal(t, tabID, kind.pinnedTab(payload))
	require.NoError(t, kind.read(t, fresh, payload))

	// A stale Worker inventory can omit the Hub placement without
	// granting permission to release its private bytes.
	inventory, err := hub.engine.BeginWorkerTabInventory(ctx, hub.owner, hub.workerID)
	require.NoError(t, err)
	inventory.RecordHostedTabs([]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: otherID}})
	require.NoError(t, hub.engine.FinishWorkerTabInventory(ctx, inventory))
	require.NotContains(t, hub.tabs(t), tabID)
	readProofs := func(ctx context.Context, ids []string, apply func(*leapmuxv1.CheckArtifactViewerRevocationsResponse) error) error {
		confirmed, err := hub.store.ArtifactViewerLifetimes().ListRevoked(ctx, hub.owner, hub.workerID, ids)
		if err != nil {
			return err
		}
		return apply(&leapmuxv1.CheckArtifactViewerRevocationsResponse{
			OwnerUserId: hub.owner.String(), WorkerId: hub.workerID, ConfirmedTabIds: confirmed,
		})
	}
	require.NoError(t, fresh.reconcileArtifactViewers(ctx, readProofs))
	_, err = fresh.TabPayloads.Get(ctx, hub.owner.String(), tabID)
	require.NoError(t, err)

	fresh.Shutdown()
	require.NoError(t, freshDatabase.Close())
	require.NotContains(t, hub.tabs(t), tabID)
	require.NoError(t, hub.engine.CloseArtifactViewer(ctx, hub.owner, hub.workerID, tabID))
	reconnected, _ := newRecoveryService(t, hub.config(openRecoveryDatabase(t, path), directory))
	_, err = reconnected.TabPayloads.Get(ctx, hub.owner.String(), tabID)
	require.NoError(t, err, "an offline close cannot remove the locally stored pin")
	require.NoError(t, reconnected.reconcileArtifactViewers(ctx, readProofs))
	require.NoError(t, reconnected.reconcileArtifactViewers(ctx, readProofs))
	_, err = reconnected.TabPayloads.Get(ctx, hub.owner.String(), tabID)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
	require.ErrorIs(t, kind.read(t, reconnected, payload), errArtifactNotFound, "the proof releases the pin")
}

func TestArtifactViewerCreationRejectsAndRetiresOnlyUnpublishedPin(t *testing.T) {
	t.Parallel()
	t.Run("rejected", func(t *testing.T) {
		t.Parallel()
		testViewerCreationRefused(t, refusedByHub("The workspace is archived."), nil)
	})
	t.Run("permanent error", func(t *testing.T) {
		t.Parallel()
		testViewerCreationRefused(t, nil, connect.NewError(connect.CodeFailedPrecondition, "the tab ID belongs to a different publication"))
	})
}

func testViewerCreationRefused(t *testing.T, refusal *leapmuxv1.PublishTabResponse, failure error) {
	t.Helper()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)
	var publication leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "report", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, Title: "Report", Source: []byte{0, 255},
		}, &publication)
	address := testArtifactAddress(&publication)
	const rejectedID, publishedID = "rejected-viewer", "published-viewer"
	method := leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	callArtifactRPC(t, dispatcher, owner, method, artifactViewerCreation(creationIntent(publishedID), address), &leapmuxv1.RegisterTabPayloadResponse{})
	svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		return refusal, failure
	}
	request := artifactViewerCreation(creationIntent(rejectedID), address)
	for range 2 {
		result := callArtifactRPC(t, dispatcher, owner, method, request, nil)
		require.Len(t, result.rejections(), 1)
		require.EqualValues(t, codes.Aborted, result.rejections()[0].code)
	}
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: owner.UserID.String(), WorkerID: svc.WorkerID, TabID: rejectedID})
	require.NoError(t, err)
	require.Equal(t, creationRejected, row.State)
	_, err = svc.TabPayloads.Get(t.Context(), owner.UserID.String(), rejectedID)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
	_, err = svc.Queries.GetArtifactTabAccess(t.Context(), db.GetArtifactTabAccessParams{
		UserID: owner.UserID.String(), ArtifactID: address.GetRef().GetArtifactId(), TabID: rejectedID,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
	surviving, err := svc.TabPayloads.Get(t.Context(), owner.UserID.String(), publishedID)
	require.NoError(t, err)
	body, err := svc.getArtifact(t.Context(), owner, &leapmuxv1.GetArtifactRequest{
		Address: surviving.GetArtifact(), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, []byte{0, 255}, body.GetChunk())
}

func TestArtifactViewerCreationRejectionRollsBackWhenPinDeleteFails(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, dispatcher, _ := setupTestService(t, withClock(clock))
	trap, stop := testutil.NewTimerTraps(t, clock, tabCreationRetryTimerTag)
	address := publishViewerFixture(t, svc)
	owner := artifactTestCaller(t, svc)
	ctx := creationOutcomeContext(t)
	const id = "blocked-viewer"
	_, err := svc.DB.ExecContext(ctx, `CREATE TRIGGER fail_payload_delete BEFORE DELETE ON worker_tab_payloads
		WHEN old.tab_id = 'blocked-viewer' BEGIN SELECT RAISE(ABORT, 'blocked test delete'); END`)
	require.NoError(t, err)
	var publishCount atomic.Int32
	svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		publishCount.Add(1)
		return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{
			Rejected: &leapmuxv1.RejectedTabPublication{Message: "The workspace is archived."},
		}}, nil
	}
	payload, err := proto.Marshal(artifactViewerCreation(creationIntent(id), address))
	require.NoError(t, err)
	writer, done := newTestWriter(), make(chan struct{})
	go func() {
		defer close(done)
		dispatcher.DispatchWith(ctx, owner, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, Payload: payload,
		}, writer)
	}()
	timer := trap.MustWait(ctx)
	require.Equal(t, time.Second, timer.Duration)
	key := db.GetTabCreationParams{UserID: owner.UserID.String(), WorkerID: svc.WorkerID, TabID: id}
	creation, err := svc.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	require.Equal(t, creationPending, creation.State)
	_, err = svc.TabPayloads.Get(ctx, owner.UserID.String(), id)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER fail_payload_delete")
	require.NoError(t, err)
	timer.MustRelease(ctx)
	testutil.AdvanceAndAwaitStop(t, ctx, clock, time.Second, stop)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the rejection did not finish after retirement became possible")
	}
	require.EqualValues(t, 2, publishCount.Load())
	require.Len(t, writer.rejections(), 1)
	require.EqualValues(t, codes.Aborted, writer.rejections()[0].code)
	creation, err = svc.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	require.Equal(t, creationRejected, creation.State)
	_, err = svc.TabPayloads.Get(ctx, owner.UserID.String(), id)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
}

func TestArtifactViewerCancellationRecoversAfterWorkerRestart(t *testing.T) {
	t.Parallel()
	for _, kind := range viewerTestKinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			testViewerCancellationRecovers(t, kind)
		})
	}
}

func testViewerCancellationRecovers(t *testing.T, viewer viewerTestKind) {
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	path := filepath.Join(directory, "worker.db")
	database := openRecoveryDatabase(t, path)
	cfg := hub.config(database, directory)
	publishing, canceling := make(chan struct{}), make(chan struct{})
	cfg.PublishTab = func(ctx context.Context, _ *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		close(publishing)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	var cancelOnce sync.Once
	cfg.CancelTabPublication = func(ctx context.Context, publication *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		outcome, err := hub.engine.CancelTabPublication(ctx, hub.owner, hub.workerID, publication, mode)
		cancelOnce.Do(func() { close(canceling) })
		return outcome, err
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	owner := artifactTestCaller(t, svc)
	opened := viewer.open(t, svc)
	const id = "cancel-viewer"
	ctx := creationOutcomeContext(t)
	releaseCleanup := holdPayloadDeletionForCancellation(t, ctx, svc)
	const register = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	const closeTab = leapmuxv1connect.WorkerTabServiceCloseTabProcedure
	request := &leapmuxv1.RegisterTabPayloadRequest{Creation: hub.intent(id), Payload: opened}
	closeRequest := &leapmuxv1.CloseTabRequest{
		Tab: &leapmuxv1.TabIdent{TabType: viewer.tabType, TabId: id},
	}
	dispatch := func(d *channel.Dispatcher, caller channel.Caller, method string, message proto.Message) *testResponseWriter {
		payload, err := proto.Marshal(message)
		if err != nil {
			panic(err)
		}
		writer := newTestWriter()
		d.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, writer)
		return writer
	}
	registered := make(chan *testResponseWriter, 1)
	go func() { registered <- dispatch(dispatcher, owner, register, request) }()
	select {
	case <-publishing:
	case writer := <-registered:
		t.Fatalf("registration did not reach the Hub: %v", writer.rejections())
	case <-ctx.Done():
		t.Fatal("registration did not start")
	}
	delegated := owner
	delegated.RelayWorkerID = "other-worker"
	for _, caller := range []channel.Caller{delegated, channel.LocalIPCCaller(owner.UserID)} {
		write := dispatch(dispatcher, caller, register, request)
		require.Len(t, write.rejections(), 1)
		require.EqualValues(t, codes.PermissionDenied, write.rejections()[0].code)
		closed := dispatch(dispatcher, caller, closeTab, closeRequest)
		require.Len(t, closed.rejections(), 1)
		require.EqualValues(t, codes.PermissionDenied, closed.rejections()[0].code)
	}
	wrongKinds := []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE}
	for _, other := range viewerTestKinds {
		if other.tabType != viewer.tabType {
			wrongKinds = append(wrongKinds, other.tabType)
		}
	}
	for _, kind := range wrongKinds {
		otherType := proto.CloneOf(closeRequest)
		otherType.Tab.TabType = kind
		closed := dispatch(dispatcher, owner, closeTab, otherType)
		require.Len(t, closed.rejections(), 1)
		require.EqualValues(t, codes.PermissionDenied, closed.rejections()[0].code)
	}
	const getPayload = leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure
	getRequest := &leapmuxv1.GetTabPayloadRequest{TabId: id}
	fileReader := channel.NewCaller(owner.UserID, mustScopes("file:read").Close())
	fileReader.ChannelLifetime = owner.ChannelLifetime
	for _, caller := range []channel.Caller{fileReader, delegated, channel.LocalIPCCaller(owner.UserID)} {
		hidden := dispatch(dispatcher, caller, getPayload, getRequest)
		require.Len(t, hidden.rejections(), 1)
		require.EqualValues(t, codes.NotFound, hidden.rejections()[0].code)
		require.Empty(t, hidden.responsesSnapshot())
	}
	read := dispatch(dispatcher, owner, getPayload, getRequest)
	require.Empty(t, read.rejections())
	require.Len(t, read.responsesSnapshot(), 1)
	response := &leapmuxv1.GetTabPayloadResponse{}
	require.NoError(t, proto.Unmarshal(read.responsesSnapshot()[0].GetPayload(), response))
	require.Equal(t, id, viewer.pinnedTab(response.GetPayload()))
	fileRequest := &leapmuxv1.RegisterTabPayloadRequest{
		Creation: request.GetCreation(),
		Payload:  fileTabPayload(filepath.Join(directory, "file.txt"), directory),
	}
	replaced := dispatch(dispatcher, owner, register, fileRequest)
	require.Len(t, replaced.rejections(), 1)
	require.EqualValues(t, codes.FailedPrecondition, replaced.rejections()[0].code)
	stored, err := svc.TabPayloads.Get(ctx, owner.UserID.String(), id)
	require.NoError(t, err)
	require.Equal(t, id, viewer.pinnedTab(stored), "a refused registration keeps the viewer")
	require.NoError(t, viewer.read(t, svc, stored))

	removal := proto.CloneOf(closeRequest)
	removal.WorktreeAction = leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE
	refusedRemoval := dispatch(dispatcher, owner, closeTab, removal)
	require.Len(t, refusedRemoval.rejections(), 1)
	require.EqualValues(t, codes.InvalidArgument, refusedRemoval.rejections()[0].code)

	closing := startCloseAs(t, dispatcher, ctx, owner, closeRequest)
	select {
	case <-canceling:
	case <-ctx.Done():
		t.Fatal("close did not persist cancellation")
	}
	key := db.GetTabCreationParams{UserID: owner.UserID.String(), WorkerID: svc.WorkerID, TabID: id}
	awaitAdmittedCreationCancellation(t, ctx, svc, key)
	svc.Shutdown()
	<-registered
	<-closing.done
	releaseCleanup()
	require.NoError(t, database.Close())

	fresh, freshDispatcher := newRecoveryService(t, hub.config(openRecoveryDatabase(t, path), directory))
	// Give the post-restart recovery phase its own wall-clock budget so slow
	// pre-restart dispatches, shutdown, and SQLite reopening on loaded CI
	// runners cannot starve ResolvePendingTabCreations.
	ctx = creationOutcomeContext(t)
	row, err := fresh.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	require.Equal(t, creationCancelRequested, row.State)
	require.NoError(t, fresh.ResolvePendingTabCreations(ctx))
	row, err = fresh.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	require.Equal(t, creationCanceled, row.State)
	require.NotContains(t, hub.tabs(t), id)
	_, err = fresh.TabPayloads.Get(ctx, owner.UserID.String(), id)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
	replayed := startCloseAs(t, freshDispatcher, ctx, artifactTestCaller(t, fresh), closeRequest).wait(t, fresh)
	saved, err := recordedCreationCloseResponse(row)
	require.NoError(t, err)
	require.True(t, proto.Equal(saved, replayed), "the replayed close reports the recorded outcome")
}
