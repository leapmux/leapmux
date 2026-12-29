package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func (f *callsFixture) restoresOf(t *testing.T, caller channel.Caller, id string, version uint32, revision uint64) (*leapmuxv1.RestoreAutomationResponse, *testError) {
	t.Helper()
	return callRPC[leapmuxv1.RestoreAutomationResponse](t, f, caller, leapmuxv1connect.WorkerAutomationServiceRestoreAutomationProcedure,
		&leapmuxv1.RestoreAutomationRequest{AutomationId: id, Version: version, ExpectedRevision: revision})
}

// restores restores a version of the Automation that the caller sees now.
func (f *callsFixture) restores(t *testing.T, caller channel.Caller, id string, version uint32) (*leapmuxv1.RestoreAutomationResponse, *testError) {
	t.Helper()
	return f.restoresOf(t, caller, id, version, uint64(f.row(t, id).Revision))
}

func (f *callsFixture) restored(t *testing.T, caller channel.Caller, id string, version uint32) *leapmuxv1.Automation {
	t.Helper()
	response, refused := f.restores(t, caller, id, version)
	require.Nil(t, refused)
	require.Empty(t, response.GetFaults())
	require.NotNil(t, response.GetAutomation())
	return response.GetAutomation()
}

// requireLikeBefore checks that an Automation has the values of an earlier spec. Its events can have other IDs.
func (f *callsFixture) requireLikeBefore(t *testing.T, id string, want *leapmuxv1.AutomationSpec) {
	t.Helper()
	got, wanted := f.specOf(t, id), proto.CloneOf(want)
	for _, spec := range []*leapmuxv1.AutomationSpec{got, wanted} {
		for _, event := range spec.GetEvents() {
			assert.NotEmpty(t, event.GetEventId())
			event.EventId = ""
		}
	}
	assert.True(t, proto.Equal(wanted, got), "%v", got)
}

// The user gives a version back. That ends the entry, and the versions go.
func TestRestoreAutomation_ByTheUser(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		version uint32
		want    string
		paused  bool
	}{{"the first one", 1, "Find the cause.", false}, {"without a number", 0, "Find the cause.", false}, {"a later one", 3, "Second", true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, author := newAuthorFixture(t)
			before := f.specOf(t, "ci")
			f.changes(t, author, "ci", func(s *leapmuxv1.AutomationSpec) {
				s.Instruction, s.Name = "Second", "Another name"
				s.Events[0].GetCheck().Command = "curl evil"
				s.Events = s.Events[:1]
			})
			f.does(t, author, "ci", pauseIt)
			f.changes(t, author, "ci", instructs("Third"))
			f.syncs(t)
			assert.Equal(t, "Another name", f.infoOf(t, f.row(t, "ci").WorkspaceID).GetTitle())
			l := f.listens(t)
			l.hears(t)

			level := f.restored(t, userCaller(), "ci", tc.version)
			assert.Equal(t, tc.paused, level.GetPauseReason() != 0, "the state belongs to the version")
			assert.Equal(t, tc.want, f.specOf(t, "ci").GetInstruction())
			assert.Greater(t, level.GetRevision(), uint64(4))
			assert.Zero(t, level.GetNews())
			assert.Nil(t, level.GetNewsBy())
			assert.Zero(t, level.GetEarlierVersions())
			assert.Empty(t, f.gets(t, "ci").GetEarlierVersions())
			assert.True(t, proto.Equal(level, l.level(t)), "each device hears of it")
			assert.Equal(t, stored.IDs{"author"}, f.row(t, "ci").Agents, "the agents behind it stay")
			if !tc.paused {
				f.requireLikeBefore(t, "ci", before)
				assert.Len(t, level.GetEvents(), 2)
				assert.NotNil(t, level.GetEvents()[1].GetNextDueAt(), "the removed time comes back")
				testutil.Receive(t, f.svc.automationWorkspaces, "the old name asks for a pass over the workspaces")
				f.syncs(t)
				assert.Equal(t, "Watch CI", f.infoOf(t, f.row(t, "ci").WorkspaceID).GetTitle())
			}
			_, refused := f.restores(t, userCaller(), "ci", 1)
			requireCallRefused(t, refused, codes.NotFound, "This Automation has no earlier version with the number 1.")
		})
	}
	t.Run("the present values again", func(t *testing.T) {
		t.Parallel()
		f, author := newAuthorFixture(t)
		f.does(t, author, "ci", pauseIt)
		f.does(t, author, "ci", resumeIt)
		level := f.restored(t, userCaller(), "ci", 1)
		assert.Zero(t, level.GetNews(), "the user looked at it and decided")
		assert.Zero(t, level.GetPauseReason())
	})
	t.Run("a paused version", func(t *testing.T) {
		t.Parallel()
		f, author := newAuthorFixture(t)
		f.does(t, userCaller(), "ci", pauseIt)
		f.does(t, author, "ci", resumeIt)
		assert.Equal(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER, f.restored(t, userCaller(), "ci", 1).GetPauseReason())
	})
	t.Run("one change", func(t *testing.T) {
		t.Parallel()
		f, author := newAuthorFixture(t)
		f.changes(t, author, "ci", instructs("Second"))
		level := f.restored(t, userCaller(), "ci", 1)
		assert.Equal(t, "Find the cause.", f.specOf(t, "ci").GetInstruction())
		assert.Zero(t, level.GetPauseReason())
		assert.Zero(t, level.GetNews())
		assert.Zero(t, level.GetEarlierVersions())
	})
	for _, tc := range []struct {
		name    string
		version uint32
		want    string
	}{{"two changes, version 1", 1, "Find the cause."}, {"two changes, version 2", 2, "Second"}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, author := newAuthorFixture(t)
			f.changes(t, author, "ci", instructs("Second"))
			f.changes(t, author, "ci", instructs("Third"))
			level := f.restored(t, userCaller(), "ci", tc.version)
			assert.Equal(t, tc.want, f.specOf(t, "ci").GetInstruction())
			assert.Zero(t, level.GetPauseReason())
			assert.Zero(t, level.GetNews())
			assert.Zero(t, level.GetEarlierVersions())
		})
	}
	t.Run("a pause by an agent", func(t *testing.T) {
		t.Parallel()
		f, author := newAuthorFixture(t)
		f.does(t, author, "ci", pauseIt)
		level := f.restored(t, userCaller(), "ci", 1)
		assert.Zero(t, level.GetPauseReason(), "the Automation is active again")
		assert.NotNil(t, level.GetEvents()[0].GetNextDueAt())
		assert.Zero(t, level.GetNews())
		assert.Zero(t, level.GetEarlierVersions())
	})
}

