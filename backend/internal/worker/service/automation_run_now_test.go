package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

func (f *eventsFixture) runNow(t *testing.T, caller channel.Caller, requestID, text string) *db.AutomationRun {
	t.Helper()
	run, err := f.engine().RunNow(t.Context(), caller, "automation", requestID, text)
	require.NoError(t, err)
	return run
}

// The user, a script in a terminal, and an agent start a run in the same way, also while the Automation is paused. Nobody
// asks the condition.
func TestRunNow_StartsARun(t *testing.T) {
	t.Parallel()
	for name, caller := range map[string]channel.Caller{
		"the user": userCaller(), "a script": tabCaller("terminal-of-user"), "an agent": agentTabCaller("ordinary"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, withCondition(scratchSpec(checkEvent("check", 5*time.Minute))))
			seedAgentOpenedBy(t, f.svc, "ordinary")
			f.conditionGives(1, "")
			f.pauseByUser(t)
			run := f.runNow(t, caller, "request-1", "Look at @the timeouts.")
			assert.Equal(t, "request-1", run.ID)
			assert.Equal(t, runNowTitle, run.Title)
			assert.Equal(t, "Look at @the timeouts.", run.CauseText)
			assert.Empty(t, run.EventID)
			assert.Empty(t, run.CausedBy)
			assert.False(t, run.ExitCode.Valid || run.PlannedAt.Valid)
			started := f.works(t)
			assert.Contains(t, f.texts()[0], `"event":"Run Now","time":"2026-12-28T08:00:00Z","text":"Look at \u0040the timeouts."`)
			assert.Empty(t, requireAgentRow(t, f.svc, started.AgentID).OpenedByAgents)
			assert.False(t, started.UserInputAt.Valid, "the text is data, and no input of the user")
			assert.Empty(t, f.ran())
		})
	}
}

// Each refusal of the table of Run Now. Nothing is stored.
func TestRunNow_Refusals(t *testing.T) {
	t.Parallel()
	seeds := func(eventID, set string) func(*testing.T, *eventsFixture) {
		return func(t *testing.T, f *eventsFixture) { f.seedRun(t, "older", eventID, set) }
	}
	exec := func(statement string) func(*testing.T, *eventsFixture) {
		return func(t *testing.T, f *eventsFixture) { f.exec(t, statement) }
	}
	for name, tc := range map[string]struct {
		before    func(*testing.T, *eventsFixture)
		shared    bool
		requestID string
		text      string
		want      error
		message   string
	}{
		"a run by hand works, without a text":  {before: seeds("", runWorks), want: errRunByHandWorks},
		"a run by hand works, and only spaces": {before: seeds("", runWorks), text: " \n", want: errRunByHandWorks},
		"a run by hand opens its tab":          {before: seeds("", runStarts), text: "Look.", want: errRunByHandOpens},
		"another run works in the same folder": {before: seeds("check", runWorks), shared: true, text: "Look.", want: errFolderInUse},
		"the Worker is offline":                {before: func(_ *testing.T, f *eventsFixture) { f.connects(false) }, want: errAutomationsOffline},
		"it does not exist":                    {before: exec(`DELETE FROM automations`), want: errAutomationGone},
		"it was deleted":                       {before: exec(`UPDATE automations SET workspace_state = 4`), want: errAutomationGone},
		"the user deletes it":                  {before: exec(`UPDATE automations SET workspace_state = 3`), want: errAutomationGone},
		"it belongs to another owner":          {before: exec(`UPDATE automations SET owner_user_id = 'user-2'`), want: errAutomationGone},
		"its workspace does not exist yet":     {before: exec(`UPDATE automations SET workspace_state = 1`), want: errNoWorkspaceYet},
		"no request ID":                        {requestID: "none", want: errRequestID},
		"a request ID with a path":             {requestID: "../x", want: errRequestID},
		"a text with one byte too many":        {text: strings.Repeat("a", 16*1024+1), message: "The text has 16385 bytes, and at most 16384 are possible."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := scratchSpec()
			if tc.shared {
				spec = sharedSpec(t)
			}
			f := newEventsFixture(t, spec)
			f.engine().notes.isOpen = false // The seeded runs have no agent, so no look may end them.
			if tc.before != nil {
				tc.before(t, f)
			}
			before := f.lines(t)
			requestID := "request"
			if tc.requestID != "" {
				requestID = strings.TrimPrefix(tc.requestID, "none")
			}
			run, err := f.engine().RunNow(t.Context(), userCaller(), "automation", requestID, tc.text)
			assert.Nil(t, run)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			} else {
				require.EqualError(t, err, tc.message)
			}
			assert.Equal(t, before, f.lines(t))
			assert.Empty(t, f.starts())
		})
	}
	t.Run("a text of 16 KB is possible", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t, scratchSpec())
		f.runNow(t, userCaller(), "request", strings.Repeat("a", 16*1024))
		f.works(t)
	})
	t.Run("a run of another event in its own folder", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t, scratchSpec())
		f.olderRun(t, "check")
		f.runNow(t, userCaller(), "request", "")
		f.works(t)
	})
}

