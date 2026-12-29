package service

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// lookAt sets the next look of a check.
func (f *eventsFixture) lookAt(t *testing.T, eventID, clock string) {
	t.Helper()
	f.exec(t, `UPDATE automation_events SET next_due_at = ? WHERE event_id = ?`, sqltime.NewSQLiteTime(moment(t, clock)), eventID)
}

// newCheckFixture has one check, which looks at 08:05:00 and then every 5 minutes.
func newCheckFixture(t *testing.T, change func(*leapmuxv1.AutomationSpec), opts ...setupOption) *eventsFixture {
	t.Helper()
	spec := scratchSpec(checkEvent("check", 5*time.Minute))
	if change != nil {
		change(spec)
	}
	f := newEventsFixture(t, spec, opts...)
	f.lookAt(t, "check", "08:05:00")
	return f
}

func conditional(s *leapmuxv1.AutomationSpec) { withCondition(s) }

// The table "A check looked, and it found" of the plan, with both tables of the database after it.
func TestDecision_OfACheck(t *testing.T) {
	t.Parallel()
	t.Run("no problem", func(t *testing.T) {
		t.Parallel()
		f := newCheckFixture(t, nil)
		f.seedRun(t, "older", "check", runFailedAndEnded)
		f.exec(t, `UPDATE automation_runs SET sequence = 9`)
		f.at(t, "08:05:00")
		assert.Equal(t, []string{"check look-check in " + f.svc.HomeDir}, f.ran(), "in the home folder with Scratch")
		assert.Len(t, f.lines(t), 1)
		assert.Equal(t, db.AutomationEvent{
			AutomationID: "automation", EventID: "check", NextDueAt: sqltime.NewSQLiteTime(moment(t, "08:10:00")), SolvedAfterRun: sql.NullInt64{Int64: 9, Valid: true},
		}, f.event(t, "check"), "the runs before this moment do not count any more")
	})
	t.Run("a problem", func(t *testing.T) {
		t.Parallel()
		f := newCheckFixture(t, nil)
		f.checkGives(3, "/ is 93% full")
		f.at(t, "08:05:00")
		run := f.works(t)
		assert.Equal(t, "check", run.EventID)
		assert.Equal(t, "Problem of check", run.Title)
		assert.Equal(t, sql.NullInt64{Int64: 3, Valid: true}, run.ExitCode)
		assert.Equal(t, "/ is 93% full", run.CauseText)
		assert.False(t, run.PlannedAt.Valid)
		assert.Equal(t, moment(t, "08:05:00"), run.StartedAt.UTC())
		assert.Empty(t, run.CausedBy)
		assert.Empty(t, run.Branch)
		assert.Equal(t, int64(0), f.event(t, "check").SolvedAfterRun.Int64)

		f.at(t, "08:10:00")
		f.at(t, "09:00:00")
		assert.Len(t, f.ran(), 1, "it never looks while its own run works")
	})
	t.Run("the check itself failed", func(t *testing.T) {
		t.Parallel()
		f := newCheckFixture(t, conditional)
		f.checkGives(127, "sh: gh: not found")
		for i := range 4 {
			f.at(t, fmt.Sprintf("08:%02d:00", 5*(i+1)))
			event := f.event(t, "check")
			assert.Equal(t, int64(i+1), event.Failures)
			assert.Equal(t, moment(t, "08:05:00"), event.FailingSince.Time.UTC())
			assert.Equal(t, "sh: gh: not found", event.Failure)
			f.requireDue(t, "check", fmt.Sprintf("08:%02d:00", 5*(i+2)), "the interval stays")
		}
		f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'check/check', '2030-01-01T00:00:00.000Z')`)
		f.checkGives(0, "")
		f.at(t, "08:25:00")
		event := f.event(t, "check")
		assert.Zero(t, event.Failures)
		assert.False(t, event.FailingSince.Valid)
		assert.Empty(t, event.Failure)
		assert.Empty(t, f.snoozes(t), "the entry goes with the next answer")
		assert.Empty(t, f.lines(t))
		assert.Len(t, f.ran(), 5, "nobody asked the condition")
	})
	t.Run("a folder that is no path", func(t *testing.T) {
		t.Parallel()
		f := newCheckFixture(t, func(s *leapmuxv1.AutomationSpec) { s.Launch.Scratch, s.Launch.WorkingDir = false, "not/absolute" })
		f.at(t, "08:05:00")
		assert.Empty(t, f.ran())
		assert.Equal(t, int64(1), f.event(t, "check").Failures)
		assert.Contains(t, f.event(t, "check").Failure, "must be absolute")
	})
	t.Run("a problem, and a run of it works meanwhile", func(t *testing.T) {
		t.Parallel()
		f := newCheckFixture(t, nil)
		f.seedRun(t, "older", "check", runEndedClosed)
		f.commands.check = func(context.Context, *leapmuxv1.AutomationCheck) (*leapmuxv1.AutomationCommandOutcome, error) {
			// The user continues the old run while the check looks.
			f.exec(t, `UPDATE automation_runs SET status = 2, ended_at = NULL, released_at = NULL`)
			return checkEnds(1, ""), nil
		}
		before := f.event(t, "check")
		f.at(t, "08:05:00")
		assert.Len(t, f.lines(t), 1, "no line and no run")
		assert.Equal(t, before, f.event(t, "check"), "the check stays due")
	})
}

// A problem that stays: 3 runs, then the pause, and the looks go on. A look without a problem ends the pause.
func TestDecision_AProblemThatNoRunSolves(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, nil)
	f.checkGives(1, "")
	f.at(t, "08:05:00")
	for i := range 3 {
		run := f.finishes(t)
		require.Len(t, f.lines(t), i+1)
		assert.Equal(t, run.EndedAt.Time.Add(30*time.Minute).UTC(), f.event(t, "check").NextDueAt.UTC(), "it looks half an hour after the end, whatever its interval is")
		f.passes(t, 30*time.Minute-time.Second)
		assert.Len(t, f.ran(), i+1)
		f.passes(t, time.Second)
		assert.Len(t, f.ran(), i+2)
	}
	require.Len(t, f.lines(t), 3, "the event pauses")
	for range 3 {
		f.passes(t, 5*time.Minute)
	}
	assert.Len(t, f.ran(), 7, "it looks on in its interval")
	require.Len(t, f.lines(t), 3)
	assert.Nil(t, f.automation(t).PauseReason)

	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'problem/check', '2030-01-01T00:00:00.000Z')`)
	f.checkGives(0, "")
	f.passes(t, 5*time.Minute)
	assert.Empty(t, f.snoozes(t))
	f.checkGives(1, "")
	for i := range 3 {
		f.passes(t, 30*time.Minute)
		require.Len(t, f.lines(t), i+4, "the next problem has 3 runs again")
		f.finishes(t)
	}
	f.passes(t, 30*time.Minute)
	assert.Len(t, f.lines(t), 6)
}