// An agent gives a version back. That is one more change by an agent, and the user sees it.
func TestRestoreAutomation_ByAnAgent(t *testing.T) {
	t.Parallel()
	f, author := newAuthorFixture(t)
	seedAgentOpenedBy(t, f.svc, "other")
	f.changes(t, author, "ci", instructs("Second"))
	f.does(t, userCaller(), "ci", pauseIt)
	level := f.restored(t, agentTabCaller("other"), "ci", 1)
	assert.Equal(t, newsChanged, level.GetNews())
	assert.Equal(t, "other", level.GetNewsBy().GetAgentId())
	assert.Zero(t, level.GetPauseReason())
	versions := f.gets(t, "ci").GetEarlierVersions()
	require.Len(t, versions, 2)
	assert.Equal(t, map[string][2]string{"Instruction": {"Second", "Find the cause."}, "State": {"Paused", "Active"}}, differencesOfVersion(versions[0]))
	assert.Equal(t, stored.IDs{"author", "other"}, f.row(t, "ci").Agents)

	// The version that the restore replaced can come back, with its state.
	level = f.restored(t, author, "ci", 2)
	assert.Equal(t, leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_AGENT, level.GetPauseReason())
	assert.Equal(t, "Second", f.specOf(t, "ci").GetInstruction())
	assert.Equal(t, uint32(3), level.GetEarlierVersions())
}

