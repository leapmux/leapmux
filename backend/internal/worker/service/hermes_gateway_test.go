package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const fixtureInstance = "1234567890abcdef1234567890abcdef"

type gatewayTestViewer struct {
	agenttest.IdleAgent
	pair agent.GatewayBinding
}

func (v gatewayTestViewer) GatewayBinding() (agent.GatewayBinding, bool) {
	return v.pair, v.pair.InstanceID != "" && v.pair.ProfileID != ""
}

func defaultGatewayViewer() gatewayTestViewer {
	return gatewayTestViewer{pair: agent.GatewayBinding{InstanceID: fixtureInstance, ProfileID: "private-path"}}
}

type testGatewayOperator struct {
	reviewErr                      error
	reviews, submitCalls, restarts int
	shared                         bool
	beforeReview, beforeAdmission  func()
	afterAdmission                 func(context.Context)
	inspectRestart                 func(context.Context) error
}

func (o *testGatewayOperator) Review(context.Context, agent.Options) (agent.GatewayReview, error) {
	o.reviews++
	if o.reviewErr != nil {
		return agent.GatewayReview{}, o.reviewErr
	}
	if o.beforeReview != nil {
		o.beforeReview()
	}
	return agent.GatewayReview{InstanceKey: fixtureInstance, SharedCleanup: o.shared, Service: leapmuxv1.GatewayRestartService_GATEWAY_RESTART_SERVICE_SYSTEMD_USER, Profiles: []agent.GatewayProfile{{Label: "default", ProfileID: "private-path"}, {Label: "ops", ProfileID: "private-ops"}}}, nil
}
func (o *testGatewayOperator) Restart(ctx context.Context, _ agent.Options, review agent.GatewayReview, admit func() error) error {
	o.submitCalls++
	if o.inspectRestart != nil {
		if err := o.inspectRestart(ctx); err != nil {
			return err
		}
	}
	if o.shared != review.SharedCleanup {
		return agent.ErrGatewayStale
	}
	if o.beforeAdmission != nil {
		o.beforeAdmission()
	}
	if err := admit(); err != nil {
		return err
	}
	o.restarts++
	if o.afterAdmission != nil {
		o.afterAdmission(ctx)
	}
	return nil
}

