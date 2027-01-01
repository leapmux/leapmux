package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

// hasSession gives an agent a session of its program, as the start of a real program does.
func (f *cleanupFixture) hasSession(t *testing.T, agentID string) {
	t.Helper()
	require.NoError(t, f.svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: agentID, AgentSessionID: "session-" + agentID}))
}

// reopening is the request of the app for the tab of a closed agent.
func (f *cleanupFixture) reopening(t *testing.T, closedID, agentID string) *leapmuxv1.OpenAgentRequest {
	t.Helper()
	closed := requireAgentRow(t, f.svc, closedID)
	creation := creationIntent(agentID)
	creation.Placement.WorkspaceId = workspaceOfRuns
	return &leapmuxv1.OpenAgentRequest{
		Creation: creation, Title: closed.Title, ReopenedAgentId: closedID,
		Launch:        &leapmuxv1.AgentLaunch{WorkingDir: closed.WorkingDir, AgentProvider: closed.AgentProvider},
		SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: closed.AgentSessionID},
	}
}

func (f *cleanupFixture) reopens(t *testing.T, closedID, agentID string) {
	t.Helper()
	f.opensElsewhere(t, userCaller(), leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, f.reopening(t, closedID, agentID))
}

func (f *cleanupFixture) closesAgent(t *testing.T, agentID string) {
	t.Helper()
	f.closesTab(t, userCaller(), agentTabIdent(agentID), keepsAnswer)
}

func (f *cleanupFixture) creationState(t *testing.T, tabID string) int64 {
	t.Helper()
	row, err := f.svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: f.svc.WorkerID, TabID: tabID})
	require.NoError(t, err)
	return row.State
}

// startsOf returns the starts of the program of an agent, each with the session that it resumes.
func (f *cleanupFixture) startsOf(agentID string) []string {
	return slices.DeleteFunc(f.runFixture.starts(), func(start string) bool { return !strings.HasPrefix(start, agentID+" ") })
}

// isOver waits until a run ended and its programs are gone.
func (f *cleanupFixture) isOver(t *testing.T, runID string) {
	t.Helper()
	testutil.RequireEventually(t, func() bool { return f.byID(t, runID).ReleasedAt.Valid }, "the run ends")
	require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), runID))
	f.quiet(t)
}

// The user closes the tab of a run and reopens it. The tab belongs to its run again, and no program starts, whatever the
// run did at the close. A message of the user continues the run in the earlier session.
func TestReopenedRun_StartsNoProgram(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before func(t *testing.T, f *cleanupFixture)
		want   leapmuxv1.AutomationRunStatus
	}{
		"closed while it works": {func(*testing.T, *cleanupFixture) {}, runStopped},
		"finished with an open program": {func(t *testing.T, f *cleanupFixture) {
			f.turn(t, f.byID(t, "r001").AgentID, false)
			f.pass(t, 11*time.Second)
			require.Equal(t, runFinished, f.byID(t, "r001").Status)
			require.False(t, f.byID(t, "r001").ReleasedAt.Valid)
		}, runFinished},
		"finished with a closed program": {func(t *testing.T, f *cleanupFixture) { f.ends(t, "r001") }, runFinished},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			run := f.starts(t, "r001")
			f.hasSession(t, run.AgentID)
			tc.before(t, f)
			f.closesAgent(t, run.AgentID)
			f.reopens(t, run.AgentID, "reopened")
			require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), run.ID))

			after := f.byID(t, run.ID)
			assert.Equal(t, "reopened", after.AgentID)
			assert.Equal(t, tc.want, after.Status)
			assert.True(t, after.ReleasedAt.Valid)
			assert.False(t, after.UserInputAt.Valid, "a reopened tab is no message")
			assert.False(t, f.svc.Agents.HasAgent("reopened"))
			assert.Empty(t, f.startsOf("reopened"))
			assert.Equal(t, pausedByRunEnd, f.queue(t, "reopened").PauseReason)
			assert.Equal(t, creationCommitted, f.creationState(t, "reopened"), "nothing is left of the creation")
			assert.Equal(t, []string{"reopened"}, f.hub.open())
			row := requireAgentRow(t, f.svc, "reopened")
			assert.Empty(t, row.OpenedByAgents)
			assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE, f.svc.agentToProto(&row, f.svc.agentLivenessOf(&row), nil).GetStatus())

			require.Empty(t, f.send(t, userCaller(), messageTo("reopened", "in", "go on")))
			testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), "reopened: go on") }, "the message starts the program")
			f.quiet(t)
			assert.Equal(t, []string{"reopened session-" + run.AgentID}, f.startsOf("reopened"))
			after = f.byID(t, run.ID)
			assert.Equal(t, runWorking, after.Status)
			assert.True(t, after.UserInputAt.Valid)
		})
	}
}

