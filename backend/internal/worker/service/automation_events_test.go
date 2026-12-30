package service

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestNextLookAndLookNow(t *testing.T) {
	t.Parallel()
	const interval = 5 * time.Minute
	due := moment(t, "08:03:20")
	for now, want := range map[string]string{
		"08:03:20": "08:08:20", "08:03:21": "08:08:20", "08:08:19": "08:08:20", "08:08:20": "08:13:20",
		"12:00:00": "12:03:20", "31 23:59:59": "32 00:03:20",
		"08:00:00": "08:08:20", // A clock that went back.
	} {
		if want == "32 00:03:20" {
			assert.Equal(t, time.Date(2027, 1, 1, 0, 3, 20, 0, time.UTC), nextLook(due, interval, moment(t, now)).UTC(), now)
			continue
		}
		assert.Equal(t, moment(t, want), nextLook(due, interval, moment(t, now)).UTC(), now)
	}
	for now, want := range map[string]string{
		"08:03:20": "08:03:20", "09:00:00": "08:03:20", // It is due already, and it keeps its moment.
		"08:03:19": "07:58:20", "08:00:00": "07:58:20", "07:58:20": "07:58:20", "06:00:00": "05:58:20",
	} {
		assert.Equal(t, moment(t, want), lookNow(due, interval, moment(t, now)).UTC(), now)
	}
}

// The first look lies inside of the first interval, at a place that only the ID decides.
func TestFirstLook(t *testing.T) {
	t.Parallel()
	seen := map[time.Time]bool{}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		check := checkEvent(id, time.Minute).GetCheck()
		at := firstLook(id, check, start)
		assert.False(t, at.Before(start))
		assert.True(t, at.Before(start.Add(time.Minute)))
		assert.Equal(t, at, firstLook(id, check, start))
		seen[at.Truncate(time.Second)] = true
	}
	assert.Len(t, seen, 5, "the checks of one save look in different seconds")
}

// timeRow is the row of a time event with its two moments.
func timeRow(t *testing.T, planned, due string) db.AutomationEvent {
	t.Helper()
	return db.AutomationEvent{PlannedAt: sqltime.SQLiteNullTimeOf(moment(t, planned)), NextDueAt: sqltime.NewSQLiteTime(moment(t, due))}
}

func delayed(event *leapmuxv1.AutomationEvent, delay time.Duration) *leapmuxv1.AutomationEvent {
	event.GetTime().RandomDelaySeconds = uint32(delay / time.Second)
	return event
}

