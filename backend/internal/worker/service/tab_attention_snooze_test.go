package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	attentionCompleted = leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED
	agentTabType       = leapmuxv1.TabType_TAB_TYPE_AGENT
	terminalTabType    = leapmuxv1.TabType_TAB_TYPE_TERMINAL
)

type snoozeFixture struct {
	t     *testing.T
	svc   *Service
	d     *testServiceDispatcher
	clock *quartz.Mock
	rec   *privateEventRecorder
}

func newSnoozeFixture(t *testing.T, opts ...setupOption) *snoozeFixture {
	t.Helper()
	return newSnoozeFixtureAt(t, time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC), opts...)
}

func newSnoozeFixtureAt(t *testing.T, start time.Time, opts ...setupOption) *snoozeFixture {
	t.Helper()
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	clock.Set(start).MustWait(t.Context())
	svc, d, _ := setupTestService(t, append([]setupOption{withClock(clock)}, opts...)...)
	return &snoozeFixture{
		t: t, svc: svc, d: d, clock: clock,
		rec: startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION),
	}
}

func (f *snoozeFixture) event(tabType leapmuxv1.TabType, id string) {
	f.t.Helper()
	f.svc.RecordTabAttention(f.t.Context(), tabType, id, attentionCompleted, nil)
}

func (f *snoozeFixture) snooze(tab *leapmuxv1.TabIdent, throughSeq uint64, delay time.Duration) *leapmuxv1.TabAttentionState {
	f.t.Helper()
	w := newTestWriter()
	dispatch(f.d, leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure, &leapmuxv1.SnoozeTabAttentionRequest{
		Tab: tab, ThroughSeq: throughSeq, SnoozedUntilMs: f.clock.Now().Add(delay).UnixMilli(),
	}, w)
	return decodeResponse(f.t, w, &leapmuxv1.SnoozeTabAttentionResponse{}).GetState()
}

// stored returns the deadline that the database holds, or nil.
func (f *snoozeFixture) stored(tabType leapmuxv1.TabType, id string) *time.Time {
	f.t.Helper()
	row, err := f.svc.Queries.GetTabAttention(f.t.Context(), db.GetTabAttentionParams{TabID: id, TabType: tabType})
	require.NoError(f.t, err)
	if !row.SnoozedUntil.Valid {
		return nil
	}
	return &row.SnoozedUntil.Time
}

// published returns the last state of a tab that a client received.
func (f *snoozeFixture) published(id string) *leapmuxv1.TabAttentionState {
	var last *leapmuxv1.TabAttentionState
	for _, event := range f.rec.snapshot() {
		if state := event.GetStateUpdate().GetTabAttention(); state.GetTab().GetTabId() == id {
			last = state
		}
	}
	return last
}

func (f *snoozeFixture) advance(d time.Duration) {
	f.t.Helper()
	// The timer reads the wall clock again each minute, and an advance stops at each timer.
	for d > 0 {
		step := min(d, snoozeRecheckInterval)
		f.clock.Advance(step).MustWait(f.t.Context())
		d -= step
	}
}

func TestSnoozeTabAttention_HidesAnEntryUntilItsDeadline(t *testing.T) {
	t.Parallel()
	f := newSnoozeFixture(t)
	seedAgent(t, f.svc, "agent-1")
	seedTerminal(t, f.svc, "term-1")
	f.event(agentTabType, "agent-1")
	f.event(terminalTabType, "term-1")

	state := f.snooze(agentTabIdent("agent-1"), 1, 30*time.Minute)
	deadline := f.clock.Now().Add(30 * time.Minute)
	assert.Equal(t, deadline.UnixMilli(), state.GetSnoozedUntilMs())
	require.Eventually(t, func() bool { return f.published("agent-1").GetSnoozedUntilMs() == deadline.UnixMilli() }, time.Second*5, time.Millisecond)
	// The later snooze of another tab keeps the earlier deadline.
	f.snooze(terminalTabIdent("term-1"), 1, 2*time.Hour)

	f.advance(29 * time.Minute)
	require.NotNil(t, f.stored(agentTabType, "agent-1"))
	assert.True(t, deadline.Equal(*f.stored(agentTabType, "agent-1")))

	f.advance(time.Minute)
	assert.Nil(t, f.stored(agentTabType, "agent-1"))
	require.Eventually(t, func() bool { return f.published("agent-1").SnoozedUntilMs == nil }, time.Second*5, time.Millisecond)
	back := f.published("agent-1")
	assert.Equal(t, uint64(1), back.GetAttentionSeq())
	assert.Equal(t, uint64(0), back.GetAckSeq(), "the end of a snooze is no acknowledgement")
	assert.NotNil(t, f.stored(terminalTabType, "term-1"))

	f.advance(90 * time.Minute)
	assert.Nil(t, f.stored(terminalTabType, "term-1"))
}