// Only the runs that ended count, and never a line without a run.
func TestDecision_WhatCountsAsARunWithoutASolution(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, func(s *leapmuxv1.AutomationSpec) { s.Events = append(s.Events, checkEvent("other", time.Hour)) })
	f.exec(t, `DELETE FROM automation_events WHERE event_id = 'other'`)
	for i, id := range []string{"a", "b"} {
		f.seedRun(t, id, "check", runFailedAndEnded)
		f.seedRun(t, "of-other-"+id, "other", runFailedAndEnded)
		_, err := f.engine().addLine(t.Context(), f.svc.Queries, "automation", lineConditionNotMet, runCause{eventID: "check", title: "line"}, "", "", f.clock.Now().Add(time.Duration(i)*time.Second))
		require.NoError(t, err)
	}
	f.checkGives(1, "")
	f.at(t, "08:05:00")
	assert.Len(t, f.lines(t), 7, "these are 2 runs of this event, so a third one starts")
}

// The table "A time is due" of the plan.
func TestDecision_OfATime(t *testing.T) {
	t.Parallel()
	daily := func(change func(*leapmuxv1.AutomationSchedule)) *leapmuxv1.AutomationEvent {
		event := timeEvent("time", "daily 09:00")
		if change != nil {
			change(event.GetTime())
		}
		return event
	}
	noAbsence := func(s *leapmuxv1.AutomationSchedule) { s.RunAfterAbsence = false }
	delay := func(s *leapmuxv1.AutomationSchedule) { s.RandomDelaySeconds = 3600 }
	for name, tc := range map[string]struct {
		event  *leapmuxv1.AutomationEvent
		shared bool
		older  string // The state of an older run of "busy", or "".
		busy   string
		draw   int64
		at     string
		want   leapmuxv1.AutomationRunStatus
		title  string
		notice string
	}{
		"on time":                                {event: daily(nil), at: "09:00:00", want: runWorking, title: "Daily at 09:00"},
		"two minutes later":                      {event: daily(nil), at: "09:02:00", want: runWorking, title: "Daily at 09:00"},
		"one second later than on time":          {event: daily(nil), at: "09:02:01", want: runWorking, title: "Daily at 09:00 · Late by 2 minutes"},
		"late":                                   {event: daily(nil), at: "11:40:30", want: runWorking, title: "Daily at 09:00 · Late by 2 hours 40 minutes"},
		"on time, without a run after absences":  {event: daily(noAbsence), at: "09:02:00", want: runWorking, title: "Daily at 09:00"},
		"late, without a run after absences":     {event: daily(noAbsence), at: "09:02:01", want: lineMissed, title: "Daily at 09:00", notice: reasonMissed},
		"late for its draw, inside of its range": {event: daily(delay), draw: 420, at: "09:55:00", want: runWorking, title: "Daily at 09:00"},
		"at the end of its range":                {event: daily(delay), draw: 420, at: "10:02:00", want: runWorking, title: "Daily at 09:00"},
		"late, counted from the end of its range": {
			event: daily(delay), draw: 420, at: "10:03:30", want: runWorking, title: "Daily at 09:00 · Late by 3 minutes",
		},
		"its run works still":                 {event: daily(nil), older: runWorks, busy: "time", at: "09:00:00", want: lineSkipped, title: "Daily at 09:00", notice: reasonRunBefore},
		"its run starts still":                {event: daily(nil), older: runStarts, busy: "time", at: "09:00:00", want: lineSkipped, title: "Daily at 09:00", notice: reasonRunBefore},
		"another run in its own folder":       {event: daily(nil), older: runWorks, busy: "other", at: "09:00:00", want: runWorking, title: "Daily at 09:00"},
		"another run in the same folder":      {event: daily(nil), shared: true, older: runWorks, busy: "other", at: "09:00:00", want: lineSkipped, title: "Daily at 09:00", notice: "Another run works in this folder."},
		"a run by hand in the same folder":    {event: daily(nil), shared: true, older: runWorks, busy: "", at: "09:00:00", want: lineSkipped, title: "Daily at 09:00", notice: "Another run works in this folder."},
		"late, and its run works still":       {event: daily(noAbsence), older: runWorks, busy: "time", at: "10:00:00", want: lineMissed, title: "Daily at 09:00", notice: reasonMissed},
		"its run ended, with an open program": {event: daily(nil), older: runEndedOpen, busy: "time", at: "09:00:00", want: runWorking, title: "Daily at 09:00"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := scratchSpec(tc.event)
			if tc.shared {
				spec = sharedSpec(t, tc.event)
			}
			f := newEventsFixture(t, spec)
			if tc.draw != 0 {
				f.exec(t, `UPDATE automation_events SET next_due_at = ?`, sqltime.NewSQLiteTime(moment(t, "09:00:00").Add(time.Duration(tc.draw)*time.Second)))
			}
			if tc.older != "" {
				f.seedRun(t, "older", tc.busy, tc.older)
				f.exec(t, `UPDATE automation_runs SET user_input_at = started_at`) // No time limit ends it.
			}
			f.at(t, tc.at)
			line := f.newest(t)
			if tc.want == runWorking {
				line = f.works(t)
			} else {
				assert.Equal(t, line.StartedAt.Time, line.EndedAt.Time)
				assert.True(t, line.CleanedAt.Valid, "nothing is left to stop or to clean up")
				assert.Empty(t, line.AgentID)
			}
			assert.Equal(t, tc.want, line.Status)
			assert.Equal(t, tc.title, line.Title)
			assert.Equal(t, tc.notice, line.Notice)
			assert.Equal(t, moment(t, "09:00:00"), line.PlannedAt.Time.UTC())
			assert.Equal(t, moment(t, tc.at), line.StartedAt.UTC())
			f.requireDue(t, "time", "29 09:00:00", "the next planned time")
			assert.Empty(t, f.ran(), "a time runs no command")
		})
	}
}