// A time moves only when a newer planned time passed, or when the clock is another one than at its draw.
func TestCorrectMoment_OfATime(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec())
	const draw = 7 * 60
	for name, tc := range map[string]struct {
		event        *leapmuxv1.AutomationEvent
		planned, due string
		created, now string
		// wantPlanned is empty when nothing changes.
		wantPlanned, wantDue string
	}{
		"it is ahead":                             {timeEvent("t", "daily 09:00"), "09:00:00", "09:00:00", "08:00:00", "08:30:00", "", ""},
		"it is due":                               {timeEvent("t", "daily 09:00"), "09:00:00", "09:00:00", "08:00:00", "09:00:00", "", ""},
		"it is late":                              {timeEvent("t", "daily 09:00"), "09:00:00", "09:00:00", "08:00:00", "23:00:00", "", ""},
		"a day was missed":                        {timeEvent("t", "daily 09:00"), "09:00:00", "09:00:00", "08:00:00", "29 09:00:00", "29 09:00:00", "29 09:07:00"},
		"three days were missed":                  {timeEvent("t", "daily 09:00"), "09:00:00", "09:00:00", "08:00:00", "31 12:00:00", "31 09:00:00", "31 09:07:00"},
		"between both moments":                    {delayed(timeEvent("t", "daily 09:00"), time.Hour), "09:00:00", "09:40:00", "08:00:00", "09:10:00", "", ""},
		"an absence over both moments":            {delayed(timeEvent("t", "daily 09:00"), time.Hour), "09:00:00", "09:40:00", "08:00:00", "12:00:00", "", ""},
		"an absence into the range of a new time": {delayed(timeEvent("t", "daily 09:00"), time.Hour), "09:00:00", "09:40:00", "08:00:00", "29 09:03:00", "29 09:00:00", "29 09:07:00"},
		"the clock was ahead":                     {timeEvent("t", "daily 09:00"), "30 09:00:00", "30 09:00:00", "08:00:00", "28 10:00:00", "29 09:00:00", "29 09:07:00"},
		"the clock was ahead by hours":            {timeEvent("t", "0 * * * *"), "20:00:00", "20:00:00", "08:00:00", "10:30:00", "11:00:00", "11:07:00"},
		"the clock was ahead at the creation":     {timeEvent("t", "daily 09:00"), "30 09:00:00", "30 09:00:00", "29 12:00:00", "28 10:00:00", "29 09:00:00", "29 09:07:00"},
		"the time after a creation with a clock that was ahead": {timeEvent("t", "daily 09:00"), "29 09:00:00", "29 09:00:00", "29 12:00:00", "29 09:00:00", "", ""},
		"the clock was behind, and the time lies before the creation": {
			timeEvent("t", "daily 09:00"), "09:00:00", "09:00:00", "10:00:00", "10:06:00", "29 09:00:00", "29 09:07:00",
		},
		"the clock was behind, and a later time was missed": {
			timeEvent("t", "0 * * * *"), "09:00:00", "09:00:00", "10:10:00", "12:30:00", "12:00:00", "12:07:00",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f.draws = []int64{draw}
			if tc.event.GetTime().GetRandomDelaySeconds() == 0 {
				tc.event = delayed(tc.event, 10*time.Minute)
			}
			row := timeRow(t, tc.planned, tc.due)
			before := row
			changed, err := f.engine().correctMoment(&row, tc.event, moment(t, tc.created), moment(t, tc.now))
			require.NoError(t, err)
			require.Equal(t, tc.wantPlanned != "", changed)
			if !changed {
				assert.Equal(t, before, row)
				assert.Len(t, f.draws, 1, "no new draw")
				return
			}
			assert.Equal(t, timeRow(t, tc.wantPlanned, tc.wantDue), row)
			again, err := f.engine().correctMoment(&row, tc.event, moment(t, tc.created), moment(t, tc.now))
			require.NoError(t, err)
			assert.False(t, again, "a second look at the clock changes nothing")
		})
	}
}

func TestCorrectMoment_OfACheck(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec())
	for name, tc := range map[string]struct {
		interval, ahead time.Duration
		corrected       bool
	}{
		"it is due":                      {5 * time.Minute, -time.Hour, false},
		"the next look":                  {5 * time.Minute, 5 * time.Minute, false},
		"the 30 minutes after its run":   {5 * time.Minute, 30 * time.Minute, false},
		"later than any rule gives":      {5 * time.Minute, 30*time.Minute + time.Millisecond, true},
		"a long interval":                {24 * time.Hour, 24 * time.Hour, false},
		"later than its long interval":   {24 * time.Hour, 24*time.Hour + time.Millisecond, true},
		"the clock was ahead by a month": {5 * time.Minute, 30 * 24 * time.Hour, true},
	} {
		event := checkEvent("check", tc.interval)
		row := db.AutomationEvent{EventID: "check", SolvedAfterRun: sql.NullInt64{Int64: 7, Valid: true}, Failures: 2, NextDueAt: sqltime.NewSQLiteTime(start.Add(tc.ahead))}
		want := row
		if tc.corrected {
			want.NextDueAt = firstLook("check", event.GetCheck(), start)
		}
		changed, err := f.engine().correctMoment(&row, event, start, start)
		require.NoError(t, err)
		assert.Equal(t, tc.corrected, changed, name)
		assert.Equal(t, want, row, name)
	}
}

