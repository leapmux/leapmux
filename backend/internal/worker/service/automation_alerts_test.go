package service

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	alertWaits  = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_WAITS_FOR_USER
	alertBlocks = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_BLOCKS
)

func (f *engineFixture) alerts(t *testing.T) []*leapmuxv1.AutomationRunAlert {
	t.Helper()
	f.quiet(t)
	alerts, err := f.readAlerts(t)
	require.NoError(t, err)
	return alerts
}

// alertsOf gives the alerts as "<run>: <kind>".
func (f *engineFixture) alertsOf(t *testing.T) []string {
	t.Helper()
	out := []string{}
	for _, alert := range f.alerts(t) {
		out = append(out, fmt.Sprintf("%s: %s", alert.GetRunId(), alert.GetKind().String()[len("AUTOMATION_RUN_ALERT_KIND_"):]))
	}
	return out
}

func (f *engineFixture) snoozeEntry(t *testing.T, entry string) {
	t.Helper()
	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', ?, '2030-01-01T00:00:00.000Z')`, entry)
}

// A run stands in the alerts once its question is open for 10 seconds, whatever the tab says about it. The answer takes
// it out with its snooze.
func TestRunAlerts_ARunThatWaits(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		asks   func(*testing.T, *engineFixture) (asking string)
		status string
	}{
		"its own agent": {func(t *testing.T, f *engineFixture) string {
			f.turn(t, "own", true)
			f.ask(t, f.sink(t, "own"), "prompt")
			return "own"
		}, runWorks},
		"an agent that it opened": {func(t *testing.T, f *engineFixture) string {
			f.ask(t, f.sink(t, "helper"), "prompt")
			return "helper"
		}, runWorks},
		"a subagent": {func(t *testing.T, f *engineFixture) string {
			sink := f.sink(t, "own")
			child, err := sink.EnsureChildAgent(agent.ChildAgentSpec{ProviderChildKey: "task", Title: "Child", RegistryRole: bgtask.RoleChildTask})
			require.NoError(t, err)
			f.ask(t, requireChildOutputSink(t, sink, child), "prompt")
			return child
		}, runWorks},
		"a run that starts": {func(t *testing.T, f *engineFixture) string {
			f.ask(t, f.sink(t, "own"), "prompt")
			return "own"
		}, runStarts},
		"a finished run": {func(t *testing.T, f *engineFixture) string {
			f.ask(t, f.sink(t, "own"), "prompt")
			f.requireStatus(t, runWorking, "it works again")
			return "own"
		}, runEndedOpen},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			setAutomationRun(t, f.svc, "own", tc.status)
			asking := tc.asks(t, f)
			f.pass(t, 9*time.Second)
			before := f.changes.Load()
			assert.Empty(t, f.alerts(t), "another agent can answer at once")
			f.pass(t, 2*time.Second)
			alerts := f.alerts(t)
			require.Len(t, alerts, 1)
			assert.Equal(t, alertWaits, alerts[0].GetKind())
			assert.Equal(t, "run-own", alerts[0].GetRunId())
			assert.Equal(t, "run", alerts[0].GetTitle())
			assert.Equal(t, []string{asking}, alerts[0].GetAgentIds())
			testutil.RequireEventually(t, func() bool { return f.changes.Load() > before }, "the devices hear of it")

			f.snoozeEntry(t, "run/run-own")
			f.snoozeEntry(t, "run/another-run")
			f.answer(t, asking)
			assert.Empty(t, f.alerts(t))
			assert.Equal(t, []string{"run/another-run"}, f.snoozes(t))
		})
	}
	t.Run("one agent works while another one asks", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.turn(t, "helper", true)
		f.ask(t, f.sink(t, "own"), "prompt")
		f.pass(t, time.Hour)
		assert.Empty(t, f.alerts(t))
	})
}

