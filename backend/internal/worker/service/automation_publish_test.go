package service

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// listener is an app or `leapmux events` with an open private stream about the Automations.
type listener struct {
	f       *callsFixture
	rec     *privateEventRecorder
	read    int
	markers int
}

func (f *callsFixture) listens(t *testing.T) *listener {
	t.Helper()
	f.quiet(t)
	return &listener{f: f, rec: startPrivateEventRecorder(t, f.svc, automationsDomain)}
}

// events returns what came since the last call. A marker comes after it, so an empty result means that nothing went out. The
// stream sends the notices of one moment after the levels, so only a second marker comes after everything.
func (l *listener) events(t *testing.T) []*leapmuxv1.WorkerPrivateEvent {
	t.Helper()
	l.f.quiet(t)
	isMarker := func(event *leapmuxv1.WorkerPrivateEvent) bool {
		return strings.HasPrefix(event.GetStateUpdate().GetAutomationRunsChanged().GetAutomationId(), "marker-")
	}
	end := 0
	for range 2 {
		l.markers++
		marker := fmt.Sprintf("marker-%d", l.markers)
		l.f.svc.publishAutomationRuns(marker)
		testutil.RequireEventually(t, func() bool {
			end = slices.IndexFunc(l.rec.snapshot(), func(event *leapmuxv1.WorkerPrivateEvent) bool {
				return event.GetStateUpdate().GetAutomationRunsChanged().GetAutomationId() == marker
			})
			return end >= 0
		}, "the marker arrives")
	}
	got := slices.DeleteFunc(l.rec.snapshot()[l.read:end], isMarker)
	l.read = end + 1
	return got
}

// hears returns events in words, such as "level automation" or "RUN_STARTED run-1".
func (l *listener) hears(t *testing.T) []string {
	t.Helper()
	heard := []string{}
	for _, event := range l.events(t) {
		switch update := event.GetStateUpdate().GetUpdate().(type) {
		case *leapmuxv1.WorkerStateUpdate_Automation:
			heard = append(heard, "level "+update.Automation.GetAutomationId())
		case *leapmuxv1.WorkerStateUpdate_AutomationRemoved:
			heard = append(heard, "removed "+update.AutomationRemoved.GetAutomationId())
		case *leapmuxv1.WorkerStateUpdate_AutomationRunsChanged:
			heard = append(heard, "runs "+update.AutomationRunsChanged.GetAutomationId())
		case *leapmuxv1.WorkerStateUpdate_BootstrapComplete:
			heard = append(heard, "complete")
		}
	}
	return heard
}

func (l *listener) notices(t *testing.T) []*leapmuxv1.AutomationNotice {
	t.Helper()
	var notices []*leapmuxv1.AutomationNotice
	for _, event := range l.events(t) {
		if notice := event.GetCommand().GetAutomationNotice(); notice != nil {
			notices = append(notices, notice)
		}
	}
	return notices
}

// awaitNotices is notices for a number that comes surely. The engine tells about a step after it stored it, so a notice can
// come a moment after the state.
func (l *listener) awaitNotices(t *testing.T, count int) (notices []*leapmuxv1.AutomationNotice) {
	t.Helper()
	testutil.RequireEventually(t, func() bool {
		notices = append(notices, l.notices(t)...)
		return len(notices) >= count
	}, "%d notices come", count)
	return notices
}

// awaitLevel is level for one that comes surely, as awaitNotices is for notices.
func (l *listener) awaitLevel(t *testing.T, says func(*leapmuxv1.Automation) bool) (level *leapmuxv1.Automation) {
	t.Helper()
	testutil.RequireEventually(t, func() bool {
		level = l.level(t)
		return level != nil && says(level)
	}, "the level comes")
	return level
}

// level returns the newest level of an Automation since the last call.
func (l *listener) level(t *testing.T) *leapmuxv1.Automation {
	t.Helper()
	var newest *leapmuxv1.Automation
	for _, event := range l.events(t) {
		if level := event.GetStateUpdate().GetAutomation(); level != nil {
			newest = level
		}
	}
	return newest
}

