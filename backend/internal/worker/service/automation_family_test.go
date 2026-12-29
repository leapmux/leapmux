package service

import (
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// runOf gives an Automation a run of its present version, whose own agent is agentID, and returns the caller of this agent.
func (f *callsFixture) runOf(t *testing.T, automationID, agentID string) channel.Caller {
	t.Helper()
	seedAgentOpenedBy(t, f.svc, agentID)
	f.seedRun(t, "run-of-"+agentID, "event", runWorks)
	f.exec(t, `UPDATE automation_runs SET automation_id = ?, agent_id = ?, agents = (SELECT agents FROM automations WHERE id = ?) WHERE id = ?`, automationID, agentID, automationID, "run-of-"+agentID)
	f.hub.has(agentTabIdent(agentID))
	f.hub.moveTo(t, agentID, f.row(t, automationID).WorkspaceID)
	return agentTabCaller(agentID)
}

// newFamilyFixture is a Worker with the Automation "first" of the user. Its run created "second", and the run of that one
// created "third". The other Automation, "automation", belongs to another family.
func newFamilyFixture(t *testing.T) *callsFixture {
	t.Helper()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(checkEvent("a", 5*time.Minute))
	f.saved(t, userCaller(), "first", 0, spec)
	f.saved(t, f.runOf(t, "first", "of-first"), "second", 0, spec)
	f.saved(t, f.runOf(t, "second", "of-second"), "third", 0, spec)
	f.exec(t, `UPDATE automations SET ancestors = ? WHERE id = 'automation'`, stored.Ancestors{{ID: "of-another-family", Name: "First"}})
	return f
}

func (f *callsFixture) changesFamily(t *testing.T, caller channel.Caller, id string, kind leapmuxv1.AutomationChangeKind) *leapmuxv1.ChangeAutomationStateResponse {
	t.Helper()
	response, refused := f.changesState(t, caller, &leapmuxv1.ChangeAutomationStateRequest{AutomationId: id, Kind: kind, Family: true})
	require.Nil(t, refused)
	return response
}

func (f *callsFixture) requirePaused(t *testing.T, want map[string]bool) {
	t.Helper()
	got := map[string]bool{}
	for id := range want {
		got[id] = f.row(t, id).PauseReason != nil
	}
	assert.Equal(t, want, got)
}

func TestFamily_ThreeLevels(t *testing.T) {
	t.Parallel()
	f := newFamilyFixture(t)
	assert.Equal(t, stored.Ancestors{{ID: "first", Name: "Watch CI"}, {ID: "second", Name: "Watch CI"}}, f.row(t, "third").Ancestors)

	response, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "first", Kind: pauseIt})
	require.Nil(t, refused)
	assert.Equal(t, uint32(1), response.GetChanged())
	assert.Equal(t, uint32(2), response.GetOthersGoOn(), "the call did not ask for the family")
	f.requirePaused(t, map[string]bool{"first": true, "second": false, "third": false, "automation": false})

	response = f.changesFamily(t, userCaller(), "first", pauseIt)
	assert.Equal(t, uint32(2), response.GetChanged(), "the first one was paused already")
	assert.Zero(t, response.GetOthersGoOn())
	f.requirePaused(t, map[string]bool{"first": true, "second": true, "third": true, "automation": false})
	assert.Equal(t, uint32(3), f.changesFamily(t, userCaller(), "first", resumeIt).GetChanged())
	response = f.changesFamily(t, userCaller(), "second", pauseIt)
	assert.Equal(t, uint32(2), response.GetChanged())
	f.requirePaused(t, map[string]bool{"first": false, "second": true, "third": true})

	// Without the one in the middle, the last one still belongs to the first one.
	response, refused = f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "second", Kind: deleteIt})
	require.Nil(t, refused)
	assert.Equal(t, uint32(1), response.GetOthersGoOn())
	f.requireNone(t, "second")
	assert.Equal(t, uint32(2), f.changesFamily(t, userCaller(), "first", deleteIt).GetChanged())
	f.requireNone(t, "first")
	f.requireNone(t, "third")
	assert.Equal(t, workspaceReady, f.automation(t).WorkspaceState, "a stranger stays")
}

// Another machine has the Automation that identifies the family. A client asks each machine, and this one has a part of the
// family, or none.
func TestFamily_OfAnotherMachine(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	spec := newSpec(checkEvent("a", 5*time.Minute))
	far := relayedCaller("far", codexAgent("far"))
	far.Run = &leapmuxv1.CallingRun{Creators: []*leapmuxv1.AutomationAncestor{{AutomationId: "far-first", Name: "Far"}, {AutomationId: "far-second", Name: "Farther"}}}
	f.saved(t, far, "here", 0, spec)
	f.saved(t, far, "gone", 0, spec)
	f.does(t, far, "gone", deleteIt) // Only its entry is left, and that is no member.
	f.create(t, "foreign", "user-2", testHub, scratchSpec())
	f.exec(t, `UPDATE automations SET ancestors = ? WHERE id = 'foreign'`, stored.Ancestors{{ID: "far-first"}})

	for _, id := range []string{"far-first", "far-second"} {
		for _, kind := range []leapmuxv1.AutomationChangeKind{pauseIt, resumeIt} {
			response := f.changesFamily(t, userCaller(), id, kind)
			assert.Equal(t, uint32(1), response.GetChanged())
			assert.Zero(t, response.GetOthersGoOn())
		}
		_, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: id, Kind: pauseIt})
		requireCallRefused(t, refused, codes.NotFound, "does not exist any more")
	}
	assert.Equal(t, uint32(1), f.changesFamily(t, userCaller(), "far-first", deleteIt).GetChanged())
	f.requireNone(t, "here")
	assert.Zero(t, f.changesFamily(t, userCaller(), "far-first", deleteIt).GetChanged(), "a repeated call finds nothing here")
	assert.Zero(t, f.changesFamily(t, userCaller(), "unknown", pauseIt).GetChanged())
	assert.Nil(t, f.row(t, "foreign").PauseReason)
	_, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "far-first", Kind: 4, Family: true})
	requireCallRefused(t, refused, codes.InvalidArgument, "kind must be PAUSE, RESUME, or DELETE.")
}