// The mode of the tab, a look at it, and an agent change nothing about the entry of a run that failed.
func TestRunAlerts_WhatEndsTheOneOfAFailedRun(t *testing.T) {
	t.Parallel()
	closeOwnTab := func(t *testing.T, f *engineFixture, caller channel.Caller) {
		t.Helper()
		require.Empty(t, callAs(t, f.d, caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
			Tab: &leapmuxv1.TabIdent{TabType: agentTabType, TabId: "own"},
		}))
		testutil.RequireEventually(t, func() bool { return requireAgentRow(t, f.svc, "own").ClosedAt.Valid }, "the tab is closed")
	}
	for name, tc := range map[string]struct {
		act   func(*testing.T, *engineFixture)
		stays bool
	}{
		"Open": {func(t *testing.T, f *engineFixture) {
			require.NoError(t, f.engine().dismissRunAlert(t.Context(), "automation", "run/run-own"))
		}, false},
		"Dismiss": {func(t *testing.T, f *engineFixture) {
			require.NoError(t, f.engine().dismissRunAlert(t.Context(), "automation", "runs/run-own"))
		}, false},
		"an input of the user": {func(t *testing.T, f *engineFixture) {
			f.continueRun(t, "go on")
			f.awaitTexts(t, "own: go on")
		}, false},
		"the user closes the tab": {func(t *testing.T, f *engineFixture) { closeOwnTab(t, f, userCaller()) }, false},
		"an agent closes the tab": {func(t *testing.T, f *engineFixture) { closeOwnTab(t, f, agentTabCaller("ordinary")) }, true},
		"the Worker learns the close from the Hub": {func(t *testing.T, f *engineFixture) {
			f.svc.closeAgentTabCommon("user", "own", keepWorktreeChoice, nil)
		}, true},
		"the user closes the tab of a helper": {func(t *testing.T, f *engineFixture) {
			require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
				Tab: &leapmuxv1.TabIdent{TabType: agentTabType, TabId: "helper"},
			}))
		}, true},
		"an acknowledgment of the tab": {func(t *testing.T, f *engineFixture) {
			f.svc.RecordTabAttention(t.Context(), agentTabType, "own", attentionCompleted, nil)
			f.svc.acknowledgeTabAttention(t.Context(), agentTabType, "own")
		}, true},
		"a message of an agent": {func(t *testing.T, f *engineFixture) {
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "for later")))
		}, true},
		"Dismiss of another Automation": {func(t *testing.T, f *engineFixture) {
			f.exec(t, `INSERT INTO automations (id, owner_user_id, hub_url, workspace_id, workspace_state, spec, created_at, updated_at)
				SELECT 'another', owner_user_id, hub_url, 'workspace-2', workspace_state, spec, created_at, updated_at FROM automations`)
			f.seedEndedRun(t, "of-another", "event", runFailed)
			f.exec(t, `UPDATE automation_runs SET automation_id = 'another', alert = 2, ended_at = '2020-01-01T00:00:00.000Z' WHERE id = 'of-another'`)
			require.NoError(t, f.engine().dismissRunAlert(t.Context(), "another", "runs/run-own"))
			other, err := f.svc.Queries.GetAutomationRun(t.Context(), "of-another")
			require.NoError(t, err)
			assert.NotNil(t, other.Alert)
			require.NoError(t, f.engine().dismissRunAlert(t.Context(), "automation", "run/unknown"))
			require.ErrorIs(t, f.engine().dismissRunAlert(t.Context(), "automation", "paused"), errUnknownAlertEntry)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			defer drainAllInFlight(f.svc)
			f.crash(t, "own")
			testutil.RequireEventually(t, func() bool { return f.run(t).Alert != nil }, "the run failed")
			f.stopped(t)
			alerts := f.alerts(t)
			require.Len(t, alerts, 1)
			assert.Equal(t, alertFailed, alerts[0].GetKind())
			assert.Equal(t, "The program of the agent ended.", alerts[0].GetText())
			assert.Equal(t, []string{"own"}, alerts[0].GetAgentIds())
			f.snoozeEntry(t, "run/run-own")

			tc.act(t, f)
			if tc.stays {
				assert.Equal(t, []string{"run-own: FAILED"}, f.alertsOf(t))
				assert.Equal(t, []string{"run/run-own"}, f.snoozes(t))
				return
			}
			assert.Empty(t, f.alertsOf(t))
			assert.Empty(t, f.snoozes(t), "the snooze goes with the entry")
			assert.Nil(t, f.run(t).Alert)
		})
	}
}

