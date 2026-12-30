package service

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	runTellsMe       = `notify_when_done = 1`
	runHasUserInput  = `user_input_at = '2026-01-01T00:30:00.000Z'`
	settleTurnEnded  = leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED
	settleExit       = leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_PROCESS_EXIT
	attentionExit    = leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT
	attentionIsEmpty = leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_UNSPECIFIED
)

// seedRunTabs stores a run with its own agent, an opened agent, one that this agent opened, a subagent of the own agent,
// and a terminal, and one agent and one terminal without a run.
func seedRunTabs(t *testing.T, svc *Service) {
	t.Helper()
	seedAgentOpenedBy(t, svc, "own")
	seedAgentOpenedBy(t, svc, "helper", "own")
	seedAgentOpenedBy(t, svc, "later", "helper", "own")
	seedAgentOpenedBy(t, svc, "ordinary")
	require.NoError(t, svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "subagent", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
		ParentAgentID: sql.NullString{String: "own", Valid: true},
	}))
	seedTerminalOpenedBy(t, svc, "terminal", "helper", "own")
	seedTerminalOpenedBy(t, svc, "terminal-of-user")
	seedAutomationRun(t, svc, "own", runWorks)
}

// storedAttention returns the kind that a tab holds, or UNSPECIFIED.
func storedAttention(t *testing.T, svc *Service, tabID string) leapmuxv1.TabAttentionKind {
	t.Helper()
	items, err := svc.SnapshotTabAttention(t.Context(), []string{tabID}, []string{tabID})
	require.NoError(t, err)
	if len(items) == 0 {
		return attentionIsEmpty
	}
	return items[0].GetKind()
}

// The table of Section "Who hears of a run": which end of which tab the user hears, by the setting of the run, by its
// state, and after an input of the user.
func TestRunAttention_WhoHearsOfAnEnd(t *testing.T) {
	t.Parallel()
	type ends struct{ turn, exit []string }
	agents := []string{"own", "helper", "later", "ordinary"}
	for name, tc := range map[string]struct {
		set string
		// quiet has the agents with quiet_turn_end.
		quiet []string
		// heard has the tabs whose end gives an entry.
		heard ends
	}{
		"quiet, and it works": {runWorks, []string{"own", "helper", "later"}, ends{
			turn: []string{"ordinary"}, exit: []string{"ordinary", "terminal-of-user"},
		}},
		"quiet, and finished with an open program": {runEndedOpen, []string{"own", "helper", "later"}, ends{
			turn: []string{"ordinary"}, exit: []string{"ordinary", "terminal-of-user"},
		}},
		"it tells me, and it works": {runWorks + `, ` + runTellsMe, []string{"helper", "later"}, ends{
			turn: []string{"own", "ordinary"}, exit: []string{"own", "subagent", "ordinary", "terminal-of-user"},
		}},
		"it tells me, and LeapMux closed its programs": {runEndedClosed + `, ` + runTellsMe, []string{"helper", "later"}, ends{
			turn: []string{"ordinary"}, exit: []string{"ordinary", "terminal-of-user"},
		}},
		"the user wrote to it": {runWorks + `, ` + runHasUserInput, nil, ends{
			turn: agents, exit: []string{"own", "helper", "later", "subagent", "ordinary", "terminal", "terminal-of-user"},
		}},
		"the user wrote to it, and LeapMux closed its programs": {runEndedClosed + `, ` + runHasUserInput, nil, ends{
			turn: []string{"ordinary"}, exit: []string{"ordinary", "terminal-of-user"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)
			seedRunTabs(t, svc)
			setAutomationRun(t, svc, "own", tc.set)

			for _, id := range append(agents, "subagent") {
				want := assert.False
				if slices.Contains(tc.quiet, id) {
					want = assert.True
				}
				want(t, listAgentInfo(t, d, id).GetQuietTurnEnd(), "AgentInfo of %s", id)
				row := requireAgentRow(t, svc, id)
				want(t, svc.agentStateLevel(t.Context(), &row, nil, nil, nil).GetQuietTurnEnd(), "AgentStateLevel of %s", id)
			}

			check := func(heard []string, tabs []string, kind leapmuxv1.TabAttentionKind, end func(id string)) {
				t.Helper()
				for _, id := range tabs {
					end(id)
					want := attentionIsEmpty
					if slices.Contains(heard, id) {
						want = kind
					}
					assert.Equal(t, want, storedAttention(t, svc, id), "%s: %s", kind, id)
				}
				_, err := svc.DB.ExecContext(t.Context(), `DELETE FROM tab_attention`)
				require.NoError(t, err)
			}
			settle := func(cause leapmuxv1.AgentSettleCause) func(string) {
				return func(id string) {
					svc.Output.onActivityPublished(id, activityPublishDecision{published: true, settling: true, settleCause: cause, isRoot: id != "subagent"})
				}
			}
			// The turn of a subagent never gives an entry.
			check(tc.heard.turn, append(agents, "subagent"), attentionCompleted, settle(settleTurnEnded))
			check(tc.heard.exit, append(agents, "subagent"), attentionExit, settle(settleExit))
			exit := svc.makeTerminalExitFn()
			check(tc.heard.exit, []string{"terminal", "terminal-of-user"}, attentionExit, func(id string) { exit(id, 1) })
		})
	}
}