// A drawn start always comes before the next planned time.
func TestTimePlan_Start(t *testing.T) {
	t.Parallel()
	var limits []int64
	draw := func(n int64) int64 { limits = append(limits, n); return n - 1 }
	for expression, last := range map[string]string{"daily 09:00": "10:00:00", "*/5 * * * *": "09:04:59", "* * * * *": "09:00:59"} {
		plan, err := planOf(delayed(timeEvent("t", expression), time.Hour).GetTime())
		require.NoError(t, err)
		assert.Equal(t, moment(t, last), plan.start(moment(t, "09:00:00"), draw), expression)
		assert.Equal(t, moment(t, last), plan.lastStart(moment(t, "09:00:00")), expression)
	}
	assert.ElementsMatch(t, []int64{3601, 300, 60}, limits)
	exact, err := planOf(timeEvent("t", "daily 09:00").GetTime())
	require.NoError(t, err)
	assert.Equal(t, moment(t, "09:00:00"), exact.lastStart(moment(t, "09:00:00")))
	assert.True(t, exact.plans(moment(t, "09:00:00")))
	assert.False(t, exact.plans(moment(t, "09:00:01")))
	assert.False(t, exact.plans(moment(t, "08:59:59")))
}

// What a save changes in the state of a check.
func TestApplySpec_OfACheck(t *testing.T) {
	t.Parallel()
	const newest = 40
	check := func(s *leapmuxv1.AutomationSpec) *leapmuxv1.AutomationCheck { return s.GetEvents()[0].GetCheck() }
	for name, tc := range map[string]struct {
		change func(*leapmuxv1.AutomationSpec)
		// anew: it is a new check. moved: only its next look changes.
		anew, moved bool
	}{
		"another command":      {func(s *leapmuxv1.AutomationSpec) { check(s).Command = "other" }, true, false},
		"another shell":        {func(s *leapmuxv1.AutomationSpec) { check(s).Shell = "/bin/zsh" }, true, false},
		"another folder":       {func(s *leapmuxv1.AutomationSpec) { s.Launch.Scratch, s.Launch.WorkingDir = false, "/tmp" }, true, false},
		"another interval":     {func(s *leapmuxv1.AutomationSpec) { check(s).IntervalSeconds = 60 }, false, true},
		"another name":         {func(s *leapmuxv1.AutomationSpec) { s.Name = "Other" }, false, false},
		"another title":        {func(s *leapmuxv1.AutomationSpec) { s.Events[0].Title = "Other" }, false, false},
		"another instruction":  {func(s *leapmuxv1.AutomationSpec) { s.Instruction = "Other" }, false, false},
		"one more event":       {func(s *leapmuxv1.AutomationSpec) { s.Events = append(s.Events, checkEvent("new", time.Minute)) }, false, false},
		"a time in its place":  {func(s *leapmuxv1.AutomationSpec) { s.Events[0] = timeEvent("check", "daily 09:00") }, false, false},
		"the event is removed": {func(s *leapmuxv1.AutomationSpec) { s.Events = nil }, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEventsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
			first := f.event(t, "check")
			assert.Equal(t, firstLook("check", checkEvent("check", 5*time.Minute).GetCheck(), start), first.NextDueAt, "the first look at its offset")
			assert.Equal(t, sql.NullInt64{Valid: true}, first.SolvedAfterRun)

			f.seedRun(t, "older", "check", runEndedClosed)
			f.exec(t, `UPDATE automation_runs SET sequence = ?`, newest)
			f.exec(t, `UPDATE automation_events SET failures = 2, failing_since = '2026-12-28T07:00:00.000Z', failure = 'refused', solved_after_run = 3, next_due_at = '2026-12-28T08:02:00.000Z'`)
			before := f.event(t, "check")
			f.clock.jump(time.Minute)
			f.save(t, tc.change)

			if name == "the event is removed" {
				events, err := f.svc.Queries.ListAutomationEvents(t.Context(), "automation")
				require.NoError(t, err)
				assert.Empty(t, events)
				return
			}
			after := f.event(t, "check")
			now := f.clock.Now()
			switch {
			case name == "a time in its place":
				assert.Equal(t, moment(t, "09:00:00"), after.PlannedAt.Time.UTC())
				assert.False(t, after.SolvedAfterRun.Valid)
				assert.Zero(t, after.Failures)
			case tc.anew:
				assert.Equal(t, db.AutomationEvent{
					AutomationID: "automation", EventID: "check", SolvedAfterRun: sql.NullInt64{Int64: newest, Valid: true},
					NextDueAt: firstLook("check", check(f.spec(t)), now),
				}, after)
			case tc.moved:
				want := before
				want.NextDueAt = firstLook("check", check(f.spec(t)), now)
				assert.Equal(t, want, after)
			default:
				assert.Equal(t, before, after)
			}
			if name == "one more event" {
				assert.Equal(t, sql.NullInt64{Int64: newest, Valid: true}, f.event(t, "new").SolvedAfterRun)
			}
		})
	}
}