func TestHermesGatewayRestart(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	op := &testGatewayOperator{shared: true}
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	reg, ok := testRegistry.Registration(provider)
	require.True(t, ok)
	reg.SharedGateway = op
	registry, err := agent.NewRegistry(reg)
	require.NoError(t, err)
	svc, d, _ := setupTestService(t, withRegistry(registry), withClock(clock))
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	other := caller
	other.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	review := &leapmuxv1.ReviewHermesGatewayRestartRequest{WorkerShortcut: true}
	const inspect = leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure
	const mutate = leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure
	send := func(c channel.Caller, method string, request proto.Message) *testResponseWriter {
		t.Helper()
		payload, err := proto.Marshal(request)
		require.NoError(t, err)
		w := newTestWriter()
		dispatchTestRequest(d, t.Context(), c, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
		return w
	}
	relay := caller
	relay.RelayWorkerID = "remote"
	expiredChannel := caller
	inactive, disconnect := context.WithCancel(t.Context())
	expiredChannel.ChannelLifetime = channel.NewChannelLifetime(inactive)
	disconnect()
	for _, denied := range []channel.Caller{relay, expiredChannel, channel.LocalIPCCaller(svc.RegisteredBy()), channel.LocalAgentCaller(userid.MustNew("other")), channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE))} {
		w := send(denied, inspect, review)
		require.Len(t, w.errors, 1)
		assert.Equal(t, codePermissionDenied, w.errors[0].code)
	}
	for _, bad := range []*leapmuxv1.ReviewHermesGatewayRestartRequest{{}, {CandidateAgentIds: []string{""}}, {CandidateAgentIds: []string{"v", "v"}}, {CandidateAgentIds: []string{"v"}, OriginAgentId: "other"}, {WorkerShortcut: true, OriginAgentId: "v", CandidateAgentIds: []string{"v"}}} {
		w := send(caller, inspect, bad)
		require.Len(t, w.errors, 1)
		assert.Equal(t, codeInvalidArgument, w.errors[0].code)
	}
	assert.Zero(t, op.reviews)
	get := func() *leapmuxv1.ReviewHermesGatewayRestartResponse {
		return decodeQueueResponse(t, send(caller, inspect, review), &leapmuxv1.ReviewHermesGatewayRestartResponse{})
	}
	submit := func(c channel.Caller, id string) leapmuxv1.GatewayRestartOutcome {
		return decodeQueueResponse(t, send(c, mutate, &leapmuxv1.RestartHermesGatewayRequest{ReviewId: id}), &leapmuxv1.RestartHermesGatewayResponse{}).Outcome
	}
	op.reviewErr = agent.ErrGatewayUnconfirmed
	refused := get()
	assert.Equal(t, reviewUnverified, refused.GetRefusal())
	assert.Empty(t, refused.GetReviewed().GetReviewId())
	assert.Zero(t, op.submitCalls)
	op.reviewErr = nil
	first := get()
	require.NotEmpty(t, first.GetReviewed().GetReviewId())
	assert.True(t, first.GetReviewed().GetHasSharedCleanup())
	assert.Empty(t, first.GetReviewed().GetProfiles()[0].AgentIds)
	assert.NotContains(t, first.String(), "private-path")
	assert.Equal(t, gatewayStale, submit(other, first.GetReviewed().GetReviewId()))
	assert.Zero(t, op.restarts)
	assert.Equal(t, gatewayReady, submit(caller, first.GetReviewed().GetReviewId()))
	assert.Equal(t, gatewayStale, submit(caller, first.GetReviewed().GetReviewId()))
	expired := get()
	clock.Advance(60 * time.Second).MustWait(t.Context())
	assert.Equal(t, gatewayStale, submit(caller, expired.GetReviewed().GetReviewId()))
	changed := get()
	op.shared = false
	assert.Equal(t, gatewayStale, submit(caller, changed.GetReviewed().GetReviewId()))
	review = &leapmuxv1.ReviewHermesGatewayRestartRequest{CandidateAgentIds: []string{"v", "other"}, OriginAgentId: "v"}
	require.Equal(t, reviewUnmatched, get().GetRefusal())
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "v", WorkingDir: t.TempDir(), AgentProvider: provider}))
	svc.Agents.PutAgentForTest("v", defaultGatewayViewer())
	bound := get()
	require.NotNil(t, bound.GetReviewed())
	assert.Equal(t, []string{"v"}, bound.GetReviewed().GetProfiles()[0].AgentIds)
	svc.Agents.PutAgentForTest("v", defaultGatewayViewer())
	assert.Equal(t, gatewayStale, submit(caller, bound.GetReviewed().GetReviewId()))
	assert.Equal(t, 1, op.restarts)
	assert.Equal(t, gatewayReady, submit(caller, get().GetReviewed().GetReviewId()))
	require.Equal(t, 2, op.restarts)

	replace := func() { svc.Agents.PutAgentForTest("v", defaultGatewayViewer()) }
	op.beforeReview = replace
	stale := get()
	assert.Equal(t, reviewStale, stale.GetRefusal())
	assert.Empty(t, stale.GetReviewed().GetReviewId())
	op.beforeReview = nil
	op.beforeAdmission = replace
	assert.Equal(t, gatewayStale, submit(caller, get().GetReviewed().GetReviewId()))
	owner := svc.RegisteredBy()
	op.beforeAdmission = func() { svc.SetRegisteredBy(userid.MustNew("replacement")) }
	assert.Equal(t, gatewayStale, submit(caller, get().GetReviewed().GetReviewId()))
	svc.SetRegisteredBy(owner)
	op.beforeAdmission = func() { clock.Advance(time.Minute).MustWait(t.Context()) }
	assert.Equal(t, gatewayStale, submit(caller, get().GetReviewed().GetReviewId()))
	op.beforeAdmission = nil
	assert.Equal(t, 2, op.restarts)

	recent := get()
	clock.Advance(time.Minute - time.Nanosecond).MustWait(t.Context())
	op.beforeAdmission = func() {
		assert.Equal(t, reviewBusy, get().GetRefusal())
		assert.Equal(t, gatewayBusy, submit(caller, recent.GetReviewed().GetReviewId()))
	}
	require.Equal(t, gatewayReady, submit(caller, recent.GetReviewed().GetReviewId()))
	op.beforeAdmission = nil

	lifetime, cancel := context.WithCancel(t.Context())
	caller.ChannelLifetime = channel.NewChannelLifetime(lifetime)
	op.beforeAdmission = cancel
	assert.Equal(t, gatewayStale, submit(caller, get().GetReviewed().GetReviewId()))
	assert.Equal(t, 3, op.restarts)
	op.beforeAdmission = nil
	lifetime, cancel = context.WithCancel(t.Context())
	caller.ChannelLifetime = channel.NewChannelLifetime(lifetime)
	op.afterAdmission = func(ctx context.Context) {
		cancel()
		assert.NoError(t, ctx.Err(), "the Worker owns verification after delivery")
	}
	assert.Equal(t, gatewayReady, submit(caller, get().GetReviewed().GetReviewId()))
	assert.Equal(t, 4, op.restarts)

	caller = other
	ctx, _, finish, refusal := svc.gatewayOperation(caller, "")
	require.NoError(t, refusal)
	defer finish()
	svc.Shutdown()
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
	assert.False(t, svc.gatewayOwner(caller))
}