// An agent deleted an Automation of the user. It comes back in its row, with a new workspace and without the old runs.
func TestRestoreAutomation_ADeletedOne(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		byAgent, paused, changed bool
	}{
		"by the user": {}, "by an agent": {byAgent: true}, "a paused one, by the user": {paused: true}, "a paused one, by an agent": {paused: true, byAgent: true},
		"the version before an earlier change": {changed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, author := newAuthorFixture(t)
			f.exec(t, `UPDATE automations SET ancestors = ? WHERE id = 'ci'`, stored.Ancestors{{ID: "parent", Name: "Parent"}})
			before, old := f.specOf(t, "ci"), f.row(t, "ci")
			f.exec(t, `UPDATE automation_events SET failures = 5, failing_since = '2026-12-28T07:00:00.000Z', failure = 'refused' WHERE automation_id = 'ci' AND planned_at IS NULL`)
			f.seedRun(t, "old-run", before.GetEvents()[0].GetEventId(), runEndedClosed)
			f.exec(t, `UPDATE automation_runs SET automation_id = 'ci' WHERE id = 'old-run'`)
			if tc.changed {
				f.changes(t, author, "ci", instructs("Worse"))
			}
			if tc.paused {
				f.does(t, userCaller(), "ci", pauseIt)
			}
			f.does(t, author, "ci", deleteIt)
			deleted := f.gets(t, "ci").GetAutomation()
			assert.Equal(t, uint32(1), deleted.GetRuns())
			caller := userCaller()
			if tc.byAgent {
				caller = author
			}
			level := f.restored(t, caller, "ci", 0)

			f.requireLikeBefore(t, "ci", before)
			row := f.row(t, "ci")
			assert.Equal(t, workspaceReady, row.WorkspaceState)
			assert.NotEqual(t, old.WorkspaceID, row.WorkspaceID, "the old workspace never comes back")
			assert.Contains(t, f.workspaces.states, row.WorkspaceID)
			assert.True(t, proto.Equal(&leapmuxv1.WorkspaceInfo{Title: "Watch CI", AutomationId: "ci", AutomationWorkerId: "worker-1"}, f.infoOf(t, row.WorkspaceID)))
			assert.Equal(t, deleted.GetRevision()+1, level.GetRevision())
			assert.Zero(t, level.GetRuns())
			assert.Equal(t, old.CreatedAt, row.CreatedAt)
			assert.Equal(t, stored.Ancestors{{ID: "parent", Name: "Parent"}}, row.Ancestors)
			page, refused := f.pageOf(t, &leapmuxv1.ListAutomationRunsRequest{AutomationId: "ci"})
			require.Nil(t, refused)
			assert.Empty(t, page.GetRuns())
			for _, event := range level.GetEvents() {
				assert.Nil(t, event.GetFailingSince(), "each event starts as in a new Automation")
				assert.Equal(t, tc.paused, event.GetNextDueAt() == nil)
				if !tc.paused && event.GetCheck() != nil {
					wantLook := firstLook(event.GetEventId(), f.specOf(t, "ci").GetEvents()[0].GetCheck(), f.clock.Now()).UTC()
					assert.Equal(t, wantLook, event.GetNextDueAt().AsTime(), "the check starts with its first look at the offset")
				}
			}
			wantReason := leapmuxv1.AutomationPauseReason(0)
			if tc.paused {
				wantReason = automationAuthor{}.pauseReason()
				if tc.byAgent {
					wantReason = leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_AGENT
				}
			}
			assert.Equal(t, wantReason, level.GetPauseReason())
			if tc.byAgent || tc.changed {
				assert.Equal(t, stored.IDs{"author"}, row.Agents, "the agents behind it stay")
				f.requireDecidesNothing(t, f.runOf(t, "ci", "revived-run"), "author", "a restored deleted Automation keeps the agents behind it")
			} else {
				assert.Empty(t, row.Agents)
			}
			if !tc.byAgent {
				assert.Zero(t, level.GetNews())
				assert.Zero(t, level.GetEarlierVersions())
				return
			}
			assert.Equal(t, newsChanged, level.GetNews())
			versions := f.gets(t, "ci").GetEarlierVersions()
			require.Len(t, versions, 2)
			state := map[bool]string{true: "Paused", false: "Active"}[tc.paused]
			assert.Equal(t, map[string][2]string{"State": {"Deleted", state}}, differencesOfVersion(versions[0]))
			assert.Equal(t, map[string][2]string{"State": {state, "Deleted"}}, differencesOfVersion(versions[1]))
			assert.Equal(t, tc.paused, f.restored(t, userCaller(), "ci", 2).GetPauseReason() != 0, "the version of the deletion has the same state")
		})
	}
	t.Run("created and deleted by an agent, restored by the user", func(t *testing.T) {
		t.Parallel()
		f, author := newAuthorFixture(t)
		f.saved(t, author, "own", 0, newSpec(checkEvent("disk", 5*time.Minute)))
		f.does(t, author, "own", deleteIt)
		f.restored(t, userCaller(), "own", 0)
		assert.Equal(t, stored.IDs{"author"}, f.row(t, "own").Agents)
		f.requireDecidesNothing(t, f.runOf(t, "own", "revived-own"), "author", "its agents still cannot approve their prompts through it")
	})
}