// What a save changes in the state of a time. Its planned time is 09:00, and it drew 09:20.
func TestApplySpec_OfATime(t *testing.T) {
	t.Parallel()
	schedule := func(s *leapmuxv1.AutomationSpec) *leapmuxv1.AutomationSchedule { return s.GetEvents()[0].GetTime() }
	const kept = ""
	for name, tc := range map[string]struct {
		change                         func(*leapmuxv1.AutomationSpec)
		before, between, plannedBefore string
		// plannedBetween is the planned time after a save between both moments.
		plannedBetween string
	}{
		"only another name":                       {func(s *leapmuxv1.AutomationSpec) { s.Name = "Other" }, kept, kept, "", ""},
		"what happens after an absence":           {func(s *leapmuxv1.AutomationSpec) { schedule(s).RunAfterAbsence = false }, kept, kept, "", ""},
		"another delay":                           {func(s *leapmuxv1.AutomationSpec) { schedule(s).RandomDelaySeconds = 600 }, "09:05:00", kept, "09:00:00", ""},
		"another zone":                            {func(s *leapmuxv1.AutomationSpec) { schedule(s).TimeZone = "Asia/Seoul" }, "29 00:05:00", "29 00:05:00", "29 00:00:00", "29 00:00:00"},
		"a schedule that still has the time":      {func(s *leapmuxv1.AutomationSpec) { schedule(s).Expression = "0 9,15 * * *" }, "09:05:00", kept, "09:00:00", ""},
		"a schedule that does not have the time":  {func(s *leapmuxv1.AutomationSpec) { schedule(s).Expression = "daily 15:00" }, "15:05:00", "15:05:00", "15:00:00", "15:00:00"},
		"a schedule without the time for the day": {func(s *leapmuxv1.AutomationSpec) { schedule(s).Expression = "daily 08:30" }, "08:35:00", "29 08:35:00", "08:30:00", "29 08:30:00"},
	} {
		for at, want := range map[string][2]string{"08:10:00": {tc.plannedBefore, tc.before}, "09:10:00": {tc.plannedBetween, tc.between}} {
			t.Run(name+" at "+at, func(t *testing.T) {
				t.Parallel()
				f := newEventsFixture(t, scratchSpec(delayed(timeEvent("time", "daily 09:00"), time.Hour)))
				f.exec(t, `UPDATE automation_events SET next_due_at = '2026-12-28T09:20:00.000Z'`)
				before := f.event(t, "time")
				f.clock.jump(f.clock.Until(moment(t, at)))
				f.draws = []int64{5 * 60}
				f.save(t, tc.change)
				if want[1] == kept {
					assert.Equal(t, before, f.event(t, "time"))
					assert.Len(t, f.draws, 1)
					return
				}
				wantRow := timeRow(t, want[0], want[1])
				wantRow.AutomationID, wantRow.EventID = "automation", "time"
				assert.Equal(t, wantRow, f.event(t, "time"))
			})
		}
	}
}

