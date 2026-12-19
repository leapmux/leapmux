package devin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// spawn feeds the call that runs a subagent.
func (p *devinPeer) spawn(callID, title, task string, metadata map[string]any) {
	p.t.Helper()
	p.update(toolCall(callID, "run_subagent", map[string]any{"title": title, "task": task, "profile": "subagent_general"}, metadata))
}

// startSubagent feeds the start of a subagent, which repeats the title and the task of its call.
func (p *devinPeer) startSubagent(agentID, title, task string) {
	p.t.Helper()
	p.update(toolUpdate(agentID, "in_progress", map[string]any{devinMetaSubagentStarted: map[string]any{
		"agentId": agentID, "title": title, "task": task, "profile": "General", "depth": 1, "isBackground": false,
	}}))
}

func (p *devinPeer) endSubagent(agentID string, success bool, summary string) {
	p.t.Helper()
	p.update(toolUpdate(agentID, "completed", map[string]any{devinMetaSubagentCompleted: map[string]any{
		"agentId": agentID, "success": success, "summary": summary, "depth": 1,
	}}))
}

func (p *devinPeer) pauseSubagent(agentID string, paused bool) {
	p.t.Helper()
	p.update(toolUpdate(agentID, "in_progress", map[string]any{devinMetaSubagentPaused: map[string]any{"agentId": agentID, "paused": paused}}))
}

func (p *devinPeer) taskStatus(rowKey string) bgtask.Status {
	p.t.Helper()
	row, found := p.sink.BackgroundTask(rowKey)
	require.True(p.t, found, "the registry holds no row %q", rowKey)
	return row.Status
}

// child returns the transcript of the subagent of one registry row.
func (p *devinPeer) child(rowKey string) *agenttest.Sink {
	p.t.Helper()
	row, found := p.sink.BackgroundTask(rowKey)
	require.True(p.t, found, "the registry holds no row %q", rowKey)
	child := p.sink.Child(row.ChildAgentID)
	require.NotNil(p.t, child)
	return child
}

func TestDevinSubagentStreamsIntoItsOwnTranscript(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("delegate")
	p.spawn("call_1", "Explore files", "look at a.txt", nil)
	p.startSubagent("25518924", "Explore files", "look at a.txt")
	assert.Equal(t, bgtask.StatusRunning, p.taskStatus("call_1"))

	p.text("child reading", ownedBy("25518924"))
	p.update(toolCall("call_2", "read", map[string]any{"file_path": "/a.txt"}, ownedBy("25518924")))
	p.update(toolUpdate("call_2", "completed", ownedBy("25518924")))
	p.text("CHILD REPORT", ownedBy("25518924"))
	p.endSubagent("25518924", true, "CHILD REPORT")
	p.update(toolUpdate("call_1", "completed", nil))
	p.text("The subagent is done.", nil)
	p.finish(prompt, "end_turn")

	child := p.child("call_1")
	assert.Equal(t, []string{"child reading", "CHILD REPORT"}, assembledTexts(child, agent.AssembledMessageKindText))
	assert.Equal(t, []string{"The subagent is done."}, p.texts(), "no text of the subagent reaches the main transcript")
	assert.Equal(t, bgtask.StatusSucceeded, p.taskStatus("call_1"))
	assert.Len(t, p.sink.BackgroundTasks(), 1)
}

// The start states no call, so the title and the task find it. Two equal calls link in their order.
func TestDevinSubagentStartFindsItsCall(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("delegate")
	p.spawn("call_1", "Same", "do it", nil)
	p.spawn("call_2", "Same", "do it", nil)
	p.spawn("call_3", "Other", "do it", nil)

	p.startSubagent("33", "Other", "do it")
	p.startSubagent("11", "Same", "do it")
	p.startSubagent("22", "Same", "do it")
	for agentID, rowKey := range map[string]string{"11": "call_1", "22": "call_2", "33": "call_3"} {
		p.text("from "+agentID, ownedBy(agentID))
		p.endSubagent(agentID, true, "done")
		assert.Equal(t, []string{"from " + agentID}, assembledTexts(p.child(rowKey), agent.AssembledMessageKindText))
		assert.Equal(t, bgtask.StatusSucceeded, p.taskStatus(rowKey))
	}
	assert.Len(t, p.sink.BackgroundTasks(), 3)
}

func TestDevinSubagentWithoutACallGetsARowOfItsOwn(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.startSubagent("11", "", "do it")
	row, found := p.sink.BackgroundTask("11")
	require.True(t, found)
	assert.Equal(t, "Devin subagent", row.Title)
	p.endSubagent("11", false, "it failed")
	assert.Equal(t, bgtask.StatusFailed, p.taskStatus("11"))
}