// A sleep of 3 days gives one run for the newest missed time, or one line.
func TestDecision_AfterAnAbsence(t *testing.T) {
	t.Parallel()
	for _, runs := range []bool{true, false} {
		for name, away := range map[string]func(*eventsFixture, bool){
			"a sleep of the machine": func(*eventsFixture, bool) {},
			"without the Hub":        func(f *eventsFixture, begins bool) { f.connects(!begins) },
		} {
			t.Run(fmt.Sprintf("%s, %v", name, runs), func(t *testing.T) {
				t.Parallel()
				event := timeEvent("time", "daily 09:00")
				event.GetTime().RunAfterAbsence = runs
				f := newEventsFixture(t, scratchSpec(event))
				away(f, true)
				f.at(t, "31 10:30:00")
				away(f, false)
				f.tick(t)
				require.Len(t, f.lines(t), 1, "only the newest planned time counts")
				line := f.newest(t)
				assert.Equal(t, moment(t, "31 09:00:00"), line.PlannedAt.Time.UTC())
				if runs {
					assert.Equal(t, "Daily at 09:00 · Late by 1 hour 30 minutes", line.Title)
				} else {
					assert.Equal(t, lineMissed, line.Status)
				}
				assert.Equal(t, time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC), f.event(t, "time").NextDueAt.UTC())
			})
		}
	}
}

