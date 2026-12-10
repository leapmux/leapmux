package service

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// startedClose is one CloseTab request that a test dispatched on its own
// goroutine. The dispatch runs apart from the test because a handler can
// block, and DispatchWith is synchronous.
type startedClose struct {
	request *leapmuxv1.CloseTabRequest
	writer  *testResponseWriter
	done    chan struct{}
}

// startClose dispatches CloseTab for a close that the test expects the Worker
// to accept, and returns at once. A test passes t.Context() unless it cancels
// the request itself.
func startClose(t *testing.T, d testRPCDispatcher, ctx context.Context, req *leapmuxv1.CloseTabRequest) *startedClose {
	t.Helper()
	return startCloseAs(t, d, ctx, channel.LocalAgentCaller(userid.MustNew("user-1")), req)
}

// startCloseAs is startClose with an explicit caller. A request without a
// close_id gets a new one, on a copy, so that a test can send one request
// twice and wait for each close's own outcome.
func startCloseAs(t *testing.T, d testRPCDispatcher, ctx context.Context, caller channel.Caller, req *leapmuxv1.CloseTabRequest) *startedClose {
	t.Helper()
	if req.GetCloseId() == "" {
		req = proto.CloneOf(req)
		req.CloseId = uuid.NewString()
	}
	payload, err := proto.Marshal(req)
	require.NoError(t, err)
	started := &startedClose{request: req, writer: newTestWriter(), done: make(chan struct{})}
	go func() {
		defer close(started.done)
		dispatchTestRequest(d, ctx, caller, &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerTabServiceCloseTabProcedure, Payload: payload}, started.writer)
	}()
	return started
}

// reply waits until the dispatch returns, then requires that the Worker
// accepted the request with exactly one response.
func (c *startedClose) reply(t *testing.T) {
	t.Helper()
	select {
	case <-c.done:
	case <-testutil.DeadlineContext(t).Done():
		require.FailNow(t, "the CloseTab dispatch did not return")
	}
	require.Empty(t, c.writer.rejections())
	require.Len(t, c.writer.responsesSnapshot(), 1)
}

// wait returns the outcome of the close, which the Worker reports under the
// request's close_id.
func (c *startedClose) wait(t *testing.T, svc *Service) *leapmuxv1.TabCloseOutcome {
	t.Helper()
	c.reply(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	outcome, err := svc.closeOutcomes.wait(ctx, c.request.GetCloseId())
	require.NoError(t, err, "the Worker did not report the outcome of the close")
	return outcome
}

// finished reports whether the close already has its outcome.
func (c *startedClose) finished(svc *Service) bool {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := svc.closeOutcomes.wait(ctx, c.request.GetCloseId())
	return err == nil
}

// closeTabAndWait closes one tab through the real CloseTab RPC and returns the
// outcome of the close.
func closeTabAndWait(t *testing.T, svc *Service, d testRPCDispatcher, req *leapmuxv1.CloseTabRequest) *leapmuxv1.TabCloseOutcome {
	t.Helper()
	return startClose(t, d, t.Context(), req).wait(t, svc)
}

// holdAgentRetirement holds every agent close in beforeAgentRetirementFn until
// the test calls the returned release, or the test ends. entered closes when
// the first close reaches the hook.
func holdAgentRetirement(t *testing.T, svc *Service) (entered <-chan struct{}, release func()) {
	t.Helper()
	reached := make(chan struct{})
	reachedOnce := sync.OnceFunc(func() { close(reached) })
	gate := make(chan struct{})
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	svc.beforeAgentRetirementFn = func(string) {
		reachedOnce()
		<-gate
	}
	return reached, release
}

func awaitSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-testutil.DeadlineContext(t).Done():
		require.FailNow(t, what)
	}
}

func TestCloseTabRepliesBeforeTheStop(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const agentID = "agent-replies-first"
	seedAgent(t, svc, agentID)
	entered, release := holdAgentRetirement(t, svc)

	started := startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID)})
	awaitSignal(t, entered, "the close did not reach the retirement hook")
	started.reply(t)

	release()
	result := started.wait(t, svc)
	assert.Equal(t, teardownConfirmed, result.GetTeardownState(), result.GetFailureMessage())
}

