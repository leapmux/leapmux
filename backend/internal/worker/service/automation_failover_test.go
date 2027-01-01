package service

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// replacesTabs lets the Hub replace the tab of an agent, as a failover asks for it.
func (f *cleanupFixture) replacesTabs() {
	f.svc.HubAuthorityID = "hub"
	list := f.svc.ListOwnedTabs
	f.svc.ListOwnedTabs = func(ctx context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		answer, err := list(ctx)
		for _, tab := range answer.GetTabStates() {
			tab.ArchiveState = leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE
		}
		return answer, err
	}
	f.svc.ReplacePublishedTab = func(_ context.Context, request *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
		id := request.GetPublication().GetCreation().GetTabId()
		f.hub.mu.Lock()
		defer f.hub.mu.Unlock()
		if old := f.hub.tabs[request.GetOldTabId()]; old != nil { // A repeated request finds the new tab.
			f.hub.published[id] = true
			f.hub.tabs[id] = &tabAtHub{ident: agentTabIdent(id), workspaceID: old.workspaceID}
			delete(f.hub.tabs, request.GetOldTabId())
		}
		return &leapmuxv1.ReplacePublishedTabResponse{Tab: &leapmuxv1.PublishedTab{Tab: agentTabIdent(id), WorkspaceId: f.hub.tabs[id].workspaceID}}, nil
	}
}

// failsOver moves an agent to Codex, and returns the new agent.
func (f *cleanupFixture) failsOver(t *testing.T, caller channel.Caller, agentID string) string {
	t.Helper()
	require.Empty(t, callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, failoverOf(agentID)))
	f.quiet(t)
	successor := requireAgentRow(t, f.svc, agentID).ReplacedByAgentID
	require.NotEmpty(t, successor)
	return successor
}

func failoverOf(agentID string) *leapmuxv1.FailoverAgentRequest {
	return &leapmuxv1.FailoverAgentRequest{AgentId: agentID, TargetProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, RequestId: "failover-of-" + agentID}
}

func requireOneRefusal(t *testing.T, rejections []testError, code codes.Code, message string) {
	t.Helper()
	require.Len(t, rejections, 1)
	requireCallRefused(t, &rejections[0], code, message)
}

// The user moves the own agent of an ended run to another provider, for example after a usage limit. The new agent is the
// own one of the run, and the run continues with it, as after a restart of the agent by the user.
func TestFailoverOfARun_ContinuesIt(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, f *cleanupFixture){
		"finished with an open program": func(t *testing.T, f *cleanupFixture) {
			f.turn(t, f.byID(t, "r001").AgentID, false)
			f.pass(t, 11*time.Second)
			require.Equal(t, runFinished, f.byID(t, "r001").Status)
			require.False(t, f.byID(t, "r001").ReleasedAt.Valid)
		},
		"finished with a closed program": func(t *testing.T, f *cleanupFixture) { f.ends(t, "r001") },
		"failed": func(t *testing.T, f *cleanupFixture) {
			require.NoError(t, f.engine().endRun(t.Context(), "r001", endOf(runEndsNow(runFailed, "The usage limit is reached."))))
			f.isOver(t, "r001")
			require.NotNil(t, f.byID(t, "r001").Alert)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.replacesTabs()
			run := f.starts(t, "r001")
			f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
			end(t, f)

			successor := f.failsOver(t, userCaller(), run.AgentID)
			after := f.byID(t, run.ID)
			assert.Equal(t, successor, after.AgentID)
			assert.Contains(t, []leapmuxv1.AutomationRunStatus{runWorking, runFinished}, after.Status, "nothing works yet, so an open run finishes again at once")
			assert.True(t, after.UserInputAt.Valid)
			assert.False(t, after.ReleasedAt.Valid)
			assert.Nil(t, after.Alert)
			assert.True(t, f.svc.Agents.HasAgent(successor))
			assert.False(t, f.agentIsOpen(t, run.AgentID))
			assert.True(t, after.Folders[0].IsOwn, "the folder belongs to the run itself")
			assert.Equal(t, channel.CallingAgents{codexAgent(successor)}, requireAgentRow(t, f.svc, "helper").OpenedByAgents)
			for _, tabID := range []string{successor, "helper", run.AgentID} {
				owner, err := runOfTab(t.Context(), f.svc.Queries, tabID)
				require.NoError(t, err)
				require.NotNil(t, owner, tabID)
				assert.Equal(t, run.ID, owner.ID, tabID)
			}

			testutil.RequireEventually(t, func() bool {
				f.pass(t, 11*time.Second)
				return f.byID(t, run.ID).Status == runFinished
			}, "nothing works")
			f.passInMinutes(t, 2*closesAfterWork)
			assert.True(t, f.svc.Agents.HasAgent(successor), "the user took the run over")
		})
	}
}

