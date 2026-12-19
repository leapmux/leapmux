package devin

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// A client that groups messages gets the arguments of a call while the model writes them, before any `tool_call`.
func TestDevinArgumentPreviewIsProgressOfTheModel(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("write a file")
	preview := func(content string) map[string]any {
		update := toolUpdate("call_1", "", map[string]any{contracts.DevinMetaInferenceToolName: "write"})
		update["rawInput"] = map[string]any{"content": content}
		return update
	}

	p.update(preview("line one"))
	p.update(preview("line one, line two"))
	p.update(preview("line one, line two"))
	assert.Empty(t, p.sink.Messages(), "a preview is no row")
	updates := p.sink.ProgressUpdates()
	require.Len(t, updates, 2, "an unchanged preview states nothing new")
	assert.Equal(t, agent.ModelTextProgress(devinPreviewScope+"call_1", updates[0].Text), updates[0])
	assert.Contains(t, updates[0].Text, "line one")
	assert.NotContains(t, updates[1].Text, "line one", "the second preview counts only what the model added")

	p.update(toolCall("call_1", "write", map[string]any{"file_path": "/a", "content": "line one, line two"}, nil))
	p.agent.stateMu.Lock()
	assert.Empty(t, p.agent.calls.previews)
	p.agent.stateMu.Unlock()
	assert.Len(t, p.sink.Messages(), 1, "the announced call opens one row")
}

func TestDevinPreviewOfAnOpenCallReachesTheBase(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("run it")
	p.update(toolCall("call_1", "exec", map[string]any{"command": "ls"}, nil))
	raw := json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"call_1","content":[]}`)
	assert.False(t, p.agent.handleSessionUpdate(devinTestSession, p.agent.Sink(), raw))
	assert.True(t, p.agent.handleSessionUpdate(devinTestSession, p.agent.Sink(), json.RawMessage(strings.Replace(string(raw), "call_1", "call_2", 1))))
}

func TestDevinSessionUpdateHandlerIgnoresWhatIsNoToolUpdate(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	for _, raw := range []string{
		`not JSON`, `{}`, `{"sessionUpdate":"tool_call_update"}`, `{"sessionUpdate":"plan","toolCallId":"x"}`,
	} {
		assert.False(t, p.agent.handleSessionUpdate(devinTestSession, p.agent.Sink(), json.RawMessage(raw)), raw)
	}
	assert.False(t, p.agent.handleSessionUpdate("session-other", p.agent.Sink(), json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"x"}`)))
}

func TestDevinJudgmentShowsThePermissionCheck(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("run it")
	p.update(toolCall("call_1", "exec", map[string]any{"command": "ls"}, nil))
	judging := func(value bool) {
		p.update(toolUpdate("call_1", "in_progress", map[string]any{devinMetaJudging: value}))
	}
	checks := func() []any {
		var states []any
		for _, value := range p.sink.SessionInfoValues(contracts.SessionInfoKeyRunningTool) {
			fields := value.(map[string]interface{})
			assert.Equal(t, "call_1", fields[contracts.RunningToolFieldSpanId])
			states = append(states, fields[contracts.RunningToolFieldPermissionCheck])
		}
		return states
	}
	judging(true)
	judging(true)
	assert.Equal(t, []any{true}, checks(), "a repeated state states nothing new")
	judging(false)
	judging(false)
	assert.Equal(t, []any{true, nil}, checks())
}

// backgroundShell moves one command to the background.
func (p *devinPeer) backgroundShell(callID, shellID, command string) {
	p.t.Helper()
	p.update(toolCall(callID, "exec", map[string]any{"command": command}, nil))
	p.update(toolUpdate(callID, "in_progress", map[string]any{devinMetaBackgroundShellID: shellID, devinMetaBackgroundCommand: command}))
}

func (p *devinPeer) commandEnded(callID string, exitCode any) {
	p.t.Helper()
	if exitCode != nil {
		p.update(toolUpdate(callID, "in_progress", map[string]any{devinMetaTerminalExit: map[string]any{"terminal_id": "t", "exit_code": exitCode, "signal": nil}}))
	}
	p.update(toolUpdate(callID, "completed", nil))
}

func TestDevinBackgroundShellKeepsARowUntilItEnds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		exitCode any
		want     bgtask.Status
	}{
		"success":                {0, bgtask.StatusSucceeded},
		"failure":                {3, bgtask.StatusFailed},
		"killed":                 {-1, bgtask.StatusStopped},
		"an exit without a code": {"", bgtask.StatusStopped},
		"no exit before the end": {nil, bgtask.StatusStopped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			prompt := p.prompt("serve")
			p.backgroundShell("call_1", "ad6d43", "sleep 30")
			p.update(toolUpdate("call_1", "in_progress", map[string]any{devinMetaBackgroundShellID: "ad6d43"}))
			p.finish(prompt, "end_turn")

			row, found := p.sink.BackgroundTask(devinShellRowPrefix + "ad6d43")
			require.True(t, found)
			assert.Equal(t, bgtask.StatusRunning, row.Status, "the command outlives its turn")
			assert.Equal(t, "sleep 30", row.Title)
			assert.Equal(t, bgtask.KindShell, row.Kind)

			p.commandEnded("call_1", tc.exitCode)

			row, _ = p.sink.BackgroundTask(devinShellRowPrefix + "ad6d43")
			assert.Equal(t, tc.want, row.Status)
			assert.Len(t, p.sink.BackgroundTasks(), 1)
		})
	}
}

func TestDevinForegroundCommandGetsNoRow(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("list")
	p.update(toolCall("call_1", "exec", map[string]any{"command": "ls"}, nil))
	p.commandEnded("call_1", 0)
	assert.Empty(t, p.sink.BackgroundTasks())
}

func TestDevinBackgroundShellWithoutACommandStatesItsID(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("serve")
	p.update(toolCall("call_1", "exec", map[string]any{"command": "x"}, nil))
	p.update(toolUpdate("call_1", "in_progress", map[string]any{devinMetaBackgroundShellID: "ad6d43"}))
	row, found := p.sink.BackgroundTask(devinShellRowPrefix + "ad6d43")
	require.True(t, found)
	assert.Equal(t, "Shell ad6d43", row.Title)
}

// A call id can return in a later turn. The exit of the earlier call says nothing about it.
func TestDevinNewCallForgetsTheExitOfAnEarlierOne(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("run")
	p.update(toolCall("call_1", "exec", map[string]any{"command": "false"}, nil))
	p.commandEnded("call_1", 1)
	_, found := p.agent.exits.read("call_1")
	require.True(t, found)
	p.update(toolCall("call_1", "exec", map[string]any{"command": "true"}, nil))
	_, found = p.agent.exits.read("call_1")
	assert.False(t, found)
}

func TestTerminalExitsKeepsOnlyReadableExits(t *testing.T) {
	t.Parallel()
	var exits terminalExits
	exits.record("a", json.RawMessage(`"text"`))
	_, found := exits.read("a")
	assert.False(t, found)
	exits.record("a", json.RawMessage(`{"exit_code":null,"signal":"SIGTERM"}`))
	exit, found := exits.read("a")
	require.True(t, found)
	assert.Nil(t, exit.ExitCode)
	require.NotNil(t, exit.Signal)
	assert.Equal(t, "SIGTERM", *exit.Signal)
	exits.reset()
	_, found = exits.read("a")
	assert.False(t, found)
}
