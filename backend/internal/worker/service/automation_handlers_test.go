package service

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/automationfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func (f *callsFixture) lists(t *testing.T) []*leapmuxv1.Automation {
	t.Helper()
	response, refused := callRPC[leapmuxv1.ListAutomationsResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure, &leapmuxv1.ListAutomationsRequest{})
	require.Nil(t, refused)
	return response.GetAutomations()
}

func (f *callsFixture) gets(t *testing.T, id string) *leapmuxv1.GetAutomationResponse {
	t.Helper()
	response, refused := callRPC[leapmuxv1.GetAutomationResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, &leapmuxv1.GetAutomationRequest{AutomationId: id})
	require.Nil(t, refused)
	return response
}

func (f *callsFixture) pageOf(t *testing.T, request *leapmuxv1.ListAutomationRunsRequest) (*leapmuxv1.ListAutomationRunsResponse, *testError) {
	t.Helper()
	return callRPC[leapmuxv1.ListAutomationRunsResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure, request)
}

// deletedByAnAgent leaves only the entry of an Automation.
func (f *callsFixture) deletedByAnAgent(t *testing.T, id string) {
	t.Helper()
	f.create(t, id, "user-1", testHub, scratchSpec(checkEvent("check", time.Minute)))
	actor, err := proto.Marshal(&leapmuxv1.AgentActor{AgentId: "author", Title: "Author"})
	require.NoError(t, err)
	f.exec(t, `DELETE FROM automation_events WHERE automation_id = ?`, id)
	f.exec(t, `UPDATE automations SET workspace_state = 4, news = 3, news_by = ?, created_by = ?, deleted_runs = 7, revision = 4 WHERE id = ?`, actor, actor, id)
}

func TestListAutomations(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", time.Minute)))
	f.create(t, "foreign", "user-2", testHub, scratchSpec())
	f.create(t, "elsewhere", "user-1", "https://other.example.test", scratchSpec())
	f.deletedByAnAgent(t, "z-deleted")
	levels := f.lists(t)
	require.Len(t, levels, 2)
	assert.Equal(t, "automation", levels[0].GetAutomationId())
	deleted := levels[1]
	assert.Equal(t, "z-deleted", deleted.GetAutomationId())
	assert.Equal(t, leapmuxv1.AutomationNews_AUTOMATION_NEWS_DELETED, deleted.GetNews())
	assert.Equal(t, uint32(7), deleted.GetRuns())
	assert.Equal(t, "Author", deleted.GetNewsBy().GetTitle())
	require.Len(t, deleted.GetEvents(), 1)
	assert.Equal(t, "look-check", deleted.GetEvents()[0].GetCheck().GetCommandStart(), "the entry shows its command")
	assert.Nil(t, deleted.GetEvents()[0].GetNextDueAt())

	assert.NotEmpty(t, f.gets(t, "z-deleted").GetFile(), "its content stays readable")
	for _, id := range []string{"foreign", "elsewhere", "unknown"} {
		_, refused := callRPC[leapmuxv1.GetAutomationResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure, &leapmuxv1.GetAutomationRequest{AutomationId: id})
		requireCallRefused(t, refused, codes.NotFound, "does not exist any more")
	}
}

func TestGetAutomation(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.saveRole(t, "role", false, &leapmuxv1.MemoryRole{Name: "On call"})
	spec := newSpec(checkEvent("disk", 5*time.Minute))
	spec.Launch.RoleId = new("reviewer")
	level := f.saved(t, userCaller(), "ci", 0, spec)
	f.svc.setDisplayName("mac-mini")

	got := f.gets(t, "ci")
	assert.True(t, proto.Equal(level, got.GetAutomation()), "%v", got.GetAutomation())
	assert.True(t, proto.Equal(f.specOf(t, "ci"), got.GetSpec()))
	assert.Contains(t, got.GetFile(), "machine: mac-mini\n")
	assert.Contains(t, got.GetFile(), "role: On call\n")
	assert.Contains(t, got.GetFile(), "permissions: smart\n")

	// The file gives the same Automation again.
	file, err := automationfile.Read([]byte(got.GetFile()))
	require.NoError(t, err)
	fromFile, err := file.Spec(func(string) (string, error) { return "reviewer", nil })
	require.NoError(t, err)
	assert.Equal(t, uint64(1), f.saved(t, userCaller(), "ci", 1, fromFile).GetRevision(), "an exported file changes nothing")

	f.saveRole(t, "gone", true, &leapmuxv1.MemoryRole{Name: "On call"})
	assert.Contains(t, f.gets(t, "ci").GetFile(), "role: id:reviewer\n", "a deleted role has only its ID, also while its content is still there")
}

// The dialog of a deletion asks about the scratch folders that still exist.
func TestGetAutomation_CountsTheScratchFolders(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	assert.Zero(t, f.gets(t, "automation").GetScratchFolders())
	run := f.runs(t, "r001")
	f.runs(t, "r002")
	assert.Equal(t, uint32(2), f.gets(t, "automation").GetScratchFolders())
	f.exec(t, `DELETE FROM scratch_folders WHERE scratch_id = ?`, run.Folders[0].ScratchID)
	assert.Equal(t, uint32(1), f.gets(t, "automation").GetScratchFolders(), "the user deleted one by hand")
}

