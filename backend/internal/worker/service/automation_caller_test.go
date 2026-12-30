package service

import (
	"testing"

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

// seedFamily gives the Automation of seedAutomationRun a name, an ancestor, and the agents behind it, and its run a
// cause and the agents behind its version. It returns what each call of this run must state.
func seedFamily(t *testing.T, svc *Service) *leapmuxv1.CallingRun {
	t.Helper()
	spec, err := proto.Marshal(&leapmuxv1.AutomationSpec{Name: "Watch CI"})
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `UPDATE automations SET spec = ?, ancestors = ?, agents = ? WHERE id = 'automation'`,
		spec, stored.Ancestors{{ID: "earlier", Name: "Tidy up"}}, stored.IDs{"author", "opener-of-author", "later-writer"})
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `UPDATE automation_runs SET caused_by = ?, agents = ? WHERE automation_id = 'automation'`, stored.IDs{"cause"}, stored.IDs{"author", "opener-of-author"})
	require.NoError(t, err)
	return &leapmuxv1.CallingRun{
		Creators: []*leapmuxv1.AutomationAncestor{{AutomationId: "earlier", Name: "Tidy up"}, {AutomationId: "automation", Name: "Watch CI"}},
		CausedBy: []string{"cause", "automation"},
		AgentIds: []string{"author", "opener-of-author"},
	}
}

func requireRunOfCaller(t *testing.T, svc *Service, caller channel.Caller, want *leapmuxv1.CallingRun, message string) {
	t.Helper()
	got, err := svc.runOfCaller(t.Context(), caller)
	require.NoError(t, err, message)
	assert.True(t, proto.Equal(want, got), "%s: %v", message, got)
}