// A check looks every minute, and it finds the same each time. No device hears of it.
func TestPublish_ALookThatChangesNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(*testing.T, *callsFixture)
		code    int32
		output  string
	}{
		"no problem":               {nil, 0, ""},
		"no problem with a number": {nil, 0, "42 % full"},
		"the check itself failed":  {nil, 127, "sh: df: not found"},
		"a problem that 3 runs did not solve": {func(t *testing.T, f *callsFixture) {
			for i := range 3 {
				f.seedRun(t, fmt.Sprintf("run-%d", i), "check", runEndedClosed)
			}
		}, 1, "93 % full"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCallsFixture(t, scratchSpec(checkEvent("check", time.Minute)))
			if tc.prepare != nil {
				tc.prepare(t, f)
			}
			f.checkGives(tc.code, tc.output)
			f.lookAt(t, "check", "08:00:30")
			for range 4 { // The third failure in a row changes the level.
				f.passes(t, time.Minute)
			}
			l := f.listens(t)
			f.passes(t, time.Minute)
			require.Contains(t, l.hears(t), "complete")
			looks := len(f.ran())
			for range 10 {
				f.passes(t, time.Minute)
			}
			assert.Len(t, f.ran(), looks+10)
			assert.Empty(t, l.hears(t))
		})
	}
}

// A device calculates the later looks from the one that it knows. It hears of each other change of this moment.
func TestSaysTheSame(t *testing.T) {
	t.Parallel()
	at := func(clock string) *timestamppb.Timestamp { return timestamppb.New(moment(t, clock)) }
	level := func(change func(check, time *leapmuxv1.AutomationEventState, level *leapmuxv1.Automation)) *leapmuxv1.Automation {
		check := &leapmuxv1.AutomationEventState{EventId: "check", NextDueAt: at("09:00:00"), Kind: &leapmuxv1.AutomationEventState_Check{Check: &leapmuxv1.AutomationCheckState{IntervalSeconds: 300}}}
		planned := &leapmuxv1.AutomationEventState{EventId: "time", NextDueAt: at("10:00:00"), Kind: &leapmuxv1.AutomationEventState_Time{Time: &leapmuxv1.AutomationSchedule{}}}
		made := &leapmuxv1.Automation{AutomationId: "a", Events: []*leapmuxv1.AutomationEventState{check, planned}}
		if change != nil {
			change(check, planned, made)
		}
		return made
	}
	type state = leapmuxv1.AutomationEventState
	for name, tc := range map[string]struct {
		change func(check, time *state, level *leapmuxv1.Automation)
		same   bool
	}{
		"nothing":                        {nil, true},
		"the next look":                  {func(check, _ *state, _ *leapmuxv1.Automation) { check.NextDueAt = at("09:05:00") }, true},
		"a much later look":              {func(check, _ *state, _ *leapmuxv1.Automation) { check.NextDueAt = at("12:35:00") }, true},
		"a look in another rhythm":       {func(check, _ *state, _ *leapmuxv1.Automation) { check.NextDueAt = at("09:05:01") }, false},
		"an earlier look":                {func(check, _ *state, _ *leapmuxv1.Automation) { check.NextDueAt = at("08:55:00") }, false},
		"no look":                        {func(check, _ *state, _ *leapmuxv1.Automation) { check.NextDueAt = nil }, false},
		"a later time":                   {func(_, time *state, _ *leapmuxv1.Automation) { time.NextDueAt = at("10:05:00") }, false},
		"another number of events":       {func(_, _ *state, level *leapmuxv1.Automation) { level.Events = level.Events[:1] }, false},
		"the next look with a new title": {func(check, _ *state, _ *leapmuxv1.Automation) { check.NextDueAt, check.Title = at("09:05:00"), "New" }, false},
		"the next look with another name": {func(check, _ *state, level *leapmuxv1.Automation) {
			check.NextDueAt, level.Name = at("09:05:00"), "New"
		}, false},
		"the next look of another event": {func(check, _ *state, _ *leapmuxv1.Automation) {
			check.NextDueAt, check.EventId = at("09:05:00"), "other"
		}, false},
	} {
		sent, next := level(nil), level(tc.change)
		copied := proto.CloneOf(next)
		assert.Equal(t, tc.same, saysTheSame(sent, next), name)
		assert.True(t, proto.Equal(copied, next), "the comparison changes no level: %s", name)
	}
}