// Everything that a level can show.
func TestAutomationLevel(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("한", 500)
	spec := withCondition(scratchSpec(checkEvent("fails", 5*time.Minute), checkEvent("paused", 5*time.Minute), timeEvent("time", "weekdays 09:00")))
	spec.Events[0].GetCheck().Command = long
	f := newCallsFixture(t, spec)
	f.exec(t, `UPDATE automation_events SET failures = 2, failing_since = '2026-12-28T07:00:00.000Z', failure = 'not found' WHERE event_id = 'fails'`)
	for i := range 3 {
		f.seedRun(t, fmt.Sprintf("run-%d", i), "paused", runEndedClosed)
	}
	f.seedRun(t, "stopped-check", "fails", `status = 10, agent_id = '', input_id = '', ended_at = started_at, released_at = started_at, cleaned_at = started_at`)
	f.seedRun(t, "stopped-time", "time", `status = 10, agent_id = '', input_id = '', ended_at = started_at, released_at = started_at, cleaned_at = started_at`)
	f.exec(t, `UPDATE automations SET condition_failing_since = '2026-12-28T07:30:00.000Z', condition_failure = 'broken', ancestors = ?`, stored.Ancestors{{ID: "first", Name: "First"}, {ID: "nearest", Name: "Nearest"}})
	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'condition', '2030-01-01T00:00:00.000Z'), ('automation', 'paused', '2020-01-01T00:00:00.000Z')`)
	f.exec(t, `INSERT INTO automation_replaced_specs (automation_id, spec, was_paused, was_deleted, next_spec, next_paused, next_deleted, replaced_by, replaced_at) VALUES ('automation', x'', 0, 0, x'', 0, 0, x'', '2026-01-01T00:00:00.000Z'), ('automation', x'', 0, 0, x'', 0, 0, x'', '2026-01-01T00:00:00.000Z')`)

	level := f.lists(t)[0]
	assert.Equal(t, uint64(1), level.GetRevision())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, level.GetAgentProvider())
	assert.Empty(t, level.GetRepositoryKey(), "Scratch")
	assert.Equal(t, []string{"First", "Nearest"}, []string{level.GetAncestors()[0].GetName(), level.GetAncestors()[1].GetName()})
	assert.Equal(t, uint32(2), level.GetEarlierVersions())
	require.Len(t, level.GetSnoozes(), 1, "a snooze that is over hides nothing")
	assert.Equal(t, "condition", level.GetSnoozes()[0].GetEntry())

	fails, paused, planned := level.GetEvents()[0], level.GetEvents()[1], level.GetEvents()[2]
	assert.Equal(t, uint32(1500), fails.GetCheck().GetCommandBytes())
	assert.Equal(t, strings.Repeat("한", 341), fails.GetCheck().GetCommandStart(), "at most 1,024 bytes, and whole characters")
	assert.Equal(t, uint32(300), fails.GetCheck().GetIntervalSeconds())
	assert.Nil(t, fails.GetFailingSince(), "only after 3 failures in a row")
	assert.Empty(t, fails.GetFailure())
	assert.Nil(t, fails.GetPausedSince())
	assert.NotNil(t, fails.GetNextDueAt())
	assert.Equal(t, time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC), paused.GetPausedSince().AsTime(), "the end of the third run")
	assert.NotNil(t, paused.GetNextDueAt(), "a paused check goes on looking")
	assert.Equal(t, "Weekdays at 09:00", planned.GetTitle())
	assert.Equal(t, "weekdays 09:00", planned.GetTime().GetExpression())
	assert.Equal(t, moment(t, "09:00:00"), planned.GetNextDueAt().AsTime())

	condition := level.GetCondition()
	assert.Equal(t, "is-monday", condition.GetCommandStart())
	assert.Equal(t, time.Date(2026, 12, 28, 7, 30, 0, 0, time.UTC), condition.GetFailingSince().AsTime())
	assert.Equal(t, "broken", condition.GetFailure())
	assert.Equal(t, uint32(2), condition.GetStoppedEvents())
	assert.Equal(t, "Weekdays at 09:00", condition.GetEventTitle(), "the newest one")

	f.exec(t, `UPDATE automation_events SET failures = 3 WHERE event_id = 'fails'`)
	f.exec(t, `UPDATE automations SET condition_failing_since = NULL, condition_failure = ''`)
	level = f.lists(t)[0]
	assert.Equal(t, "not found", level.GetEvents()[0].GetFailure())
	assert.Equal(t, time.Date(2026, 12, 28, 7, 0, 0, 0, time.UTC), level.GetEvents()[0].GetFailingSince().AsTime())
	assert.True(t, proto.Equal(&leapmuxv1.AutomationConditionState{CommandStart: "is-monday", CommandBytes: 9}, level.GetCondition()))
}

func TestListAutomationRuns_Pages(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.create(t, "other", "user-1", testHub, scratchSpec())
	f.finished(t, numbered("r", 60)...)
	ids := func(page *leapmuxv1.ListAutomationRunsResponse) []string {
		out := []string{}
		for _, run := range page.GetRuns() {
			out = append(out, run.GetRunId())
		}
		return out
	}
	for _, tc := range []struct {
		before      string
		size        uint32
		first, last string
		count       int
		more        bool
	}{
		{"", 0, "r60", "r11", 50, true}, {"r11", 0, "r10", "r01", 10, false}, {"", 1, "r60", "r60", 1, true},
		{"", 60, "r60", "r01", 60, false}, {"", 59, "r60", "r02", 59, true}, {"r02", 5, "r01", "r01", 1, false},
	} {
		page, refused := f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "automation", BeforeRunId: tc.before, PageSize: tc.size})
		require.Nil(t, refused)
		got := ids(page)
		require.Len(t, got, tc.count, "%+v", tc)
		assert.Equal(t, tc.first, got[0], "%+v", tc)
		assert.Equal(t, tc.last, got[len(got)-1], "%+v", tc)
		assert.Equal(t, tc.more, page.GetHasMore(), "%+v", tc)
	}
	page, refused := f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "automation", BeforeRunId: "r01"})
	require.Nil(t, refused)
	assert.Empty(t, page.GetRuns())
	f.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200)
		INSERT INTO automation_runs (id, automation_id, event_id, status, title, notify_when_done, started_at, ended_at, released_at, cleaned_at)
		SELECT 'line-' || i, 'automation', 'e', 8, 'x', 0, '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z' FROM n`)
	page, refused = f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "automation", PageSize: 100_000})
	require.Nil(t, refused)
	assert.Len(t, page.GetRuns(), 200)
	assert.True(t, page.GetHasMore())

	_, refused = f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "automation", BeforeRunId: "gone"})
	requireCallRefused(t, refused, codes.NotFound, "This run does not exist any more.")
	_, refused = f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "other", BeforeRunId: "r05"})
	requireCallRefused(t, refused, codes.NotFound, "This run does not exist any more.")
	_, refused = f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "unknown"})
	requireCallRefused(t, refused, codes.NotFound, "This Automation does not exist any more.")
	f.deletedByAnAgent(t, "deleted")
	_, refused = f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "deleted"})
	requireCallRefused(t, refused, codes.NotFound, "This Automation does not exist any more.")
}

