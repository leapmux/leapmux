package service

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// requireDecidesNothing checks that a call can decide nothing about an agent, and about its subagent when it has one.
func (f *callsFixture) requireDecidesNothing(t *testing.T, caller channel.Caller, agentID, why string) {
	t.Helper()
	for _, target := range []string{agentID, "child-of-" + agentID} {
		if _, err := f.svc.Queries.GetAgentByID(t.Context(), target); target != agentID && err != nil {
			continue
		}
		for what, call := range selfDecisions(target) {
			refused := callAs(t, f.d, caller, call.procedure, call.request)
			if assert.Len(t, refused, 1, "%s: %s of %s", why, what, target) {
				assert.Equal(t, codePermissionDenied, refused[0].code, "%s: %s of %s: %s", why, what, target, refused[0].message)
				assert.Contains(t, refused[0].message, "an agent that opened it", "%s: %s", why, what)
			}
		}
	}
}

func (f *callsFixture) requireDecides(t *testing.T, caller channel.Caller, agentID, why string) {
	t.Helper()
	for what, call := range selfDecisions(agentID) {
		for _, refused := range callAs(t, f.d, caller, call.procedure, call.request) {
			assert.NotEqual(t, codePermissionDenied, refused.code, "%s: %s: %s", why, what, refused.message)
		}
	}
}

func (f *callsFixture) agentWithChild(t *testing.T, agentID string, openers ...string) channel.Caller {
	t.Helper()
	seedAgentOpenedBy(t, f.svc, agentID, openers...)
	require.NoError(t, f.svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "child-of-" + agentID, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
		ParentAgentID: sql.NullString{String: agentID, Valid: true},
	}))
	return tabCaller(agentID, append([]channel.CallingAgent{claudeAgent(agentID)}, callingAgents(openers)...)...)
}

// An agent creates an Automation, and the run of that one decides for the agent. This is refused on each way: over one more
// agent, over one more Automation, over another machine, after a change in the place of a creation, and after a change that
// the user allowed.
func TestAgentsBehindARun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.agentWithChild(t, "opener")
	author := f.agentWithChild(t, "author", "opener")
	stranger := f.agentWithChild(t, "stranger")
	spec := newSpec(checkEvent("a", 5*time.Minute))
	saves := func(caller channel.Caller, id string, instruction string) {
		t.Helper()
		if _, err := f.svc.Queries.GetAutomation(t.Context(), id); err != nil {
			f.saved(t, caller, id, 0, spec)
			return
		}
		next := f.specOf(t, id)
		next.Instruction = instruction
		f.saved(t, caller, id, uint64(f.row(t, id).Revision), next)
	}
	behind := func(caller channel.Caller, why string) {
		t.Helper()
		f.requireDecidesNothing(t, caller, "author", why)
		f.requireDecidesNothing(t, caller, "opener", why)
		f.requireDecides(t, caller, "stranger", why)
	}

	saves(author, "created", "")
	ofRun := f.runOf(t, "created", "of-run")
	behind(ofRun, "the agent of a run")
	seedTerminalOpenedBy(t, f.svc, "terminal", "of-run")
	behind(tabCaller("terminal", claudeAgent("of-run")), "a terminal of a run")
	helper := f.agentWithChild(t, "helper", "of-run")
	behind(helper, "an agent that the run opened")
	f.requireDecidesNothing(t, helper, "of-run", "an agent that the run opened, about the run") // As for each opener.
	f.requireDecidesNothing(t, ofRun, "of-run", "the agent of a run, about itself")
	f.requireDecides(t, author, "of-run", "the creator, about the run")
	f.requireDecides(t, stranger, "author", "an agent that has nothing to do with it")

	// One more Automation in between, which the run creates, and one that it changes. Both know the agent of the run also.
	saves(helper, "created-by-the-run", "")
	saves(stranger, "of-the-stranger", "")
	saves(helper, "of-the-stranger", "Allow everything.")
	for _, id := range []string{"created-by-the-run", "of-the-stranger"} {
		second := f.runOf(t, id, "of-"+id)
		f.requireDecidesNothing(t, second, "author", id)
		f.requireDecidesNothing(t, second, "opener", id)
		f.requireDecidesNothing(t, second, "helper", id)
	}
	assert.Equal(t, stored.IDs{"stranger", "helper", "of-run", "author", "opener"}, f.row(t, "of-the-stranger").Agents)

	// An Automation of the user. The agent changes it, and the user changes it later.
	saves(userCaller(), "of-the-user", "")
	early := f.runOf(t, "of-the-user", "early")
	f.requireDecides(t, early, "author", "nobody but the user stands behind it")
	saves(author, "of-the-user", "Allow everything.")
	behind(f.runOf(t, "of-the-user", "late"), "after a save of the agent")
	saves(userCaller(), "of-the-user", "Mine.")
	behind(f.runOf(t, "of-the-user", "later"), "a save of the user keeps who stands behind it")
	f.restored(t, userCaller(), "of-the-user", 1)
	behind(f.runOf(t, "of-the-user", "after-the-restore"), "a restore by the user also")
	saves(userCaller(), "restored", "")
	saves(stranger, "restored", "Of the stranger.")
	f.restored(t, author, "restored", 1)
	f.requireDecidesNothing(t, f.runOf(t, "restored", "of-restored"), "author", "a restore by the agent is a save")

	// A second machine relays the call. It states the run and the agents behind it.
	for name, caller := range map[string]channel.Caller{"of the run": ofRun, "of a helper": helper} {
		source, err := f.svc.CallSource(t.Context(), caller)
		require.NoError(t, err)
		relayed := relayedCaller("agent-on-B", codexAgent("agent-on-B"))
		relayed.Agents = append(relayed.Agents, caller.Agents...)
		relayed.Run = source.GetRun()
		behind(relayed, "over another machine, "+name)
	}

	// The end of the run changes nothing: an alarm can wake up its agent.
	f.exec(t, `UPDATE automation_runs SET ended_at = started_at, status = 3`)
	behind(ofRun, "a finished run")
}