// What a device hears from the save of an Automation to its deletion.
func TestPublish_TheLifeOfAnAutomation(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	f.lookAt(t, "check", "08:05:00")
	l := f.listens(t)
	assert.Equal(t, []string{"level automation", "complete"}, l.hears(t), "a new stream starts with all of them")

	f.saved(t, userCaller(), "ci", 0, newSpec(timeEvent("", "daily 09:00")))
	assert.Contains(t, l.hears(t), "level ci")
	f.pauseByUser(t)
	level := l.level(t)
	assert.Equal(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER, level.GetPauseReason())
	assert.Nil(t, level.GetEvents()[0].GetNextDueAt(), "nothing is due while it is paused")
	f.resume(t)
	level = l.level(t)
	assert.Zero(t, level.GetPauseReason())
	assert.NotNil(t, level.GetEvents()[0].GetNextDueAt())

	f.checkGives(1, "a problem")
	f.at(t, "08:05:00")
	run := f.works(t)
	heard := l.hears(t)
	assert.Contains(t, heard, "runs automation")
	assert.Contains(t, heard, "level automation")
	row := f.automation(t)
	present, err := f.engine().level(t.Context(), &row)
	require.NoError(t, err)
	assert.Equal(t, uint32(1), present.GetWorkingRuns())
	assert.Nil(t, present.GetEvents()[0].GetNextDueAt(), "its own run holds the check back")

	f.finishes(t)
	level = l.awaitLevel(t, func(level *leapmuxv1.Automation) bool { return level.GetWorkingRuns() == 0 })
	assert.Equal(t, f.clock.Now().Add(30*time.Minute).UTC(), level.GetEvents()[0].GetNextDueAt().AsTime())
	require.NoError(t, f.engine().stopRun(t.Context(), run.ID))
	l.hears(t)

	f.deletes(t, false)
	assert.Contains(t, l.hears(t), "removed automation")
}

// A stream that starts later can know a newer state than the others. It hears when the old state comes back.
func TestPublish_ANewStreamInBetween(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	first := f.listens(t)
	require.Equal(t, []string{"level automation", "complete"}, first.hears(t))
	f.svc.publishAutomation("automation")
	assert.Equal(t, []string{"level automation"}, first.hears(t), "the snapshot forgot what the streams know")
	f.svc.publishAutomation("automation")
	assert.Empty(t, first.hears(t))

	// The state changes, a second stream starts, and the state changes back. Only then the engine publishes it.
	f.exec(t, `UPDATE automations SET pause_reason = 1`)
	second := f.listens(t)
	assert.NotZero(t, second.level(t).GetPauseReason())
	f.exec(t, `UPDATE automations SET pause_reason = NULL`)
	f.svc.publishAutomation("automation")
	level := second.level(t)
	require.NotNil(t, level)
	assert.Zero(t, level.GetPauseReason())
}

// Nobody listens, so nobody reads the rows, and nothing old stays for the next stream.
func TestPublish_WithoutAStream(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	l := f.listens(t)
	f.svc.publishAutomation("automation")
	require.Len(t, f.engine().sent.levels, 1)
	l.rec.cancel()
	testutil.RequireEventually(t, func() bool { return !f.svc.PrivateEvents.HasSubscribers(f.svc.RegisteredBy()) }, "the stream ends")
	f.svc.publishAutomation("automation")
	assert.Empty(t, f.engine().sent.levels)
}

// The rows of another owner of this machine go to nobody.
func TestPublish_OfAnotherOwner(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.create(t, "foreign", "user-2", testHub, scratchSpec())
	f.create(t, "elsewhere", "user-1", "https://other.example.test", scratchSpec())
	l := f.listens(t)
	assert.Equal(t, []string{"level automation", "complete"}, l.hears(t))
	f.svc.publishAutomation("foreign")
	assert.NotContains(t, l.hears(t), "level foreign")
}

