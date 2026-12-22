package service

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	db "github.com/leapmux/leapmux/internal/worker/generated/db"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestCreationCancellation_ReplaysPendingRemoveResult(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repository := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repository, "cancel-result")
	path := filepath.Join(worktree.WorkingDir, "file.txt")
	require.NoError(t, os.WriteFile(path, []byte("uncommitted file\n"), 0o600))
	entered := make(chan struct{})
	release := make(chan struct{})
	svc.PublishTab = func(ctx context.Context, _ *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		close(entered)
		select {
		case <-release:
			return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{Rejected: &leapmuxv1.RejectedTabPublication{Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, Message: "Tab creation was canceled."}}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	registration := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatch(dispatcher, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, &leapmuxv1.RegisterTabPayloadRequest{Creation: creationIntent("cancel-file"), Payload: &leapmuxv1.TabPayload{WorkingDir: worktree.WorkingDir, Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: path}}}}, registration)
	}()
	defer func() { close(release); <-done }()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("registration did not reach publication")
	}
	request := &leapmuxv1.CloseTabRequest{
		Tab:                  &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "cancel-file"},
		WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
		ForceWorktreeRemoval: true,
		ReviewedForceReasons: []string{"The worktree has uncommitted or untracked changes"},
	}
	firstResult := closeTabAndWait(t, svc, dispatcher, request)
	require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, firstResult.GetWorktreeRemoval())
	_, err := os.Stat(worktree.WorkingDir)
	require.ErrorIs(t, err, os.ErrNotExist)
	retryResult := closeTabAndWait(t, svc, dispatcher, request)
	assert.True(t, proto.Equal(firstResult, retryResult), "a retry after a lost response must return the recorded removal outcome")
}

func TestCreationCancellation_OwnsCleanupAfterRecoveryCallerCancels(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		directory := t.TempDir()
		payload := &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filepath.Join(directory, "pending.txt")}}}
		require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "caller-cancel", Payload: payload}))
		publication, err := proto.Marshal(&leapmuxv1.TabPublication{Creation: creationIntent("caller-cancel"), TabType: leapmuxv1.TabType_TAB_TYPE_FILE})
		require.NoError(t, err)
		require.NoError(t, svc.Queries.InsertTabCreation(t.Context(), db.InsertTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "caller-cancel", TabType: int64(leapmuxv1.TabType_TAB_TYPE_FILE), RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: publication, RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationPending}))
		changed, err := svc.Queries.RequestTabCreationCancel(t.Context(), db.RequestTabCreationCancelParams{State: creationCancelRequested, CancelAction: sql.NullInt64{Int64: int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP), Valid: true}, CancelMode: sql.NullInt64{Int64: int64(cancelUnpublished), Valid: true}, UserID: "user-1", WorkerID: svc.WorkerID, TabID: "caller-cancel", State_2: creationPending})
		require.NoError(t, err)
		require.Equal(t, int64(1), changed)
		key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "caller-cancel"}
		row, err := svc.Queries.GetTabCreation(t.Context(), key)
		require.NoError(t, err)
		release := make(chan struct{})
		observed := make(chan error, 1)
		var first sync.Once
		svc.CancelTabPublication = func(ctx context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
			first.Do(func() { observed <- ctx.Err() })
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			select {
			case <-release:
				return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		caller, cancel := context.WithCancel(t.Context())
		cancel()
		done := make(chan error, 1)
		go func() { _, err := svc.finishPendingCreationCancellation(caller, row); done <- err }()
		synctest.Wait()
		returned := false
		select {
		case err := <-done:
			returned = true
			assert.ErrorIs(t, err, context.Canceled)
		default:
			assert.Fail(t, "the canceled recovery caller remained attached to cleanup")
		}
		if returned {
			require.NoError(t, <-observed, "the cleanup producer must use the Service context")
			close(release)
			svc.creations.workers.Wait()
			completed, err := svc.Queries.GetTabCreation(t.Context(), key)
			require.NoError(t, err)
			assert.Equal(t, creationCanceled, completed.State)
			_, err = svc.TabPayloads.Get(t.Context(), "user-1", "caller-cancel")
			assert.ErrorIs(t, err, ErrTabPayloadNotFound)
		} else {
			close(release)
			svc.creations.stop()
			assert.ErrorIs(t, <-done, context.Canceled)
		}
	})
}