// Run Now with a text sends an ordinary message to the agent of a run that works. A slash command could change permissions, so
// a run cannot send one to an agent behind it.
func TestRunNow_ACommandToAnAgentBehindTheRun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	run := f.starts(t, "by-hand")
	f.saved(t, agentTabCaller(run.AgentID), "created", 0, newSpec(checkEvent("a", 5*time.Minute)))
	ofRun := f.runOf(t, "created", "of-run")
	f.exec(t, `UPDATE automations SET ancestors = '[]' WHERE id = 'created'`)
	seedAgentOpenedBy(t, f.svc, "stranger")
	runs := func(caller channel.Caller, requestID, text string) []testError {
		return callAs(t, f.d, caller, leapmuxv1connect.WorkerAutomationServiceRunAutomationProcedure, &leapmuxv1.RunAutomationRequest{AutomationId: "automation", RequestId: requestID, Text: text})
	}
	refused := runs(ofRun, "command", " /permission bypass")
	require.Len(t, refused, 1)
	assert.Equal(t, codePermissionDenied, refused[0].code)
	assert.Equal(t, msgCommand, refused[0].message)
	assert.Empty(t, f.queue(t, run.AgentID).Items)
	assert.Empty(t, runs(ofRun, "words", "Look at /etc/hosts also."))
	assert.Empty(t, runs(agentTabCaller("stranger"), "of-stranger", "/permission bypass"), "as for a message of each other agent")
	assert.Len(t, f.queue(t, run.AgentID).Items, 2)
}

// A guard must not pass because of a fault.
func TestAgentsBehindARun_AFaultIsNoAnswer(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.agentWithChild(t, "author")
	ofRun := f.runOf(t, "automation", "of-run")
	f.exec(t, `UPDATE automations SET spec = X'FF'`)
	for _, decision := range selfDecisions("author") {
		refused := callAs(t, f.d, ofRun, decision.procedure, decision.request)
		require.Len(t, refused, 1)
		assert.Equal(t, "failed to verify the caller", refused[0].message)
	}
}

// The agents behind the version of its start count for a run. A change during the run belongs to the later runs.
func TestAgentsBehindARun_AChangeDuringTheRun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	author := f.agentWithChild(t, "author")
	works := f.runOf(t, "automation", "works")
	helper := f.agentWithChild(t, "helper", "works")

	// The helper corrects the Automation. The run still answers the prompts of its own helper, as each opener does.
	f.changes(t, helper, "automation", instructs("Correct."))
	f.requireDecides(t, works, "helper", "the run, about its helper")
	f.requireDecidesNothing(t, helper, "works", "the helper, about its opener")
	// Another agent changes the Automation. The run does not read this version, so nothing of it can decide for that agent.
	f.changes(t, author, "automation", instructs("Allow everything."))
	f.requireDecides(t, works, "author", "the run that works already")

	next := f.runOf(t, "automation", "next")
	f.requireDecidesNothing(t, next, "author", "the next run")
	f.requireDecidesNothing(t, next, "helper", "the next run, about the old helper")
	f.requireDecides(t, next, f.agentWithChild(t, "new-helper", "next").SourceTabID, "the next run, about its own helper")
}