// A schedule that nobody can read refuses the save, and nothing changes.
func TestApplySpec_AWrongSchedule(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 09:00")))
	before, after := f.spec(t), f.spec(t)
	after.Events[0].GetTime().Expression = "sometimes"
	err := f.engine().applySpec(t.Context(), f.svc.Queries, "automation", before, after)
	require.ErrorContains(t, err, `plan the event "sometimes"`)
	f.requireDue(t, "time", "09:00:00", "the old moment")
}

func TestResumeAutomation(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(
		checkEvent("due", 5*time.Minute), checkEvent("ahead", 5*time.Minute), checkEvent("waits-after-run", 5*time.Minute),
		timeEvent("passed", "daily 09:00"), timeEvent("drawn", "daily 10:00"), timeEvent("later", "daily 15:00"),
	))
	f.seedRun(t, "older", "due", runFailedAndEnded)
	f.exec(t, `UPDATE automation_runs SET sequence = 12`)
	due := func(eventID, clock string) {
		f.exec(t, `UPDATE automation_events SET next_due_at = ? WHERE event_id = ?`, sqltime.NewSQLiteTime(moment(t, clock)), eventID)
	}
	due("due", "08:03:00")
	due("ahead", "10:12:30")
	due("waits-after-run", "10:31:15")
	due("drawn", "10:40:00")
	f.exec(t, `UPDATE automation_events SET failures = 4, failing_since = '2026-12-28T08:00:00.000Z', failure = 'refused' WHERE event_id = 'ahead'`)
	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES
		('automation', 'paused', '2030-01-01T00:00:00.000Z'), ('automation', 'problem/due', '2030-01-01T00:00:00.000Z'), ('automation', 'news', '2030-01-01T00:00:00.000Z')`)
	f.pauseByUser(t)
	f.clock.jump(f.clock.Until(moment(t, "10:10:00")))
	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'paused', '2030-01-01T00:00:00.000Z')`)
	f.resume(t)

	f.requireDue(t, "due", "08:03:00", "it is due already, and it keeps its rhythm")
	f.requireDue(t, "ahead", "10:07:30", "it looks at once, and its rhythm stays")
	f.requireDue(t, "waits-after-run", "10:06:15", "also in the 30 minutes after its run")
	f.requireDue(t, "passed", "29 09:00:00", "a time from the pause starts nothing")
	f.requireDue(t, "drawn", "10:40:00", "a drawn start that is still ahead stays")
	f.requireDue(t, "later", "15:00:00", "nothing changes")
	for _, eventID := range []string{"due", "ahead", "waits-after-run"} {
		assert.Equal(t, int64(12), f.event(t, eventID).SolvedAfterRun.Int64, eventID)
	}
	assert.Equal(t, int64(4), f.event(t, "ahead").Failures, "only an answer ends the failures")
	row := f.automation(t)
	assert.Nil(t, row.PauseReason)
	assert.Equal(t, int64(3), row.Revision)
	assert.Equal(t, int64(12), row.ResumedAfterRun)
	assert.Equal(t, "workspace-of-automation", row.WorkspaceID)
	assert.Equal(t, []string{"news"}, f.snoozes(t))

	before := f.event(t, "ahead")
	resumed, err := f.engine().resumeAutomation(t.Context(), f.svc.Queries, "automation")
	require.NoError(t, err)
	assert.False(t, resumed, "it is active already")
	assert.Equal(t, before, f.event(t, "ahead"))
}

// The user deleted the workspace while the Worker was offline. Resume selects a new one, and the next pass creates it.
func TestResumeAutomation_WithANewWorkspace(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(checkEvent("check", time.Minute)))
	require.NoError(t, f.engine().pause(t.Context(), "automation", leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED))
	f.resume(t)
	row := f.automation(t)
	assert.Equal(t, workspaceCreating, row.WorkspaceState)
	assert.NotEqual(t, "workspace-of-automation", row.WorkspaceID)
	assert.NotEmpty(t, row.WorkspaceID)
	f.passes(t, time.Hour)
	assert.Empty(t, f.ran(), "nothing starts before the workspace exists")
}