// A restart of the Worker starts no program for a reopened tab of an ended run.
func TestReopenedRun_TheResumeSweepSkipsIt(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	f.reopens(t, run.AgentID, "reopened")
	runSweep(t, f.svc)
	assert.False(t, f.svc.Agents.HasAgent("reopened"))
}

// An ordinary tab starts its program at once, also when the request says which tab it reopens.
func TestReopenedAgent_WithoutARunStartsAtOnce(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.opens(t, userCaller(), tabOfAgent, "ordinary", t.TempDir(), nil)
	f.hasSession(t, "ordinary")
	f.closesAgent(t, "ordinary")
	f.reopens(t, "ordinary", "reopened")
	assert.Equal(t, []string{"reopened session-ordinary"}, f.startsOf("reopened"))
	assert.True(t, f.svc.Agents.HasAgent("reopened"))
	assert.False(t, f.queue(t, "reopened").Paused)
}

// The agents and the terminals that the closed agent opened belong to the run as before, and so does the closed agent: a
// page of the browser that it opened still refers to it.
func TestReopenedRun_KeepsWhatItsAgentOpened(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
	f.opens(t, tabCaller("helper", claudeAgent("helper"), claudeAgent(run.AgentID)), tabOfAgent, "helper-of-helper", t.TempDir(), nil)
	f.opens(t, agentTabCaller(run.AgentID), tabOfTerminal, "terminal", t.TempDir(), nil)
	f.closesAgent(t, run.AgentID)
	f.reopens(t, run.AgentID, "reopened")

	assert.Equal(t, callingAgents([]string{"reopened"}), requireAgentRow(t, f.svc, "helper").OpenedByAgents)
	assert.Equal(t, callingAgents([]string{"helper", "reopened"}), requireAgentRow(t, f.svc, "helper-of-helper").OpenedByAgents)
	for _, tabID := range []string{"reopened", "helper", "helper-of-helper", "terminal", run.AgentID} {
		owner, err := runOfTab(t.Context(), f.svc.Queries, tabID)
		require.NoError(t, err)
		require.NotNil(t, owner, tabID)
		assert.Equal(t, run.ID, owner.ID, tabID)
	}

	// The next reopening does the same again.
	f.closesAgent(t, "reopened")
	f.hasSession(t, "reopened")
	f.reopens(t, "reopened", "again")
	assert.Equal(t, "again", f.byID(t, run.ID).AgentID)
	assert.Equal(t, callingAgents([]string{"again"}), requireAgentRow(t, f.svc, "helper").OpenedByAgents)
	owner, err := runOfTab(t.Context(), f.svc.Queries, run.AgentID)
	require.NoError(t, err)
	require.NotNil(t, owner)
}

// A reopened helper belongs to its run while the own tab of the run is open. Its program starts at once as long as the run
// works. After the end, it starts only with a message, also while the program of the run is still open.
func TestReopenedHelper_FollowsItsRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before         func(t *testing.T, f *cleanupFixture)
		starts, paused bool
	}{
		"the run works": {before: func(*testing.T, *cleanupFixture) {}, starts: true},
		"the run finished with an open program": {before: func(t *testing.T, f *cleanupFixture) {
			f.turn(t, f.byID(t, "r001").AgentID, false)
			f.pass(t, 11*time.Second)
			require.Equal(t, runFinished, f.byID(t, "r001").Status)
			require.False(t, f.byID(t, "r001").ReleasedAt.Valid)
		}},
		"the run finished with a closed program": {before: func(t *testing.T, f *cleanupFixture) { f.ends(t, "r001") }, paused: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			run := f.starts(t, "r001")
			f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
			f.opens(t, tabCaller("helper", claudeAgent("helper"), claudeAgent(run.AgentID)), tabOfAgent, "helper-of-helper", t.TempDir(), nil)
			f.hasSession(t, "helper")
			tc.before(t, f)
			f.closesAgent(t, "helper")
			before := f.byID(t, run.ID)
			f.reopens(t, "helper", "reopened")
			assert.Equal(t, before, f.byID(t, run.ID), "the run does what it did")
			assert.Equal(t, callingAgents([]string{run.AgentID}), requireAgentRow(t, f.svc, "reopened").OpenedByAgents)
			assert.Equal(t, callingAgents([]string{"reopened", run.AgentID}), requireAgentRow(t, f.svc, "helper-of-helper").OpenedByAgents)
			assert.Equal(t, tc.starts, f.svc.Agents.HasAgent("reopened"))
			assert.Equal(t, tc.paused, f.queue(t, "reopened").PauseReason == pausedByRunEnd)
			assert.Equal(t, creationCommitted, f.creationState(t, "reopened"))

			require.Empty(t, f.send(t, userCaller(), messageTo("reopened", "in", "go on")))
			testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), "reopened: go on") }, "the program takes the message")
			assert.Equal(t, []string{"reopened session-helper"}, f.startsOf("reopened"))
			assert.Equal(t, runWorking, f.byID(t, run.ID).Status)
		})
	}
}