func TestHermesGatewayCancelsReinspection(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"request", "channel"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			op := &testGatewayOperator{}
			reg, ok := testRegistry.Registration(gatewayProvider)
			require.True(t, ok)
			reg.SharedGateway = op
			registry, err := agent.NewRegistry(reg)
			require.NoError(t, err)
			svc, _, _ := setupTestService(t, withRegistry(registry))
			caller := channel.LocalAgentCaller(svc.RegisteredBy())
			channelCtx, loseChannel := context.WithCancel(t.Context())
			defer loseChannel()
			caller.ChannelLifetime = channel.NewChannelLifetime(channelCtx)
			w := newTestWriter()
			svc.handleReviewHermesGatewayRestart(t.Context(), caller, &leapmuxv1.ReviewHermesGatewayRestartRequest{WorkerShortcut: true}, w)
			review := decodeQueueResponse(t, w, &leapmuxv1.ReviewHermesGatewayRestartResponse{})
			require.NotEmpty(t, review.GetReviewed().GetReviewId())
			entered, finished, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			defer close(release)
			op.inspectRestart = func(ctx context.Context) error {
				close(entered)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					return agent.ErrGatewayStale
				}
			}
			request, loseRequest := context.WithCancel(t.Context())
			defer loseRequest()
			go func() {
				defer close(finished)
				svc.handleRestartHermesGateway(request, caller, &leapmuxv1.RestartHermesGatewayRequest{ReviewId: review.GetReviewed().GetReviewId()}, newTestWriter())
			}()
			testutil.Receive(t, entered, "startup inspection")
			if source == "channel" {
				loseChannel()
			} else {
				loseRequest()
			}
			testutil.Receive(t, finished, "cancelled reinspection")
			assert.Zero(t, op.restarts)
			next := caller
			next.ChannelLifetime = channel.NewChannelLifetime(t.Context())
			w = newTestWriter()
			svc.handleReviewHermesGatewayRestart(t.Context(), next, &leapmuxv1.ReviewHermesGatewayRestartRequest{WorkerShortcut: true}, w)
			assert.NotNil(t, decodeQueueResponse(t, w, &leapmuxv1.ReviewHermesGatewayRestartResponse{}).GetReviewed())
		})
	}
}