// What a line of the list says, for a run that works, one that waits, one that ended, and one that the cleanup deleted.
func TestListAutomationRuns_OneRun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	newest := func() *leapmuxv1.AutomationRun {
		page, refused := f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "automation", PageSize: 1})
		require.Nil(t, refused)
		return page.GetRuns()[0]
	}
	f.lookAt(t, "check", "08:05:00")
	f.checkGives(3, "93 % full")
	f.at(t, "08:05:00")
	row := f.works(t)
	run := newest()
	assert.Equal(t, row.ID, run.GetRunId())
	assert.Equal(t, "automation", run.GetAutomationId())
	assert.Equal(t, "check", run.GetEventId())
	assert.Equal(t, runWorking, run.GetStatus())
	assert.Equal(t, row.AgentID, run.GetAgentId())
	assert.Equal(t, "Problem of check", run.GetTitle())
	assert.Equal(t, int32(3), run.GetExitCode())
	assert.Equal(t, "93 % full", run.GetText())
	assert.Nil(t, run.GetPlannedAt())
	assert.Nil(t, run.GetEndedAt())
	assert.Equal(t, row.StartedAt.UTC(), run.GetStartedAt().AsTime())
	assert.Equal(t, f.clock.Now().Add(testRunLimit).UTC(), run.GetDeadline().AsTime())
	assert.False(t, run.GetWaitsForUser() || run.GetProgramOpen() || run.GetUserWrote())

	f.ask(t, f.sink(t, row.AgentID), "prompt")
	run = newest()
	assert.True(t, run.GetWaitsForUser(), "the list says it at once")
	assert.Nil(t, run.GetDeadline(), "the time stands still")
	f.answer(t, row.AgentID)

	f.says(t, row.AgentID, "I found the cause.")
	f.finishes(t)
	run = newest()
	assert.Equal(t, runFinished, run.GetStatus())
	assert.Equal(t, "I found the cause.", run.GetLastReply())
	assert.True(t, run.GetProgramOpen())
	assert.NotNil(t, run.GetDeadline(), "its program closes then")
	assert.NotNil(t, run.GetEndedAt())
	f.closes(t, row.ID)
	run = newest()
	assert.False(t, run.GetProgramOpen())
	assert.Nil(t, run.GetDeadline())
	assert.Equal(t, row.AgentID, run.GetAgentId(), "its tab is open")

	f.exec(t, `UPDATE automation_runs SET user_input_at = started_at, folders = ?`, stored.Folders{
		{ScratchID: "own", TabID: row.AgentID, Kept: "a tab uses this folder"},
		{Worktree: "/work/load", Branch: "load", TabID: "helper", Title: "Load test", Kept: "1 commit that no branch has"},
		{Worktree: "/work/gone", Branch: "gone", TabID: "helper"},
	})
	f.exec(t, `UPDATE agents SET closed_at = '2026-12-28T10:00:00.000Z' WHERE id = ?`, row.AgentID)
	run = newest()
	assert.Empty(t, run.GetAgentId(), "its tab is closed")
	assert.True(t, run.GetUserWrote())
	require.Len(t, run.GetKeptFolders(), 2)
	base, err := f.svc.scratchBase()
	require.NoError(t, err)
	assert.True(t, proto.Equal(&leapmuxv1.AutomationRunFolder{Path: filepath.Join(base, "own"), Scratch: true, Reason: "a tab uses this folder"}, run.GetKeptFolders()[0]), "%v", run.GetKeptFolders()[0])
	assert.True(t, proto.Equal(&leapmuxv1.AutomationRunFolder{Path: "/work/load", Reason: "1 commit that no branch has", AgentTitle: "Load test"}, run.GetKeptFolders()[1]))
}