// A run without its own tab stops at each message, so a helper that the user reopens after it is an ordinary tab.
func TestReopenedHelper_WithoutTheOwnTab(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", t.TempDir(), nil)
	f.hasSession(t, "helper")
	f.closesAgent(t, run.AgentID)
	f.isOver(t, run.ID)
	f.closesAgent(t, "helper")
	f.reopens(t, "helper", "reopened")
	assert.True(t, f.svc.Agents.HasAgent("reopened"))
	assert.Empty(t, requireAgentRow(t, f.svc, "reopened").OpenedByAgents)
	owner, err := runOfTab(t.Context(), f.svc.Queries, "reopened")
	require.NoError(t, err)
	assert.Nil(t, owner)
}

// The cleanup closes the reopened tab of an old run, and it deletes the worktree that the first agent of the run created. A
// worktree with work stays, and so does one that the user kept at the close of the tab. The list of the runs gives no other
// agent as the owner of this worktree.
func TestReopenedRun_TheCleanupTakesIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		hasWork bool
		answer  leapmuxv1.WorktreeAction
		kept    bool
	}{
		"clean":            {answer: noAnswer},
		"with work":        {answer: noAnswer, hasWork: true, kept: true},
		"kept by the user": {answer: keepsAnswer, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, worktreeSpec(pathutil.Canonicalize(initRepo(t)), ""))
			f.keeps(t, 1)
			run := f.starts(t, "r001")
			f.hasSession(t, run.AgentID)
			run = f.ends(t, "r001")
			worktree := run.Folders[0].Worktree
			if tc.hasWork {
				require.NoError(t, os.WriteFile(filepath.Join(worktree, "new.txt"), []byte("work"), 0o600))
			}
			f.closesTab(t, userCaller(), agentTabIdent(run.AgentID), tc.answer)
			f.reopens(t, run.AgentID, "reopened")
			f.cleansUp(t)
			require.True(t, f.agentIsOpen(t, "reopened"), "one of the newest runs stays")

			f.finished(t, "newer")
			f.cleansUp(t)
			assert.False(t, f.agentIsOpen(t, "reopened"))
			after := f.byID(t, run.ID)
			if !tc.kept {
				assert.NoDirExists(t, worktree)
				assert.True(t, after.CleanedAt.Valid)
				return
			}
			assert.DirExists(t, worktree)
			require.Len(t, after.Folders, 1)
			assert.NotEmpty(t, after.Folders[0].Kept)
			assert.Empty(t, after.Folders[0].Title, "the worktree belongs to the run itself")
		})
	}
}

// The user moved the tab of a run into another workspace, and closed and reopened it there. The run still counts as kept.
func TestReopenedRun_InAnotherWorkspaceStays(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	f.keeps(t, 1)
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.ends(t, "r001")
	f.hub.moveTo(t, run.AgentID, "of-the-user")
	f.closesAgent(t, run.AgentID)
	request := f.reopening(t, run.AgentID, "reopened")
	request.Creation.Placement.WorkspaceId = "of-the-user"
	f.opensElsewhere(t, userCaller(), leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request)
	f.finished(t, "newer")
	f.cleansUp(t)
	assert.True(t, f.agentIsOpen(t, "reopened"))
	assert.False(t, f.byID(t, run.ID).CleanedAt.Valid)
}