// A text while a run by hand works goes to its agent, as an ordinary message of the caller.
func TestRunNow_ATextForARunThatWorks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caller channel.Caller
		sender *inputqueue.AgentSender
	}{
		"of the user": {userCaller(), nil},
		"of an agent": {agentTabCaller("ordinary"), &inputqueue.AgentSender{TabID: "ordinary", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, scratchSpec())
			seedAgentOpenedBy(t, f.svc, "ordinary")
			f.runNow(t, userCaller(), "first", "")
			run := f.works(t)
			_, err := f.svc.InputQueue.SetPaused(t.Context(), run.AgentID, true) // So the test can read the queue.
			require.NoError(t, err)
			for range 2 {
				got := f.runNow(t, tc.caller, "second", "The provider changed its limit.")
				assert.Equal(t, "first", got.ID, "no new run")
				queue := f.queue(t, run.AgentID)
				require.Len(t, queue.Items, 1, "a repeated call sends nothing twice")
				assert.Equal(t, "second", queue.Items[0].ID)
				assert.Equal(t, tc.sender, queue.Items[0].Sender)
				assert.Equal(t, "The provider changed its limit.", queue.Items[0].TextPreview)
			}
			assert.Len(t, f.lines(t), 1)
			_, limited := f.limitOf(t, "first")
			assert.Equal(t, tc.sender != nil, limited, "a message of the user ends the time limit")
			assert.Equal(t, tc.sender == nil, f.newest(t).UserInputAt.Valid)
		})
	}
}

// A repeated call finds what the first one did, also after the end of the run, and it starts nothing.
func TestRunNow_ARepeatedCall(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec())
	f.runNow(t, userCaller(), "first", "")
	run := f.works(t)
	require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), run.AgentID))
	f.runNow(t, userCaller(), "message", "More.")
	assert.Equal(t, "first", f.runNow(t, userCaller(), "first", "").ID, "although a run by hand works")
	f.finishesNow(t)
	assert.Equal(t, "first", f.runNow(t, userCaller(), "first", "").ID)
	assert.Equal(t, "first", f.runNow(t, userCaller(), "message", "More.").ID)
	f.connects(false)
	assert.Equal(t, "first", f.runNow(t, userCaller(), "first", "").ID, "also without the Hub")
	assert.Len(t, f.lines(t), 1)

	f.create(t, "other", "user-1", testHub, scratchSpec())
	f.engine().changed = func(string) {}
	_, err := f.engine().RunNow(t.Context(), userCaller(), "other", "first", "")
	require.ErrorIs(t, err, errRequestIsOther)
}

// A client sends the same call again while the first one still waits for its decision. Both get the same run, and the text
// arrives once.
func TestRunNow_TheSameCallTwiceAtOnce(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "Look at the timeouts."} {
		t.Run(fmt.Sprintf("text %q", text), func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, scratchSpec())
			type result struct {
				run *db.AutomationRun
				err error
			}
			results := make(chan result, 2)
			f.engine().mu.Lock() // The engine decides about something else.
			for range 2 {
				go func() {
					run, err := f.engine().RunNow(t.Context(), userCaller(), "automation", "request-1", text)
					results <- result{run, err}
				}()
			}
			f.engine().mu.Unlock()
			for range 2 {
				got := testutil.Receive(t, results, "an answer")
				require.NoError(t, got.err)
				assert.Equal(t, "request-1", got.run.ID)
			}
			f.works(t)
			assert.Len(t, f.lines(t), 1)
			assert.Len(t, f.texts(), 1)
			assert.False(t, f.newest(t).UserInputAt.Valid, "the second call sends no message")
		})
	}
}