func TestAutomationSettings(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	get := func() uint32 {
		response, refused := callRPC[leapmuxv1.GetAutomationSettingsResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceGetAutomationSettingsProcedure, &leapmuxv1.GetAutomationSettingsRequest{})
		require.Nil(t, refused)
		return response.GetSettings().GetKeepRuns()
	}
	set := func(keep uint32, dryRun bool) (*leapmuxv1.SetAutomationSettingsResponse, *testError) {
		return callRPC[leapmuxv1.SetAutomationSettingsResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure,
			&leapmuxv1.SetAutomationSettingsRequest{Settings: &leapmuxv1.AutomationSettings{KeepRuns: keep}, DryRun: dryRun})
	}
	assert.Equal(t, uint32(contracts.AutomationKeepRunsDefault), get())
	pinned := f.runs(t, "pinned")
	f.hub.pin(t, pinned.AgentID, true)
	f.svc.ListAutomationWorkspaces = func(_ context.Context, ids []string) ([]*leapmuxv1.AutomationWorkspace, error) {
		return []*leapmuxv1.AutomationWorkspace{{WorkspaceId: ids[0], PinnedTabs: []*leapmuxv1.TabIdent{agentTabIdent(pinned.AgentID)}}}, nil
	}
	f.finished(t, numbered("r", 5)...)
	drain := func() bool {
		select {
		case <-f.engine().cleanupDue:
			return true
		default:
			return false
		}
	}
	drain()

	response, refused := set(2, true)
	require.Nil(t, refused)
	assert.Equal(t, uint32(3), response.GetDeletedRuns(), "without the run with a pinned tab")
	assert.Equal(t, uint32(10), get(), "a dry run changes nothing")
	assert.False(t, drain())
	assert.Len(t, f.lines(t), 6)

	response, refused = set(2, false)
	require.Nil(t, refused)
	assert.Equal(t, uint32(3), response.GetDeletedRuns())
	assert.Equal(t, uint32(2), get())
	assert.True(t, drain(), "the cleanup starts at once")
	for keep, want := range map[uint32]uint32{0: 0, 1000: 1000, 1: 1} {
		_, refused = set(keep, false)
		require.Nil(t, refused)
		assert.Equal(t, want, get())
	}
	_, refused = set(1001, false)
	requireCallRefused(t, refused, codes.InvalidArgument, "keep_runs must be 1 to 1000, or 0 for every run.")
	_, refused = callRPC[leapmuxv1.SetAutomationSettingsResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure, &leapmuxv1.SetAutomationSettingsRequest{})
	requireCallRefused(t, refused, codes.InvalidArgument, "keep_runs must be")

	f.offline.Store(true)
	_, refused = set(2, true)
	requireCallRefused(t, refused, codes.Unavailable, "it does not know which runs have a pinned tab")
	response, refused = set(3, false)
	require.Nil(t, refused, "a save needs no Hub")
	assert.Zero(t, response.GetDeletedRuns())
	assert.Equal(t, uint32(3), get())
}

func TestPreviewAutomationTime(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	const berlin = "Europe/Berlin"
	at := func(year int, month time.Month, day, hour, minute, second int) time.Time {
		return time.Date(year, month, day, hour, minute, second, 0, time.UTC)
	}
	// It is Monday, 2026-12-28 08:00 UTC.
	for name, tc := range map[string]struct {
		time            *leapmuxv1.AutomationSchedule
		now             time.Time
		planned, latest time.Time
		fault           string
	}{
		"daily":                    {time: &leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "UTC"}, planned: at(2026, 12, 28, 9, 0, 0)},
		"the zone of this machine": {time: &leapmuxv1.AutomationSchedule{Expression: "daily 09:00"}, planned: at(2026, 12, 29, 0, 0, 0)},
		"weekdays":                 {time: &leapmuxv1.AutomationSchedule{Expression: "weekdays 07:00", TimeZone: "UTC"}, planned: at(2026, 12, 29, 7, 0, 0)},
		"a list of days":           {time: &leapmuxv1.AutomationSchedule{Expression: "sat,sun 07:00", TimeZone: "UTC"}, planned: at(2027, 1, 2, 7, 0, 0)},
		"cron":                     {time: &leapmuxv1.AutomationSchedule{Expression: "*/15 * * * *", TimeZone: "UTC"}, planned: at(2026, 12, 28, 8, 15, 0)},
		"a random delay": {
			time:    &leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "UTC", RandomDelaySeconds: 900},
			planned: at(2026, 12, 28, 9, 0, 0), latest: at(2026, 12, 28, 9, 15, 0),
		},
		"a delay that is longer than the time to the next one": {
			time:    &leapmuxv1.AutomationSchedule{Expression: "*/5 * * * *", TimeZone: "UTC", RandomDelaySeconds: 3600},
			planned: at(2026, 12, 28, 8, 5, 0), latest: at(2026, 12, 28, 8, 9, 59),
		},
		"the hour that does not exist in spring": {
			time: &leapmuxv1.AutomationSchedule{Expression: "daily 02:30", TimeZone: berlin}, now: at(2027, 3, 28, 0, 0, 0),
			planned: at(2027, 3, 28, 1, 0, 0),
		},
		"no schedule":        {time: &leapmuxv1.AutomationSchedule{Expression: "sometimes", TimeZone: "UTC"}, fault: "a schedule has the days and a time"},
		"no zone":            {time: &leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "Mars/Base"}, fault: `"Mars/Base" is not a time zone`},
		"February 30":        {time: &leapmuxv1.AutomationSchedule{Expression: "0 9 30 2 *", TimeZone: "UTC"}, fault: "day"},
		"a delay in seconds": {time: &leapmuxv1.AutomationSchedule{Expression: "daily 09:00", TimeZone: "UTC", RandomDelaySeconds: 90}, fault: "Use whole minutes."},
		"nothing":            {time: nil, fault: "a schedule has the days and a time"},
	} {
		if !tc.now.IsZero() {
			f.clock.jump(f.clock.Until(tc.now))
		}
		response, refused := callRPC[leapmuxv1.PreviewAutomationTimeResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServicePreviewAutomationTimeProcedure, &leapmuxv1.PreviewAutomationTimeRequest{Time: tc.time})
		require.Nil(t, refused, name)
		if !tc.now.IsZero() {
			f.clock.jump(f.clock.Until(start))
		}
		if tc.fault != "" {
			assert.Contains(t, response.GetFault(), tc.fault, name)
			assert.Nil(t, response.GetPlannedAt(), name)
			assert.Nil(t, response.GetLatestAt(), name)
			continue
		}
		if tc.latest.IsZero() {
			tc.latest = tc.planned
		}
		require.Empty(t, response.GetFault(), name)
		assert.Equal(t, tc.planned, response.GetPlannedAt().AsTime(), name)
		assert.Equal(t, tc.latest, response.GetLatestAt().AsTime(), name)
	}
}