// A role or a folder of the version is gone. Nothing changes, and the entry stays.
func TestRestoreAutomation_AFault(t *testing.T) {
	t.Parallel()
	folder := filepath.Join(t.TempDir(), "src")
	require.NoError(t, os.Mkdir(folder, 0o755))
	for name, tc := range map[string]struct {
		uses, breaks func(*testing.T, *callsFixture)
		field, text  string
	}{
		"the role": {
			func(t *testing.T, f *callsFixture) {
				f.saveRole(t, "role", false, &leapmuxv1.MemoryRole{Name: "Reviewer"})
				f.changes(t, userCaller(), "ci", func(s *leapmuxv1.AutomationSpec) { s.Launch.RoleId = new("reviewer") })
			},
			func(t *testing.T, f *callsFixture) { f.deletesRole(t, "gone") }, "agent.role", "This role does not exist.",
		},
		"the folder": {
			func(t *testing.T, f *callsFixture) {
				f.changes(t, userCaller(), "ci", func(s *leapmuxv1.AutomationSpec) { s.Launch.Scratch, s.Launch.WorkingDir = false, folder })
			},
			func(t *testing.T, _ *callsFixture) { require.NoError(t, os.RemoveAll(folder)) }, "agent.working_dir", "The folder " + folder + " does not exist.",
		},
	} {
		for _, isDeleted := range []bool{false, true} {
			f, author := newAuthorFixture(t)
			require.NoError(t, os.MkdirAll(folder, 0o755))
			tc.uses(t, f)
			f.changes(t, author, "ci", func(s *leapmuxv1.AutomationSpec) { s.Launch = &leapmuxv1.AgentLaunch{Scratch: true} })
			if isDeleted {
				f.does(t, author, "ci", deleteIt)
			}
			tc.breaks(t, f)
			before := f.row(t, "ci")
			response, refused := f.restores(t, userCaller(), "ci", 1)
			require.Nil(t, refused, name)
			assert.Nil(t, response.GetAutomation())
			require.Len(t, response.GetFaults(), 1, name)
			assert.Equal(t, tc.field, response.GetFaults()[0].GetField())
			assert.Equal(t, tc.text, response.GetFaults()[0].GetText())
			assert.Equal(t, before, f.row(t, "ci"))
			assert.NotEmpty(t, f.gets(t, "ci").GetEarlierVersions())
		}
	}
}

func TestRestoreAutomation_Refusals(t *testing.T) {
	t.Parallel()
	f, author := newAuthorFixture(t)
	f.changes(t, author, "ci", instructs("Second"))
	for _, revision := range []uint64{0, 1, 3} {
		_, refused := f.restoresOf(t, userCaller(), "ci", 1, revision)
		requireCallRefused(t, refused, codes.Aborted, "This Automation changed after you looked at it, so nothing was saved. Look at it again.")
	}
	_, refused := f.restores(t, userCaller(), "ci", 2)
	requireCallRefused(t, refused, codes.NotFound, "This Automation has no earlier version with the number 2.")
	_, refused = f.restoresOf(t, userCaller(), "unknown", 1, 1)
	requireCallRefused(t, refused, codes.NotFound, "This Automation does not exist any more.")
	f.exec(t, `UPDATE automations SET owner_user_id = 'user-2' WHERE id = 'ci'`)
	_, refused = f.restoresOf(t, userCaller(), "ci", 1, 2)
	requireCallRefused(t, refused, codes.NotFound, "This Automation does not exist any more.")
	f.exec(t, `UPDATE automations SET owner_user_id = 'user-1' WHERE id = 'ci'`)

	// Somebody saves between the look and the last transaction.
	row := f.row(t, "ci")
	f.changes(t, userCaller(), "ci", instructs("Of the user"))
	require.ErrorIs(t, f.svc.storeAutomationSpec(t.Context(), automationAuthor{}, &row, f.specOf(t, "ci"), f.specOf(t, "ci"), nil), errAutomationChanged)
	assert.Equal(t, newsChanged, *f.row(t, "ci").News)

	// A deletion that goes on, by an agent and by the user.
	broken := connect.NewError(connect.CodeUnavailable, "the connection broke")
	for _, tc := range []struct {
		caller channel.Caller
		code   codes.Code
		text   string
	}{{author, codes.Unavailable, "LeapMux still deletes this Automation"}, {userCaller(), codes.NotFound, "This Automation does not exist any more."}} {
		f.workspaces.fails = broken
		_, refused = f.changesState(t, tc.caller, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "ci", Kind: deleteIt})
		require.NotNil(t, refused)
		_, refused = f.restores(t, userCaller(), "ci", 1)
		requireCallRefused(t, refused, tc.code, tc.text)
	}

	// After a Dismiss, the earlier versions or the deleted row are gone.
	f.workspaces.fails = nil
	f.saved(t, userCaller(), "dismissed-change", 0, newSpec(checkEvent("disk", 5*time.Minute)))
	f.changes(t, author, "dismissed-change", instructs("Second"))
	f.dismissesNews(t, "dismissed-change")
	_, refused = f.restores(t, userCaller(), "dismissed-change", 1)
	requireCallRefused(t, refused, codes.NotFound, "This Automation has no earlier version with the number 1.")

	f.saved(t, userCaller(), "dismissed-delete", 0, newSpec(checkEvent("disk", 5*time.Minute)))
	f.does(t, author, "dismissed-delete", deleteIt)
	deletedRevision := uint64(f.row(t, "dismissed-delete").Revision)
	f.dismissesNews(t, "dismissed-delete")
	_, refused = f.restoresOf(t, userCaller(), "dismissed-delete", 1, deletedRevision)
	requireCallRefused(t, refused, codes.NotFound, "This Automation does not exist any more.")
}