// The user wrote to a run in a shared folder, and a second check is due since then. No commit says that this run blocks
// now, and the devices hear it at once.
func TestPublish_ARunThatBlocks(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, sharedSpec(t, checkEvent("check", 5*time.Minute), checkEvent("second", 5*time.Minute)))
	f.lookAt(t, "check", "08:01:00")
	f.lookAt(t, "second", "08:04:00")
	f.checkGives(1, "a problem")
	f.at(t, "08:01:00")
	run := f.works(t)
	require.Empty(t, f.send(t, userCaller(), messageTo(run.AgentID, "in", "wait")))
	f.quiet(t)
	l := f.listens(t)
	assert.Empty(t, l.level(t).GetRunAlerts())
	f.at(t, "08:04:00")
	level := l.level(t)
	require.Len(t, level.GetRunAlerts(), 1)
	assert.Equal(t, alertBlocks, level.GetRunAlerts()[0].GetKind())
	assert.Equal(t, moment(t, "08:04:00"), level.GetRunAlerts()[0].GetSince().AsTime())
	for range 5 {
		f.passes(t, time.Minute)
	}
	assert.Empty(t, l.hears(t), "each further look at the same state says nothing")
}

// The level gets the repository of the folder as soon as Git answered.
func TestPublish_TheRepositoryOfTheFolder(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	l := f.listens(t)
	repo := initRepo(t)
	git(t, repo, "remote", "add", "origin", "https://github.com/acme/payments-api.git")
	spec := newSpec(checkEvent("disk", time.Minute))
	spec.Launch = &leapmuxv1.AgentLaunch{WorkingDir: repo}
	f.saved(t, userCaller(), "ci", 0, spec)
	row := f.row(t, "ci")
	testutil.RequireEventually(t, func() bool {
		level, err := f.engine().level(t.Context(), &row)
		return err == nil && level.GetRepositoryKey() == "github.com/acme/payments-api"
	}, "Git gives the key")
	testutil.RequireEventually(t, func() bool { return l.level(t).GetRepositoryKey() == "github.com/acme/payments-api" }, "the devices get it")

	// The user changed the remote. The next save reads it again.
	git(t, repo, "remote", "set-url", "origin", "https://github.com/acme/api.git")
	next := f.specOf(t, "ci")
	next.Name = "Other"
	f.saved(t, userCaller(), "ci", 1, next)
	testutil.RequireEventually(t, func() bool { return l.level(t).GetRepositoryKey() == "github.com/acme/api" }, "the devices get the new one")
}