func holdPayloadDeletionForCancellation(t *testing.T, ctx context.Context, svc *Service) func() {
	t.Helper()
	_, err := svc.DB.ExecContext(ctx, "CREATE TRIGGER hold_canceled_payload BEFORE DELETE ON worker_tab_payloads BEGIN SELECT RAISE(ABORT, 'hold canceled payload'); END")
	require.NoError(t, err)
	release := sync.OnceFunc(func() {
		_, err := svc.DB.ExecContext(t.Context(), "DROP TRIGGER hold_canceled_payload")
		assert.NoError(t, err)
	})
	t.Cleanup(release)
	return release
}

func awaitAdmittedCreationCancellation(t *testing.T, ctx context.Context, svc *Service, key db.GetTabCreationParams) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		row, err := svc.Queries.GetTabCreation(ctx, key)
		require.NoError(c, err)
		require.Equal(c, creationCancelRequested, row.State)
		assert.True(c, row.CancelAdmitted)
	}, 10*time.Second, 10*time.Millisecond)
}

func TestCreationCancellation_CloseCallerDetachesWhileOwnedCleanupContinues(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	svc, dispatcher, _ := setupTestService(t)
	ctx := creationOutcomeContext(t)
	publicationEntered, cancellationEntered := make(chan struct{}), make(chan struct{})
	releasePublication := make(chan struct{})
	var publicationOnce, cancellationOnce sync.Once
	var callers sync.WaitGroup
	finishPublication := sync.OnceFunc(func() { close(releasePublication) })
	defer func() { finishPublication(); svc.creations.stop(); callers.Wait() }()
	releaseCleanup := holdPayloadDeletionForCancellation(t, ctx, svc)
	defer releaseCleanup()
	svc.PublishTab = func(ctx context.Context, _ *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		publicationOnce.Do(func() { close(publicationEntered) })
		select {
		case <-releasePublication:
			return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{Rejected: &leapmuxv1.RejectedTabPublication{Message: "Tab creation was canceled."}}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var fences atomic.Int32
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		fences.Add(1)
		cancellationOnce.Do(func() { close(cancellationEntered) })
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}
	method, creation := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_FILE, "close-caller", directory)
	creatorDone := make(chan struct{})
	callers.Go(func() { defer close(creatorDone); dispatch(dispatcher, method, creation, newTestWriter()) })
	select {
	case <-publicationEntered:
	case <-ctx.Done():
		t.Fatal("creation did not reach publication")
	}
	callerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	request := &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "close-caller"}, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP}
	writer, done := newTestWriter(), make(chan struct{})
	callers.Go(func() {
		defer close(done)
		svc.handleCloseTab(callerCtx, channel.NewCaller(userid.MustNew("user-1"), authscope.NonAdminGrant()), request, writer)
	})
	select {
	case <-cancellationEntered:
	case <-ctx.Done():
		t.Fatal("close did not reach cancellation")
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the canceled CloseTab caller remained attached to owned cleanup")
	}
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: "close-caller"}
	awaitAdmittedCreationCancellation(t, ctx, svc, key)
	_, err := svc.TabPayloads.Get(ctx, "user-1", "close-caller")
	require.NoError(t, err, "caller cancellation must not stop or complete cleanup")
	releaseCleanup()
	finishPublication()
	select {
	case <-creatorDone:
	case <-ctx.Done():
		t.Fatal("creator did not finish")
	}
	svc.creations.workers.Wait()
	row, err := svc.Queries.GetTabCreation(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
	assert.True(t, row.CloseResponsePayload.Valid)
	assert.EqualValues(t, 1, fences.Load(), "cleanup uses the durable fence after the CloseTab caller detaches")
	_, err = svc.TabPayloads.Get(ctx, "user-1", "close-caller")
	assert.ErrorIs(t, err, ErrTabPayloadNotFound)
	result := closeTabAndWait(t, svc, dispatcher, request)
	saved, err := recordedCreationCloseResponse(row)
	require.NoError(t, err)
	assert.True(t, proto.Equal(saved, result))
}