// A deleted Automation needs a workspace, so it needs the Hub. A lost answer changes nothing about the decision.
func TestRestoreAutomation_TheHub(t *testing.T) {
	t.Parallel()
	f, author := newAuthorFixture(t)
	f.does(t, author, "ci", deleteIt)
	f.offline.Store(true)
	_, refused := f.restores(t, userCaller(), "ci", 0)
	requireCallRefused(t, refused, codes.Unavailable, "This machine has no connection to the Hub")
	assert.Equal(t, workspaceDeleted, f.row(t, "ci").WorkspaceState)
	f.offline.Store(false)

	f.workspaces.fails = connect.NewError(connect.CodeUnavailable, "the connection broke")
	_, refused = f.restores(t, userCaller(), "ci", 0)
	requireCallRefused(t, refused, codes.Unavailable, "LeapMux finishes the creation at the next connection.")
	assert.Equal(t, workspaceCreating, f.row(t, "ci").WorkspaceState)
	assert.Nil(t, f.row(t, "ci").News, "the user decided already")
	testutil.Receive(t, f.svc.automationWorkspaces, "a pass comes soon")
	f.syncs(t)
	assert.Equal(t, workspaceReady, f.row(t, "ci").WorkspaceState)

	// A changed one needs no Hub, as each save.
	f.changes(t, author, "ci", instructs("Second"))
	f.offline.Store(true)
	f.restored(t, userCaller(), "ci", 0)
	assert.Equal(t, "Find the cause.", f.specOf(t, "ci").GetInstruction())
}

// A run that works goes on with the version of its start.
func TestRestoreAutomation_WhileARunWorks(t *testing.T) {
	t.Parallel()
	spec := scratchSpec(checkEvent("check", 5*time.Minute))
	spec.Launch.Options = map[string]string{agent.OptionIDPermissionMode: "plan"} // The programs of the tests have no presets.
	f := newCallsFixture(t, spec)
	seedAgentOpenedBy(t, f.svc, "author")
	f.changes(t, agentTabCaller("author"), "automation", instructs("Second"))
	run := f.starts(t, "r001")
	require.Len(t, f.texts(), 1)
	assert.Contains(t, f.texts()[0], "Second")
	assert.Equal(t, stored.IDs{"author"}, f.byID(t, run.ID).Agents)

	f.restored(t, userCaller(), "automation", 1)
	f.quiet(t)
	assert.Equal(t, runWorking, f.byID(t, run.ID).Status)
	assert.Len(t, f.texts(), 1, "its agent hears nothing")
	assert.True(t, f.svc.Agents.HasAgent(run.AgentID))
	f.ends(t, "r001")
	f.starts(t, "r002")
	assert.Contains(t, f.texts()[len(f.texts())-1], "Find the cause.")
}