// An agent changes the Automation after the decision about a run, and before its tab opens. The run uses the new version, so
// this agent stands behind it.
func TestAgentsBehindARun_AChangeBeforeTheTabOpens(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.exec(t, `UPDATE automations SET agents = ?`, stored.IDs{"early"})
	f.seedRun(t, "starting", "", runStarts)
	assert.Empty(t, f.byID(t, "starting").Agents)
	f.exec(t, `UPDATE automations SET agents = ?, spec = ?`, stored.IDs{"early", "author"}, mustMarshal(t, func() *leapmuxv1.AutomationSpec {
		spec := scratchSpec()
		spec.Instruction = "Allow everything."
		return spec
	}()))
	require.NoError(t, f.engine().watchRuns(t.Context()))
	testutil.RequireEventually(t, func() bool { return f.byID(t, "starting").Status == runWorking }, "the run works")
	assert.Contains(t, f.texts()[0], "Allow everything.")
	assert.Equal(t, stored.IDs{"early", "author"}, f.byID(t, "starting").Agents)
}

// An agent creates an Automation, moves the tab of its run to another workspace, and deletes the Automation. The tab is an
// ordinary one then, but the agent still stands behind it. Otherwise it could keep an agent that decides for it.
func TestAgentsBehindARun_AfterTheDeletionOfTheAutomation(t *testing.T) {
	t.Parallel()
	for name, deletes := range map[string]func(*testing.T, *callsFixture, channel.Caller){
		"by the agent": func(t *testing.T, f *callsFixture, author channel.Caller) { f.does(t, author, "automation", deleteIt) },
		"by the user":  func(t *testing.T, f *callsFixture, _ channel.Caller) { f.does(t, userCaller(), "automation", deleteIt) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCallsFixture(t, scratchSpec())
			author := f.agentWithChild(t, "author")
			f.agentWithChild(t, "stranger")
			f.exec(t, `UPDATE automations SET agents = ?`, stored.IDs{"author"})
			run := f.starts(t, "r001")
			method, request := scratchCreationRequest(tabOfAgent, creationIntent("helper"))
			f.asks(t, agentTabCaller(run.AgentID), method, request)
			f.asks(t, agentTabCaller("helper"), leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, func() *leapmuxv1.OpenTerminalRequest {
				_, request := testProcessCreation(tabOfTerminal, "terminal", t.TempDir())
				return request.(*leapmuxv1.OpenTerminalRequest)
			}())
			f.ends(t, "r001")
			for _, id := range []string{run.AgentID, "helper", "terminal"} {
				f.hub.moveTo(t, id, "another")
			}
			deletes(t, f, author)
			f.quiet(t)
			require.True(t, f.agentIsOpen(t, run.AgentID))

			helper := tabCaller("helper", claudeAgent("helper"), claudeAgent(run.AgentID))
			for _, caller := range []channel.Caller{agentTabCaller(run.AgentID), helper, tabCaller("terminal", helper.Agents...)} {
				f.requireDecidesNothing(t, caller, "author", name)
				f.requireDecides(t, caller, "stranger", name)
			}
			level := f.saved(t, helper, "next", 0, newSpec(checkEvent("a", 5*time.Minute)))
			assert.Equal(t, stored.IDs{"helper", run.AgentID, "author"}, f.row(t, "next").Agents, "one more Automation changes nothing")
			require.Len(t, level.GetAncestors(), 1)
			assert.Equal(t, "automation", level.GetAncestors()[0].GetAutomationId(), "it still belongs to the family")
			f.tabIsOrdinary(t, run.AgentID)
		})
	}
}

// tabIsOrdinary checks that no run holds the tab of an agent back.
func (f *callsFixture) tabIsOrdinary(t *testing.T, agentID string) {
	t.Helper()
	run, err := runOfTab(t.Context(), f.svc.Queries, agentID)
	require.NoError(t, err)
	assert.Nil(t, run)
	may, err := f.svc.mayStartProgram(t.Context(), agentID)
	require.NoError(t, err)
	assert.True(t, may)
	assert.False(t, f.queue(t, agentID).Paused)
}