// Who paused it, over a pause and a resume by the user and by an agent.
func TestChangeAutomationState_PauseAndResume(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	seedAgentOpenedBy(t, f.svc, "author")
	author := agentTabCaller("author")
	f.saved(t, userCaller(), "ci", 0, newSpec(checkEvent("disk", 5*time.Minute)))
	requireChanged := func(caller channel.Caller, kind leapmuxv1.AutomationChangeKind, want uint32, revision int64, reason leapmuxv1.AutomationPauseReason) {
		t.Helper()
		response, refused := f.changesState(t, caller, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "ci", Kind: kind})
		require.Nil(t, refused)
		assert.Equal(t, want, response.GetChanged())
		assert.Equal(t, revision, f.row(t, "ci").Revision)
		assert.Equal(t, reason, f.gets(t, "ci").GetAutomation().GetPauseReason())
	}
	const byUser, byAgent = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_AGENT
	requireChanged(author, pauseIt, 1, 2, byAgent)
	requireChanged(userCaller(), pauseIt, 0, 2, byAgent)
	requireChanged(author, pauseIt, 0, 2, byAgent)
	requireChanged(userCaller(), resumeIt, 1, 3, 0)
	requireChanged(author, resumeIt, 0, 3, 0)
	requireChanged(userCaller(), pauseIt, 1, 4, byUser)
	requireChanged(author, pauseIt, 0, 4, byUser)
	requireChanged(author, resumeIt, 1, 5, 0)

	changes := func(caller channel.Caller, id string, kind leapmuxv1.AutomationChangeKind) *testError {
		_, refused := f.changesState(t, caller, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: id, Kind: kind})
		return refused
	}
	requireCallRefused(t, changes(userCaller(), "unknown", pauseIt), codes.NotFound, "does not exist any more")
	f.deletedByAnAgent(t, "deleted")
	for _, kind := range []leapmuxv1.AutomationChangeKind{pauseIt, resumeIt} {
		requireCallRefused(t, changes(userCaller(), "deleted", kind), codes.NotFound, "does not exist any more")
	}
	requireCallRefused(t, changes(author, "deleted", deleteIt), codes.NotFound, "does not exist any more")
	for _, kind := range []leapmuxv1.AutomationChangeKind{0, 4} {
		requireCallRefused(t, changes(userCaller(), "ci", kind), codes.InvalidArgument, "kind must be PAUSE, RESUME, or DELETE.")
	}
}

// A pause closes the programs of the ended runs, and a run that works goes on. After a resume, the apps know the next
// look again.
func TestChangeAutomationState_WhatFollows(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	changes := func(kind leapmuxv1.AutomationChangeKind) {
		t.Helper()
		_, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "automation", Kind: kind})
		require.Nil(t, refused)
	}
	f.runNow(t, userCaller(), "ended", "")
	require.False(t, f.finishes(t).ReleasedAt.Valid, "its program is open")
	f.runNow(t, userCaller(), "works", "")
	f.works(t)
	l := f.listens(t)
	l.hears(t)

	changes(pauseIt)
	f.quiet(t)
	assert.True(t, f.byID(t, "ended").ReleasedAt.Valid)
	assert.Equal(t, runWorking, f.byID(t, "works").Status)
	paused := l.level(t)
	assert.Equal(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER, paused.GetPauseReason())
	assert.Nil(t, paused.GetEvents()[0].GetNextDueAt())
	changes(resumeIt)
	resumed := l.level(t)
	assert.Zero(t, resumed.GetPauseReason())
	assert.NotNil(t, resumed.GetEvents()[0].GetNextDueAt())
}

// The user deleted the workspace. Resume gives the Automation a new one.
func TestChangeAutomationState_ResumeWithANewWorkspace(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	clear(f.workspaces.states)
	f.syncs(t)
	require.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_WORKSPACE_DELETED), f.automation(t).PauseReason)
	_, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "automation", Kind: resumeIt})
	require.Nil(t, refused)
	testutil.Receive(t, f.svc.automationWorkspaces, "a pass creates it")
	f.syncs(t)
	row := f.automation(t)
	assert.Equal(t, workspaceReady, row.WorkspaceState)
	assert.Contains(t, f.workspaces.states, row.WorkspaceID)
	assert.NotEqual(t, workspaceOfRuns, row.WorkspaceID)
}

func TestRunAndStopAutomation(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	runIt := func(id, requestID, text string) (*leapmuxv1.RunAutomationResponse, *testError) {
		return callRPC[leapmuxv1.RunAutomationResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure,
			&leapmuxv1.RunAutomationRequest{AutomationId: id, RequestId: requestID, Text: text})
	}
	stop := func(runID string) (*leapmuxv1.StopAutomationRunResponse, *testError) {
		return callRPC[leapmuxv1.StopAutomationRunResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceStopAutomationRunProcedure, &leapmuxv1.StopAutomationRunRequest{RunId: runID})
	}
	response, refused := runIt("automation", "run-1", "a text")
	require.Nil(t, refused)
	assert.Equal(t, "run-1", response.GetRun().GetRunId())
	assert.Equal(t, "a text", response.GetRun().GetText())
	assert.NotEmpty(t, response.GetRun().GetAgentId())
	f.works(t)
	_, refused = runIt("automation", "run-2", "")
	requireCallRefused(t, refused, codes.FailedPrecondition, "A run that you started still works.")
	_, refused = runIt("unknown", "run-2", "")
	requireCallRefused(t, refused, codes.NotFound, "does not exist any more")

	stopped, refused := stop("run-1")
	require.Nil(t, refused)
	assert.Equal(t, runStopped, stopped.GetRun().GetStatus())
	assert.NotNil(t, stopped.GetRun().GetEndedAt())
	again, refused := stop("run-1")
	require.Nil(t, refused, "it ended already")
	assert.Equal(t, runStopped, again.GetRun().GetStatus())
	_, refused = stop("unknown")
	requireCallRefused(t, refused, codes.NotFound, "This run does not exist any more.")

	f.create(t, "foreign", "user-2", testHub, scratchSpec())
	f.seedRun(t, "of-another-user", "event", runWorks)
	f.exec(t, `UPDATE automation_runs SET automation_id = 'foreign' WHERE id = 'of-another-user'`)
	_, refused = stop("of-another-user")
	requireCallRefused(t, refused, codes.NotFound, "This run does not exist any more.")
	assert.Equal(t, runWorking, f.byID(t, "of-another-user").Status)
}