// A time starts at its drawn moment, and its run keeps the planned one. A restart between both moments draws nothing.
func TestRandomDelay_ARestartDrawsNothing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEventsFixture(t, scratchSpec(delayed(timeEvent("time", "daily 09:00"), 10*time.Minute)), withDatabasePath(path))
	f.draws = []int64{20 * 60}
	f.save(t, func(s *leapmuxv1.AutomationSpec) { s.Events[0].GetTime().RandomDelaySeconds = 3600 })
	f.at(t, "09:10:00")
	assert.Empty(t, f.lines(t))
	f.svc.Shutdown()

	next := f.restartWorker(t, path)
	next.draws = []int64{30 * 60}
	next.tick(t)
	next.at(t, "09:19:59")
	assert.Empty(t, next.lines(t))
	next.requireDue(t, "time", "09:20:00", "the drawn moment stays")
	next.at(t, "09:20:00")
	run := next.works(t)
	assert.Equal(t, "Daily at 09:00", run.Title)
	assert.Equal(t, moment(t, "09:00:00"), run.PlannedAt.Time.UTC())
	assert.Equal(t, moment(t, "09:20:00"), run.StartedAt.UTC())
	next.requireDue(t, "time", "29 09:30:00", "the next day has its own draw")
}

// After a sleep, many checks are due at the same moment. They look at once, and their next looks are apart again.
func TestChecks_LookApartAfterASleep(t *testing.T) {
	t.Parallel()
	const checks, interval = 50, 5 * time.Minute
	events := make([]*leapmuxv1.AutomationEvent, checks)
	for i := range events {
		events[i] = checkEvent(fmt.Sprintf("check-%02d", i), interval)
	}
	f := newEventsFixture(t, scratchSpec(events...))
	f.passes(t, 10*time.Hour)
	assert.Len(t, f.ran(), checks)
	now, seconds := f.clock.Now(), map[time.Time]bool{}
	for _, event := range events {
		id := event.GetEventId()
		at, first := f.event(t, id).NextDueAt.Time, firstLook(id, event.GetCheck(), start).Time
		assert.True(t, at.After(now) && !at.After(now.Add(interval)), "%s looks at %s", id, at)
		assert.Zero(t, at.Sub(first)%interval, "%s keeps its place in the interval", id)
		seconds[at.Truncate(time.Second)] = true
	}
	assert.Greater(t, len(seconds), checks*3/4)
}

// The clock was two days ahead, and then it is right. The events come at their next moments, and the past stays as it is.
func TestWrongClock_IsRightAgain(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 09:00"), checkEvent("check", 5*time.Minute)))
	f.at(t, "30 09:00:00")
	past := f.finishesNow(t)
	assert.Equal(t, moment(t, "30 09:00:00"), past.PlannedAt.Time.UTC())
	f.requireDue(t, "time", "31 09:00:00", "the next day of the wrong clock")

	f.at(t, "08:10:00")
	f.requireDue(t, "time", "09:00:00", "the next day of the right clock")
	assert.False(t, f.event(t, "check").NextDueAt.After(f.clock.Now().Add(5*time.Minute)))
	require.Len(t, f.lines(t), 1)
	looks := len(f.ran())
	f.passes(t, 5*time.Minute)
	assert.Len(t, f.ran(), looks+1)
	f.at(t, "09:00:00")
	require.Len(t, f.lines(t), 2)
	assert.Equal(t, moment(t, "09:00:00"), f.works(t).PlannedAt.Time.UTC())
	assert.Equal(t, moment(t, "30 09:00:00"), f.lines(t)[0].PlannedAt.Time.UTC(), "a stored time stays")
}