// Another agent can move the agent of a finished run while its program is open. This is no input of the user, so the
// program of the new agent closes as the one before.
func TestFailoverOfARun_ByAnAgent(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.replacesTabs()
	seedAgentOpenedBy(t, f.svc, "ordinary")
	run := f.starts(t, "r001")
	f.turn(t, run.AgentID, false)
	f.pass(t, 11*time.Second)
	require.Equal(t, runFinished, f.byID(t, run.ID).Status)

	successor := f.failsOver(t, agentTabCaller("ordinary"), run.AgentID)
	after := f.byID(t, run.ID)
	assert.Equal(t, successor, after.AgentID)
	assert.False(t, after.UserInputAt.Valid)
	assert.True(t, f.svc.Agents.HasAgent(successor))
	f.passInMinutes(t, closesAfterWork+time.Minute)
	f.isOver(t, run.ID)
	assert.False(t, f.svc.Agents.HasAgent(successor))
	assert.Equal(t, pausedByRunEnd, f.queue(t, successor).PauseReason)

	rejections := callAs(t, f.d, agentTabCaller("ordinary"), leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, failoverOf(successor))
	requireOneRefusal(t, rejections, codes.FailedPrecondition, msgRunEndedForAgent)
}

// An agent that the run opened fails over while the run has an open program. Afterwards the new one could not start, and
// the refusal says why.
func TestFailoverOfAHelper(t *testing.T) {
	t.Parallel()
	for name, closed := range map[string]bool{"with an open program": false, "with a closed program": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.replacesTabs()
			run := f.starts(t, "r001")
			f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
			f.turn(t, run.AgentID, false)
			f.pass(t, 11*time.Second)
			if closed {
				f.closes(t, run.ID)
				before := f.byID(t, run.ID)
				requireOneRefusal(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, failoverOf("helper")), codes.FailedPrecondition, msgRunEndedForUser)
				assert.Equal(t, before, f.byID(t, run.ID))
				assert.True(t, f.agentIsOpen(t, "helper"))
				return
			}
			successor := f.failsOver(t, userCaller(), "helper")
			after := f.byID(t, run.ID)
			assert.Equal(t, run.AgentID, after.AgentID)
			assert.False(t, after.ReleasedAt.Valid)
			assert.True(t, after.UserInputAt.Valid)
			assert.Equal(t, callingAgents([]string{run.AgentID}), requireAgentRow(t, f.svc, successor).OpenedByAgents)
			assert.True(t, f.svc.Agents.HasAgent(successor))
		})
	}
}

// The Hub refuses the replacement. The run keeps its agent and its end.
func TestFailoverOfARun_ThatTheHubRefuses(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.replacesTabs()
	f.svc.ReplacePublishedTab = func(context.Context, *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the tab is gone")
	}
	f.starts(t, "r001")
	before := f.ends(t, "r001")
	require.Len(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, failoverOf(before.AgentID)), 1)
	f.quiet(t)
	assert.Equal(t, before, f.byID(t, "r001"))
	assert.True(t, f.agentIsOpen(t, before.AgentID))
}