// What a request for a reopened tab cannot do. Each refusal leaves the run as it is.
func TestReopenedRun_Refusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caller channel.Caller
		change func(t *testing.T, f *cleanupFixture, request *leapmuxv1.OpenAgentRequest)
		stays  bool // The tab of the run stays open.
		code   codes.Code
		text   string
	}{
		"by an agent": {caller: agentTabCaller("somebody"), code: codes.PermissionDenied, text: msgReopenByAgent},
		"without a session": {change: func(_ *testing.T, _ *cleanupFixture, request *leapmuxv1.OpenAgentRequest) {
			request.SessionSource = nil
		}, code: codes.InvalidArgument, text: "reopened_agent_id requires resume_session_id"},
		"while the tab is open": {stays: true, code: codes.FailedPrecondition, text: errNativeSessionAlreadyOpen.Error()},
		"while the cleanup deletes the run": {change: func(t *testing.T, f *cleanupFixture, _ *leapmuxv1.OpenAgentRequest) {
			f.engine().claims.claim("r001")
			t.Cleanup(func() { f.engine().claims.release("r001") })
		}, code: codes.FailedPrecondition, text: msgRunIsDeleted},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			run := f.starts(t, "r001")
			f.hasSession(t, run.AgentID)
			if !tc.stays {
				f.closesAgent(t, run.AgentID)
				f.isOver(t, run.ID)
			}
			request := f.reopening(t, run.AgentID, "reopened")
			if tc.change != nil {
				tc.change(t, f, request)
			}
			caller := tc.caller
			if caller.UserID.IsZero() {
				caller = userCaller()
			}
			before := f.byID(t, run.ID)
			rejections := callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request)
			require.Len(t, rejections, 1)
			assert.Equal(t, int32(tc.code), rejections[0].code)
			assert.Equal(t, tc.text, rejections[0].message)
			assert.Equal(t, before, f.byID(t, run.ID))
			_, err := f.svc.Queries.GetAgentByID(t.Context(), "reopened")
			assert.Error(t, err, "no tab came into being")
		})
	}
}

// The Worker stops after it stored the reopened tab and before the Hub knows it. The next start publishes the tab, and its
// program still waits for the user.
func TestReopenedRun_ThatTheStopOfTheWorkerMet(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newCleanupFixture(t, scratchSpec(), withDatabasePath(path))
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	f.isOver(t, run.ID)
	f.svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		return nil, errors.New("the Hub is away")
	}
	payload, err := proto.Marshal(f.reopening(t, run.AgentID, "reopened"))
	require.NoError(t, err)
	ctx, answered := testutil.DeadlineContext(t), make(chan struct{})
	go func() {
		defer close(answered)
		request := &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, Payload: payload}
		dispatchTestRequest(f.d, ctx, userCaller(), request, newTestWriter())
	}()
	testutil.RequireEventually(t, func() bool { return f.byID(t, run.ID).AgentID == "reopened" }, "the Worker stored the tab")
	f.svc.Shutdown()
	testutil.Receive(t, answered, "the call ends")
	require.Equal(t, creationPending, f.creationState(t, "reopened"))

	next := eventsFixtureOf(t, f.clock, withDatabasePath(path))
	tabs := next.recordsTabs()
	next.svc.RestoreState()
	next.svc.DecideRunsAfterRestart(t.Context())
	require.NoError(t, next.svc.PrepareTabInventory(t.Context()))
	require.NoError(t, next.engine().watchRuns(t.Context()))
	runSweep(t, next.svc)
	awaitCreationRecovery(t, next.svc)
	after := &cleanupFixture{eventsFixture: next}
	testutil.RequireEventually(t, func() bool { return after.creationState(t, "reopened") == creationCommitted }, "the creation ends")
	assert.Len(t, *tabs.Load(), 1)
	assert.Empty(t, next.starts())
	assert.Equal(t, pausedByRunEnd, next.queue(t, "reopened").PauseReason)
}

// A message of another agent to a reopened tab of an ended run waits, because only the user continues a run.
func TestReopenedRun_AMessageOfAnAgentWaits(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	seedAgentOpenedBy(t, f.svc, "ordinary")
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	f.reopens(t, run.AgentID, "reopened")
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("reopened", "in", "go on")))
	f.quiet(t)
	assert.Empty(t, f.startsOf("reopened"))
	assert.Len(t, f.queue(t, "reopened").Items, 1)
	assert.Equal(t, runStopped, f.byID(t, run.ID).Status)
}