func TestRunOfCaller_OnTheMachineOfTheRun(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgentOpenedBy(t, svc, "own")
	seedAgentOpenedBy(t, svc, "helper", "own")
	seedAgentOpenedBy(t, svc, "later", "helper", "own")
	seedAgentOpenedBy(t, svc, "ordinary")
	seedTerminalOpenedBy(t, svc, "terminal", "helper", "own")
	seedTerminalOpenedBy(t, svc, "terminal-of-user")
	seedAutomationRun(t, svc, "own", runWorks)
	want := seedFamily(t, svc)
	seedAutomationRun(t, svc, "own-of-other", runWorks)
	_, err := svc.DB.ExecContext(t.Context(), `INSERT INTO automations (id, owner_user_id, hub_url, workspace_id, workspace_state, spec, created_at, updated_at)
		VALUES ('other', 'user', 'https://hub.example.test', 'workspace-2', 2, X'', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `UPDATE automation_runs SET automation_id = 'other' WHERE agent_id = 'own-of-other'`)
	require.NoError(t, err)
	other := &leapmuxv1.CallingRun{Creators: []*leapmuxv1.AutomationAncestor{{AutomationId: "other"}}, CausedBy: []string{"other"}}

	own, helper, later, ofOther := claudeAgent("own"), claudeAgent("helper"), claudeAgent("later"), claudeAgent("own-of-other")
	for name, tc := range map[string]struct {
		caller channel.Caller
		want   *leapmuxv1.CallingRun
	}{
		"its own agent":                                    {tabCaller("own", own), want},
		"an agent that it opened":                          {tabCaller("helper", helper, own), want},
		"an agent that this one opened":                    {tabCaller("later", later, helper, own), want},
		"a terminal that an agent opened":                  {tabCaller("terminal", helper, own), want},
		"a quake terminal that it opened":                  {tabCaller("", own), want},
		"a terminal, restarted by another run":             {tabCaller("terminal", ofOther, helper, own), other},
		"an agent of no run":                               {tabCaller("ordinary", claudeAgent("ordinary")), nil},
		"a terminal of the user":                           {tabCaller("terminal-of-user"), nil},
		"the browser":                                      {userCaller(), nil},
		"an agent of a third machine, for its opener here": {relayedCaller("agent-on-B", claudeAgent("agent-on-B"), own), want},
	} {
		requireRunOfCaller(t, svc, tc.caller, tc.want, name)
	}

	// The sibling Worker of a relayed call knows the nearest run. This Worker knows only its own ones.
	stated := &leapmuxv1.CallingRun{CausedBy: []string{"on-another-machine"}}
	relayed := relayedCaller("agent-on-B", claudeAgent("agent-on-B"), own)
	relayed.Run = stated
	requireRunOfCaller(t, svc, relayed, stated, "a relayed call states its run")

	// An ended run still counts: its agent can call while its program stops, and after an alarm.
	setAutomationRun(t, svc, "own", runEndedClosed)
	requireRunOfCaller(t, svc, tabCaller("helper", helper, own), want, "after the end")

	_, err = svc.DB.ExecContext(t.Context(), `DELETE FROM automations WHERE id = 'automation'`)
	require.NoError(t, err)
	requireRunOfCaller(t, svc, tabCaller("own", own), nil, "after the deletion of the Automation")
}

// A guard that asks for the run must not pass because of a fault.
func TestRunOfCaller_AFaultIsNoAnswer(t *testing.T) {
	t.Parallel()
	for name, breakIt := range map[string]string{
		"the spec of the Automation": `UPDATE automations SET spec = X'FF'`,
		"the run":                    `ALTER TABLE automation_runs RENAME COLUMN released_at TO gone`,
		"the stated run":             `UPDATE agents SET opened_by_run = X'FF' WHERE id = 'opened-from-afar'`,
		"the column of a stated run": `ALTER TABLE terminals RENAME COLUMN opened_by_run TO gone`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			seedAgentOpenedBy(t, svc, "own")
			seedAgentOpenedBy(t, svc, "opened-from-afar")
			seedAutomationRun(t, svc, "own", runWorks)
			_, err := svc.DB.ExecContext(t.Context(), breakIt)
			require.NoError(t, err)
			failed := 0
			for _, agentID := range []string{"own", "opened-from-afar"} {
				run, err := svc.runOfCaller(t.Context(), agentTabCaller(agentID))
				source, sourceErr := svc.CallSource(t.Context(), agentTabCaller(agentID))
				if err != nil {
					failed++
					assert.Nil(t, run)
					assert.Error(t, sourceErr)
					assert.Nil(t, source)
				}
			}
			assert.NotZero(t, failed)
		})
	}
}

// machine is a Worker with a recorder of the control tokens of its tabs.
type machine struct {
	svc *Service
	d   testRPCDispatcher
	ipc *spawnRecorder
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	m := &machine{ipc: newSpawnRecorder()}
	svc, d, _ := setupTestService(t, withRemoteIPC(m.ipc))
	m.svc, m.d = svc, d
	failCreationProcessStarts(svc)
	t.Cleanup(func() { drainAllInFlight(svc) })
	return m
}

// caller is the caller that the control token of a tab gives.
func (m *machine) caller(tabID string) channel.Caller {
	m.svc.AgentStartup.WaitForInFlight()
	m.svc.TerminalStartup.WaitForInFlight()
	m.ipc.mu.Lock()
	defer m.ipc.mu.Unlock()
	caller := tabCaller(tabID, append(m.ipc.agents[tabID], m.ipc.terminals[tabID]...)...)
	caller.Run = m.ipc.runs[tabID]
	return caller
}

// open opens a tab here, for a call of caller.
func (m *machine) open(t *testing.T, caller channel.Caller, source *leapmuxv1.CallSource, kind leapmuxv1.TabType, tabID string) {
	t.Helper()
	method, request := testProcessCreation(kind, tabID, t.TempDir())
	payload, err := proto.Marshal(request)
	require.NoError(t, err)
	w := newTestWriter()
	dispatchTestRequest(m.d, testutil.DeadlineContext(t), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload, Source: source}, w)
	require.Empty(t, w.rejections())
}

// openFrom opens a tab here for a tab of from, over the relay of that machine.
func (m *machine) openFrom(t *testing.T, from *machine, caller channel.Caller, kind leapmuxv1.TabType, tabID string) {
	t.Helper()
	source, err := from.svc.CallSource(t.Context(), caller)
	require.NoError(t, err)
	relay := channel.NewCaller(userid.MustNew("user-1"), authscope.UnscopedGrant())
	relay.RelayWorkerID = "sibling"
	m.open(t, relay, source, kind, tabID)
}

// The rows of a run stand only on its own machine. An agent and a terminal that it opens on a second machine belong
// to it there also, over any number of steps, and on the way back.
func TestRunOfCaller_OverTwoMachines(t *testing.T) {
	t.Parallel()
	const agentTab, terminalTab = leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL
	a, b := newMachine(t), newMachine(t)
	seedAgentOpenedBy(t, a.svc, "own")
	seedAgentOpenedBy(t, a.svc, "ordinary")
	seedAutomationRun(t, a.svc, "own", runWorks)
	want := seedFamily(t, a.svc)

	a.open(t, agentTabCaller("own"), nil, agentTab, "helper-on-a")
	b.openFrom(t, a, a.caller("helper-on-a"), agentTab, "agent-on-b")
	b.openFrom(t, a, a.caller("helper-on-a"), terminalTab, "terminal-on-b")
	b.open(t, b.caller("agent-on-b"), nil, agentTab, "later-on-b")
	b.open(t, b.caller("later-on-b"), nil, terminalTab, "later-terminal-on-b")
	b.openFrom(t, a, agentTabCaller("ordinary"), agentTab, "of-ordinary-on-b")
	b.open(t, userCaller(), nil, terminalTab, "terminal-of-user-on-b")
	a.openFrom(t, b, b.caller("later-on-b"), agentTab, "back-on-a")

	for _, tabID := range []string{"agent-on-b", "terminal-on-b", "later-on-b", "later-terminal-on-b"} {
		requireRunOfCaller(t, b.svc, b.caller(tabID), want, tabID)
	}
	for _, tabID := range []string{"of-ordinary-on-b", "terminal-of-user-on-b"} {
		requireRunOfCaller(t, b.svc, b.caller(tabID), nil, tabID)
	}
	requireRunOfCaller(t, a.svc, a.caller("helper-on-a"), want, "helper-on-a")
	requireRunOfCaller(t, a.svc, a.caller("back-on-a"), want, "back-on-a")

	// Every tab opened by a call of a run stores opened_by_run at creation time.
	for tabID, m := range map[string]*machine{"helper-on-a": a, "agent-on-b": b, "later-on-b": b, "of-ordinary-on-b": b, "back-on-a": a} {
		row := requireAgentRow(t, m.svc, tabID)
		assert.Equal(t, tabID != "of-ordinary-on-b", row.OpenedByRun != nil, tabID)
	}

	// A new tab on its own machine belongs to the run in every way, so it ends with the run.
	run, err := runOfTab(t.Context(), a.svc.Queries, "back-on-a")
	require.NoError(t, err)
	require.NotNil(t, run)
	assert.Equal(t, "run-own", run.ID)
	run, err = runOfTab(t.Context(), b.svc.Queries, "agent-on-b")
	require.NoError(t, err)
	assert.Nil(t, run, "the second machine has no run")
}

// An agent of a run uses a shell on a second machine that is no tab of its own: a Quake terminal, and a terminal of the user
// that it restarts with a command. No row has the run then, so the token of the shell has it.
func TestRunOfCaller_InAShellOnASecondMachine(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	a, b := newMachine(t), newMachine(t)
	seedAgentOpenedBy(t, a.svc, "own")
	seedAutomationRun(t, a.svc, "own", runWorks)
	want := seedFamily(t, a.svc)
	source, err := a.svc.CallSource(t.Context(), agentTabCaller("own"))
	require.NoError(t, err)
	relay := channel.NewCaller(userid.MustNew("user-1"), authscope.UnscopedGrant())
	relay.RelayWorkerID = "sibling"
	ask := func(caller channel.Caller, source *leapmuxv1.CallSource, method string, request proto.Message) *testResponseWriter {
		t.Helper()
		payload, err := proto.Marshal(request)
		require.NoError(t, err)
		w := newTestWriter()
		dispatchTestRequest(b.d, testutil.DeadlineContext(t), caller, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload, Source: source}, w)
		require.Empty(t, w.rejections())
		return w
	}

	quake := &leapmuxv1.OpenTerminalResponse{}
	lastResponse(t, ask(relay, source, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		Shell: testutil.TestShell(), WorkingDir: t.TempDir(), Target: &leapmuxv1.OpenTerminalRequest_Quake{Quake: &leapmuxv1.QuakeTerminalTarget{}},
	}), quake)
	inQuake := b.caller(quake.GetTerminalId())
	inQuake.SourceTabID = "" // A Quake terminal is no tab.
	requireRunOfCaller(t, b.svc, inQuake, want, "a Quake terminal")

	require.NoError(t, b.svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{ID: "of-the-user", WorkingDir: t.TempDir(), ShellStartDir: t.TempDir(), Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{}}))
	testutil.RegisterTerminalCleanup(t, b.svc.Terminals, "of-the-user")
	restart := func(command, replaces string) channel.Caller {
		t.Helper()
		ask(relay, source, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
			TerminalId: "of-the-user", InitialCommand: command, Cols: 80, Rows: 24, ReplaceShellInstanceId: replaces,
		})
		return b.caller("of-the-user")
	}
	requireRunOfCaller(t, b.svc, restart("leapmux agent approve", ""), want, "a terminal of the user, restarted with a command")
	shell := listOneTerminal(t, b.d, "of-the-user").GetShellInstanceId()
	requireRunOfCaller(t, b.svc, restart("", shell), nil, "nobody chose what runs there")
}

// The relaying Worker adds the title and the workspace of each agent that it has.
func TestCallSource_StatesTheAgentsFromTheRows(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedAgentOpenedBy(t, svc, "own")
	seedAgentOpenedBy(t, svc, "helper", "agent-on-b", "own")
	for id, title := range map[string]string{"own": "Fix the flake", "helper": "Read the log"} {
		_, err := svc.DB.ExecContext(t.Context(), `UPDATE agents SET title = ?, workspace_id = ? WHERE id = ?`, title, "workspace-of-"+id, id)
		require.NoError(t, err)
	}
	seedAutomationRun(t, svc, "own", runWorks)
	want := seedFamily(t, svc)

	caller := tabCaller("helper", claudeAgent("helper"), codexAgent("agent-on-b"), claudeAgent("own"))
	source, err := svc.CallSource(t.Context(), caller)
	require.NoError(t, err)
	assert.True(t, proto.Equal(&leapmuxv1.CallSource{
		TabId: "helper",
		Agents: []*leapmuxv1.CallingAgent{
			{AgentId: "helper", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Title: "Read the log", WorkspaceId: "workspace-of-helper"},
			{AgentId: "agent-on-b", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
			{AgentId: "own", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Title: "Fix the flake", WorkspaceId: "workspace-of-own"},
		},
		Run: want,
	}, source), "%v", source)
	assert.Empty(t, caller.Agents[0].Title, "the control token keeps its agents")

	source, err = svc.CallSource(t.Context(), tabCaller("terminal-of-user"))
	require.NoError(t, err)
	assert.True(t, proto.Equal(&leapmuxv1.CallSource{TabId: "terminal-of-user"}, source), "%v", source)
	source, err = svc.CallSource(t.Context(), userCaller())
	require.NoError(t, err)
	assert.Nil(t, source)
}

// A process in a tab of this Worker, and a client over its own channel, cannot state a run. The call is refused, and no
// tab exists.
func TestOpenTab_OnlyASiblingWorkerStatesARun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	for name, caller := range map[string]channel.Caller{"a local tab": agentTabCaller("agent-1"), "the browser": userCaller()} {
		method, request := testProcessCreation(leapmuxv1.TabType_TAB_TYPE_AGENT, "new", t.TempDir())
		payload, err := proto.Marshal(request)
		require.NoError(t, err)
		w := newTestWriter()
		dispatchTestRequest(m.d, testutil.DeadlineContext(t), caller, &leapmuxv1.InnerRpcRequest{
			Method: method, Payload: payload, Source: &leapmuxv1.CallSource{TabId: "forged", Run: &leapmuxv1.CallingRun{CausedBy: []string{"forged"}}},
		}, w)
		require.Len(t, w.rejections(), 1, name)
		assert.Contains(t, w.rejections()[0].message, "only a sibling Worker", name)
		_, err = m.svc.Queries.GetAgentByID(t.Context(), "new")
		assert.Error(t, err, name)
	}
}