// A save makes the random delay smaller after the draw. The drawn moment stays, and it is not late then.
func TestDecision_ASmallerDelayAfterTheDraw(t *testing.T) {
	t.Parallel()
	for _, runAfterAbsence := range []bool{false, true} {
		t.Run(fmt.Sprintf("a run after an absence: %v", runAfterAbsence), func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, scratchSpec())
			f.draws = []int64{40 * 60}
			f.save(t, func(s *leapmuxv1.AutomationSpec) {
				event := delayed(timeEvent("time", "daily 09:00"), time.Hour)
				event.GetTime().RunAfterAbsence = runAfterAbsence
				s.Events = []*leapmuxv1.AutomationEvent{event}
			})
			f.at(t, "09:05:00")
			f.save(t, func(s *leapmuxv1.AutomationSpec) { s.Events[0].GetTime().RandomDelaySeconds = 0 })
			f.requireDue(t, "time", "09:40:00", "the drawn moment stays")
			f.at(t, "09:42:00")
			assert.Equal(t, "Daily at 09:00", f.works(t).Title)
		})
	}
}

// A Hub that is away for a moment changes nothing, and one that is away longer counts as an absence.
func TestDecision_AShortStopOfTheConnection(t *testing.T) {
	t.Parallel()
	for away, want := range map[string][2]string{
		"09:00:30":    {"Hourly", "2026-12-28T09:00:00Z"},
		"09:10:00":    {"Hourly · Late by 10 minutes", "2026-12-28T09:00:00Z"},
		"10:01:00":    {"Hourly", "2026-12-28T10:00:00Z"},
		"11:00:00":    {"Hourly", "2026-12-28T11:00:00Z"},
		"11:20:00":    {"Hourly · Late by 20 minutes", "2026-12-28T11:00:00Z"},
		"30 11:20:00": {"Hourly · Late by 20 minutes", "2026-12-30T11:00:00Z"},
	} {
		t.Run(away, func(t *testing.T) {
			t.Parallel()
			event := timeEvent("time", "0 * * * *")
			event.Title = "Hourly"
			f := newEventsFixture(t, scratchSpec(event))
			f.at(t, "08:59:00")
			f.connects(false)
			f.at(t, away)
			assert.Empty(t, f.lines(t))
			f.connects(true)
			f.tick(t)
			require.Len(t, f.lines(t), 1)
			assert.Equal(t, want[0], f.newest(t).Title)
			assert.Equal(t, want[1], f.newest(t).PlannedAt.Time.UTC().Format(time.RFC3339))
		})
	}
}

// Each planned time starts once, also when its delay is longer than the time until the next one.
func TestDecision_EachTimeStartsOnce(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(delayed(timeEvent("time", "* * * * *"), time.Hour)))
	planned := []string{}
	for range 6 * 60 / 5 {
		f.passes(t, 5*time.Second)
		if lines := f.lines(t); len(lines) > len(planned) {
			require.Len(t, lines, len(planned)+1)
			planned = append(planned, f.finishesNow(t).PlannedAt.Time.UTC().Format("15:04:05"))
		}
	}
	assert.Equal(t, []string{"08:01:00", "08:02:00", "08:03:00", "08:04:00", "08:05:00", "08:06:00"}, planned)
	assert.NotContains(t, f.statuses(t), lineSkipped)
}

// finishesNow stops the newest run, so the next one can start at once.
func (f *eventsFixture) finishesNow(t *testing.T) db.AutomationRun {
	t.Helper()
	run := f.works(t)
	f.turn(t, run.AgentID, false)
	require.NoError(t, f.engine().stopRun(t.Context(), run.ID))
	require.NoError(t, f.engine().stops.wait(t.Context(), run.ID))
	return run
}