func TestSnoozeTabAttention_ASecondSnoozeMovesTheDeadline(t *testing.T) {
	t.Parallel()
	f := newSnoozeFixture(t)
	seedAgent(t, f.svc, "agent-1")
	f.event(agentTabType, "agent-1")
	f.snooze(agentTabIdent("agent-1"), 1, 2*time.Hour)
	f.snooze(agentTabIdent("agent-1"), 1, 10*time.Minute)
	f.advance(10 * time.Minute)
	assert.Nil(t, f.stored(agentTabType, "agent-1"))

	f.snooze(agentTabIdent("agent-1"), 1, 10*time.Minute)
	f.snooze(agentTabIdent("agent-1"), 1, 2*time.Hour)
	f.advance(10 * time.Minute)
	assert.NotNil(t, f.stored(agentTabType, "agent-1"), "the old deadline must not end the new snooze")
}

func TestSnoozeTabAttention_ANewEventAndAnAcknowledgementEndIt(t *testing.T) {
	t.Parallel()
	f := newSnoozeFixture(t)
	seedAgent(t, f.svc, "agent-1")
	f.event(agentTabType, "agent-1")
	f.snooze(agentTabIdent("agent-1"), 1, time.Hour)

	f.event(agentTabType, "agent-1")
	assert.Nil(t, f.stored(agentTabType, "agent-1"))
	require.Eventually(t, func() bool { return f.published("agent-1").GetAttentionSeq() == 2 }, time.Second*5, time.Millisecond)
	assert.Nil(t, f.published("agent-1").SnoozedUntilMs)

	// The caller did not see the second event, so nothing changes and no client receives a state.
	before := len(f.rec.snapshot())
	state := f.snooze(agentTabIdent("agent-1"), 1, time.Hour)
	assert.Equal(t, uint64(2), state.GetAttentionSeq())
	assert.Nil(t, state.SnoozedUntilMs)
	assert.Nil(t, f.stored(agentTabType, "agent-1"))

	f.snooze(agentTabIdent("agent-1"), 2, time.Hour)
	require.Eventually(t, func() bool { return f.published("agent-1").GetSnoozedUntilMs() != 0 }, time.Second*5, time.Millisecond)
	assert.Len(t, f.rec.snapshot(), before+1, "the refused snooze must publish nothing")
	w := newTestWriter()
	dispatch(f.d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab: agentTabIdent("agent-1"), ThroughSeq: 2,
	}, w)
	assert.Nil(t, decodeResponse(t, w, &leapmuxv1.AckTabAttentionResponse{}).GetState().SnoozedUntilMs)
	assert.Nil(t, f.stored(agentTabType, "agent-1"))
}

// snoozeAs snoozes agent-1 through its present event for one hour, as caller.
func (f *snoozeFixture) snoozeAs(caller channel.Caller) {
	f.t.Helper()
	require.Empty(f.t, callAs(f.t, f.d, caller, leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure, &leapmuxv1.SnoozeTabAttentionRequest{
		Tab: agentTabIdent("agent-1"), ThroughSeq: f.row().GetAttentionSeq(), SnoozedUntilMs: f.clock.Now().Add(time.Hour).UnixMilli(),
	}))
}