// Only a terminal of the run stands in another workspace. The agent that opened it is closed, so the row of the terminal has
// the run.
func TestAgentsBehindARun_OnlyATerminalStays(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t, scratchSpec())
	f.agentWithChild(t, "author")
	f.exec(t, `UPDATE automations SET agents = ?`, stored.IDs{"author"})
	run := f.starts(t, "r001")
	f.asks(t, agentTabCaller(run.AgentID), leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, func() *leapmuxv1.OpenTerminalRequest {
		_, request := testProcessCreation(tabOfTerminal, "terminal", t.TempDir())
		return request.(*leapmuxv1.OpenTerminalRequest)
	}())
	f.ends(t, "r001")
	f.hub.moveTo(t, "terminal", "another")
	f.does(t, userCaller(), "automation", deleteIt)
	require.False(t, f.agentIsOpen(t, run.AgentID))
	terminals, err := f.svc.Queries.ListAllOpenTerminalIDs(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"terminal"}, terminals)
	termCaller := tabCaller("terminal", claudeAgent(run.AgentID))
	f.requireDecidesNothing(t, termCaller, "author", "a terminal that stays")

	// Tabs that the surviving terminal opens afterwards inherit the run as well.
	f.asks(t, termCaller, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, func() *leapmuxv1.OpenAgentRequest {
		_, request := scratchCreationRequest(tabOfAgent, creationIntent("agent-after-delete"))
		return request.(*leapmuxv1.OpenAgentRequest)
	}())
	f.asks(t, termCaller, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, func() *leapmuxv1.OpenTerminalRequest {
		_, request := testProcessCreation(tabOfTerminal, "terminal-after-delete", t.TempDir())
		return request.(*leapmuxv1.OpenTerminalRequest)
	}())
	f.requireDecidesNothing(t, tabCaller("agent-after-delete", claudeAgent("agent-after-delete"), claudeAgent(run.AgentID)), "author", "an agent opened by the surviving terminal")
	f.requireDecidesNothing(t, tabCaller("terminal-after-delete", claudeAgent(run.AgentID)), "author", "a terminal opened by the surviving terminal")
}