// Ten daily times and ten runs by hand start 20 runs, and nothing pauses. Each new run closes the program of the last one
// of its event.
func TestRunNow_ManyRunsPauseNothing(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 09:00")))
	for i := range 10 {
		f.runNow(t, userCaller(), "by-hand-"+string(rune('a'+i)), "")
		assert.False(t, f.finishes(t).ReleasedAt.Valid)
		f.passes(t, f.clock.Until(f.event(t, "time").NextDueAt.Time))
		assert.Equal(t, "time", f.finishes(t).EventID)
	}
	open := 0
	for _, line := range f.lines(t) {
		assert.Equal(t, runFinished, line.Status)
		if !line.ReleasedAt.Valid {
			open++
		}
	}
	assert.Len(t, f.lines(t), 20)
	assert.Equal(t, 1, open, "only the program of the newest run, because the other ones closed 10 minutes after their work")
	assert.Nil(t, f.automation(t).PauseReason)
}

// An Automation that a run led to cannot start itself again, over any number of steps.
func TestRunNow_TheChain(t *testing.T) {
	t.Parallel()
	a := newEventsFixture(t, scratchSpec())
	a.engine().changed = func(string) {}
	a.create(t, "between", "user-1", testHub, scratchSpec())
	start := func(automationID, requestID string, caller channel.Caller) (*db.AutomationRun, error) {
		t.Helper()
		run, err := a.engine().RunNow(t.Context(), caller, automationID, requestID, "")
		if err == nil {
			a.works(t)
		}
		return run, err
	}
	first, err := start("automation", "first", userCaller())
	require.NoError(t, err)

	own := claudeAgent(first.AgentID)
	seedAgentOpenedBy(t, a.svc, "child", first.AgentID)
	relayed := relayedCaller("agent-on-b", claudeAgent("agent-on-b"))
	relayed.Run = &leapmuxv1.CallingRun{CausedBy: []string{"automation"}}
	// An agent on a second machine that the run opened there, and that now calls this one directly.
	seedAgentOpenedBy(t, a.svc, "opened-from-afar")
	a.exec(t, `UPDATE agents SET opened_by_run = ? WHERE id = 'opened-from-afar'`, mustMarshal(t, relayed.Run))
	for name, caller := range map[string]channel.Caller{
		"its own agent":                         tabCaller(first.AgentID, own),
		"a child of its agent":                  tabCaller("child", claudeAgent("child"), own),
		"a call that another machine relays":    relayed,
		"an agent that it opened from afar":     agentTabCaller("opened-from-afar"),
		"a terminal that its agent opened here": tabCaller("terminal", own),
	} {
		_, err := start("automation", "again", caller)
		require.ErrorIs(t, err, errRunLedToCall, name)
	}

	between, err := start("between", "second", tabCaller(first.AgentID, own))
	require.NoError(t, err, "another Automation is no circle")
	assert.Equal(t, stored.IDs{"automation"}, between.CausedBy)
	_, err = start("automation", "third", agentTabCaller(between.AgentID))
	require.ErrorIs(t, err, errRunLedToCall, "two Automations that start each other stop at the second call")
	_, err = start("between", "third", agentTabCaller(between.AgentID))
	require.ErrorIs(t, err, errRunLedToCall)
	_, err = start("automation", "other", agentTabCaller("nobody"))
	require.ErrorIs(t, err, errRunByHandWorks, "every other agent may call it")
}

// A deletion ends each run, and waits until the programs are gone.
func TestEndAllRuns(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 09:00")))
	f.at(t, "09:00:00")
	works := f.works(t)
	f.turn(t, works.AgentID, false)
	finished := f.olderRun(t, "check")
	f.exec(t, `UPDATE automation_runs SET `+runEndedOpen+` WHERE id = ?`, finished.ID)
	stops := make(chan struct{})
	f.set(&f.onStop, func() { <-stops })
	f.exec(t, `UPDATE automations SET workspace_state = 3`)
	f.engine().automationChanged("automation")
	done := make(chan error, 1)
	go func() { done <- f.engine().endAllRuns(t.Context(), "automation") }()
	assert.Never(t, func() bool { return len(done) > 0 }, 200*time.Millisecond, 10*time.Millisecond)
	close(stops)
	require.NoError(t, testutil.Receive(t, done, "the programs are gone"))
	assert.Equal(t, []leapmuxv1.AutomationRunStatus{runStopped, runFinished}, f.statuses(t))
	assert.False(t, f.svc.Agents.HasAgent(works.AgentID))
	assert.False(t, f.svc.Agents.HasAgent(finished.AgentID))
	require.NoError(t, f.engine().endAllRuns(t.Context(), "automation"), "a repeated call does nothing")

	require.Empty(t, f.send(t, userCaller(), messageTo(works.AgentID, "in", "go on")))
	f.quiet(t)
	assert.Equal(t, runStopped, f.lines(t)[0].Status, "no input continues a run of a deletion")
}