// A quiet run hides only an end. Everything that asks the user for something still gives an entry.
func TestRunAttention_AQuietRunHidesNothingElse(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedRunTabs(t, svc)
	for _, kind := range []leapmuxv1.TabAttentionKind{
		leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ACTIVITY,
		leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR,
	} {
		for tabID, tabType := range map[string]leapmuxv1.TabType{"own": agentTabType, "helper": agentTabType, "terminal": terminalTabType} {
			svc.RecordTabAttention(t.Context(), tabType, tabID, kind, nil)
			assert.Equal(t, kind, storedAttention(t, svc, tabID), "%s: %s", tabID, kind)
			svc.ClearTabAttention(t.Context(), tabType, tabID)
		}
	}
}

// A start that fails gives an entry also in a quiet run. After the end of the run, LeapMux itself stopped the start.
func TestRunAttention_AFailedStart(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedRunTabs(t, svc)
	row := requireAgentRow(t, svc, "helper")
	svc.broadcastAgentFailed(&row, "refused", nil)
	assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR, storedAttention(t, svc, "helper"))
	setAutomationRun(t, svc, "own", runEndedClosed)
	row = requireAgentRow(t, svc, "later")
	svc.broadcastAgentFailed(&row, "refused", nil)
	assert.Equal(t, attentionIsEmpty, storedAttention(t, svc, "later"))
}

// When the Worker cannot read the run, the user hears of the end.
func TestRunAttention_AFaultHidesNoEnd(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	seedRunTabs(t, svc)
	_, err := svc.DB.ExecContext(t.Context(), `ALTER TABLE automation_runs RENAME COLUMN user_input_at TO gone`)
	require.NoError(t, err)
	assert.False(t, listAgentInfo(t, d, "own").GetQuietTurnEnd())
	svc.Output.onActivityPublished("own", activityPublishDecision{published: true, settling: true, settleCause: settleTurnEnded, isRoot: true})
	assert.Equal(t, attentionCompleted, storedAttention(t, svc, "own"))
}

// lastQuiet returns the last published quiet_turn_end of each agent of the fixture.
func lastQuiet(rec *privateEventRecorder) map[string]bool {
	quiet := make(map[string]bool)
	for _, event := range rec.snapshot() {
		if level := event.GetStateUpdate().GetAgentState(); level != nil {
			quiet[level.GetAgentId()] = level.GetQuietTurnEnd()
		}
	}
	return quiet
}

// The first input of the user makes every agent of the run audible, on every device, and it shows no old end.
func TestRunAttention_AnInputOfTheUserPublishesEveryAgent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set   string
		input func(*testing.T, *runFixture)
	}{
		"a message to a run that works": {runWorks, func(t *testing.T, f *runFixture) {
			require.Empty(t, f.send(t, userCaller(), messageTo("helper", "in", "go on")))
		}},
		"a message to a finished run with an open program": {runEndedOpen, func(t *testing.T, f *runFixture) {
			require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
		}},
		"a message to an ended run": {runEndedClosed, func(t *testing.T, f *runFixture) {
			require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
		}},
		"a goal that the program took": {runWorks, func(t *testing.T, f *runFixture) {
			_, err := f.svc.applyUserAction(t.Context(), userCaller(), "own", userGoal)
			require.NoError(t, err)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			if tc.set == runEndedClosed {
				f.end(t, tc.set)
			} else {
				setAutomationRun(t, f.svc, "own", tc.set)
			}
			// The end of yesterday.
			f.svc.Output.onActivityPublished("helper", activityPublishDecision{published: true, settling: true, settleCause: settleTurnEnded, isRoot: true})
			rec := startPrivateEventRecorder(t, f.svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
			assert.Equal(t, map[string]bool{"own": true, "helper": true, "ordinary": false}, lastQuiet(rec), "a new stream has the present state")

			tc.input(t, f)
			testutil.RequireEventually(t, func() bool {
				quiet := lastQuiet(rec)
				return !quiet["own"] && !quiet["helper"]
			}, "both agents of the run are audible")
			assert.Equal(t, attentionIsEmpty, storedAttention(t, f.svc, "helper"), "no old end appears")
			f.settle(t)
		})
	}
}

// Only the first input changes who hears of the run, and a message of an agent never does.
func TestRunAttention_WhatPublishesNothing(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	require.Empty(t, f.send(t, tabCaller("own", claudeAgent("own")), messageTo("helper", "of-an-agent", "help me")))
	f.settle(t)
	assert.True(t, listAgentInfo(t, f.d, "helper").GetQuietTurnEnd())

	setAutomationRun(t, f.svc, "own", runWorks+`, `+runHasUserInput)
	require.NoError(t, f.svc.inTransaction(t.Context(), func(tx *sql.Tx) error {
		change, err := f.svc.applyUserInput(t.Context(), f.svc.Queries.WithTx(tx), "own", userMessage)
		assert.Zero(t, change)
		return err
	}))
	assert.Equal(t, time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC), f.run(t).UserInputAt.Time.UTC(), "the first input stays")
}