// row returns the state of agent-1 as a client reads it.
func (f *snoozeFixture) row() *leapmuxv1.TabAttentionState {
	f.t.Helper()
	w := newTestWriter()
	dispatch(f.d, leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure, &leapmuxv1.ListTabAttentionRequest{TabIds: []string{"agent-1"}}, w)
	items := decodeResponse(f.t, w, &leapmuxv1.ListTabAttentionResponse{}).GetItems()
	require.Len(f.t, items, 1)
	return items[0]
}

func TestSnoozeTabAttention_SaysWhetherAnAgentSetIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caller channel.Caller
		want   bool
	}{
		"the agent of the tab":            {agentTabCaller("agent-1"), true},
		"another agent":                   {agentTabCaller("agent-2"), true},
		"an agent on another machine":     {relayedCaller("agent-on-A", claudeAgent("agent-on-A")), true},
		"a terminal that an agent opened": {tabCaller("terminal", claudeAgent("agent-1")), true},
		"the app":                         {userCaller(), false},
		"a terminal of the user":          {tabCaller("terminal-of-user"), false},
		"a terminal of the user far away": {relayedCaller("terminal-on-A"), false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSnoozeFixture(t)
			seedAgent(t, f.svc, "agent-1")
			f.event(agentTabType, "agent-1")
			f.snoozeAs(tc.caller)
			assert.NotNil(t, f.row().SnoozedUntilMs)
			assert.Equal(t, tc.want, f.row().GetSnoozedByAgent())
			require.Eventually(t, func() bool { return f.published("agent-1").GetSnoozedUntilMs() != 0 }, 5*time.Second, time.Millisecond)
			assert.Equal(t, tc.want, f.published("agent-1").GetSnoozedByAgent())

			// The newest snooze counts. A snooze that changes nothing leaves the one of somebody else.
			f.snoozeAs(userCaller())
			assert.False(t, f.row().GetSnoozedByAgent())
			f.snoozeAs(agentTabCaller("agent-1"))
			assert.True(t, f.row().GetSnoozedByAgent())
			f.event(agentTabType, "agent-1")
			f.snoozeAs(userCaller())
			require.Empty(t, callAs(t, f.d, agentTabCaller("agent-1"), leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure, &leapmuxv1.SnoozeTabAttentionRequest{
				Tab: agentTabIdent("agent-1"), ThroughSeq: 1, SnoozedUntilMs: f.clock.Now().Add(time.Hour).UnixMilli(),
			}))
			assert.NotNil(t, f.row().SnoozedUntilMs)
			assert.False(t, f.row().GetSnoozedByAgent())
		})
	}
}