// What `leapmux events` hears. Each problem is one notice, and not one for each look.
func TestNotices(t *testing.T) {
	t.Parallel()
	const (
		created         = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CREATED
		started         = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_STARTED
		ended           = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_RUN_ENDED
		checkFailed     = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CHECK_FAILED
		conditionFailed = leapmuxv1.AutomationNoticeKind_AUTOMATION_NOTICE_KIND_CONDITION_FAILED
	)
	kinds := func(notices []*leapmuxv1.AutomationNotice) []leapmuxv1.AutomationNoticeKind {
		out := []leapmuxv1.AutomationNoticeKind{}
		for _, notice := range notices {
			out = append(out, notice.GetKind())
		}
		return out
	}
	t.Run("a new Automation", func(t *testing.T) {
		t.Parallel()
		f := newCallsFixture(t, scratchSpec())
		l := f.listens(t)
		f.saved(t, userCaller(), "ci", 0, newSpec(checkEvent("disk", time.Minute)))
		notices := l.notices(t)
		require.Equal(t, []leapmuxv1.AutomationNoticeKind{created}, kinds(notices))
		assert.Equal(t, "ci", notices[0].GetAutomationId())
		assert.Equal(t, "Watch CI", notices[0].GetAutomationName())
		f.saved(t, userCaller(), "ci", 0, newSpec(checkEvent("disk", time.Minute)))
		assert.Empty(t, l.notices(t), "a repeated creation is no new one")
	})
	t.Run("a run", func(t *testing.T) {
		t.Parallel()
		f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
		f.lookAt(t, "check", "08:05:00")
		f.checkGives(1, "a problem")
		l := f.listens(t)
		f.at(t, "08:05:00")
		run := f.finishes(t)
		notices := l.awaitNotices(t, 2)
		require.Equal(t, []leapmuxv1.AutomationNoticeKind{started, ended}, kinds(notices))
		for _, notice := range notices {
			assert.Equal(t, run.ID, notice.GetRun().GetRunId())
			assert.Equal(t, "check", notice.GetEventId())
		}
		assert.Equal(t, "a problem", notices[0].GetRun().GetText())
		assert.Equal(t, runFinished, notices[1].GetRun().GetStatus())
		require.NoError(t, f.engine().stopRun(t.Context(), run.ID))
		assert.Empty(t, l.notices(t), "the program of a finished run closes, and the run ended before")

		f.runNow(t, userCaller(), "by-hand", "")
		f.works(t)
		require.NoError(t, f.engine().stopRun(t.Context(), "by-hand"))
		notices = l.awaitNotices(t, 2)
		require.Equal(t, []leapmuxv1.AutomationNoticeKind{started, ended}, kinds(notices))
		assert.Empty(t, notices[1].GetEventId())
		assert.Equal(t, runStopped, notices[1].GetRun().GetStatus())
	})
	t.Run("a check that fails", func(t *testing.T) {
		t.Parallel()
		f := newCallsFixture(t, scratchSpec(checkEvent("check", time.Minute)))
		f.lookAt(t, "check", "08:00:30")
		f.checkGives(127, "not found")
		l := f.listens(t)
		for range 2 {
			f.passes(t, time.Minute)
		}
		assert.Empty(t, l.notices(t))
		for range 3 {
			f.passes(t, time.Minute)
		}
		notices := l.notices(t)
		require.Equal(t, []leapmuxv1.AutomationNoticeKind{checkFailed}, kinds(notices), "as for the entry in Needs Attention")
		assert.Equal(t, "check", notices[0].GetEventId())
		assert.Nil(t, notices[0].GetRun())
	})
	t.Run("a condition that fails", func(t *testing.T) {
		t.Parallel()
		f := newCallsFixture(t, withCondition(scratchSpec(checkEvent("check", time.Minute))))
		f.lookAt(t, "check", "08:00:30")
		f.checkGives(1, "a problem")
		f.conditionGives(2, "broken")
		l := f.listens(t)
		for range 3 {
			f.passes(t, time.Minute)
		}
		notices := l.notices(t)
		require.Equal(t, []leapmuxv1.AutomationNoticeKind{conditionFailed}, kinds(notices), "one line, and one entry")
		assert.Equal(t, lineConditionFailed, notices[0].GetRun().GetStatus())
		assert.Contains(t, notices[0].GetRun().GetFailure(), "broken")
	})
}

// A command prints bytes that are no text. The stream of each device must start nevertheless.
func TestPublish_ACommandWithoutText(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the command is a line of sh")
	}
	f := newCallsFixture(t, scratchSpec(checkEvent("check", time.Minute)))
	f.engine().commands = automation.NewCheckRunner(quartz.NewReal())
	f.save(t, func(s *leapmuxv1.AutomationSpec) {
		s.Events[0].GetCheck().Shell, s.Events[0].GetCheck().Command = "/bin/sh", `printf '\351t\351 \033[31mrot\n'; exit 126`
	})
	for range 3 {
		f.lookAt(t, "check", f.clock.Now().UTC().Format("15:04:05"))
		f.tick(t)
	}
	caller := channel.LocalAgentCaller(f.svc.RegisteredBy())
	snapshot, err := f.svc.buildPrivateEventsSnapshot(context.Background(), caller, PrivateSubscribeOptions{Domains: map[leapmuxv1.WorkerStateDomain]bool{automationsDomain: true}})
	require.NoError(t, err)
	require.Len(t, snapshot.Updates, 1)
	event := snapshot.Updates[0].GetAutomation().GetEvents()[0]
	assert.Contains(t, event.GetFailure(), "rot")
	_, err = proto.Marshal(snapshot.Updates[0])
	require.NoError(t, err, "each string is valid UTF-8")
}