func (f *callsFixture) writes(t *testing.T) (changes int64) {
	t.Helper()
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), `SELECT total_changes()`).Scan(&changes))
	return changes
}

func TestTestAutomationCommand(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	dir := t.TempDir()
	launch := &leapmuxv1.AgentLaunch{WorkingDir: dir}
	try := func(request *leapmuxv1.TestAutomationCommandRequest) (*leapmuxv1.AutomationCommandOutcome, *testError) {
		response, refused := callRPC[leapmuxv1.TestAutomationCommandResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure, request)
		return response.GetOutcome(), refused
	}
	check := &leapmuxv1.TestAutomationCommandRequest_Check{Check: &leapmuxv1.AutomationCheck{Command: "look"}}
	condition := &leapmuxv1.TestAutomationCommandRequest_OnlyIf{OnlyIf: &leapmuxv1.AutomationCondition{Command: "ask"}}
	f.checkGives(1, "93 % full")
	f.conditionGives(1, "")
	before := f.writes(t)
	outcome, refused := try(&leapmuxv1.TestAutomationCommandRequest{Command: check, Launch: launch})
	require.Nil(t, refused)
	assert.Equal(t, answerRun, outcome.GetAnswer(), "a problem starts a run")
	assert.Equal(t, "93 % full", outcome.GetOutput())
	outcome, refused = try(&leapmuxv1.TestAutomationCommandRequest{Command: condition, Launch: launch})
	require.Nil(t, refused)
	assert.Equal(t, answerNoRun, outcome.GetAnswer(), "the same code means the opposite for a condition")
	assert.Equal(t, before, f.writes(t), "nothing is stored")
	assert.Equal(t, []string{"check look in " + dir, "condition ask in " + dir}, f.ran())

	for _, request := range []*leapmuxv1.TestAutomationCommandRequest{{}, {Command: &leapmuxv1.TestAutomationCommandRequest_Check{Check: &leapmuxv1.AutomationCheck{Command: " "}}}} {
		_, refused = try(request)
		requireCallRefused(t, refused, codes.InvalidArgument, "The request has no command.")
	}

	// The form closes, and the command ends with the call. The shutdown of the Worker ends it also.
	entered, release := f.commandWaits(false, checkEnds(0, ""))
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan *testError, 1)
	call := func(ctx context.Context) {
		_, refused := callRPCUntil[leapmuxv1.TestAutomationCommandResponse](t, ctx, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure,
			&leapmuxv1.TestAutomationCommandRequest{Command: check, Launch: launch})
		done <- refused
	}
	go call(ctx)
	testutil.Receive(t, entered, "the command runs")
	cancel()
	require.NotNil(t, testutil.Receive(t, done, "the call ends"))
	go call(t.Context())
	testutil.Receive(t, entered, "the command runs")
	f.engine().stop()
	require.NotNil(t, testutil.Receive(t, done, "the shutdown ends the command"))
	assert.True(t, f.engine().drained(time.Minute))
	go call(t.Context())
	require.NotNil(t, testutil.Receive(t, done, "no command starts any more"))
}

func TestRetryAutomationEvent(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute), timeEvent("time", "daily 09:00")))
	retry := func(caller channel.Caller, id, eventID string) *testError {
		_, refused := callRPC[leapmuxv1.RetryAutomationEventResponse](t, f, caller, leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, &leapmuxv1.RetryAutomationEventRequest{AutomationId: id, EventId: eventID})
		return refused
	}
	for i := range 3 {
		f.seedRun(t, fmt.Sprintf("run-%d", i), "check", runEndedClosed)
	}
	require.NotNil(t, f.lists(t)[0].GetEvents()[0].GetPausedSince())
	require.Nil(t, retry(userCaller(), "automation", "check"))
	assert.Len(t, f.ran(), 1, "the answer comes when the round ended")
	assert.Nil(t, f.lists(t)[0].GetEvents()[0].GetPausedSince())
	requireCallRefused(t, retry(userCaller(), "automation", "unknown"), codes.NotFound, "does not have this event any more")
	requireCallRefused(t, retry(userCaller(), "automation", "time"), codes.FailedPrecondition, "The condition did not stop a run of this time.")
	require.Nil(t, retry(userCaller(), "automation", ""), "no event waits for the condition")
	requireCallRefused(t, retry(userCaller(), "unknown", ""), codes.NotFound, "This Automation does not exist any more.")
	f.pauseByUser(t)
	requireCallRefused(t, retry(userCaller(), "automation", "check"), codes.FailedPrecondition, "This Automation is paused. Resume it first.")
}

// An agent can also resume an event and ask the condition again, but no run can do that for the Automation that led to it.
func TestRetryAutomationEvent_ByAnAgent(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	f.create(t, "second", "user-1", testHub, scratchSpec(checkEvent("other", 5*time.Minute)))
	retry := func(caller channel.Caller, id, eventID string) []testError {
		return callAs(t, f.d, caller, leapmuxv1connect.WorkerAutomationServiceRetryAutomationEventProcedure, &leapmuxv1.RetryAutomationEventRequest{AutomationId: id, EventId: eventID})
	}
	seedAgentOpenedBy(t, f.svc, "author")
	assert.Empty(t, retry(agentTabCaller("author"), "automation", "check"))
	assert.Len(t, f.ran(), 1, "the check looks at once")

	ofRun := f.runOf(t, "automation", "of-run")
	seedAgentOpenedBy(t, f.svc, "helper", "of-run")
	helper := tabCaller("helper", claudeAgent("helper"), claudeAgent("of-run"))
	const refusal = "A run of this Automation led to this call, so it cannot start another one."
	for _, eventID := range []string{"check", ""} {
		refused := retry(helper, "automation", eventID)
		require.Len(t, refused, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), refused[0].code)
		assert.Equal(t, refusal, refused[0].message)
	}
	// The run that this starts knows where it comes from. So two Automations that start each other stop at the second call.
	f.checkGives(3, "93 % full")
	require.Empty(t, retry(ofRun, "second", "other"))
	f.quiet(t)
	page, refused := f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "second"})
	require.Nil(t, refused)
	require.Len(t, page.GetRuns(), 1)
	started := f.byID(t, page.GetRuns()[0].GetRunId())
	assert.Equal(t, stored.IDs{"automation"}, started.CausedBy)
	again := retry(agentTabCaller(started.AgentID), "automation", "check")
	require.Len(t, again, 1)
	assert.Equal(t, refusal, again[0].message)
}