func TestCloseTabSurvivesACallerCancellation(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const agentID = "agent-caller-leaves"
	seedAgent(t, svc, agentID)
	entered, release := holdAgentRetirement(t, svc)

	ctx, cancel := context.WithCancel(t.Context())
	started := startClose(t, d, ctx, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID)})
	awaitSignal(t, entered, "the close did not reach the retirement hook")
	cancel()
	release()

	result := started.wait(t, svc)
	assert.Equal(t, teardownConfirmed, result.GetTeardownState(), "%s: %s", result.GetFailureMessage(), result.GetFailureDetail())
	agent, err := svc.Queries.GetAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	assert.True(t, agent.ClosedAt.Valid, "the close retires the agent row")
	creation, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: agentID})
	require.NoError(t, err)
	assert.False(t, creation.TeardownPending, "the close finishes its teardown")
}

func TestCloseTabConfirmsAJoinLongerThanTheAttempt(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, d, _ := setupTestService(t, withClock(clock))
	const terminalID = "terminal-slow-join"
	seedTerminal(t, svc, terminalID)
	registry := &svc.TerminalStartup.startupCore
	startCtx, stopStart := context.WithCancel(t.Context())
	defer stopStart()
	entry := registry.begin(terminalID, stopStart)
	require.NotNil(t, entry)
	finish := sync.OnceFunc(func() { registry.finishEntry(entry) })
	t.Cleanup(finish)

	started := startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent(terminalID)})
	// The close's stop cancels the held startup. The stop runs after the
	// identity read, the proof, and the reservation.
	awaitSignal(t, startCtx.Done(), "the close did not stop the held startup")
	ctx := testutil.DeadlineContext(t)
	clock.Advance(svc.creationAttemptTimeout()).MustWait(ctx)
	clock.Advance(time.Second).MustWait(ctx)
	finish()

	result := started.wait(t, svc)
	assert.Equal(t, teardownConfirmed, result.GetTeardownState(), "%s: %s", result.GetFailureMessage(), result.GetFailureDetail())
}

func TestCloseTabReportsPendingPastTheBudget(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, d, _ := setupTestService(t, withClock(clock))
	const terminalID = "terminal-past-budget"
	seedTerminal(t, svc, terminalID)
	registry := &svc.TerminalStartup.startupCore
	_, stopStart := context.WithCancel(t.Context())
	defer stopStart()
	entry := registry.begin(terminalID, stopStart)
	require.NotNil(t, entry)
	t.Cleanup(func() { registry.finishEntry(entry) })
	budget := clock.Trap().AfterFunc(closeBudgetTimerTag)
	defer budget.Close()
	ctx := testutil.DeadlineContext(t)

	closing := startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent(terminalID)})
	// The budget starts right after the reservation, before any advance.
	budget.MustWait(ctx).MustRelease(ctx)
	for elapsed := time.Duration(0); elapsed < contracts.TabCloseBudget; {
		step, advanced := clock.AdvanceNext()
		advanced.MustWait(ctx)
		elapsed += step
	}

	outcome := closing.wait(t, svc)
	assert.Equal(t, teardownPending, outcome.GetTeardownState())
	assert.Equal(t, "The Worker is still stopping the tab", outcome.GetFailureMessage())
	assert.False(t, svc.tabsClosing("user-1", []*leapmuxv1.TabIdent{terminalTabIdent(terminalID)}))
}

func TestCloseTabSecondRequestMeetsTheRunningTeardown(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const agentID = "agent-closed-twice"
	seedAgent(t, svc, agentID)
	var hooks atomic.Int32
	reached := make(chan struct{})
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	svc.beforeAgentRetirementFn = func(string) {
		if hooks.Add(1) == 1 {
			close(reached)
		}
		<-gate
	}

	first := startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID), CloseId: "first-close"})
	awaitSignal(t, reached, "the first close did not reach the retirement hook")
	second := startClose(t, d, t.Context(), &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID), CloseId: "second-close"})
	first.reply(t)
	second.reply(t)
	secondOutcome := second.wait(t, svc)
	assert.Equal(t, teardownPending, secondOutcome.GetTeardownState())
	assert.Equal(t, "The Worker is still closing this tab", secondOutcome.GetFailureMessage())

	release()
	assert.Equal(t, teardownConfirmed, first.wait(t, svc).GetTeardownState())
	assert.EqualValues(t, 1, hooks.Load(), "one teardown runs")
}