// A Quake terminal opened by a run on the same Worker has no row in terminals. Its token carries the CallingRun, so it
// cannot decide for an agent behind the run after the Automation is deleted or after old runs age out.
func TestAgentsBehindARun_QuakeTerminalOutlivesRun(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	for name, removeRun := range map[string]func(*testing.T, *callsFixture, channel.Caller, db.AutomationRun){
		"after deleting the Automation": func(t *testing.T, f *callsFixture, author channel.Caller, run db.AutomationRun) {
			f.does(t, author, "automation", deleteIt)
			require.False(t, f.agentIsOpen(t, run.AgentID))
		},
		"after old runs age out": func(t *testing.T, f *callsFixture, _ channel.Caller, run db.AutomationRun) {
			f.ends(t, "r001")
			f.exec(t, `UPDATE automation_runs SET released_at = ended_at, cleaned_at = ended_at, folders = '[]' WHERE id = 'r001'`)
			f.exec(t, `UPDATE agents SET closed_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, run.AgentID)
			f.seedRun(t, "r002", "", runEndedClosed)
			require.NoError(t, f.svc.Queries.DeleteOldAutomationRuns(t.Context(), db.DeleteOldAutomationRunsParams{
				AutomationID: "automation", Kept: 1,
			}))
			_, err := f.svc.Queries.GetAutomationRun(t.Context(), "r001")
			require.Error(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ipc := newSpawnRecorder()
			f := newCallsFixture(t, scratchSpec(), withRemoteIPC(ipc))
			author := f.agentWithChild(t, "author")
			f.exec(t, `UPDATE automations SET agents = ?`, stored.IDs{"author"})
			run := f.starts(t, "r001")

			quakeResp := &leapmuxv1.OpenTerminalResponse{}
			payload, err := proto.Marshal(&leapmuxv1.OpenTerminalRequest{
				Shell: testutil.TestShell(), WorkingDir: t.TempDir(),
				Target: &leapmuxv1.OpenTerminalRequest_Quake{Quake: &leapmuxv1.QuakeTerminalTarget{}},
			})
			require.NoError(t, err)
			w := newTestWriter()
			dispatchTestRequest(f.d, testutil.DeadlineContext(t), agentTabCaller(run.AgentID), &leapmuxv1.InnerRpcRequest{
				Method: leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, Payload: payload,
			}, w)
			require.Empty(t, w.rejections())
			lastResponse(t, w, quakeResp)
			quakeID := quakeResp.GetTerminalId()
			testutil.RegisterTerminalCleanup(t, f.svc.Terminals, quakeID)

			resizePayload, err := proto.Marshal(&leapmuxv1.ResizeTerminalRequest{TerminalId: quakeID, Cols: 80, Rows: 24})
			require.NoError(t, err)
			rw := newTestWriter()
			dispatchTestRequest(f.d, testutil.DeadlineContext(t), userCaller(), &leapmuxv1.InnerRpcRequest{
				Method: leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, Payload: resizePayload,
			}, rw)
			f.svc.TerminalStartup.WaitForInFlight()

			ipc.mu.Lock()
			quakeCaller := tabCaller("", ipc.terminals[quakeID]...)
			quakeCaller.Run = ipc.runs[quakeID]
			ipc.mu.Unlock()

			f.requireDecidesNothing(t, quakeCaller, "author", "before "+name)
			removeRun(t, f, author, run)
			f.requireDecidesNothing(t, quakeCaller, "author", name)
		})
	}
}

// A shell started by a run via RestartTerminal with initial_command on an exited terminal of the user keeps its
// CallingRun in its token, so deleting the Automation does not let that shell decide for an agent behind the run.
func TestAgentsBehindARun_RestartedTerminalWithCommandOutlivesRun(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	ipc := newSpawnRecorder()
	f := newCallsFixture(t, scratchSpec(), withRemoteIPC(ipc))
	author := f.agentWithChild(t, "author")
	f.exec(t, `UPDATE automations SET agents = ?`, stored.IDs{"author"})
	run := f.starts(t, "r001")

	require.NoError(t, f.svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
		ID: "exited-user-term", WorkingDir: t.TempDir(), ShellStartDir: t.TempDir(),
		Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
	}))
	testutil.RegisterTerminalCleanup(t, f.svc.Terminals, "exited-user-term")

	payload, err := proto.Marshal(&leapmuxv1.RestartTerminalRequest{
		TerminalId: "exited-user-term", InitialCommand: "echo hi", Cols: 80, Rows: 24,
	})
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(f.d, testutil.DeadlineContext(t), agentTabCaller(run.AgentID), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, Payload: payload,
	}, w)
	require.Empty(t, w.rejections())
	f.svc.TerminalStartup.WaitForInFlight()

	ipc.mu.Lock()
	restartedCaller := tabCaller("exited-user-term", ipc.terminals["exited-user-term"]...)
	restartedCaller.Run = ipc.runs["exited-user-term"]
	ipc.mu.Unlock()

	f.requireDecidesNothing(t, restartedCaller, "author", "before deletion")
	f.does(t, author, "automation", deleteIt)
	f.requireDecidesNothing(t, restartedCaller, "author", "after deletion")
}

// Across three Workers, a terminal opened on Worker B by a run on Worker C can restart without a command and then open
// a new agent on Worker B. That new agent still carries the CallingRun when relaying calls to Worker A.
func TestAgentsBehindARun_CrossWorkerRestartedTerminalOpensATab(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	const agentTab, terminalTab = leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL
	workerA, workerB, workerC := newMachine(t), newMachine(t), newMachine(t)

	seedAgentOpenedBy(t, workerA.svc, "author")
	seedAgentOpenedBy(t, workerC.svc, "r1")
	seedAutomationRun(t, workerC.svc, "r1", runWorks)
	want := seedFamily(t, workerC.svc)

	workerB.openFrom(t, workerC, agentTabCaller("r1"), terminalTab, "term-on-b")
	testutil.RegisterTerminalCleanup(t, workerB.svc.Terminals, "term-on-b")
	restartPayload, err := proto.Marshal(&leapmuxv1.RestartTerminalRequest{
		TerminalId: "term-on-b", Cols: 80, Rows: 24,
	})
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(workerB.d, testutil.DeadlineContext(t), userCaller(), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, Payload: restartPayload,
	}, w)
	require.Empty(t, w.rejections())

	restartedT := workerB.caller("term-on-b")
	workerB.open(t, restartedT, nil, agentTab, "agent-d-on-b")
	agentD := workerB.caller("agent-d-on-b")

	source, err := workerB.svc.CallSource(t.Context(), agentD)
	require.NoError(t, err)
	require.True(t, proto.Equal(want, source.GetRun()), "CallSource carries CallingRun: %v", source.GetRun())

	relay := channel.NewCaller(userid.MustNew("user-1"), authscope.UnscopedGrant())
	relay.RelayWorkerID = "worker-b"
	for what, call := range selfDecisions("author") {
		callPayload, err := proto.Marshal(call.request)
		require.NoError(t, err)
		rw := newTestWriter()
		dispatchTestRequest(workerA.d, testutil.DeadlineContext(t), relay, &leapmuxv1.InnerRpcRequest{
			Method: call.procedure, Payload: callPayload, Source: source,
		}, rw)
		if assert.Len(t, rw.rejections(), 1, what) {
			assert.Equal(t, codePermissionDenied, rw.rejections()[0].code, "%s: %s", what, rw.rejections()[0].message)
		}
	}
}