func (f *callsFixture) changesNotice(t *testing.T, request *leapmuxv1.SetAutomationNoticeRequest) *testError {
	t.Helper()
	_, refused := callRPC[leapmuxv1.SetAutomationNoticeResponse](t, f, userCaller(), leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure, request)
	return refused
}

func dismisses(id, entry string, revision uint64) *leapmuxv1.SetAutomationNoticeRequest {
	return &leapmuxv1.SetAutomationNoticeRequest{AutomationId: id, ExpectedRevision: revision, Change: &leapmuxv1.SetAutomationNoticeRequest_Dismiss{Dismiss: entry}}
}

func snoozesUntil(id, entry string, revision uint64, until *timestamppb.Timestamp) *leapmuxv1.SetAutomationNoticeRequest {
	return &leapmuxv1.SetAutomationNoticeRequest{AutomationId: id, ExpectedRevision: revision, Change: &leapmuxv1.SetAutomationNoticeRequest_Snooze{Snooze: &leapmuxv1.AutomationSnooze{Entry: entry, Until: until}}}
}

// seedEntries gives the Automation each entry that it can have.
func (f *callsFixture) seedEntries(t *testing.T) {
	t.Helper()
	actor, err := proto.Marshal(&leapmuxv1.AgentActor{AgentId: "author"})
	require.NoError(t, err)
	f.exec(t, `UPDATE automations SET news = 2, news_by = ?, pause_reason = 2, condition_failing_since = '2026-12-28T07:30:00.000Z', condition_failure = 'broken', revision = 3`, actor)
	f.exec(t, `INSERT INTO automation_replaced_specs (automation_id, spec, was_paused, was_deleted, next_spec, next_paused, next_deleted, replaced_by, replaced_at) VALUES ('automation', x'', 0, 0, x'', 0, 0, x'', '2026-01-01T00:00:00.000Z')`)
	f.exec(t, `UPDATE automation_events SET failures = 3, failing_since = '2026-12-28T07:00:00.000Z', failure = 'x' WHERE event_id = 'fails'`)
	for i := range 3 {
		f.seedRun(t, fmt.Sprintf("solved-nothing-%d", i), "paused", runEndedClosed)
	}
	f.seedRun(t, "failed-1", "fails", runFailedAndEnded+`, alert = 2, failure = 'x'`)
	f.seedRun(t, "failed-2", "fails", runFailedAndEnded+`, alert = 2, failure = 'x'`)
}