func TestHermesGatewayViewerInventory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	makeWorker := func(workerID string) (*Service, *testGatewayOperator, *testServiceDispatcher, channel.Caller) {
		t.Helper()
		op := &testGatewayOperator{}
		reg, ok := testRegistry.Registration(gatewayProvider)
		require.True(t, ok)
		reg.SharedGateway = op
		registry, err := agent.NewRegistry(reg)
		require.NoError(t, err)
		svc, dispatcher, _ := setupTestService(t, withRegistry(registry))
		svc.WorkerID = workerID
		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
		return svc, op, dispatcher, caller
	}
	svc, op, dispatcher, caller := makeWorker("inventory-worker")
	alias, aliasOp, aliasDispatcher, aliasCaller := makeWorker("alias-worker")
	require.Equal(t, caller.UserID, aliasCaller.UserID)
	aliasCaller.ChannelLifetime = caller.ChannelLifetime
	put := func(svc *Service, id string, provider leapmuxv1.AgentProvider, binding agent.GatewayBinding) {
		t.Helper()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{ID: id, WorkingDir: t.TempDir(), AgentProvider: provider}))
		svc.Agents.PutAgentForTest(id, gatewayTestViewer{pair: binding})
	}
	bound := defaultGatewayViewer().pair
	defaultTab, secondTab, opsTab := "default", "also-default", "ops"
	for _, row := range []struct {
		id       string
		provider leapmuxv1.AgentProvider
		binding  agent.GatewayBinding
	}{
		{defaultTab, gatewayProvider, bound},
		{secondTab, gatewayProvider, bound},
		{opsTab, gatewayProvider, agent.GatewayBinding{InstanceID: fixtureInstance, ProfileID: "private-ops"}},
		{"other-instance", gatewayProvider, agent.GatewayBinding{InstanceID: "abcdef1234567890abcdef1234567890", ProfileID: bound.ProfileID}},
		{"unknown-profile", gatewayProvider, agent.GatewayBinding{InstanceID: fixtureInstance, ProfileID: "not-served"}},
		{"archived", gatewayProvider, bound},
		{"closed", gatewayProvider, bound},
		{"unready", gatewayProvider, agent.GatewayBinding{}},
		{"elsewhere", gatewayProvider, bound},
		{"wrong-provider", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, bound},
	} {
		put(svc, row.id, row.provider, row.binding)
	}
	put(alias, "alias", gatewayProvider, bound)
	_, err := svc.Queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{ID: "archived", WorkspaceArchived: true})
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(ctx, "closed")
	require.NoError(t, err)
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{ID: "child", ParentAgentID: sql.NullString{String: defaultTab, Valid: true}, WorkingDir: t.TempDir(), AgentProvider: gatewayProvider}))
	svc.Agents.PutAgentForTest("child", defaultGatewayViewer())
	svc.ResolveTabPublication = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error) {
		if request.GetCreation().GetTabId() == "elsewhere" {
			return &leapmuxv1.ResolveTabPublicationResponse{}, nil
		}
		return fixtureResolveTabPublication(ctx, request)
	}
	send := func(dispatcher *testServiceDispatcher, c channel.Caller, method string, request proto.Message) *testResponseWriter {
		t.Helper()
		payload, err := proto.Marshal(request)
		require.NoError(t, err)
		w := newTestWriter()
		dispatchTestRequest(dispatcher, ctx, c, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, w)
		return w
	}
	review := func(dispatcher *testServiceDispatcher, c channel.Caller, origin string, candidates ...string) *leapmuxv1.ReviewHermesGatewayRestartResponse {
		t.Helper()
		w := send(dispatcher, c, leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure, &leapmuxv1.ReviewHermesGatewayRestartRequest{OriginAgentId: origin, CandidateAgentIds: candidates})
		return decodeQueueResponse(t, w, &leapmuxv1.ReviewHermesGatewayRestartResponse{})
	}
	submit := func(dispatcher *testServiceDispatcher, c channel.Caller, token string) leapmuxv1.GatewayRestartOutcome {
		t.Helper()
		w := send(dispatcher, c, leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure, &leapmuxv1.RestartHermesGatewayRequest{ReviewId: token})
		return decodeQueueResponse(t, w, &leapmuxv1.RestartHermesGatewayResponse{}).Outcome
	}
	for _, rejected := range []string{"missing", "archived", "closed", "unready", "elsewhere", "wrong-provider", "child", "alias", "other-instance", "unknown-profile"} {
		miss := review(dispatcher, caller, rejected, rejected, defaultTab)
		assert.Equal(t, reviewUnmatched, miss.GetRefusal(), rejected)
		assert.Empty(t, miss.GetReviewed().GetReviewId(), rejected)
		assert.Empty(t, miss.GetReviewed().GetProfiles(), rejected)
	}
	assert.Equal(t, 2, op.reviews, "only live origins can trigger independent service discovery")
	assert.Zero(t, op.submitCalls)
	receipt := review(dispatcher, caller, defaultTab, "other-instance", defaultTab, "child", "unknown-profile", opsTab, secondTab, "elsewhere")
	require.NotNil(t, receipt.GetReviewed())
	require.Len(t, receipt.GetReviewed().GetProfiles(), 2)
	assert.Equal(t, "default", receipt.GetReviewed().GetProfiles()[0].Label)
	assert.Equal(t, []string{secondTab, defaultTab}, receipt.GetReviewed().GetProfiles()[0].AgentIds)
	assert.Equal(t, "ops", receipt.GetReviewed().GetProfiles()[1].Label)
	assert.Equal(t, []string{opsTab}, receipt.GetReviewed().GetProfiles()[1].AgentIds)
	assert.NotContains(t, receipt.String(), "private-")
	aliasReceipt := review(aliasDispatcher, aliasCaller, "alias", "alias")
	require.NotNil(t, aliasReceipt.GetReviewed())
	assert.Equal(t, receipt.GetReviewed().GetInstanceKey(), aliasReceipt.GetReviewed().GetInstanceKey())
	assert.Equal(t, gatewayStale, submit(aliasDispatcher, aliasCaller, receipt.GetReviewed().GetReviewId()))
	assert.Equal(t, gatewayStale, submit(dispatcher, caller, aliasReceipt.GetReviewed().GetReviewId()))
	assert.Zero(t, op.submitCalls)
	assert.Zero(t, aliasOp.submitCalls)
	differentChannel := caller
	differentChannel.ChannelLifetime = channel.NewChannelLifetime(ctx)
	assert.Equal(t, gatewayStale, submit(dispatcher, differentChannel, receipt.GetReviewed().GetReviewId()))
	assert.Zero(t, op.submitCalls)
	require.Equal(t, gatewayReady, submit(dispatcher, caller, receipt.GetReviewed().GetReviewId()))
	assert.Equal(t, 1, op.submitCalls)
	assert.Equal(t, 1, op.restarts)
	assert.Zero(t, aliasOp.restarts)
}