func TestCreationCancellation_OrdersPayloadRegistrationBeforeRevocation(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			ctx := creationOutcomeContext(t)
			owner := userid.MustNew("user-1")
			events := subscribeTestPrivateEvents(t, svc.PrivateEvents, owner, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
			persisted, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer func() { finish(); svc.creations.stop(); <-done }()
			svc.afterPayloadPersistenceFn = func(ctx context.Context) {
				close(persisted)
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			method, request := creationRequestForTest(t, kind, "payload-order", t.TempDir())
			registration := newTestWriter()
			go func() { defer close(done); dispatch(dispatcher, method, request, registration) }()
			select {
			case <-persisted:
			case <-ctx.Done():
				t.Fatal("creation did not persist its payload")
			}
			firstEvt := testutil.Receive(t, events, "registration event before cancellation")
			assert.NotNil(t, firstEvt.GetStateUpdate().GetTabPayloadRegistered(), "registration must precede cancellation revocation")
			closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{
				Tab:            &leapmuxv1.TabIdent{TabType: kind, TabId: "payload-order"},
				WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP,
			})
			finish()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("creation did not finish after cancellation")
			}
			require.Len(t, registration.rejections(), 1)
			secondEvt := testutil.Receive(t, events, "revocation event after cancellation")
			assert.NotNil(t, secondEvt.GetStateUpdate().GetTabPayloadRevoked(), "revocation must be the final payload event")
			svc.PrivateEvents.PublishTabPayloadRevoked(owner, "sentinel", kind)
			sentinelEvt := testutil.Receive(t, events, "sentinel payload event")
			assert.Equal(t, "sentinel", sentinelEvt.GetStateUpdate().GetTabPayloadRevoked().GetTabId(), "no further payload event may follow revocation")
			_, err := svc.TabPayloads.Get(ctx, "user-1", "payload-order")
			require.ErrorIs(t, err, ErrTabPayloadNotFound)
		})
	}
}

func TestCreationCancellation_RejectsImageWorktreeRemoval(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	ctx := testutil.DeadlineContext(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	svc.PublishTab = func(ctx context.Context, _ *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		close(entered)
		select {
		case <-release:
			return &leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Rejected{Rejected: &leapmuxv1.RejectedTabPublication{Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_VALUE_DOMAIN, Message: "canceled"}}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	method, req := creationRequestForTest(t, leapmuxv1.TabType_TAB_TYPE_IMAGE, "pending-image", t.TempDir())
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatch(dispatcher, method, req, newTestWriter())
	}()
	defer func() { close(release); <-done }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("image registration did not reach publication")
	}
	w := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab:            &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_IMAGE, TabId: "pending-image"},
		WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
	}, w)
	require.Len(t, w.rejections(), 1, "pending IMAGE close with WORKTREE_ACTION_REMOVE must be rejected")
}

func TestHandleCloseTab_CallerDisconnectKeepsCreationLockUntilGoroutineExits(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	const tabID = "b-cancel-lock-handoff"
	seedPendingBrowserCreation(t, svc, tabID, "")
	registerStoredBrowserTab(t, svc, tabID, "")

	entered, release := make(chan struct{}), make(chan struct{})
	svc.CancelTabPublication = func(_ context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		close(entered)
		<-release
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}

	reqCtx, cancelReq := context.WithCancel(t.Context())
	defer cancelReq()
	w := newTestWriter()
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		svc.handleCloseTab(reqCtx, browserUserCaller(), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	}()

	testutil.Receive(t, entered, "cancellation goroutine enters confirmCancellation")
	cancelReq()
	testutil.Receive(t, returned, "handleCloseTab returns after caller disconnect")

	// The background cancellation goroutine MUST still hold svc.creations.lock
	// until confirmCancellation and setCreationCancel complete.
	acquired := make(chan struct{})
	go func() {
		unlock := svc.creations.lock(creationKey{owner: "user-1", tabID: tabID})
		close(acquired)
		unlock()
	}()
	select {
	case <-acquired:
		close(release)
		t.Fatal("handleCloseTab released svc.creations.lock early when caller disconnected")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	testutil.Receive(t, acquired, "creation lock releases once background admission finishes")
}

func TestCreationFlight_ResetsDomainOnPanic(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	w := newTestWriter()
	req := registerBrowserRequest("b-panic-domain", browserTabPayload("", "", ""))
	svc.coordinateCreation(t.Context(), browserUserCaller(), req, req.GetCreation(), leapmuxv1.TabType_TAB_TYPE_BROWSER, w, func(_ *creationOperation, writer channel.ResponseWriter) {
		_ = writer.SendErrorWithDetails(
			int32(codes.FailedPrecondition),
			"before panic",
			leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
			leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED,
		)
		panic("boom")
	})
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.Internal, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, w.errors[0].domain,
		"panic recovery must clear stale flight.domain")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, w.errors[0].reason,
		"panic recovery must clear stale flight.reason")
}