// A background call ends as soon as the subagent started, and the subagent goes on.
func TestDevinBackgroundSubagentOutlivesItsCall(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("delegate")
	p.spawn("call_1", "T", "do", nil)
	p.startSubagent("11", "T", "do")
	p.update(toolUpdate("call_1", "completed", nil))
	p.finish(prompt, "end_turn")
	assert.Equal(t, bgtask.StatusRunning, p.taskStatus("call_1"))
	p.endSubagent("11", true, "done")
	assert.Equal(t, bgtask.StatusSucceeded, p.taskStatus("call_1"))
}

func TestDevinRefusedSubagentCallClosesItsRow(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("delegate")
	p.spawn("call_1", "T", "do", nil)
	p.update(toolUpdate("call_1", "failed", nil))
	assert.Equal(t, bgtask.StatusFailed, p.taskStatus("call_1"))
	p.startSubagent("11", "T", "do")
	_, found := p.sink.BackgroundTask("11")
	assert.True(t, found, "a later start never takes the row of the refused call")
}

func TestDevinPausedSubagentGoesOnWithTheNextPrompt(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("delegate")
	p.spawn("call_1", "T", "do", nil)
	p.startSubagent("11", "T", "do")
	p.pauseSubagent("11", true)
	assert.Equal(t, bgtask.StatusPaused, p.taskStatus("call_1"))
	p.pauseSubagent("11", false)
	assert.Equal(t, bgtask.StatusRunning, p.taskStatus("call_1"))
	p.pauseSubagent("99", true)
	assert.Len(t, p.sink.BackgroundTasks(), 1, "the pause of an unknown subagent changes nothing")
}

// A second call can resume a subagent that ended. It starts under the same agent id, for another row.
func TestDevinResumedSubagentUsesTheRowOfItsNewCall(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("delegate")
	p.spawn("call_1", "T", "do", nil)
	p.startSubagent("11", "T", "do")
	p.endSubagent("11", true, "first")
	p.spawn("call_2", "T", "more", nil)
	p.startSubagent("11", "T", "more")
	p.text("again", ownedBy("11"))
	p.endSubagent("11", true, "second")
	assert.Equal(t, []string{"again"}, assembledTexts(p.child("call_2"), agent.AssembledMessageKindText))
	assert.Equal(t, bgtask.StatusSucceeded, p.taskStatus("call_1"))
	assert.Equal(t, bgtask.StatusSucceeded, p.taskStatus("call_2"))
}

func TestDevinSubagentsOfOneScriptFormAGroup(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("delegate")
	script := map[string]any{devinMetaScriptedRun: map[string]any{"scriptedRunId": "call_3"}}
	p.spawn("call_3:0", "WF1", "one", script)
	p.spawn("call_3:1", "WF2", "two", script)
	p.spawn("call_4", "Alone", "three", nil)
	for rowKey, group := range map[string]string{"call_3:0": "call_3", "call_3:1": "call_3", "call_4": ""} {
		row, found := p.sink.BackgroundTask(rowKey)
		require.True(t, found)
		assert.Equal(t, group, row.GroupKey, rowKey)
	}
	label, found, err := p.sink.LookupBackgroundTaskGroupLabel("call_3")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, devinScriptGroupLabel, label)
}

// A script runs its subagents at once, and Devin can then announce a start before the call. One row must remain: the one of
// the call, with the transcript of the subagent.
func TestDevinCallTakesOverTheSubagentThatStartedBeforeIt(t *testing.T) {
	t.Parallel()
	script := map[string]any{devinMetaScriptedRun: map[string]any{"scriptedRunId": "call_3"}}
	for name, endsFirst := range map[string]bool{"a running subagent": false, "a subagent that ended": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			prompt := p.prompt("delegate")
			p.startSubagent("11", "WF", "one")
			p.text("early", ownedBy("11"))
			if endsFirst {
				p.endSubagent("11", true, "early")
			}
			p.spawn("call_3:0", "WF", "one", script)
			if !endsFirst {
				assert.Equal(t, bgtask.StatusRunning, p.taskStatus("call_3:0"))
				p.update(toolCall("call_9", "read", map[string]any{"file_path": "/a.txt"}, ownedBy("11")))
				p.update(toolUpdate("call_9", "completed", ownedBy("11")))
				p.text("late", ownedBy("11"))
				p.endSubagent("11", true, "late")
			}
			p.update(toolUpdate("call_3:0", "completed", script))
			p.finish(prompt, "end_turn")

			require.Len(t, p.sink.BackgroundTasks(), 1)
			row, found := p.sink.BackgroundTask("call_3:0")
			require.True(t, found)
			assert.Equal(t, bgtask.StatusSucceeded, row.Status)
			assert.Equal(t, "call_3", row.GroupKey)
			assert.Equal(t, devinScriptGroupLabel, row.GroupLabel)
			want := []string{"early", "late"}
			if endsFirst {
				want = want[:1]
			}
			assert.Equal(t, want, assembledTexts(p.child("call_3:0"), agent.AssembledMessageKindText))
		})
	}
}