// Neither a daily time nor Run Now pauses anything, however often it runs. A failed or a stopped run starts no second one
// for its time.
func TestDecision_ATimeNeverPauses(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 09:00")))
	for day := range 4 {
		f.at(t, fmt.Sprintf("%d 09:00:00", 28+day))
		require.Len(t, f.lines(t), day+1)
		run := f.works(t)
		if day == 1 {
			f.crash(t, run.AgentID)
		} else {
			f.finishesNow(t)
		}
		f.passes(t, time.Hour)
		require.Len(t, f.lines(t), day+1, "one run for each time")
	}
	assert.Nil(t, f.automation(t).PauseReason)
}

// The condition is the last question. It is met, not met, or failed.
func TestDecision_TheCondition(t *testing.T) {
	t.Parallel()
	for _, eventID := range []string{"check", "time"} {
		for name, tc := range map[string]struct {
			code    int32
			status  leapmuxv1.AutomationRunStatus
			failure string
		}{
			"met":     {0, runWorking, ""},
			"not met": {1, lineConditionNotMet, ""},
			"failed":  {2, lineConditionFailed, "The condition ended with the exit code 2.\ngh: no sign-in"},
		} {
			t.Run(eventID+", "+name, func(t *testing.T) {
				t.Parallel()
				event := checkEvent("check", 5*time.Minute)
				if eventID == "time" {
					event = timeEvent("time", "daily 09:00")
				}
				f := newEventsFixture(t, withCondition(scratchSpec(event)))
				f.lookAt(t, "check", "09:00:00")
				f.checkGives(1, "93%")
				f.conditionGives(tc.code, map[bool]string{true: "gh: no sign-in"}[tc.code == 2])
				f.at(t, "09:00:00")
				assert.Equal(t, 1, countOf(f.ran(), "condition is-monday in "+f.svc.HomeDir))
				line := f.newest(t)
				if tc.status == runWorking {
					line = f.works(t)
				}
				assert.Len(t, f.lines(t), 1)
				assert.Equal(t, tc.status, line.Status)
				assert.Equal(t, tc.failure, line.Failure)
				if eventID == "check" {
					assert.Equal(t, int64(1), line.ExitCode.Int64)
					assert.Equal(t, map[bool]string{true: "", false: "93%"}[tc.status == lineConditionFailed], line.CauseText)
					assert.Equal(t, "Problem of check", line.Title)
				} else {
					assert.Equal(t, moment(t, "09:00:00"), line.PlannedAt.Time.UTC())
					f.requireDue(t, "time", "29 09:00:00", "the time is over in each case")
				}
				row := f.automation(t)
				assert.Equal(t, tc.failure, row.ConditionFailure)
				assert.Equal(t, tc.failure != "", row.ConditionFailingSince.Valid)
				assert.Equal(t, int64(1), row.Revision, "the user changed nothing")
			})
		}
	}
}

func countOf(all []string, one string) int {
	n := 0
	for _, s := range all {
		if s == one {
			n++
		}
	}
	return n
}

// Nobody asks the condition for a line "Missed" or "Skipped", and not for an event that paused.
func TestDecision_TheConditionIsTheLastQuestion(t *testing.T) {
	t.Parallel()
	missed := timeEvent("missed", "daily 09:00")
	missed.GetTime().RunAfterAbsence = false
	f := newEventsFixture(t, withCondition(scratchSpec(missed, timeEvent("skipped", "daily 10:00"), checkEvent("paused", 5*time.Minute))))
	f.seedRun(t, "works", "skipped", runWorks)
	f.exec(t, `UPDATE automation_runs SET user_input_at = started_at`)
	for _, id := range []string{"a", "b", "c"} {
		f.seedRun(t, id, "paused", runFailedAndEnded)
	}
	f.checkGives(1, "")
	f.at(t, "10:00:00")
	f.tick(t)
	assert.Contains(t, f.statuses(t), lineMissed)
	assert.Contains(t, f.statuses(t), lineSkipped)
	assert.Len(t, f.lines(t), 6)
	assert.False(t, slices.Contains(f.ran(), "condition is-monday in "+f.svc.HomeDir))
}

// Two events at the same moment ask two times, each for itself.
func TestDecision_EachEventAsksForItself(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, withCondition(scratchSpec(timeEvent("a", "daily 09:00"), timeEvent("b", "daily 09:00"))))
	f.conditionGives(1, "")
	f.at(t, "09:00:00")
	assert.Len(t, f.ran(), 2)
	assert.Equal(t, []leapmuxv1.AutomationRunStatus{lineConditionNotMet, lineConditionNotMet}, f.statuses(t))
}

