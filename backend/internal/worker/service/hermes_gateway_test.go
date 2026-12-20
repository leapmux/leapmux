package service

import (
	"context"
	"testing"
	"time"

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

type gatewayTestViewer struct{ agenttest.IdleAgent }

func (gatewayTestViewer) GatewayBinding() (agent.GatewayBinding, bool) {
	return agent.GatewayBinding{InstanceID: fixtureInstance, ProfileID: "private-path"}, true
}

type testGatewayOperator struct {
	reviews, restarts             int
	shared                        bool
	beforeReview, beforeAdmission func()
	afterAdmission                func(context.Context)
}

func (o *testGatewayOperator) Review(context.Context, agent.Options) (agent.GatewayReview, error) {
	o.reviews++
	if o.beforeReview != nil {
		o.beforeReview()
	}
	return agent.GatewayReview{InstanceKey: fixtureInstance, SharedCleanup: o.shared, Service: leapmuxv1.GatewayRestartService_GATEWAY_RESTART_SERVICE_SYSTEMD_USER, Profiles: []agent.GatewayProfile{{Label: "default", ProfileID: "private-path"}}}, nil
}
func (o *testGatewayOperator) Restart(ctx context.Context, _ agent.Options, review agent.GatewayReview, admit func() error) error {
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
	first := get()
	require.NotEmpty(t, first.ReviewId)
	assert.True(t, first.HasSharedCleanup)
	assert.Empty(t, first.Profiles[0].AgentIds)
	assert.NotContains(t, first.String(), "private-path")
	assert.Equal(t, gatewayStale, submit(other, first.ReviewId))
	assert.Zero(t, op.restarts)
	assert.Equal(t, gatewayReady, submit(caller, first.ReviewId))
	assert.Equal(t, gatewayStale, submit(caller, first.ReviewId))
	expired := get()
	clock.Advance(60 * time.Second).MustWait(t.Context())
	assert.Equal(t, gatewayStale, submit(caller, expired.ReviewId))
	changed := get()
	op.shared = false
	assert.Equal(t, gatewayStale, submit(caller, changed.ReviewId))
	review = &leapmuxv1.ReviewHermesGatewayRestartRequest{CandidateAgentIds: []string{"v", "other"}, OriginAgentId: "v"}
	require.Equal(t, gatewayUnmatched, get().Outcome)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "v", WorkingDir: t.TempDir(), AgentProvider: provider}))
	svc.Agents.PutAgentForTest("v", gatewayTestViewer{})
	bound := get()
	require.Equal(t, gatewayReviewed, bound.Outcome)
	assert.Equal(t, []string{"v"}, bound.Profiles[0].AgentIds)
	svc.Agents.PutAgentForTest("v", gatewayTestViewer{})
	assert.Equal(t, gatewayStale, submit(caller, bound.ReviewId))
	assert.Equal(t, 1, op.restarts)
	assert.Equal(t, gatewayReady, submit(caller, get().ReviewId))
	require.Equal(t, 2, op.restarts)

	replace := func() { svc.Agents.PutAgentForTest("v", gatewayTestViewer{}) }
	op.beforeReview = replace
	stale := get()
	assert.Equal(t, gatewayStale, stale.Outcome)
	assert.Empty(t, stale.ReviewId)
	op.beforeReview = nil
	op.beforeAdmission = replace
	assert.Equal(t, gatewayStale, submit(caller, get().ReviewId))
	owner := svc.RegisteredBy()
	op.beforeAdmission = func() { svc.SetRegisteredBy(userid.MustNew("replacement")) }
	assert.Equal(t, gatewayStale, submit(caller, get().ReviewId))
	svc.SetRegisteredBy(owner)
	op.beforeAdmission = func() { clock.Advance(time.Minute).MustWait(t.Context()) }
	assert.Equal(t, gatewayStale, submit(caller, get().ReviewId))
	op.beforeAdmission = nil
	assert.Equal(t, 2, op.restarts)

	recent := get()
	clock.Advance(time.Minute - time.Nanosecond).MustWait(t.Context())
	op.beforeAdmission = func() {
		assert.Equal(t, gatewayBusy, get().Outcome)
		assert.Equal(t, gatewayBusy, submit(caller, recent.ReviewId))
	}
	require.Equal(t, gatewayReady, submit(caller, recent.ReviewId))
	op.beforeAdmission = nil

	lifetime, cancel := context.WithCancel(t.Context())
	caller.ChannelLifetime = channel.NewChannelLifetime(lifetime)
	op.beforeAdmission = cancel
	assert.Equal(t, gatewayStale, submit(caller, get().ReviewId))
	assert.Equal(t, 3, op.restarts)
	op.beforeAdmission = nil
	lifetime, cancel = context.WithCancel(t.Context())
	caller.ChannelLifetime = channel.NewChannelLifetime(lifetime)
	op.afterAdmission = func(ctx context.Context) {
		cancel()
		assert.NoError(t, ctx.Err(), "the Worker owns verification after delivery")
	}
	assert.Equal(t, gatewayReady, submit(caller, get().ReviewId))
	assert.Equal(t, 4, op.restarts)

	caller = other
	ctx, _, finish, refusal := svc.gatewayOperation(caller, "")
	require.Zero(t, refusal)
	defer finish()
	svc.Shutdown()
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
	assert.False(t, svc.gatewayOwner(caller))
}