// The end of a turn ends the wait for a call, so an equal call of a later turn runs a subagent of its own.
func TestDevinCallOfALaterTurnKeepsTheEarlierSubagent(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("delegate")
	p.startSubagent("11", "T", "do")
	p.stopped("complete", "")
	p.finish(prompt, "end_turn")
	p.prompt("again")
	p.spawn("call_1", "T", "do", nil)
	assert.Len(t, p.sink.BackgroundTasks(), 2)
}

func TestDevinInterruptChildStopsOneSubagent(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("delegate")
	p.spawn("call_1", "T", "do", nil)
	p.startSubagent("11", "T", "do")

	require.NoError(t, p.agent.InterruptChild("call_1", agent.StopContext{}))
	assert.Equal(t, map[string]any{"sessionId": devinTestSession, "agentId": "11"}, p.await(devinCancelSubagentMethod).Params)
	p.endSubagent("11", false, "[Error] Canceled by user")
	assert.Equal(t, bgtask.StatusInterrupted, p.taskStatus("call_1"), "a stop of the reader is no failure")
	assert.ErrorIs(t, p.agent.InterruptChild("call_1", agent.StopContext{}), agent.ErrChildRouteNotReady, "the subagent ended")
	assert.ErrorIs(t, p.agent.InterruptChild("call_9", agent.StopContext{}), agent.ErrChildRouteNotReady)
}

func TestDevinRefusedChildInterruptKeepsTheOutcome(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, func(request peerRequest) (agenttest.RPCReply, bool) {
		if request.Method == devinCancelSubagentMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"no such agent"}`)}, true
		}
		return agenttest.RPCReply{}, false
	})
	p.prompt("delegate")
	p.spawn("call_1", "T", "do", nil)
	p.startSubagent("11", "T", "do")
	require.Error(t, p.agent.InterruptChild("call_1", agent.StopContext{}))
	p.endSubagent("11", false, "it broke")
	assert.Equal(t, bgtask.StatusFailed, p.taskStatus("call_1"))
}

func TestDevinUnreadableSubagentUpdatesChangeNothing(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	for _, key := range []string{devinMetaSubagentStarted, devinMetaSubagentCompleted, devinMetaSubagentPaused} {
		p.update(toolUpdate("11", "in_progress", map[string]any{key: "text"}))
		p.update(toolUpdate("11", "in_progress", map[string]any{key: map[string]any{}}))
	}
	assert.Empty(t, p.sink.BackgroundTasks())
	assert.False(t, p.agent.subagentsRunning())
}

func TestDevinSubagentFromToolCallReadsOnlyItsTool(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	assert.Nil(t, a.subagentFromToolCall(acp.ToolCallEnvelope{ToolCallID: "x", Meta: json.RawMessage(`{"cognition.ai/inferenceToolName":"read"}`)}))
	assert.Nil(t, a.subagentFromToolCall(acp.ToolCallEnvelope{ToolCallID: "x"}))
	observation := a.subagentFromToolCall(acp.ToolCallEnvelope{
		ToolCallID: "x", Status: "failed", Meta: json.RawMessage(`{"cognition.ai/inferenceToolName":"run_subagent"}`),
	})
	require.NotNil(t, observation)
	assert.Equal(t, "Devin subagent", observation.Title)
	assert.True(t, observation.CloseRow, "a call that ended opens nothing to wait for")
	assert.Empty(t, a.children.pending)
}

// The call of a subagent states only the session of the main agent, so the request must find the transcript of the call.
func TestDevinPermissionOfASubagentReachesItsTab(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("delegate")
	p.spawn("call_1", "T", "do", nil)
	p.startSubagent("11", "T", "do")
	p.update(toolCall("call_2", "exec", map[string]any{"command": "ls"}, ownedBy("11")))
	p.update(toolCall("call_3", "exec", map[string]any{"command": "ls"}, nil))

	line := func(toolCallID string) *providerkit.ParsedLine {
		return providerkit.ParseLine(permissionRequest(t, 7, toolCallID, nil, "allow_once"))
	}
	resolution, err := p.agent.controlOwner(devinTestSession, line("call_2"), false)
	require.NoError(t, err)
	assert.Equal(t, "11", resolution.SessionID)
	assert.NotNil(t, resolution.Sink)
	for _, toolCallID := range []string{"call_3", "call_9", ""} {
		resolution, err = p.agent.controlOwner(devinTestSession, line(toolCallID), false)
		require.NoError(t, err)
		assert.Equal(t, acp.ControlOwnerResolution{}, resolution, "the main agent owns %q", toolCallID)
	}
}

func TestPluginStatesTheChildCapabilitiesOfTheAgent(t *testing.T) {
	t.Parallel()
	agenttest.AssertChildCapabilities(t, devinProvider{}, &Agent{})
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, Registration().Provider)
}