func TestSetAutomationNotice_Dismiss(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, withCondition(scratchSpec(checkEvent("fails", 5*time.Minute), checkEvent("paused", 5*time.Minute))))
	f.seedEntries(t)
	l := f.listens(t)
	l.hears(t)
	for _, entry := range []string{"news", "condition"} {
		for _, revision := range []uint64{0, 2, 4} {
			requireCallRefused(t, f.changesNotice(t, dismisses("automation", entry, revision)), codes.Aborted, "changed after you looked at it, so its entry stays")
		}
	}
	assert.NotNil(t, f.automation(t).News)
	assert.True(t, f.automation(t).ConditionFailingSince.Valid)
	assert.Empty(t, l.hears(t))

	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'news', '2030-01-01T00:00:00.000Z'), ('automation', 'paused', '2030-01-01T00:00:00.000Z')`)
	require.Nil(t, f.changesNotice(t, dismisses("automation", "news", 3)))
	level := l.level(t)
	assert.Zero(t, level.GetNews())
	assert.Nil(t, level.GetNewsBy())
	assert.Zero(t, level.GetEarlierVersions())
	assert.Equal(t, uint64(3), level.GetRevision(), "the Automation itself did not change")
	assert.Equal(t, []string{"paused"}, f.snoozes(t))
	assert.NotNil(t, level.GetCondition().GetFailingSince(), "each entry stands for itself")
	require.Nil(t, f.changesNotice(t, dismisses("automation", "condition", 3)))
	assert.Nil(t, l.level(t).GetCondition().GetFailingSince())

	// The entry of a run stands for one run, or for it and the ones before it. A newer run stays.
	f.seedRun(t, "failed-3", "fails", runFailedAndEnded+`, alert = 2, failure = 'x'`)
	require.Nil(t, f.changesNotice(t, dismisses("automation", "runs/failed-2", 0)))
	alerts := f.lists(t)[0].GetRunAlerts()
	require.Len(t, alerts, 1)
	assert.Equal(t, "failed-3", alerts[0].GetRunId())
	require.Nil(t, f.changesNotice(t, dismisses("automation", "run/failed-3", 0)))
	assert.Empty(t, f.lists(t)[0].GetRunAlerts())

	for _, entry := range []string{"", "paused", "check/fails", "problem/paused", "other"} {
		requireCallRefused(t, f.changesNotice(t, dismisses("automation", entry, 3)), codes.InvalidArgument, "Needs Attention has no such entry")
	}
	requireCallRefused(t, f.changesNotice(t, &leapmuxv1.SetAutomationNoticeRequest{AutomationId: "automation"}), codes.InvalidArgument, "Needs Attention has no such entry")
	requireCallRefused(t, f.changesNotice(t, dismisses("unknown", "news", 1)), codes.NotFound, "does not exist any more")
	requireCallRefused(t, f.changesNotice(t, dismisses("unknown", "run/failed-1", 1)), codes.NotFound, "does not exist any more")
}

// Dismiss is the last thing of an Automation that an agent deleted.
func TestSetAutomationNotice_ADeletedAutomation(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.deletedByAnAgent(t, "deleted")
	l := f.listens(t)
	l.hears(t)
	requireCallRefused(t, f.changesNotice(t, dismisses("deleted", "news", 3)), codes.Aborted, "its entry stays")
	require.Nil(t, f.changesNotice(t, snoozesUntil("deleted", "news", 4, timestamppb.New(f.clock.Now().Add(time.Hour)))), "only Dismiss ends this entry")
	assert.Empty(t, f.snoozes(t))
	require.Nil(t, f.changesNotice(t, dismisses("deleted", "news", 4)))
	f.requireNone(t, "deleted")
	assert.Equal(t, []string{"removed deleted"}, l.hears(t))
}

func TestSetAutomationNotice_Snooze(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, withCondition(scratchSpec(checkEvent("fails", 5*time.Minute), checkEvent("paused", 5*time.Minute))))
	f.seedEntries(t)
	in := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(f.clock.Now().Add(d)) }
	l := f.listens(t)
	l.hears(t)
	entries := []string{"check/fails", "condition", "news", "paused", "problem/paused", "run/failed-1"}
	for _, entry := range entries {
		if entry != "run/failed-1" {
			requireCallRefused(t, f.changesNotice(t, snoozesUntil("automation", entry, 2, in(time.Hour))), codes.Aborted, "its entry stays")
		}
		require.Nil(t, f.changesNotice(t, snoozesUntil("automation", entry, map[bool]uint64{true: 0, false: 3}[entry == "run/failed-1"], in(time.Hour))), entry)
	}
	assert.Equal(t, entries, f.snoozes(t))
	level := l.level(t)
	require.Len(t, level.GetSnoozes(), len(entries))
	assert.Equal(t, f.clock.Now().Add(time.Hour).UTC(), level.GetSnoozes()[0].GetUntil().AsTime())

	require.Nil(t, f.changesNotice(t, snoozesUntil("automation", "news", 0, nil)), "to show an entry again hides nothing")
	require.Nil(t, f.changesNotice(t, snoozesUntil("automation", "condition", 3, in(2*time.Hour))), "a second snooze replaces the first one")
	assert.Equal(t, []string{"check/fails", "condition", "paused", "problem/paused", "run/failed-1"}, f.snoozes(t))
	// No entry stands there, so the next one with this reason must not be hidden.
	for _, entry := range []string{"check/paused", "problem/fails", "run/unknown", "other"} {
		require.Nil(t, f.changesNotice(t, snoozesUntil("automation", entry, 3, in(time.Hour))), entry)
	}
	assert.Len(t, f.snoozes(t), 5)
	for _, until := range []time.Duration{0, -time.Second, 7*24*time.Hour + time.Second} {
		requireCallRefused(t, f.changesNotice(t, snoozesUntil("automation", "paused", 3, in(until))), codes.InvalidArgument, "until must be in the future, and at most 7 days ahead.")
	}
	require.Nil(t, f.changesNotice(t, snoozesUntil("automation", "paused", 3, in(7*24*time.Hour))))
	requireCallRefused(t, f.changesNotice(t, snoozesUntil("unknown", "news", 1, in(time.Hour))), codes.NotFound, "does not exist any more")
}

// What a call of an agent gets from each procedure that only the user can call, and from the other ones.
func TestAutomationCalls_ByAnAgent(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	author := agentTabCaller("author")
	for procedure, request := range map[string]proto.Message{
		leapmuxv1connect.WorkerAutomationServiceSetAutomationNoticeProcedure:   dismisses("automation", "news", 1),
		leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure: &leapmuxv1.SetAutomationSettingsRequest{Settings: &leapmuxv1.AutomationSettings{KeepRuns: 1}},
	} {
		refused := callAs(t, f.d, author, procedure, request)
		require.Len(t, refused, 1, procedure)
		assert.Equal(t, int32(codes.PermissionDenied), refused[0].code, procedure)
		assert.Contains(t, refused[0].message, "ask the user", procedure)
	}
	for procedure, request := range map[string]proto.Message{
		leapmuxv1connect.WorkerAutomationServiceListAutomationsProcedure:        &leapmuxv1.ListAutomationsRequest{},
		leapmuxv1connect.WorkerAutomationServiceGetAutomationProcedure:          &leapmuxv1.GetAutomationRequest{AutomationId: "automation"},
		leapmuxv1connect.WorkerAutomationServiceListAutomationVersionsProcedure: &leapmuxv1.ListAutomationVersionsRequest{AutomationId: "automation"},
		leapmuxv1connect.WorkerAutomationServiceListAutomationRunsProcedure:     &leapmuxv1.ListAutomationRunsRequest{AutomationId: "automation"},
		leapmuxv1connect.WorkerAutomationServiceGetAutomationSettingsProcedure:  &leapmuxv1.GetAutomationSettingsRequest{},
		leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure:          &leapmuxv1.RunAutomationRequest{AutomationId: "automation", RequestId: "by-agent"},
		leapmuxv1connect.WorkerAutomationServiceTestAutomationCommandProcedure:  &leapmuxv1.TestAutomationCommandRequest{Command: &leapmuxv1.TestAutomationCommandRequest_Check{Check: &leapmuxv1.AutomationCheck{Command: "x"}}},
	} {
		assert.Empty(t, callAs(t, f.d, author, procedure, request), procedure)
	}
	f.quiet(t)
}