// pendingRetirementFile opens a FILE tab in directory whose creation is still
// pending, so that its close cancels the creation.
func pendingRetirementFile(t *testing.T, svc *Service, dispatcher testRPCDispatcher, id, directory string) *leapmuxv1.TabIdent {
	t.Helper()
	tab := openRetirementFile(t, dispatcher, id, directory)
	_, err := svc.DB.ExecContext(t.Context(), `UPDATE tab_creations SET state = ? WHERE tab_id = ?`, creationPending, tab.GetTabId())
	require.NoError(t, err)
	return tab
}

func TestPendingCreationCloseRepliesAtOnce(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	tab := pendingRetirementFile(t, svc, dispatcher, "pending-reply", t.TempDir())
	entered := make(chan struct{})
	enter := sync.OnceFunc(func() { close(entered) })
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	svc.CancelTabPublication = func(ctx context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		enter()
		select {
		case <-gate:
		case <-ctx.Done():
			return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_UNSPECIFIED, ctx.Err()
		}
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}

	closing := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{Tab: tab})
	awaitSignal(t, entered, "the cancellation did not reach the Hub")
	closing.reply(t)
	assert.False(t, closing.finished(svc), "the outcome waits for the cancellation")

	release()
	outcome := closing.wait(t, svc)
	assert.Equal(t, teardownConfirmed, outcome.GetTeardownState(), "%s: %s", outcome.GetFailureMessage(), outcome.GetFailureDetail())
}

func TestCompletedCancellationRepublishesItsOutcome(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	tab := pendingRetirementFile(t, svc, dispatcher, "completed-cancel", t.TempDir())
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}
	first := closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{Tab: tab})
	require.Equal(t, teardownConfirmed, first.GetTeardownState())
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tab.GetTabId()})
	require.NoError(t, err)
	require.Equal(t, creationCanceled, row.State)

	again := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{Tab: tab, CloseId: "second-close"})
	again.reply(t)
	outcome := again.wait(t, svc)

	recorded, err := recordedCreationCloseResponse(row)
	require.NoError(t, err)
	assert.True(t, proto.Equal(recorded, outcome), "the new close_id carries the recorded outcome")
	var replayed bool
	for _, event := range svc.closeOutcomes.replay(userid.MustNew("user-1")) {
		replayed = replayed || event.GetTabCloseFinished().GetCloseId() == "second-close"
	}
	assert.True(t, replayed, "the Worker publishes the outcome under the new close_id")
}

func TestPendingCreationCancelReportsAPendingOutcomeForAnError(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t, withQueryRewrite(func(query string) string {
		if strings.Contains(query, "-- name: RequestTabCreationCancel ") {
			return "UPDATE no_such_table SET state = 1"
		}
		return query
	}))
	tab := pendingRetirementFile(t, svc, dispatcher, "cancel-write-fails", t.TempDir())
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}

	closing := startClose(t, dispatcher, t.Context(), &leapmuxv1.CloseTabRequest{Tab: tab})
	closing.reply(t)
	outcome := closing.wait(t, svc)

	assert.Equal(t, teardownPending, outcome.GetTeardownState())
	assert.Equal(t, "The Worker could not stop the tab's startup", outcome.GetFailureMessage())
	assert.Contains(t, outcome.GetFailureDetail(), "no_such_table")
}