// The Worker could not store the result of the Hub. The recovery does the rest, and it still knows that the user asked.
func TestFailoverOfARun_AfterARecovery(t *testing.T) {
	t.Parallel()
	for name, byUser := range map[string]bool{"by the user": true, "by an agent": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.replacesTabs()
			seedAgentOpenedBy(t, f.svc, "ordinary")
			run := f.starts(t, "r001")
			f.turn(t, run.AgentID, false)
			f.pass(t, 11*time.Second)
			f.exec(t, `CREATE TRIGGER no_transfer BEFORE UPDATE OF response_payload ON agent_failovers WHEN OLD.response_payload IS NULL AND NEW.response_payload IS NOT NULL
				BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
			caller := userCaller()
			if !byUser {
				caller = agentTabCaller("ordinary")
			}
			require.Len(t, callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, failoverOf(run.AgentID)), 1)
			require.Equal(t, run.AgentID, f.byID(t, run.ID).AgentID, "nothing of the transfer is there")

			f.exec(t, `DROP TRIGGER no_transfer`)
			testutil.RequireEventually(t, func() bool {
				return f.svc.ResolvePendingTabCreations(t.Context()) == nil && f.byID(t, run.ID).AgentID != run.AgentID
			}, "the recovery passes the run on")
			f.quiet(t)
			after := f.byID(t, run.ID)
			assert.Equal(t, requireAgentRow(t, f.svc, run.AgentID).ReplacedByAgentID, after.AgentID)
			assert.Equal(t, byUser, after.UserInputAt.Valid)
		})
	}
}

// The user gives the new agent a note. It gets the note, and the run works until the turn ends.
func TestFailoverOfARun_WithANote(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.replacesTabs()
	f.starts(t, "r001")
	run := f.ends(t, "r001")
	request := failoverOf(run.AgentID)
	request.HandoffNote = "Go on with the tests."
	require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, request))
	successor := f.byID(t, run.ID).AgentID
	require.NotEqual(t, run.AgentID, successor)
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), successor+": Go on with the tests.") }, "the new agent gets the note")
	f.turn(t, successor, true)
	f.passInMinutes(t, 2*testRunLimit)
	assert.Equal(t, runWorking, f.byID(t, run.ID).Status, "no time limit stops a run that the user took over")
	// A late note about the turn can start the wait again, as in ends.
	testutil.RequireEventually(t, func() bool {
		f.turn(t, successor, false)
		f.pass(t, 11*time.Second)
		return f.byID(t, run.ID).Status == runFinished
	}, "the run finishes")
}

// The programs of the run close while the replacement starts, and an agent asked for the failover. The run stays over, so
// the replacement gets no program either.
func TestFailoverOfARun_ThatClosesMeanwhile(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.replacesTabs()
	seedAgentOpenedBy(t, f.svc, "ordinary")
	run := f.starts(t, "r001")
	f.turn(t, run.AgentID, false)
	f.pass(t, 11*time.Second)
	replace := f.svc.ReplacePublishedTab
	f.svc.ReplacePublishedTab = func(ctx context.Context, request *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
		assert.NoError(t, f.engine().stopRun(ctx, run.ID))
		return replace(ctx, request)
	}
	successor := f.failsOver(t, agentTabCaller("ordinary"), run.AgentID)
	f.isOver(t, run.ID)
	assert.Equal(t, successor, f.byID(t, run.ID).AgentID)
	testutil.RequireEventually(t, func() bool { return !f.svc.Agents.HasAgent(successor) }, "its program closes")
	assert.Equal(t, pausedByRunEnd, f.queue(t, successor).PauseReason)
	assert.False(t, f.byID(t, run.ID).UserInputAt.Valid)
}

// An agent without a run costs the engine no second query. The replacement of a failover joins a run later, and an answer
// from before that moment does not hide it.
func TestAgentNotes_AnAgentJoinsARunLater(t *testing.T) {
	t.Parallel()
	notes := &agentNotes{isOpen: true}
	before := notes.joinCount()
	notes.addStranger("replacement", before)
	assert.False(t, notes.write("replacement", "", true), "nobody reads a note about a stranger")

	notes.joinsRun("replacement")
	assert.True(t, notes.write("replacement", "", true))
	agents, _, ok := notes.take()
	assert.True(t, ok)
	assert.Equal(t, map[string]bool{"replacement": true}, agents)

	notes.addStranger("replacement", before)
	_, _, _ = notes.take()
	assert.True(t, notes.write("replacement", "", false), "the old answer counts as nothing")
}

// An owner without an ID owns nothing, so no run follows a failover of it.
func TestPassRunOn_WithoutAnOwner(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	_, err := f.svc.passRunOn(t.Context(), f.svc.Queries, userid.UserID{}, db.AgentFailover{OldAgentID: run.AgentID, NewAgentID: "replacement", WorkerID: f.svc.WorkerID})
	require.ErrorIs(t, err, errFailoverOwnerChanged)
	assert.Equal(t, run.AgentID, f.byID(t, run.ID).AgentID)
}