func mustMarshal(t *testing.T, message proto.Message) []byte {
	t.Helper()
	encoded, err := proto.Marshal(message)
	require.NoError(t, err)
	return encoded
}

func TestRefuseOwnCommand_ProviderAwareAndFailClosed(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, "agent-1")
	own := agentTabCaller("agent-1")

	assertPermissionDenied := func(t *testing.T, err error, msg string) {
		t.Helper()
		require.Error(t, err, msg)
		var statusErr *rpcStatusError
		require.ErrorAs(t, err, &statusErr, msg)
		assert.Equal(t, codes.PermissionDenied, statusErr.code, msg)
		assert.Contains(t, err.Error(), msgCommand, msg)
	}

	assertPermissionDenied(t, svc.refuseOwnCommand(t.Context(), own, "agent-1", "/apps/web:deploy prod"), "claude self qualified command")
	assert.NoError(t, svc.refuseOwnCommand(t.Context(), own, "agent-1", "/etc/hosts has a typo"))
	assert.NoError(t, svc.refuseOwnCommand(t.Context(), own, "agent-1", "/clear"))
	assert.NoError(t, svc.refuseOwnCommand(t.Context(), own, "agent-1", "/compact"))
	assert.NoError(t, svc.refuseOwnCommand(t.Context(), userCaller(), "agent-1", "/apps/web:deploy prod"))

	for _, running := range []bool{false, true} {
		stateLabel := "stopped"
		if running {
			stateLabel = "running"
		}
		selfID := "codex-self-" + stateLabel
		openerID := "codex-opener-" + stateLabel
		for _, id := range []string{selfID, openerID} {
			require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
				ID:            id,
				WorkingDir:    t.TempDir(),
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			}))
			if running {
				svc.Agents.PutAgentForTest(id, agenttest.NewRunningAgent(id))
			}
		}

		codexSelf := tabCaller(selfID, codexAgent(selfID))
		childOfOpener := tabCaller("child-"+stateLabel, claudeAgent("child-"+stateLabel), codexAgent(openerID))
		for _, tc := range []struct {
			label    string
			caller   channel.Caller
			targetID string
		}{
			{label: stateLabel + " codex self", caller: codexSelf, targetID: selfID},
			{label: stateLabel + " codex opener", caller: childOfOpener, targetID: openerID},
		} {
			assertPermissionDenied(t, svc.refuseOwnCommand(t.Context(), tc.caller, tc.targetID, "$review src/"), tc.label+" $review")
			assertPermissionDenied(t, svc.refuseOwnCommand(t.Context(), tc.caller, tc.targetID, "/apps/web:deploy prod"), tc.label+" qualified command")
			assert.NoError(t, svc.refuseOwnCommand(t.Context(), tc.caller, tc.targetID, "Fix the failing unit test"), tc.label+" ordinary prose")
			assert.NoError(t, svc.refuseOwnCommand(t.Context(), tc.caller, tc.targetID, "$100 budget"), tc.label+" currency text")
			assert.NoError(t, svc.refuseOwnCommand(t.Context(), tc.caller, tc.targetID, "/etc/hosts has a typo"), tc.label+" posix path")
			assert.NoError(t, svc.refuseOwnCommand(t.Context(), tc.caller, tc.targetID, "/clear"), tc.label+" /clear")
			assert.NoError(t, svc.refuseOwnCommand(t.Context(), tc.caller, tc.targetID, "/compact"), tc.label+" /compact")
		}
		assert.NoError(t, svc.refuseOwnCommand(t.Context(), userCaller(), selfID, "$review src/"))
		assert.NoError(t, svc.refuseOwnCommand(t.Context(), agentTabCaller("unrelated-agent"), selfID, "$review src/"))
	}

	// Unknown agent lookup fails closed for an agent caller.
	assert.Error(t, svc.refuseOwnCommand(t.Context(), own, "missing-agent", "/review"))
}