// A condition that takes its whole minute makes no time late.
func TestDecision_ASlowConditionMakesNoTimeLate(t *testing.T) {
	t.Parallel()
	event := timeEvent("time", "daily 09:00")
	event.GetTime().RunAfterAbsence = false
	f := newEventsFixture(t, withCondition(scratchSpec(event)))
	f.commands.ask = func(context.Context) (*leapmuxv1.AutomationCommandOutcome, error) {
		f.clock.jump(70 * time.Second)
		return conditionEnds(0, ""), nil
	}
	f.at(t, "09:01:30")
	run := f.works(t)
	assert.Equal(t, "Daily at 09:00", run.Title)
	assert.Equal(t, moment(t, "09:02:40"), run.StartedAt.UTC())
}

// What is in the way after the answer of the condition: a time gets "Skipped", and a check stays due.
func TestDecision_ARunComesInTheWayDuringTheCondition(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		event *leapmuxv1.AutomationEvent
		begin func(*testing.T, *eventsFixture)
		lines []leapmuxv1.AutomationRunStatus
	}{
		"Run Now in a shared folder, for a time": {
			timeEvent("event", "daily 09:00"),
			func(t *testing.T, f *eventsFixture) { f.seedRun(t, "by-hand", "", runWorks) },
			[]leapmuxv1.AutomationRunStatus{runFinished, runWorking, lineSkipped},
		},
		"the user continues an old run, for a time": {
			timeEvent("event", "daily 09:00"),
			func(t *testing.T, f *eventsFixture) {
				f.exec(t, `UPDATE automation_runs SET status = 2, ended_at = NULL, released_at = NULL`)
			},
			[]leapmuxv1.AutomationRunStatus{runWorking, lineSkipped},
		},
		"the user continues an old run, for a check": {
			checkEvent("event", 5*time.Minute),
			func(t *testing.T, f *eventsFixture) {
				f.exec(t, `UPDATE automation_runs SET status = 2, ended_at = NULL, released_at = NULL`)
			},
			[]leapmuxv1.AutomationRunStatus{runWorking},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, withCondition(sharedSpec(t, tc.event)))
			f.seedRun(t, "older", "event", runEndedClosed)
			f.checkGives(1, "")
			f.commands.ask = func(context.Context) (*leapmuxv1.AutomationCommandOutcome, error) {
				tc.begin(t, f)
				return conditionEnds(0, ""), nil
			}
			before := f.event(t, "event")
			f.at(t, "09:00:00")
			assert.Equal(t, tc.lines, f.statuses(t))
			if tc.event.GetCheck() != nil {
				assert.Equal(t, before, f.event(t, "event"))
			}
		})
	}
}

// A problem that is still there keeps its line, with the first and the last question. After a look without a problem, the
// next problem gets a new line, and so does an event after its run.
func TestDecision_AProblemKeepsItsLine(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, conditional)
	f.checkGives(1, "0 changes")
	f.conditionGives(1, "")
	for i := range 12 {
		f.at(t, fmt.Sprintf("%02d:%02d:00", 8+(5*(i+1))/60, 5*(i+1)%60))
	}
	require.Len(t, f.lines(t), 1)
	line := f.newest(t)
	assert.Equal(t, moment(t, "08:05:00"), line.StartedAt.UTC())
	assert.Equal(t, moment(t, "09:00:00"), line.EndedAt.Time.UTC())

	f.checkGives(4, "1 change")
	f.conditionGives(7, "broken")
	f.passes(t, 5*time.Minute)
	require.Len(t, f.lines(t), 1)
	line = f.newest(t)
	assert.Equal(t, lineConditionFailed, line.Status)
	assert.Equal(t, int64(4), line.ExitCode.Int64)
	assert.Empty(t, line.CauseText)
	assert.Equal(t, "The condition ended with the exit code 7.\nbroken", line.Failure)

	f.conditionGives(1, "")
	f.passes(t, 5*time.Minute)
	require.Len(t, f.lines(t), 1)
	line = f.newest(t)
	assert.Equal(t, lineConditionNotMet, line.Status)
	assert.Equal(t, "1 change", line.CauseText)
	assert.Empty(t, line.Failure)

	f.checkGives(0, "")
	f.passes(t, 5*time.Minute)
	f.checkGives(1, "")
	f.passes(t, 5*time.Minute)
	assert.Len(t, f.lines(t), 2, "another problem has another line")

	f.conditionGives(0, "")
	f.passes(t, 5*time.Minute)
	assert.Equal(t, runWorking, f.works(t).Status, "the run starts when the condition is met")
	f.finishes(t)
	f.conditionGives(1, "")
	f.passes(t, 30*time.Minute)
	assert.Equal(t, []leapmuxv1.AutomationRunStatus{lineConditionNotMet, lineConditionNotMet, runFinished, lineConditionNotMet}, f.statuses(t))
	assert.Equal(t, 1, mustUnsolved(t, f), "a line counts never as a run")
}

