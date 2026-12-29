package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// Resume of a paused event looks at once, and the answer comes at the end of the round. The next 3 runs count anew, and a
// run that works at this moment does not count.
func TestRetry_ResumeOfAPausedEvent(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, nil)
	for _, id := range []string{"a", "b", "c"} {
		f.seedRun(t, id, "check", runFailedAndEnded)
	}
	f.checkGives(1, "")
	f.at(t, "08:05:00")
	require.Len(t, f.lines(t), 3, "the event is paused")
	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'problem/check', '2030-01-01T00:00:00.000Z')`)
	f.clock.jump(time.Minute)
	require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", "check"))
	require.Len(t, f.lines(t), 4, "the round is over, and a run started")
	assert.Empty(t, f.snoozes(t))
	f.finishes(t)
	f.passes(t, 30*time.Minute)
	f.finishes(t)
	assert.Equal(t, 2, mustUnsolved(t, f), "the runs since Resume")
}

// Resume during the 30 minutes after a run looks at once, and the rhythm of the check stays.
func TestRetry_ACheckKeepsItsRhythm(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, nil)
	f.lookAt(t, "check", "08:33:20")
	require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", "check"))
	assert.Len(t, f.ran(), 1)
	f.requireDue(t, "check", "08:03:20", "its own look, plus whole intervals")

	// 50 checks that a restart met look at once, and then they are spread again.
	spec := scratchSpec()
	for i := range 20 {
		spec.Events = append(spec.Events, checkEvent(string(rune('a'+i)), 5*time.Minute))
	}
	many := newEventsFixture(t, spec)
	first := map[string]time.Time{}
	for _, event := range spec.GetEvents() {
		first[event.GetEventId()] = many.event(t, event.GetEventId()).NextDueAt.Time
	}
	many.passes(t, time.Hour)
	assert.Len(t, many.ran(), 20, "each one looks at once")
	many.pauseByUser(t)
	many.passes(t, time.Minute)
	many.resume(t)
	many.tick(t)
	assert.Len(t, many.ran(), 40)
	for id, at := range first {
		next := many.event(t, id).NextDueAt.Time
		assert.Zero(t, next.Sub(at)%(5*time.Minute), "the check %s is in its rhythm", id)
		assert.True(t, next.After(many.clock.Now()))
	}
}

// A look that runs already ends without an answer, because the user asked after it began. Two calls share the new round.
func TestRetry_DuringALook(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, nil)
	entered, release := f.commandWaits(false, checkEnds(0, ""))
	f.clock.jump(5 * time.Minute)
	f.engine().startDueRounds()
	testutil.Receive(t, entered, "the old look")
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- f.engine().Retry(t.Context(), userCaller(), "automation", "check") }()
	}
	testutil.Receive(t, entered, "the new look")
	require.Empty(t, results)
	release()
	for range 2 {
		require.NoError(t, testutil.Receive(t, results, "the end of the round"))
	}
	f.quiet(t)
	assert.LessOrEqual(t, len(f.ran()), 3)

	ctx, cancel := context.WithCancel(t.Context())
	entered, release = f.commandWaits(false, checkEnds(0, ""))
	go func() { testutil.Receive(t, entered, "a look"); cancel() }()
	require.ErrorIs(t, f.engine().Retry(ctx, userCaller(), "automation", "check"), context.Canceled, "the caller leaves")
	release()
	f.quiet(t)
}

// Each refusal has a text for the user, and nothing changes.
func TestRetry_Refusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before  func(*testing.T, *eventsFixture)
		eventID string
		want    error
	}{
		"the Automation is paused": {pausesByUser, "check", errAutomationPaused},
		"the Worker is offline":    {func(_ *testing.T, f *eventsFixture) { f.connects(false) }, "check", errAutomationsOffline},
		"its own run works":        {func(t *testing.T, f *eventsFixture) { f.seedRun(t, "older", "check", runWorks) }, "check", errRunOfCheckWorks},
		"an unknown event":         {nil, "gone", errEventGone},
		"a time without a line":    {nil, "time", errNothingToRetry},
		"an unknown Automation":    {func(t *testing.T, f *eventsFixture) { f.exec(t, `DELETE FROM automations`) }, "check", errAutomationGone},
		"no event that a condition stopped": {
			nil, "", nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCheckFixture(t, func(s *leapmuxv1.AutomationSpec) { s.Events = append(s.Events, timeEvent("time", "daily 09:00")) })
			if tc.before != nil {
				tc.before(t, f)
			}
			err := f.engine().Retry(t.Context(), userCaller(), "automation", tc.eventID)
			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, f.ran())
			if !errors.Is(tc.want, errAutomationGone) {
				f.requireDue(t, "check", "08:05:00", "nothing changes")
			}
		})
	}
}

// Try Again of the condition: a time asks again for its planned time of yesterday, and a check looks again.
func TestRetry_TheCondition(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) *eventsFixture {
		t.Helper()
		f := newCheckFixture(t, func(s *leapmuxv1.AutomationSpec) {
			withCondition(s)
			s.Events = append(s.Events, timeEvent("time", "daily 09:00"), timeEvent("other", "daily 23:00"))
		})
		f.checkGives(1, "")
		f.conditionGives(2, "broken")
		f.at(t, "08:05:00")
		f.exec(t, `UPDATE automation_events SET next_due_at = '2026-12-29T10:20:00.000Z' WHERE event_id = 'check'`)
		f.at(t, "09:00:00")
		f.clock.jump(f.clock.Until(moment(t, "29 08:30:00")))
		require.Equal(t, []leapmuxv1.AutomationRunStatus{lineConditionFailed, lineConditionFailed}, f.statuses(t))
		return f
	}
	t.Run("met", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.conditionGives(0, "")
		asked := len(f.ran())
		require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", ""))
		assert.Len(t, f.ran(), asked+3, "one look, and two questions")
		testutil.RequireEventually(t, func() bool { return len(f.texts()) == 2 }, "both runs start")
		f.quiet(t)
		require.Len(t, f.lines(t), 4)
		runs := map[string]string{}
		for _, line := range f.lines(t)[2:] {
			runs[line.EventID] = line.Title
			assert.Equal(t, runWorking, line.Status)
		}
		assert.Equal(t, map[string]string{"check": "Problem of check", "time": "Daily at 09:00 · Late by 23 hours 30 minutes"}, runs)
		f.requireDue(t, "time", "29 09:00:00", "the present time stays as it is")
		assert.False(t, f.automation(t).ConditionFailingSince.Valid)
		require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", ""), "nothing is left")
		assert.Len(t, f.lines(t), 4)
		require.ErrorIs(t, f.engine().Retry(t.Context(), userCaller(), "automation", "time"), errNothingToRetry)
	})
	for name, tc := range map[string]struct {
		code   int32
		status leapmuxv1.AutomationRunStatus
	}{"not met": {1, lineConditionNotMet}, "failed again": {3, lineConditionFailed}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.conditionGives(tc.code, "")
			require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", "time"))
			require.Len(t, f.lines(t), 2, "the same line")
			line := f.newest(t)
			assert.Equal(t, tc.status, line.Status)
			assert.Equal(t, moment(t, "09:00:00"), line.PlannedAt.Time.UTC())
			assert.Equal(t, moment(t, "09:00:00"), line.StartedAt.UTC())
			assert.Equal(t, moment(t, "29 08:30:00"), line.EndedAt.Time.UTC())
			assert.Equal(t, tc.code == 3, f.automation(t).ConditionFailingSince.Valid)
		})
	}
	t.Run("a time counts from its own range, and not from the next start", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.conditionGives(0, "")
		f.exec(t, `UPDATE automation_events SET next_due_at = '2026-12-29T09:00:00.000Z' WHERE event_id = 'time'`)
		require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", "time"))
		assert.Equal(t, "Daily at 09:00 · Late by 23 hours 30 minutes", f.works(t).Title)
	})
	t.Run("a time that runs after no absence", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.save(t, func(s *leapmuxv1.AutomationSpec) { eventOf(s, "time").GetTime().RunAfterAbsence = false })
		f.conditionGives(0, "")
		require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", "time"))
		assert.Equal(t, "time", f.works(t).EventID, "the user asked for this run")
	})
	t.Run("a check that finds nothing now", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.checkGives(0, "")
		require.NoError(t, f.engine().Retry(t.Context(), userCaller(), "automation", "check"))
		assert.Len(t, f.lines(t), 2)
		assert.True(t, f.automation(t).ConditionFailingSince.Valid, "nobody asked the condition")
	})
	t.Run("while the Automation is paused", func(t *testing.T) {
		t.Parallel()
		f := setup(t)
		f.pauseByUser(t)
		require.ErrorIs(t, f.engine().Retry(t.Context(), userCaller(), "automation", ""), errAutomationPaused)
	})
}

// Three failed runs in a row pause the Automation. One Resume is enough, and it resumes each paused event.
func TestResume_AfterThreeFailedRuns(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, nil)
	f.checkGives(1, "")
	f.at(t, "08:05:00")
	for i := range 3 {
		run := f.works(t)
		require.Len(t, f.lines(t), i+1)
		if i == 1 { // A finished run that works again and fails counts also.
			f.finishes(t)
			f.turn(t, run.AgentID, true)
			f.works(t)
		}
		f.crash(t, run.AgentID)
		testutil.RequireEventually(t, func() bool { return f.newest(t).ReleasedAt.Valid }, "the run failed")
		f.quiet(t)
		f.passes(t, 30*time.Minute)
	}
	require.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED), f.automation(t).PauseReason)
	require.Len(t, f.lines(t), 3)
	f.passes(t, 14*24*time.Hour)
	looks := len(f.ran())
	f.checkGives(0, "")
	f.resume(t)
	f.tick(t)
	assert.Len(t, f.ran(), looks+1, "it looks at once")
	assert.Len(t, f.lines(t), 3, "a check that finds no problem starts nothing")
	f.checkGives(1, "")
	f.passes(t, 5*time.Minute)
	f.works(t)
	assert.Len(t, f.lines(t), 4)
	assert.Nil(t, f.automation(t).PauseReason)
}
