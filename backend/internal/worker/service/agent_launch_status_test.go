package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestAgentLaunchStatusUsesTheExactAdmittedTypeAndWorker(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := svc.RegisteredBy().String()
	key := creationKey{owner: owner, tabID: "attempt"}
	check := func(expected leapmuxv1.AgentLaunchStatus) {
		t.Helper()
		status, err := svc.agentLaunchStatus(t.Context(), owner, key.tabID)
		require.NoError(t, err)
		require.Equal(t, expected, status.GetStatus())
	}
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	setFlight := func(kind leapmuxv1.TabType, worker string) {
		svc.creations.mu.Lock()
		svc.creations.flights[key] = &creationFlight{tabType: kind, workerID: worker, done: make(chan struct{})}
		svc.creations.mu.Unlock()
	}
	defer func() {
		svc.creations.mu.Lock()
		delete(svc.creations.flights, key)
		svc.creations.mu.Unlock()
	}()
	setFlight(leapmuxv1.TabType_TAB_TYPE_TERMINAL, svc.WorkerID)
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	setFlight(leapmuxv1.TabType_TAB_TYPE_AGENT, "another-worker")
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	setFlight(leapmuxv1.TabType_TAB_TYPE_AGENT, svc.WorkerID)
	check(leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_PENDING)
	other, err := svc.agentLaunchStatus(t.Context(), "another-owner", key.tabID)
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN, other.GetStatus())
}

func TestAgentLaunchStatusThroughDispatcher(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	directory := t.TempDir()
	database := openRecoveryDatabase(t, filepath.Join(directory, "status.db"))
	const attemptedID = "status-attempt"
	request := &leapmuxv1.GetAgentLaunchStatusRequest{AttemptedAgentId: attemptedID}
	cfg := hub.config(database, directory)
	publish := cfg.PublishTab
	publishing := make(chan *leapmuxv1.TabPublication, 1)
	releasePublish := make(chan struct{})
	release := sync.OnceFunc(func() { close(releasePublish) })
	defer release()
	var publishes atomic.Int32
	cfg.PublishTab = func(ctx context.Context, descriptor *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		publishes.Add(1)
		publishing <- proto.CloneOf(descriptor)
		select {
		case <-releasePublish:
			return publish(ctx, descriptor)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var proofReads int
	var mistypeProof bool
	cfg.CheckTabRetirement = func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
		proofReads++
		proofs, err := hub.manager.CheckTabRetirement(ctx, hub.workerID, tabs)
		if mistypeProof && len(proofs) > 0 {
			proofs[0].TabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
		}
		return proofs, err
	}
	svc, dispatcher := newRecoveryService(t, cfg)
	starts := failCreationProcessStarts(svc)
	ctx := creationOutcomeContext(t)
	check := func(id string, status leapmuxv1.AgentLaunchStatus) *leapmuxv1.GetAgentLaunchStatusResponse {
		t.Helper()
		statusRequest := proto.CloneOf(request)
		statusRequest.AttemptedAgentId = id
		writer := newTestWriter()
		dispatchRecoveryRequest(ctx, svc, dispatcher, leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure, statusRequest, writer)
		require.Empty(t, writer.rejections())
		require.Len(t, writer.responsesSnapshot(), 1)
		result := &leapmuxv1.GetAgentLaunchStatusResponse{}
		require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), result))
		require.Equal(t, status, result.GetStatus())
		return result
	}
	check(attemptedID, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	verb := leapmuxv1connect.WorkerTabServiceGetAgentLaunchStatusProcedure
	wire, err := proto.Marshal(request)
	require.NoError(t, err)
	unauthorized := newTestWriter()
	dispatcher.DispatchWith(ctx, channel.NewCaller(userid.MustNew("another-account"), authscope.NonAdminGrant()), &leapmuxv1.InnerRpcRequest{Method: verb, Payload: wire}, unauthorized)
	require.Len(t, unauthorized.rejections(), 1)
	assert.EqualValues(t, codes.PermissionDenied, unauthorized.rejections()[0].code)
	assert.Zero(t, publishes.Load())
	assert.Zero(t, starts.Load())

	key := creationKey{hub.owner.String(), attemptedID}
	unlock := sync.OnceFunc(svc.creations.lock(key))
	defer unlock()
	method, open := recoveryCreationRequest(t, leapmuxv1.TabType_TAB_TYPE_AGENT, hub.intent(attemptedID), directory)
	opened, openDone := newTestWriter(), make(chan struct{})
	go func() {
		defer close(openDone)
		dispatchRecoveryRequest(ctx, svc, dispatcher, method, open, opened)
	}()
	testutil.RequireEventually(t, func() bool {
		svc.creations.mu.Lock()
		defer svc.creations.mu.Unlock()
		return svc.creations.flights[key] != nil
	}, "the real creation handler did not admit the attempt")
	queryKey := db.GetTabCreationParams{UserID: hub.owner.String(), WorkerID: hub.workerID, TabID: attemptedID}
	_, err = svc.Queries.GetTabCreation(ctx, queryKey)
	require.ErrorIs(t, err, sql.ErrNoRows)
	check(attemptedID, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_PENDING)
	assert.Zero(t, publishes.Load())
	assert.Zero(t, starts.Load())

	unlock()
	var descriptor *leapmuxv1.TabPublication
	select {
	case descriptor = <-publishing:
	case <-ctx.Done():
		t.Fatal("the creation did not persist before publication")
	}
	row, err := svc.Queries.GetTabCreation(ctx, queryKey)
	require.NoError(t, err)
	var saved leapmuxv1.TabPublication
	require.NoError(t, proto.Unmarshal(row.PublicationPayload, &saved))
	assert.True(t, proto.Equal(descriptor, &saved))
	check(attemptedID, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_PENDING)
	assert.EqualValues(t, 1, publishes.Load())
	assert.Zero(t, starts.Load())
	release()
	select {
	case <-openDone:
	case <-ctx.Done():
		t.Fatal("the creation handler did not finish")
	}
	require.Empty(t, opened.rejections())
	svc.AgentStartup.WaitForInFlight()

	ready := check(attemptedID, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_READY)
	tab := &leapmuxv1.TabIdent{TabId: attemptedID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	assert.True(t, proto.Equal(tab, ready.GetPublication().GetTab()))
	require.NoError(t, hub.store.WorkspaceTabIndex().BulkDelete(ctx, []store.TabIndexKey{{UserID: hub.owner, TabID: attemptedID}}))
	check(attemptedID, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	assert.Zero(t, proofReads)

	results, err := hub.manager.SubmitInternal(ctx, crdt.SubmitInput{Batches: []*leapmuxv1.OpBatch{{BatchId: "retire-status-root", Ops: []*leapmuxv1.CrdtOp{{
		OpId: "retire-status-root-op", Body: &leapmuxv1.CrdtOp_TombstoneTab{TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: tab}},
	}}}}})
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.NotNil(t, results[0].GetCommitted())
	mistypeProof = true
	check(attemptedID, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_UNKNOWN)
	mistypeProof = false
	retired := check(attemptedID, leapmuxv1.AgentLaunchStatus_AGENT_LAUNCH_STATUS_RETIRED)
	assert.True(t, proto.Equal(ready.GetPublication(), retired.GetPublication()))
	assert.Equal(t, 2, proofReads)
	assert.EqualValues(t, 1, publishes.Load())
	assert.EqualValues(t, 1, starts.Load())
}