// Each planned time has its own line.
func TestDecision_EachTimeHasItsLine(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, withCondition(scratchSpec(timeEvent("time", "daily 09:00"))))
	f.conditionGives(1, "")
	f.at(t, "09:00:00")
	f.at(t, "29 09:00:00")
	lines := f.lines(t)
	require.Len(t, lines, 2)
	for i, planned := range []string{"09:00:00", "29 09:00:00"} {
		assert.Equal(t, lineConditionNotMet, lines[i].Status)
		assert.Equal(t, moment(t, planned), lines[i].PlannedAt.Time.UTC())
		assert.Equal(t, lines[i].StartedAt.Time, lines[i].EndedAt.Time)
	}
}

func mustUnsolved(t *testing.T, f *eventsFixture) int {
	t.Helper()
	unsolved, err := readUnsolvedRuns(t.Context(), f.svc.Queries, "automation", "check", f.event(t, "check").SolvedAfterRun.Int64)
	require.NoError(t, err)
	return unsolved.count
}

// The entry of a condition that fails in Needs Attention.
func TestDecision_TheEntryOfTheCondition(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, func(s *leapmuxv1.AutomationSpec) {
		withCondition(s)
		s.Events = append(s.Events, timeEvent("time", "daily 09:00"))
	})
	entry := func() (string, string) {
		row := f.automation(t)
		if !row.ConditionFailingSince.Valid {
			return "", row.ConditionFailure
		}
		return row.ConditionFailingSince.Time.UTC().Format("15:04"), row.ConditionFailure
	}
	entryIs := func(wantSince, wantText, why string) {
		t.Helper()
		since, text := entry()
		assert.Equal(t, wantSince, since, why)
		assert.Equal(t, wantText, text, why)
	}
	dismiss := func() {
		f.exec(t, `UPDATE automations SET condition_failing_since = NULL, condition_failure = ''`)
	}
	const failed = "The condition ended with the exit code 2.\n"
	f.checkGives(1, "")
	f.conditionGives(2, "one")
	f.at(t, "08:05:00")
	entryIs("08:05", failed+"one", "the first failure")
	f.conditionGives(2, "two")
	f.at(t, "08:10:00")
	entryIs("08:05", failed+"two", "the text follows")
	dismiss()
	f.at(t, "08:15:00")
	entryIs("", "", "a further failure of the same line does not bring it back")
	f.at(t, "09:00:00")
	entryIs("09:00", failed+"two", "the failure of another event does")
	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'condition', '2030-01-01T00:00:00.000Z')`)
	f.conditionGives(1, "")
	f.at(t, "09:05:00")
	entryIs("", "", "each answer ends it, also one that is not met")
	assert.Empty(t, f.snoozes(t))
	f.conditionGives(2, "three")
	f.at(t, "09:10:00")
	entryIs("09:10", failed+"three", "a line that changes to failed brings it back")
	f.save(t, func(s *leapmuxv1.AutomationSpec) { s.OnlyIf.Command = "other" })
	entryIs("09:10", failed+"three", "a save that changes the condition does not end it")
	f.save(t, func(s *leapmuxv1.AutomationSpec) { s.OnlyIf = nil })
	entryIs("", "", "a save that removes the condition does")
	f.save(t, func(s *leapmuxv1.AutomationSpec) { withCondition(s) })
	f.checkGives(0, "")
	f.passes(t, 5*time.Minute)
	f.checkGives(1, "")
	f.passes(t, 5*time.Minute)
	entryIs("09:20", failed+"three", "another problem has another line")
	f.conditionGives(0, "")
	f.passes(t, 5*time.Minute)
	entryIs("", "", "a condition that is met ends it")
	f.works(t)
}

// The user writes to the ended run of an event in the moment in which the next run closes it. The old run works again, and
// the engine decides again at once: a time is skipped, a check stays due, and Run Now gives its text to the agent.
func TestDecision_AMessageToTheRunThatItCloses(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		event   *leapmuxv1.AutomationEvent
		eventID string
		start   func(*testing.T, *eventsFixture)
		want    []leapmuxv1.AutomationRunStatus
		texts   []string
	}{
		"a time": {
			timeEvent("event", "daily 09:00"), "event", func(t *testing.T, f *eventsFixture) { f.at(t, "09:00:00") },
			[]leapmuxv1.AutomationRunStatus{runWorking, lineSkipped}, nil,
		},
		"a check": {
			checkEvent("event", 5*time.Minute), "event", func(t *testing.T, f *eventsFixture) {
				f.lookAt(t, "event", "08:05:00")
				f.checkGives(1, "a problem")
				f.at(t, "08:05:00")
			},
			[]leapmuxv1.AutomationRunStatus{runWorking}, nil,
		},
		"Run Now": {
			timeEvent("event", "daily 09:00"), "", func(t *testing.T, f *eventsFixture) {
				assert.Equal(t, "older-", f.runNow(t, userCaller(), "request", "look also at the logs").ID)
			},
			[]leapmuxv1.AutomationRunStatus{runWorking}, []string{"look also at the logs"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			option, between := justBefore("ListAgentIDsOfRun")
			f := newEventsFixture(t, scratchSpec(tc.event), option)
			older := f.olderRun(t, tc.eventID)
			f.pass(t, 11*time.Second)
			require.Equal(t, runFinished, f.newest(t).Status)
			sends := func() { require.Empty(t, f.send(t, userCaller(), messageTo(older.AgentID, "in", "go on"))) }
			between.Store(&sends)
			tc.start(t, f)
			require.Nil(t, between.Load())
			assert.Equal(t, tc.want, f.statuses(t))
			assert.Empty(t, f.engine().faults, "no fault, so nothing waits a minute")
			testutil.RequireEventually(t, func() bool { return len(f.texts()) > 0 }, "the message arrives")
			assert.Equal(t, older.AgentID+": go on", f.texts()[0])
			assert.True(t, f.svc.Agents.HasAgent(older.AgentID))
			for _, text := range tc.texts {
				f.turn(t, older.AgentID, false)
				_, err := f.svc.InputQueue.TurnEnded(t.Context(), older.AgentID)
				require.NoError(t, err)
				testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), older.AgentID+": "+text) }, "the text of Run Now follows")
			}
		})
	}
}

// Section 3.23 "A time is due": a working run of this time (row 2 -> SKIPPED) wins over
// the tidies_memory minimum-changes / memory-off / not-ready checks (row 3).
func TestDecision_TidiesMemory_BusyRunBeatsTidyCheck(t *testing.T) {
	t.Parallel()
	newTidyFixture := func(t *testing.T, withStore, memoryOn bool) *eventsFixture {
		t.Helper()
		spec := scratchSpec(timeEvent("time", "daily 09:00"))
		spec.TidiesMemory = true
		f := newEventsFixture(t, spec)
		if withStore {
			f.opensAccountStore(t)
			writeObjects(t, f.svc.AccountStore, "memory-settings", &leapmuxv1.StoredObject{
				ObjectId:  "memory/settings",
				ChangedBy: changedByUser(),
				Body: &leapmuxv1.StoredObject_MemorySettings{MemorySettings: &leapmuxv1.MemorySettings{
					Enabled: memoryOn,
				}},
			})
		}
		return f
	}

	for name, tc := range map[string]struct {
		withStore bool
		memoryOn  bool
	}{
		"fewer than 10 changed entries": {withStore: true, memoryOn: true},
		"memory off":                    {withStore: true, memoryOn: false},
		"account store not ready":       {withStore: false, memoryOn: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newTidyFixture(t, tc.withStore, tc.memoryOn)
			f.seedRun(t, "older", "time", runWorks)
			f.exec(t, `UPDATE automation_runs SET user_input_at = started_at`)

			f.at(t, "09:00:00")

			line := f.newest(t)
			assert.Equal(t, lineSkipped, line.Status)
			assert.Equal(t, reasonRunBefore, line.Notice)
			assert.Equal(t, moment(t, "09:00:00"), line.PlannedAt.Time.UTC())
			f.requireDue(t, "time", "29 09:00:00", "the next planned time")
		})
	}

	t.Run("no busy run still records too few changes", func(t *testing.T) {
		t.Parallel()
		f := newTidyFixture(t, true, true)
		f.at(t, "09:00:00")
		line := f.newest(t)
		assert.Equal(t, lineTooFewChanges, line.Status)
		assert.Contains(t, line.Notice, "Only 0 entries changed")
		f.requireDue(t, "time", "29 09:00:00", "the next planned time")
	})
}