func TestCloseTabAtShutdownRecordsAPendingOutcome(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const agentID = "agent-at-shutdown"
	seedAgent(t, svc, agentID)
	svc.shuttingDown.Store(true)

	outcome := closeTabAndWait(t, svc, d, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID)})

	assert.Equal(t, teardownPending, outcome.GetTeardownState())
	assert.Equal(t, "the Worker is shutting down", outcome.GetFailureMessage())
}

func TestRunTabClosePanicReportsAnOutcome(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	const agentID = "agent-close-panics"
	seedAgent(t, svc, agentID)
	svc.beforeAgentRetirementFn = func(string) { panic("the retirement hook failed") }

	outcome := closeTabAndWait(t, svc, d, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID)})

	assert.Equal(t, teardownFailed, outcome.GetTeardownState())
	assert.Equal(t, "The Worker could not finish closing the tab", outcome.GetFailureMessage())
	assert.False(t, svc.tabsClosing("user-1", []*leapmuxv1.TabIdent{agentTabIdent(agentID)}))
	awaitSignal(t, svc.Cleanup.DoneChan(), "the background close did not release its cleanup count")
}

func TestCloseTabValidatesTheCloseID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		closeID  string
		accepted bool
	}{
		{name: "empty", closeID: "", accepted: true},
		{name: "64 allowed characters", closeID: strings.Repeat("aZ9_-", 12) + "abcd", accepted: true},
		{name: "65 characters", closeID: strings.Repeat("a", 65)},
		{name: "a space", closeID: "a b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, d, _ := setupTestService(t)
			agentID := "agent-" + strings.ReplaceAll(tc.name, " ", "-")
			seedAgent(t, svc, agentID)
			request := &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID), CloseId: tc.closeID}
			if !tc.accepted {
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, request, w)
				require.Len(t, w.rejections(), 1)
				assert.Equal(t, codeInvalidArgument, w.rejections()[0].code)
				assert.Equal(t, "close_id must have 1 to 64 letters, digits, '_' or '-'", w.rejections()[0].message)
				row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
				require.NoError(t, err)
				assert.False(t, row.ClosedAt.Valid, "a refused close leaves the tab open")
				return
			}
			if tc.closeID != "" {
				assert.Equal(t, teardownConfirmed, closeTabAndWait(t, svc, d, request).GetTeardownState())
				return
			}
			// A request without a close_id closes the tab and keeps no outcome.
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, request, w)
			require.Empty(t, w.rejections())
			awaitSignal(t, svc.Cleanup.DoneChan(), "the background close did not end")
			row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
			require.NoError(t, err)
			assert.True(t, row.ClosedAt.Valid, "the close runs without a close_id")
			assert.Empty(t, svc.closeOutcomes.replay(userid.MustNew("user-1")))
		})
	}
}

func TestCloseTabBehindAReconcilerProbeStillRemoves(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "probe-then-remove")
	tab := agentTabIdent(fx.tabID)
	probing := make(chan struct{})
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	probed := make(chan retirementDisposition, 1)
	go func() {
		_, disposition := fx.svc.closeRetiredTabIf(context.Background(), "user-1", tab, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP}, func() bool {
			close(probing)
			<-gate
			return false
		}, requireHubRetirement)
		probed <- disposition
	}()
	awaitSignal(t, probing, "the reconciler probe did not reach its check")

	// The handler waits for the creation lock that the probe holds. The gate
	// opens only once the close waits there, so the close meets a running
	// probe instead of arriving after it.
	closing := startClose(t, fx.d, t.Context(), &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
	key := creationKey{owner: "user-1", tabID: fx.tabID}
	require.Eventually(t, func() bool {
		fx.svc.creations.mu.Lock()
		defer fx.svc.creations.mu.Unlock()
		entry := fx.svc.creations.locks[key]
		return entry != nil && entry.users == 2
	}, 30*time.Second, time.Millisecond, "the close must wait for the creation lock that the probe holds")
	release()
	outcome := closing.wait(t, fx.svc)

	assert.Equal(t, retirementDeferred, <-probed)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval(), "%s: %s", outcome.GetFailureMessage(), outcome.GetFailureDetail())
	replayed := fx.svc.closeOutcomes.replay(userid.MustNew("user-1"))
	require.Len(t, replayed, 1, "the probe reports no outcome")
	assert.Equal(t, closing.request.GetCloseId(), replayed[0].GetTabCloseFinished().GetCloseId())
}