// Each way out of a snooze also forgets who set it. The database refuses the one without the other.
func TestSnoozeTabAttention_EachEndForgetsTheAgent(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*snoozeFixture){
		"a new event": func(f *snoozeFixture) { f.event(agentTabType, "agent-1") },
		"an acknowledgement": func(f *snoozeFixture) {
			require.Empty(f.t, callAs(f.t, f.d, userCaller(), leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{Tab: agentTabIdent("agent-1"), ThroughSeq: 1}))
		},
		"the last prompt is answered": func(f *snoozeFixture) { f.svc.reconcileInputTabAttention(f.t.Context(), "agent-1", false) },
		"its time":                    func(f *snoozeFixture) { f.advance(time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSnoozeFixture(t)
			seedAgent(t, f.svc, "agent-1")
			f.svc.RecordTabAttention(t.Context(), agentTabType, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT, nil)
			f.snoozeAs(agentTabCaller("agent-1"))
			require.True(t, f.row().GetSnoozedByAgent())
			require.Eventually(t, func() bool { return f.published("agent-1").GetSnoozedByAgent() }, 5*time.Second, time.Millisecond)

			end(f)
			assert.Nil(t, f.row().SnoozedUntilMs)
			assert.False(t, f.row().GetSnoozedByAgent())
			require.Eventually(t, func() bool { return f.published("agent-1").SnoozedUntilMs == nil }, 5*time.Second, time.Millisecond)
			assert.False(t, f.published("agent-1").GetSnoozedByAgent())
			_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE tab_attention SET snoozed_by_agent = TRUE`)
			assert.Error(t, err)
		})
	}
}

func TestSnoozeTabAttention_WithoutAnEntryChangesNothing(t *testing.T) {
	t.Parallel()
	f := newSnoozeFixture(t)
	seedAgent(t, f.svc, "agent-1")
	state := f.snooze(agentTabIdent("agent-1"), 5, time.Hour)
	assert.Equal(t, "agent-1", state.GetTab().GetTabId())
	assert.Zero(t, state.GetAttentionSeq())
	assert.Nil(t, state.SnoozedUntilMs)
}

func TestSnoozeTabAttention_EndsAfterARestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	first := newSnoozeFixture(t, withDatabasePath(path))
	seedAgent(t, first.svc, "passed")
	seedAgent(t, first.svc, "later")
	first.event(agentTabType, "passed")
	first.event(agentTabType, "later")
	first.snooze(agentTabIdent("passed"), 1, 10*time.Minute)
	first.snooze(agentTabIdent("later"), 1, 3*time.Hour)
	first.svc.tabSnooze.stop()

	second := newSnoozeFixtureAt(t, first.clock.Now().Add(time.Hour), withDatabasePath(path))
	assert.NotNil(t, second.stored(agentTabType, "passed"), "New must start no timer")
	second.svc.RestoreState()
	// A passed deadline is due at once, so its callback runs beside the test.
	require.Eventually(t, func() bool { return second.stored(agentTabType, "passed") == nil }, 5*time.Second, time.Millisecond)
	assert.NotNil(t, second.stored(agentTabType, "later"))
	// The callback sets the next timer after it cleared the entry. An earlier advance would find no timer.
	second.svc.tabSnooze.running.Wait()
	second.advance(2 * time.Hour)
	assert.Nil(t, second.stored(agentTabType, "later"))
}

func TestSnoozeTabAttention_StopsForGood(t *testing.T) {
	t.Parallel()
	f := newSnoozeFixture(t)
	seedAgent(t, f.svc, "agent-1")
	f.event(agentTabType, "agent-1")
	f.snooze(agentTabIdent("agent-1"), 1, time.Minute)
	f.svc.tabSnooze.stop()
	f.advance(10 * time.Minute)
	assert.NotNil(t, f.stored(agentTabType, "agent-1"))
	// A request that is still in flight must not start the timer again.
	f.snooze(agentTabIdent("agent-1"), 1, time.Minute)
	f.advance(10 * time.Minute)
	assert.NotNil(t, f.stored(agentTabType, "agent-1"))
}

func TestSnoozeTabAttention_RetriesAfterAFailedWriteWithoutALoop(t *testing.T) {
	t.Parallel()
	attempts, broken := 0, true
	f := newSnoozeFixture(t, withQueryRewrite(func(query string) string {
		if !strings.Contains(query, "name: ClearDueTabAttentionSnooze ") {
			return query
		}
		attempts++
		if broken {
			return "UPDATE no_such_table SET x = 1"
		}
		return query
	}))
	seedAgent(t, f.svc, "agent-1")
	f.event(agentTabType, "agent-1")
	f.snooze(agentTabIdent("agent-1"), 1, time.Minute)
	f.advance(time.Minute)
	assert.Equal(t, 1, attempts)
	assert.NotNil(t, f.stored(agentTabType, "agent-1"))
	broken = false
	f.clock.Advance(snoozeRecheckInterval).MustWait(t.Context())
	assert.Equal(t, 2, attempts)
	assert.Nil(t, f.stored(agentTabType, "agent-1"))
}

// The timer lists the due entries first, and a new event can end a snooze before the timer reaches
// its entry. The entry then belongs to the event, so the timer neither changes nor publishes it.
func TestSnoozeTabAttention_LeavesAnEntryThatANewEventTookDuringTheTimer(t *testing.T) {
	t.Parallel()
	var f *snoozeFixture
	raced := false
	f = newSnoozeFixture(t, withQueryRewrite(func(query string) string {
		if strings.Contains(query, "name: ClearDueTabAttentionSnooze ") && !raced {
			raced = true
			_, err := f.svc.DB.ExecContext(context.Background(), `UPDATE tab_attention SET attention_seq = attention_seq + 1, snoozed_until = NULL WHERE tab_id = 'agent-1'`)
			assert.NoError(t, err)
		}
		return query
	}))
	seedAgent(t, f.svc, "agent-1")
	f.event(agentTabType, "agent-1")
	f.snooze(agentTabIdent("agent-1"), 1, time.Minute)
	require.Eventually(t, func() bool { return f.published("agent-1").GetSnoozedUntilMs() != 0 }, 5*time.Second, time.Millisecond)
	before := len(f.rec.snapshot())
	f.advance(time.Minute)
	require.True(t, raced)
	row, err := f.svc.Queries.GetTabAttention(t.Context(), db.GetTabAttentionParams{TabID: "agent-1", TabType: agentTabType})
	require.NoError(t, err)
	assert.EqualValues(t, 2, row.AttentionSeq)
	assert.Len(t, f.rec.snapshot(), before, "the event publishes its own state")
}

func TestSnoozeTabAttention_Validation(t *testing.T) {
	t.Parallel()
	f := newSnoozeFixture(t)
	ctx := context.Background()
	for _, id := range []string{"agent-1", "archived", "closed"} {
		seedAgent(t, f.svc, id)
		f.event(agentTabType, id)
	}
	seedTerminal(t, f.svc, "term-1")
	f.event(terminalTabType, "term-1")
	_, err := f.svc.Queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{WorkspaceArchived: true, ID: "archived"})
	require.NoError(t, err)
	require.NoError(t, closeErr(f.svc.Queries.CloseAgent(ctx, "closed")))

	all := authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_WRITE, leapmuxv1.Scope_SCOPE_TERMINAL_WRITE)
	now := f.clock.Now()
	for _, tc := range []struct {
		name   string
		scopes authscope.ScopeSet
		tab    *leapmuxv1.TabIdent
		seq    uint64
		until  time.Time
		code   int32
	}{
		{"no tab", all, nil, 1, now.Add(time.Hour), codeInvalidArgument},
		{"a file tab", all, fileTabIdent("file"), 1, now.Add(time.Hour), codeInvalidArgument},
		{"no sequence", all, agentTabIdent("agent-1"), 0, now.Add(time.Hour), codeInvalidArgument},
		{"the present time", all, agentTabIdent("agent-1"), 1, now, codeInvalidArgument},
		{"a time in the past", all, agentTabIdent("agent-1"), 1, now.Add(-time.Minute), codeInvalidArgument},
		{"8 days ahead", all, agentTabIdent("agent-1"), 1, now.Add(8 * 24 * time.Hour), codeInvalidArgument},
		{"one millisecond above 7 days", all, agentTabIdent("agent-1"), 1, now.Add(maxTabSnooze + time.Millisecond), codeInvalidArgument},
		{"no agent:write", authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_TERMINAL_WRITE), agentTabIdent("agent-1"), 1, now.Add(time.Hour), codePermissionDenied},
		{"no terminal:write", authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_WRITE), terminalTabIdent("term-1"), 1, now.Add(time.Hour), codePermissionDenied},
		{"an archived tab", all, agentTabIdent("archived"), 1, now.Add(time.Hour), codeFailedPrecondition},
		{"a closed tab", all, agentTabIdent("closed"), 1, now.Add(time.Hour), codeNotFound},
		{"an unknown tab", all, terminalTabIdent("unknown"), 1, now.Add(time.Hour), codeNotFound},
	} {
		w := newTestWriter()
		dispatchScoped(f.d, tc.scopes, leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure, &leapmuxv1.SnoozeTabAttentionRequest{
			Tab: tc.tab, ThroughSeq: tc.seq, SnoozedUntilMs: tc.until.UnixMilli(),
		}, w)
		require.Len(t, w.rejections(), 1, tc.name)
		assert.Equal(t, tc.code, w.rejections()[0].code, tc.name)
	}
	assert.Nil(t, f.stored(agentTabType, "agent-1"))
	assert.NotNil(t, f.snooze(agentTabIdent("agent-1"), 1, maxTabSnooze).SnoozedUntilMs, "7 days is allowed")
}