// Open ends one entry. Dismiss also ends the ones of all runs that ended before it, and a newer one stays.
func TestRunAlerts_SeveralRuns(t *testing.T) {
	t.Parallel()
	seed := func(t *testing.T) *engineFixture {
		t.Helper()
		f := newEngineFixture(t)
		for _, id := range []string{"a", "b", "c"} {
			f.clock.jump(time.Minute)
			f.seedEndedRun(t, id, "event-"+id, runFailed)
			f.exec(t, `UPDATE automation_runs SET alert = 2 WHERE id = ?`, id)
		}
		// b started after c, and it ended before it. The end decides.
		f.exec(t, `UPDATE automation_runs SET sequence = 1000 WHERE id = 'b'`)
		require.Equal(t, []string{"c: FAILED", "b: FAILED", "a: FAILED"}, f.alertsOf(t))
		return f
	}
	for entry, want := range map[string][]string{
		"run/b":  {"c: FAILED", "a: FAILED"},
		"runs/b": {"c: FAILED"},
		"runs/c": {},
		"runs/a": {"c: FAILED", "b: FAILED"},
	} {
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			f := seed(t)
			require.NoError(t, f.engine().dismissRunAlert(t.Context(), "automation", entry))
			assert.Equal(t, want, f.alertsOf(t))
		})
	}
	t.Run("another device dismissed the entry before", func(t *testing.T) {
		t.Parallel()
		f := seed(t)
		require.NoError(t, f.engine().dismissRunAlert(t.Context(), "automation", "run/b"))
		require.NoError(t, f.engine().dismissRunAlert(t.Context(), "automation", "runs/b"))
		assert.Equal(t, []string{"c: FAILED"}, f.alertsOf(t))
	})
	t.Run("the newest 50 stand there", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		for i := range endedRunAlertsMax + 5 {
			f.clock.jump(time.Second)
			f.seedEndedRun(t, fmt.Sprintf("run-%02d", i), "event", runFailed)
		}
		f.exec(t, `UPDATE automation_runs SET alert = 3 WHERE event_id = 'event'`)
		alerts := f.alertsOf(t)
		require.Len(t, alerts, endedRunAlertsMax)
		assert.Equal(t, "run-54: TIME_LIMIT", alerts[0])
		assert.Equal(t, "run-05: TIME_LIMIT", alerts[endedRunAlertsMax-1])
	})
}