// A new run in the same folder starts beside the reopened tab of an ended run, and the tab stays without a program.
func TestReopenedRun_HoldsBackNoNewRun(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, sharedSpec(t))
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	f.reopens(t, run.AgentID, "reopened")
	next := f.starts(t, "r002")
	assert.Equal(t, runWorking, next.Status)
	assert.False(t, f.svc.Agents.HasAgent("reopened"))
	assert.True(t, f.agentIsOpen(t, "reopened"))

	f.ends(t, "r002")
	require.Empty(t, f.send(t, userCaller(), messageTo("reopened", "in", "go on")))
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), "reopened: go on") }, "the message starts the program")
	// The user finishes here, and then the next run closes this program first.
	f.turn(t, "reopened", false)
	f.pass(t, 11*time.Second)
	require.Equal(t, runFinished, f.byID(t, run.ID).Status)
	f.starts(t, "r003")
	assert.False(t, f.svc.Agents.HasAgent("reopened"), "two agents never work in one folder")
}

// The programs of a run stop after the transaction that stores its end, and a tab can join the run in between. The stop
// leaves the start of this tab alone.
func TestReopenedRun_WhileTheOldProgramsStop(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	e := f.engine()
	e.mu.Lock()
	then, err := e.endLocked(t.Context(), &run, runEnd{status: runStopped})
	e.mu.Unlock()
	require.NoError(t, err)
	f.closesAgent(t, run.AgentID)

	publish := f.svc.PublishTab
	f.svc.PublishTab = func(ctx context.Context, request *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		for _, step := range then {
			step()
		}
		assert.NoError(t, e.stops.wait(ctx, run.ID))
		return publish(ctx, request)
	}
	f.reopens(t, run.AgentID, "reopened")
	assert.Equal(t, creationCommitted, f.creationState(t, "reopened"))
	assert.Equal(t, "reopened", f.byID(t, run.ID).AgentID)
	assert.Equal(t, pausedByRunEnd, f.queue(t, "reopened").PauseReason)
	assert.Empty(t, f.startsOf("reopened"))
}

// The Worker deleted the row of an agent that closed long ago. Its run still gets the reopened tab.
func TestReopenedRun_WithoutTheRowOfItsAgent(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	f.isOver(t, run.ID)
	request := f.reopening(t, run.AgentID, "reopened")
	f.exec(t, `DELETE FROM agents WHERE id = ?`, run.AgentID)
	f.opensElsewhere(t, userCaller(), leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, request)
	assert.Equal(t, "reopened", f.byID(t, run.ID).AgentID)
	assert.Empty(t, f.startsOf("reopened"))
}

// A message of the user continues the run between the end of the run and the transaction of the reopened tab. The run keeps
// its agent, and no tab comes into being.
func TestReopenedRun_AMessageInBetween(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	f.isOver(t, run.ID)
	tab, err := f.svc.readReopenedTab(t.Context(), run.AgentID)
	require.NoError(t, err)
	f.exec(t, `UPDATE automation_runs SET status = ?, ended_at = NULL, released_at = NULL WHERE id = ?`, int64(runWorking), run.ID)
	err = f.svc.inTransaction(t.Context(), func(tx *sql.Tx) error {
		return tab.takePlace(t.Context(), f.svc, f.svc.Queries.WithTx(tx), claudeAgent("reopened"))
	})
	require.ErrorIs(t, err, errRunWorksAgain)
	assert.Equal(t, run.AgentID, f.byID(t, run.ID).AgentID)
}

// Two requests reopen the same closed tab. The second one finds the session open, and the run keeps the first tab.
func TestReopenedRun_Twice(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	second := f.reopening(t, run.AgentID, "second")
	f.reopens(t, run.AgentID, "first")
	rejections := callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, second)
	require.Len(t, rejections, 1)
	assert.Equal(t, errNativeSessionAlreadyOpen.Error(), rejections[0].message)
	assert.Equal(t, "first", f.byID(t, run.ID).AgentID)
	assert.Equal(t, []string{"first"}, f.hub.open())
}

// The deletion of the Automation leaves the scratch folder of a reopened tab that the user keeps in another workspace. The
// answer gives no other agent as the owner of this folder.
func TestReopenedRun_TheDeletionOfItsAutomation(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	run := f.starts(t, "r001")
	f.hasSession(t, run.AgentID)
	f.ends(t, "r001")
	folder := f.scratchOf(t, run.AgentID)
	f.closesAgent(t, run.AgentID)
	f.reopens(t, run.AgentID, "reopened")
	f.hub.moveTo(t, "reopened", "another")

	response := f.deletes(t, true)
	require.Len(t, response.GetKeptFolders(), 1)
	assert.Empty(t, response.GetKeptFolders()[0].GetAgentTitle())
	assert.FileExists(t, filepath.Join(folder, "notes.txt"))
	assert.True(t, f.agentIsOpen(t, "reopened"))
	assert.False(t, f.queue(t, "reopened").Paused, "it is an ordinary tab now")
}