func TestHermesGatewaySerializesAdmissionWithOwnerChange(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	op := &testGatewayOperator{}
	reg, ok := testRegistry.Registration(gatewayProvider)
	require.True(t, ok)
	reg.SharedGateway = op
	registry, err := agent.NewRegistry(reg)
	require.NoError(t, err)
	svc, dispatcher, _ := setupTestService(t, withRegistry(registry), withClock(clock))
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	request := func(method string, input proto.Message) *leapmuxv1.InnerRpcRequest {
		t.Helper()
		payload, err := proto.Marshal(input)
		require.NoError(t, err)
		return &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}
	}
	w := newTestWriter()
	review := request(leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure, &leapmuxv1.ReviewHermesGatewayRestartRequest{WorkerShortcut: true})
	dispatchTestRequest(dispatcher, t.Context(), caller, review, w)
	receipt := decodeQueueResponse(t, w, &leapmuxv1.ReviewHermesGatewayRestartResponse{})
	require.NotNil(t, receipt.GetReviewed())

	traps := make(chan *quartz.Trap, 1)
	op.beforeAdmission = func() { traps <- clock.Trap().Now() }
	restart := request(leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure, &leapmuxv1.RestartHermesGatewayRequest{ReviewId: receipt.GetReviewed().GetReviewId()})
	done := make(chan *testResponseWriter, 1)
	go func() {
		w := newTestWriter()
		dispatchTestRequest(dispatcher, t.Context(), caller, restart, w)
		done <- w
	}()

	trap := testutil.Receive(t, traps, "restart admission")
	defer trap.Close()
	pause := trap.MustWait(t.Context())
	replacement := userid.MustNew("replacement")
	ownerCanChange := svc.ownerChangeMu.TryLock()
	if ownerCanChange {
		svc.ownerChangeMu.Unlock()
		svc.SetRegisteredBy(replacement)
	}
	assert.False(t, ownerCanChange, "the registered owner must remain stable through admission")

	ownerUpdated := make(chan struct{})
	go func() {
		svc.SetRegisteredBy(replacement)
		close(ownerUpdated)
	}()
	pause.MustRelease(t.Context())
	assert.Equal(t, gatewayReady, decodeQueueResponse(t, testutil.Receive(t, done, "gateway restart response"), &leapmuxv1.RestartHermesGatewayResponse{}).Outcome)
	testutil.Receive(t, ownerUpdated, "owner change")
	assert.Equal(t, replacement, svc.RegisteredBy())
	assert.Equal(t, 1, op.restarts)
}