// A run to which the user wrote holds back a time of its own event, and in a shared folder each other event also.
func TestRunAlerts_ARunThatBlocks(t *testing.T) {
	t.Parallel()
	shared := &leapmuxv1.AgentLaunch{WorkingDir: "/repo", GitSetup: createBranchSetup("prefix", "")}
	separate := &leapmuxv1.AgentLaunch{WorkingDir: "/repo", GitSetup: createWorktreeSetup("prefix", "")}
	skipped := func(t *testing.T, f *engineFixture, eventID string, sequence int) {
		f.exec(t, `INSERT INTO automation_runs (sequence, id, automation_id, event_id, status, title, notify_when_done, started_at, ended_at, released_at, cleaned_at)
			VALUES (?1, 'line-' || ?1, 'automation', ?2, 7, 'line', 0, ?3, ?3, ?3, ?3)`, sequence, eventID, sqltime.NewSQLiteTime(f.clock.Now()))
	}
	dueCheck := func(t *testing.T, f *engineFixture, eventID string, d time.Duration) {
		f.saveCheck(t, eventID)
		f.exec(t, `UPDATE automation_events SET next_due_at = ? WHERE event_id = ?`, sqltime.NewSQLiteTime(f.clock.Now().Add(d)), eventID)
	}
	for name, tc := range map[string]struct {
		launch *leapmuxv1.AgentLaunch
		event  func(*testing.T, *engineFixture)
		blocks bool
		// ago is how long the run holds back the event.
		ago time.Duration
	}{
		"a time of its own event": {separate, func(t *testing.T, f *engineFixture) {
			skipped(t, f, "event-own", 1000)
			f.clock.jump(time.Minute)
			skipped(t, f, "event-own", 1001)
			f.clock.jump(time.Minute)
		}, true, 2 * time.Minute},
		"a time that was skipped before the run": {separate, func(t *testing.T, f *engineFixture) { skipped(t, f, "event-own", 1) }, false, 0},
		"a time of another event":                {separate, func(t *testing.T, f *engineFixture) { skipped(t, f, "event-other", 1000) }, false, 0},
		"a time of another event, in a shared folder": {shared, func(t *testing.T, f *engineFixture) {
			skipped(t, f, "event-other", 1000)
		}, true, 0},
		"a check of another event, in a shared folder": {shared, func(t *testing.T, f *engineFixture) {
			dueCheck(t, f, "event-other", -5*time.Minute)
		}, true, 5 * time.Minute},
		"a check that is due, and a time that was skipped earlier": {shared, func(t *testing.T, f *engineFixture) {
			skipped(t, f, "event-other", 1000)
			f.clock.jump(time.Minute)
			dueCheck(t, f, "event-other", -30*time.Second)
		}, true, time.Minute},
		"a time that was skipped, and a check that is due since earlier": {shared, func(t *testing.T, f *engineFixture) {
			skipped(t, f, "event-other", 1000)
			dueCheck(t, f, "event-other", -5*time.Minute)
		}, true, 5 * time.Minute},
		"a check of another event that is not due yet": {shared, func(t *testing.T, f *engineFixture) {
			dueCheck(t, f, "event-other", time.Second)
		}, false, 0},
		"a check of another event, in a folder of its own": {separate, func(t *testing.T, f *engineFixture) {
			dueCheck(t, f, "event-other", -5*time.Minute)
		}, false, 0},
		"its own check": {shared, func(t *testing.T, f *engineFixture) {
			f.exec(t, `UPDATE automation_events SET next_due_at = '2000-01-01T00:00:00.000Z'`)
		}, false, 0},
		"a check of a paused Automation": {shared, func(t *testing.T, f *engineFixture) {
			dueCheck(t, f, "event-other", -5*time.Minute)
			f.exec(t, `UPDATE automations SET pause_reason = 1`)
		}, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.exec(t, `UPDATE automation_runs SET sequence = 10`)
			f.saveSpec(t, &leapmuxv1.AutomationSpec{Name: "Automation", RunLimitMs: uint64(testRunLimit / time.Millisecond), Launch: tc.launch})
			f.turn(t, "own", true)
			tc.event(t, f)
			assert.Empty(t, f.alertsOf(t), "a run that nobody continued has its time limit")
			require.NoError(t, f.svc.inTransaction(t.Context(), func(tx *sql.Tx) error {
				_, err := f.svc.applyUserInput(t.Context(), f.svc.Queries.WithTx(tx), "own", userMessage)
				return err
			}))
			if !tc.blocks {
				assert.Empty(t, f.alertsOf(t))
				return
			}
			alerts := f.alerts(t)
			require.Len(t, alerts, 1)
			assert.Equal(t, alertBlocks, alerts[0].GetKind())
			assert.Equal(t, tc.ago, f.clock.Since(alerts[0].GetSince().AsTime()))

			f.ask(t, f.sink(t, "own"), "prompt")
			f.pass(t, 11*time.Second)
			assert.Equal(t, []string{"run-own: WAITS_FOR_USER"}, f.alertsOf(t), "a run that waits stands there once")
			f.answer(t, "own")
			f.turn(t, "own", false)
			f.pass(t, 11*time.Second)
			assert.Empty(t, f.alertsOf(t), "it ends with the run")
		})
	}
}