// The pin of a REMOVE close reaches the cancellation of a pending creation: the
// Worker stores it and keeps a worktree whose HEAD moved. A repeated close
// must carry the same pin.
func TestPendingCreationCancelStoresTheHeadPin(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}
	repository := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repository, "pinned-cancel")
	tab := pendingRetirementFile(t, svc, dispatcher, "pinned-cancel-file", worktree.WorkingDir)
	reviewed := strings.TrimSpace(run(t, worktree.WorkingDir, "git", "rev-parse", "HEAD"))
	run(t, worktree.WorkingDir, "git", "commit", "--allow-empty", "-m", "late")
	moved := strings.TrimSpace(run(t, worktree.WorkingDir, "git", "rev-parse", "HEAD"))

	outcome := closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{
		Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE, ExpectedHeadCommit: proto.String(reviewed),
	})

	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, outcome.GetWorktreeRemoval())
	assert.Equal(t, "Worktree kept: it changed after the review", outcome.GetFailureMessage())
	assert.Equal(t, "HEAD moved from "+reviewed[:shortSHALen]+" to "+moved[:shortSHALen]+" after the Close Last Tab dialog read it.", outcome.GetFailureDetail())
	assert.DirExists(t, worktree.WorkingDir)
	assert.True(t, localBranchExists(t, repository, "pinned-cancel"))
	stored, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tab.GetTabId()})
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: reviewed, Valid: true}, stored.CancelExpectedHeadCommit)

	repeated := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE, ExpectedHeadCommit: proto.String(moved), CloseId: "another-pin",
	}, repeated)
	require.Len(t, repeated.rejections(), 1, "a close with another pin is a different close")
	assert.Equal(t, codeFailedPrecondition, repeated.rejections()[0].code)
	unpinned := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE, CloseId: "no-pin",
	}, unpinned)
	require.Len(t, unpinned.rejections(), 1, "a close without the pin is a different close")
	assert.Equal(t, codeFailedPrecondition, unpinned.rejections()[0].code)
	replayed := closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{
		Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE, ExpectedHeadCommit: proto.String(reviewed),
	})
	assert.True(t, proto.Equal(outcome, replayed), "the same close replays its recorded outcome")

	other := pendingRetirementFile(t, svc, dispatcher, "unspecified-cancel", t.TempDir())
	closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{Tab: other})
	unspecified, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: other.GetTabId()})
	require.NoError(t, err)
	assert.Equal(t, sql.NullInt64{Int64: int64(leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP), Valid: true}, unspecified.CancelAction)
	assert.False(t, unspecified.CancelExpectedHeadCommit.Valid)
	assert.False(t, unspecified.CancelForceWorktreeRemoval)
}

func TestPendingTabCreationCancellationPersistsForceWorktreeRemoval(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}
	repository := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repository, "forced-cancel")
	require.NoError(t, os.WriteFile(filepath.Join(worktree.WorkingDir, "dirty.txt"), []byte("dirty\n"), 0o600))
	tab := pendingRetirementFile(t, svc, dispatcher, "forced-cancel-file", worktree.WorkingDir)

	dirtyReason := []string{"The worktree has uncommitted or untracked changes"}
	outcome := closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{
		Tab:                  tab,
		WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
		ForceWorktreeRemoval: true,
		ReviewedForceReasons: dirtyReason,
	})
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval())
	assert.NoDirExists(t, worktree.WorkingDir)

	stored, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tab.GetTabId()})
	require.NoError(t, err)
	assert.True(t, stored.CancelForceWorktreeRemoval)
	assert.Contains(t, stored.CancelReviewedForceReasons, dirtyReason[0])

	// A retry with ForceWorktreeRemoval=false or different reviewed reasons must not be conflated.
	differentForce := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab:                  tab,
		WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
		ForceWorktreeRemoval: false,
		CloseId:              "non-forced-retry",
	}, differentForce)
	require.Len(t, differentForce.rejections(), 1)
	assert.Equal(t, codeFailedPrecondition, differentForce.rejections()[0].code)

	differentReasons := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab:                  tab,
		WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
		ForceWorktreeRemoval: true,
		ReviewedForceReasons: []string{`Initialized submodule "vendor/lib" (its contents were not inspected)`},
		CloseId:              "different-reasons-retry",
	}, differentReasons)
	require.Len(t, differentReasons.rejections(), 1)
	assert.Equal(t, codeFailedPrecondition, differentReasons.rejections()[0].code)

	// Replaying with matching ForceWorktreeRemoval and ReviewedForceReasons
	// (including duplicates that normalize to the same set) returns the recorded outcome.
	replayed := closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{
		Tab:                  tab,
		WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
		ForceWorktreeRemoval: true,
		ReviewedForceReasons: []string{dirtyReason[0], dirtyReason[0]},
	})
	assert.True(t, proto.Equal(outcome, replayed))
}