// Each member changes at once, whoever made it, and each one has its entry.
func TestFamily_ByAnAgent(t *testing.T) {
	t.Parallel()
	f := newFamilyFixture(t)
	seedAgentOpenedBy(t, f.svc, "author")
	author := agentTabCaller("author")
	for _, id := range []string{"second", "third"} {
		f.dismissesNews(t, id)
	}
	f.does(t, userCaller(), "third", pauseIt)
	response := f.changesFamily(t, author, "first", pauseIt)
	assert.Equal(t, uint32(2), response.GetChanged())
	assert.Equal(t, uint32(1), response.GetOthersGoOn(), "the last one was paused already")
	f.requirePaused(t, map[string]bool{"first": true, "second": true, "third": true, "automation": false})
	for id, news := range map[string]leapmuxv1.AutomationNews{"first": newsChanged, "second": newsChanged, "third": 0} {
		level := f.gets(t, id).GetAutomation()
		assert.Equal(t, news, level.GetNews(), id)
		if news != 0 {
			assert.Equal(t, "author", level.GetNewsBy().GetAgentId(), id)
		}
	}
	assert.Equal(t, uint32(3), f.changesFamily(t, author, "first", deleteIt).GetChanged())
	for _, id := range []string{"first", "second", "third"} {
		assert.Equal(t, newsDeleted, *f.row(t, id).News, id)
		assert.Equal(t, workspaceDeleted, f.row(t, id).WorkspaceState, id)
	}
	assert.Zero(t, f.changesFamily(t, author, "first", deleteIt).GetChanged(), "an entry is no member")
}

// A deletion fails for one member. The Automation that identifies the family stays, so a repeated call finds the rest.
func TestFamily_ADeletionThatFails(t *testing.T) {
	t.Parallel()
	f := newFamilyFixture(t)
	f.exec(t, `UPDATE automation_runs SET ended_at = started_at, released_at = started_at, status = 3`)
	run := f.runNowOf(t, "third")
	f.runNowOf(t, "first")
	folders := []string{f.scratchOf(t, run.AgentID), f.scratchOf(t, f.byID(t, "by-hand-of-first").AgentID)}
	f.workspaces.fails = connect.NewError(connect.CodeUnavailable, "the connection broke")
	request := &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "first", Kind: deleteIt, Family: true, DeleteScratch: true}
	_, refused := f.changesState(t, userCaller(), request)
	requireCallRefused(t, refused, codes.Unavailable, "It tries again by itself.")
	testutil.Receive(t, f.svc.automationWorkspaces, "a pass comes soon")
	assert.Equal(t, workspaceReady, f.row(t, "first").WorkspaceState)
	members, err := f.svc.familyOf(t.Context(), "first")
	require.NoError(t, err)
	require.Len(t, members, 1, "the other one is gone")

	response, refused := f.changesState(t, userCaller(), request)
	require.Nil(t, refused)
	assert.Equal(t, uint32(2), response.GetChanged())
	for _, id := range []string{"first", "second", "third"} {
		f.requireNone(t, id)
	}
	assert.DirExists(t, folders[0], "the scratch folders of the family stay")
	assert.NoDirExists(t, folders[1])
}

// runNowOf starts a run of an Automation by hand. The programs of the tests have no presets, so its version has none.
func (f *callsFixture) runNowOf(t *testing.T, id string) *db.AutomationRun {
	t.Helper()
	f.exec(t, `UPDATE automations SET spec = (SELECT spec FROM automations WHERE id = 'automation') WHERE id = ?`, id)
	run, err := f.engine().RunNow(t.Context(), userCaller(), id, "by-hand-of-"+id, "")
	require.NoError(t, err)
	f.quiet(t)
	return run
}

// A fault of one member holds up no other one, also not the Automation that the call specifies.
func TestFamily_APauseThatFails(t *testing.T) {
	t.Parallel()
	f := newFamilyFixture(t)
	f.exec(t, `CREATE TRIGGER refuses BEFORE UPDATE OF pause_reason ON automations WHEN new.id = 'second' BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	_, refused := f.changesState(t, userCaller(), &leapmuxv1.ChangeAutomationStateRequest{AutomationId: "first", Kind: pauseIt, Family: true})
	requireCallRefused(t, refused, codes.Internal, "LeapMux could not change the state of the Automation.")
	f.requirePaused(t, map[string]bool{"first": true, "second": false, "third": true})

	// Somebody deleted a member after the call read the family.
	changed, err := f.svc.changeMembers(t.Context(), automationAuthor{}, []string{"gone", "third"}, resumeIt)
	require.NoError(t, err)
	assert.Equal(t, uint32(1), changed)
}
