package ohmypi

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/uploads"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChildControlCapabilities(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	assert.Equal(t, agent.ChildCapabilities{AcceptsMessages: true, AcceptsInterrupt: true}, ompProvider{}.ChildCapabilities(nil))
	_, sends := any(r.agent).(agent.ChildSteerer)
	_, interrupts := any(r.agent).(agent.ChildInterrupter)
	assert.True(t, sends)
	assert.True(t, interrupts)
}

func TestChildInputReportsUncertainDelivery(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted, subagentEvent("Probe", `{"type":"agent_start"}`))
	ctx := testutil.DeadlineContext(t)
	ack := r.clock.Trap().NewTimer(providerkit.AwaitResponseTimerTag, CommandSteerSubagent)
	defer ack.Close()
	r.respond(func(recordedCommand) *rigReply { return &rigReply{Skip: true} })
	result := make(chan error, 1)
	go func() {
		result <- agenttest.SteerChildInput(r.agent, subagentRowKey(r.agent.sessionID, "Probe"), "Read this", nil)
	}()
	// The pipe write can finish before the fake process reads it. Observe delivery before expiring its reply timer.
	r.waitForCommand(CommandSteerSubagent, 1)
	r.clock.Advance(testutil.WaitForTimer(t, ctx, ack)).MustWait(ctx)
	select {
	case err := <-result:
		require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	case <-ctx.Done():
		t.Fatal("the child input acknowledgement did not time out")
	}
	assert.Len(t, r.commandsOfType(CommandSteerSubagent), 1, "an unknown acknowledgement must not resend the message")
}

func TestChildInputUsesTheOwnedNativeChild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	steerer, ok := any(r.agent).(agent.ChildSteerer)
	require.True(t, ok)
	r.emit(frameTaskStart, frameStarted, subagentEvent("Probe", `{"type":"agent_start"}`))
	key := subagentRowKey(r.agent.sessionID, "Probe")
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, steerer.ActiveChildTurnState(key))
	require.ErrorIs(t, agenttest.SendChildInput(steerer, key, agent.ChildInput{Content: "Read this"}), agent.ErrAgentBusy)
	assert.Empty(t, r.commandsOfType("steer_subagent"))
	attachment := &leapmuxv1.Attachment{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("revised instructions")}
	require.NoError(t, agenttest.SteerChildInput(steerer, key, "Read this", []*leapmuxv1.Attachment{attachment}))
	commands := r.commandsOfType("steer_subagent")
	require.Len(t, commands, 1)
	assert.Equal(t, "Probe", commands[0].Payload["subagentId"])
	assert.Contains(t, commands[0].Payload["message"], "Read this")
	assert.Contains(t, commands[0].Payload["message"], "revised instructions")
	assert.Empty(t, r.commandsOfType(CommandPrompt), "the message never reaches the parent prompt")

	r.emit(subagentEvent("Probe", `{"type":"agent_end","messages":[]}`))
	assert.Equal(t, agent.TurnState{}, steerer.ActiveChildTurnState(key))
	require.ErrorIs(t, agenttest.SteerChildInput(steerer, key, "Too late", nil), agent.ErrNoActiveTurn)
	require.NoError(t, agenttest.SendChildInput(steerer, key, agent.ChildInput{Content: "Start another child round"}))
	assert.Len(t, r.commandsOfType("steer_subagent"), 2)
}

func TestChildYieldsToOutsideWorkAndAcceptsOrdinaryInput(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted, subagentEvent("Probe", `{"type":"agent_start"}`))
	child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	key := subagentRowKey(r.agent.sessionID, "Probe")
	active := agent.TurnState{Active: true, Steerable: true}
	assert.Equal(t, active, r.agent.ActiveChildTurnState(key))
	gotActive, published := child.LastTurnActive()
	assert.True(t, published && gotActive, "the active loop reaches the child input queue")

	r.emit(subagentEvent("Probe", `{"type":"agent_pause","yielded":false,"awaiting":true}`),
		subagentEvent("Probe", `{"type":"agent_pause","yielded":true,"awaiting":false}`))
	assert.Equal(t, active, r.agent.ActiveChildTurnState(key))
	_, err := r.agent.SendChildInput(key, agent.ChildInput{Content: "Keep queued."})
	require.ErrorIs(t, err, agent.ErrAgentBusy)
	assert.Empty(t, r.commandsOfType(CommandSteerSubagent))

	r.emit(subagentEvent("Probe", `{"type":"agent_pause","yielded":true,"awaiting":true}`))
	assert.Equal(t, agent.TurnState{}, r.agent.ActiveChildTurnState(key))
	gotActive, published = child.LastTurnActive()
	assert.True(t, published)
	assert.False(t, gotActive, "the ready child releases its queue")
	assert.Equal(t, bgtask.StatusRunning, subagentRow(t, r, "Probe").Status)
	require.ErrorIs(t, agenttest.SteerChildInput(r.agent, key, "Use ordinary input.", nil), agent.ErrNoActiveTurn)
	_, err = r.agent.SendChildInput(key, agent.ChildInput{Content: "Start a new loop."})
	require.NoError(t, err)
	assert.Len(t, r.commandsOfType(CommandSteerSubagent), 1)

	r.emit(subagentEvent("Probe", `{"type":"agent_start"}`))
	assert.Equal(t, active, r.agent.ActiveChildTurnState(key))
	gotActive, published = child.LastTurnActive()
	assert.True(t, published && gotActive)
	r.emit(subagentEvent("Probe", `{"type":"agent_end","messages":[]}`))
	assert.Equal(t, agent.TurnState{}, r.agent.ActiveChildTurnState(key))
	gotActive, published = child.LastTurnActive()
	assert.True(t, published)
	assert.False(t, gotActive)
}

func TestChildInputRejectsInvalidPayloads(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		content     string
		attachments []*leapmuxv1.Attachment
	}{
		{name: "empty"},
		{name: "blank", content: " \n\t"},
		{name: "image", content: "Inspect", attachments: []*leapmuxv1.Attachment{{Filename: "a.png", MimeType: "image/png", Data: []byte{0x89, 0x50, 0x4e, 0x47}}}},
		{name: "binary", content: "Inspect", attachments: []*leapmuxv1.Attachment{{Filename: "a.bin", MimeType: "application/octet-stream", Data: []byte{0xff, 0xfe}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			steerer, ok := any(r.agent).(agent.ChildSteerer)
			require.True(t, ok)
			r.emit(frameTaskStart, frameStarted, subagentEvent("Probe", `{"type":"agent_start"}`))
			require.Error(t, agenttest.SteerChildInput(steerer, subagentRowKey(r.agent.sessionID, "Probe"), tc.content, tc.attachments))
			assert.Empty(t, r.commandsOfType("steer_subagent"))
		})
	}
}

func TestChildControlsRejectStaleIdentityAndNativeFailures(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	steerer, sends := any(r.agent).(agent.ChildSteerer)
	interrupter, interrupts := any(r.agent).(agent.ChildInterrupter)
	require.True(t, sends)
	require.True(t, interrupts)
	r.emit(frameTaskStart, frameStarted, subagentEvent("Probe", `{"type":"agent_start"}`))
	key := subagentRowKey(r.agent.sessionID, "Probe")
	for _, invalid := range []string{"", "Probe", "other-session/Probe", key + "/extra"} {
		require.ErrorIs(t, agenttest.SteerChildInput(steerer, invalid, "Do not deliver", nil), agent.ErrChildRouteNotReady)
		require.ErrorIs(t, interrupter.InterruptChild(invalid, agent.StopContext{}), agent.ErrChildRouteNotReady)
	}
	assert.Empty(t, r.commandsOfType("steer_subagent"))
	assert.Empty(t, r.commandsOfType("cancel_subagent"))
	r.respond(func(recordedCommand) *rigReply { return &rigReply{Error: "Subagent not running: Probe"} })
	require.ErrorContains(t, agenttest.SteerChildInput(steerer, key, "Refused", nil), "Subagent not running")
	require.ErrorContains(t, interrupter.InterruptChild(key, agent.StopContext{}), "Subagent not running")
	assert.Equal(t, bgtask.StatusRunning, subagentRow(t, r, "Probe").Status, "a refused command does not invent a final status")
	r.emit(frameCompleted)
	require.ErrorIs(t, agenttest.SendChildInput(steerer, key, agent.ChildInput{Content: "Finished"}), agent.ErrChildRouteNotReady)
	require.ErrorIs(t, interrupter.InterruptChild(key, agent.StopContext{}), agent.ErrChildRouteNotReady)
	assert.Len(t, r.commandsOfType("steer_subagent"), 1)
	assert.Len(t, r.commandsOfType("cancel_subagent"), 1)
}

func TestChildInterruptUsesNativeCancellation(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	interrupter, ok := any(r.agent).(agent.ChildInterrupter)
	require.True(t, ok)
	r.emit(`{"type":"agent_start"}`, frameTaskStart, frameStarted)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type != CommandCancelSubagent {
			return nil
		}
		unlocked := r.agent.sessionMu.TryLock()
		if unlocked {
			r.agent.sessionMu.Unlock()
		}
		assert.False(t, unlocked, "context replacement waits for the child command")
		return &rigReply{Data: json.RawMessage(`{"cancelled":true}`)}
	})
	// Stats requests can follow agent_start after the responder changes. Deliver one
	// outside cancellation so this interleaving does not depend on scheduling.
	_, err := r.agent.sendCommand(CommandGetSessionStats, nil, r.agent.APITimeout())
	require.NoError(t, err)
	require.NoError(t, interrupter.InterruptChild(subagentRowKey(r.agent.sessionID, "Probe"), agent.StopContext{}))
	commands := r.commandsOfType("cancel_subagent")
	require.Len(t, commands, 1)
	assert.Equal(t, "Probe", commands[0].Payload["subagentId"])
	assert.Empty(t, r.commandsOfType(CommandAbort))
	assert.Equal(t, bgtask.StatusRunning, subagentRow(t, r, "Probe").Status, "native lifecycle events own completion")
	r.emit(`{"type":"subagent_lifecycle","payload":{"id":"Probe","status":"aborted"}}`)
	assert.Equal(t, bgtask.StatusStopped, subagentRow(t, r, "Probe").Status)
	r.agent.Mu.Lock()
	assert.True(t, r.agent.turn.active, "the parent's turn continues")
	r.agent.Mu.Unlock()
}

// The frames below are omp 18.2.11's own, from the chat-task probe, shortened
// where a field is irrelevant.
const (
	frameTaskStart = `{"type":"tool_execution_start","toolCallId":"call_task","toolName":"task","args":{"context":"# Goal\nProbe.","tasks":[{"name":"Probe","agent":"task","task":"SUBAGENT-PROBE-MARKER: reply with ok and yield the result."}]},"intent":"probe subagent storage"}`
	frameTaskEnd   = `{"type":"tool_execution_end","toolCallId":"call_task","toolName":"task","result":{"content":[{"type":"text","text":"Spawned agent ` + "`Probe`" + ` (job ` + "`Probe`" + `)."}],"details":{"results":[],"async":{"state":"running","jobId":"Probe","type":"task"}}},"isError":false}`
	frameStarted   = `{"type":"subagent_lifecycle","payload":{"id":"Probe","agent":"task","parentToolCallId":"call_task","detached":true,"agentSource":"bundled","status":"started","sessionFile":"/s/Probe.jsonl","index":0}}`
	frameCompleted = `{"type":"subagent_lifecycle","payload":{"id":"Probe","agent":"task","parentToolCallId":"call_task","detached":true,"agentSource":"bundled","status":"completed","sessionFile":"/s/Probe.jsonl","index":0}}`

	// A `bash` call that omp moved to the background: its result states the job.
	frameBackgroundBashStart = `{"type":"tool_execution_start","toolCallId":"call_b","toolName":"bash","args":{"command":"npm run build"}}`
	frameBackgroundBashEnd   = `{"type":"tool_execution_end","toolCallId":"call_b","toolName":"bash","result":{"content":[{"type":"text","text":"Moved to the background."}],"details":{"async":{"state":"running","jobId":"bash-1","type":"bash"}}},"isError":false}`
)

// subagentEvent wraps one frame of a subagent's stream in a subagent_event.
func subagentEvent(id, event string) string {
	return `{"type":"subagent_event","payload":{"id":"` + id + `","event":` + event + `}}`
}

// subagentRow is the registry row of the rig's subagent "Probe".
func subagentRow(t *testing.T, r *rig, id string) bgtask.Item {
	t.Helper()
	row, ok := r.sink.BackgroundTask(subagentRowKey(r.agent.sessionID, id))
	require.True(t, ok, "the subagent %q has a registry row", id)
	return row
}

// subagentReports returns the subagent_report notifications of one child
// transcript.
func subagentReports(r *rig, childID string) []map[string]any {
	var out []map[string]any
	for _, notification := range r.sink.Child(childID).LeapMuxNotifications() {
		if notification["type"] == "subagent_report" {
			out = append(out, notification)
		}
	}
	return out
}

func TestASubagentGetsARowAndATranscript(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"agent_start"}`, frameTaskStart, frameTaskEnd, frameAgentEnd, frameStarted)

	row := subagentRow(t, r, "Probe")
	assert.Equal(t, bgtask.KindSubagent, row.Kind)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Equal(t, "Probe", row.Title)
	assert.Equal(t, "SUBAGENT-PROBE-MARKER: reply with ok and yield the result.", row.Description,
		"the row states the task the parent wrote")
	require.NotEmpty(t, row.ChildAgentID)
	assert.Contains(t, r.sink.ChildAgentIDs(), row.ChildAgentID)
}

func TestASubagentsEventsReachItsTranscript(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameTaskEnd, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"advisor_cost_changed"}`),
		subagentEvent("Probe", `{"type":"agent_start"}`),
		subagentEvent("Probe", `{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"Complete assignment thoroughly:\n\nSUBAGENT-PROBE-MARKER"}],"attribution":"agent"}}`),
		subagentEvent("Probe", `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"x"}}`),
		subagentEvent("Probe", `{"type":"message_end","message":{"role":"assistant","content":[{"type":"toolCall","id":"call_yield","name":"yield","arguments":{"data":{"result":"SUBAGENT-RESULT"}}}],"stopReason":"toolUse"}}`),
		subagentEvent("Probe", `{"type":"tool_execution_start","toolCallId":"call_yield","toolName":"yield","args":{"data":{"result":"SUBAGENT-RESULT"}}}`),
		subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"call_yield","toolName":"yield","result":{"content":[{"type":"text","text":"Result submitted."}],"details":{"data":{"result":"SUBAGENT-RESULT"},"status":"success"}},"isError":false}`),
		subagentEvent("Probe", `{"type":"agent_end","messages":[]}`),
		frameCompleted,
	)

	child := r.sink.Child(childID)
	assert.Contains(t, child.ProgressUpdates(), agent.ModelTextProgress("omp:content:0", "x"))
	messages := child.Messages()
	require.GreaterOrEqual(t, len(messages), 5)
	assert.JSONEq(t, `{"content":"Complete assignment thoroughly:\n\nSUBAGENT-PROBE-MARKER"}`, string(messages[0].Content),
		"the parent's prompt opens the transcript")
	assert.Equal(t, []string{"", "message_end", "tool_execution_start", "tool_execution_end", "agent_end"}, persistedTypes(messages[:5]))
	assert.True(t, messages[4].TurnEnd, "the subagent's run ends with its own turn-end row")
	var metadata map[string]json.Number
	require.NoError(t, json.Unmarshal(messages[4].Metadata, &metadata))
	assert.Equal(t, json.Number("1"), metadata[contracts.MessageMetadataFieldToolUses])

	row := subagentRow(t, r, "Probe")
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	assert.Equal(t, []string{"tool_execution_start", "tool_execution_end"}, persistedTypes(r.sink.Messages()),
		"the parent transcript holds its own task call and nothing of the subagent")
	reports := subagentReports(r, childID)
	require.Len(t, reports, 1)
	assert.JSONEq(t, `{"result":"SUBAGENT-RESULT"}`, reports[0]["text"].(string), "a structured result is its JSON")
}

func TestASubagentsYieldIsItsReport(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"tool_execution_start","toolCallId":"y","toolName":"yield","args":{}}`),
		subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"y","toolName":"yield","result":{"content":[],"details":{"data":"The answer is 42.","status":"success"}},"isError":false}`),
		frameCompleted,
	)
	reports := subagentReports(r, childID)
	require.Len(t, reports, 1)
	assert.Equal(t, "The answer is 42.", reports[0]["text"], "a text result is the report as it is")
	assert.Equal(t, "Probe", reports[0]["label"])

	// The report's identity is stable, so a replayed end writes it once.
	_, err := r.sink.PersistChildSubagentReport(agent.ChildSubagentReportWrite{
		RowKey: subagentRowKey(r.agent.sessionID, "Probe"),
		Write:  agent.SubagentReportWrite{ReportID: "omp:" + subagentRowKey(r.agent.sessionID, "Probe"), Report: agent.SubagentReport{Text: "again"}},
	})
	require.NoError(t, err)
	assert.Len(t, subagentReports(r, childID), 1)
}

func TestASubagentsStructuredYieldIsItsJSON(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"y","toolName":"yield","result":{"content":[],"details":{"data":{"result":"SUBAGENT-RESULT"},"status":"success"}},"isError":false}`),
		frameCompleted,
	)
	reports := subagentReports(r, childID)
	require.Len(t, reports, 1)
	assert.JSONEq(t, `{"result":"SUBAGENT-RESULT"}`, reports[0]["text"].(string))
}

func TestASubagentWithNoYieldWritesNoReport(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"y","toolName":"yield","result":{"content":[],"details":{"data":null}},"isError":false}`),
		frameCompleted,
	)
	assert.Empty(t, subagentReports(r, childID))
}

func TestSubagentLifecycleStatuses(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]bgtask.Status{
		"completed": bgtask.StatusSucceeded,
		"failed":    bgtask.StatusFailed,
		"aborted":   bgtask.StatusStopped,
	} {
		t.Run(status, func(t *testing.T) {
			r := newRig(t)
			r.emit(frameTaskStart, frameStarted,
				subagentEvent("Probe", `{"type":"tool_execution_start","toolCallId":"b","toolName":"bash","args":{"command":"sleep 9"}}`),
				`{"type":"subagent_lifecycle","payload":{"id":"Probe","parentToolCallId":"call_task","status":"`+status+`","index":0}}`)
			row := subagentRow(t, r, "Probe")
			assert.Equal(t, want, row.Status)
			childMessages := r.sink.Child(row.ChildAgentID).Messages()
			require.NotEmpty(t, childMessages)
			last := childMessages[len(childMessages)-1]
			assert.True(t, last.Closing, "the call the subagent never ended is closed")
			assert.Equal(t, completionForStatus(want), last.Completion)
		})
	}
}

func TestAnUnknownLifecycleStatusChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted, `{"type":"subagent_lifecycle","payload":{"id":"Probe","status":"hibernating"}}`)
	assert.Equal(t, bgtask.StatusRunning, subagentRow(t, r, "Probe").Status)
}

func TestALifecycleFrameWithNoIDIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"subagent_lifecycle","payload":{"status":"started"}}`, `{"type":"subagent_lifecycle","payload":7}`)
	assert.Empty(t, r.sink.BackgroundTasks())
}

func TestASubagentThatStartsTwiceKeepsOneRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted, frameStarted)
	assert.Len(t, r.sink.BackgroundTasks(), 1)
	assert.Len(t, r.sink.ChildAgentIDs(), 1)
}

func TestTheEndOfASubagentThisWorkerNeverSawClosesItsRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	rowKey := subagentRowKey(r.agent.sessionID, "Probe")
	require.NoError(t, r.sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: rowKey, Kind: bgtask.KindSubagent, Title: "Probe", Status: bgtask.StatusRunning}))
	r.emit(frameCompleted)
	row, ok := r.sink.BackgroundTask(rowKey)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

func TestANestedSubagentSpawnsFromItsParentsTranscript(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	parentChild := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"tool_execution_start","toolCallId":"call_inner","toolName":"task","args":{"tasks":[{"name":"Inner","task":"Go deeper."}]}}`),
		`{"type":"subagent_lifecycle","payload":{"id":"Probe.Inner","parentToolCallId":"call_inner","status":"started","index":0}}`,
	)
	inner := subagentRow(t, r, "Probe.Inner")
	require.NotEmpty(t, inner.ChildAgentID)
	assert.Contains(t, r.sink.Child(parentChild).ChildAgentIDs(), inner.ChildAgentID,
		"the inner transcript hangs off the parent subagent's own transcript")
	assert.Equal(t, "Probe.Inner", inner.Title)
}

func TestSubagentProgressShowsTheLatestActivity(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	rowKey := subagentRowKey(r.agent.sessionID, "Probe")
	progress := func(tools, output string) string {
		return `{"type":"subagent_progress","payload":{"index":0,"progress":{"id":"Probe","status":"running","recentTools":` + tools + `,"recentOutput":` + output + `}}}`
	}
	activeForm := func() string {
		row, ok := r.sink.BackgroundTask(rowKey)
		require.True(t, ok)
		return row.ActiveForm
	}

	r.emit(progress(`[]`, `[]`))
	assert.Empty(t, activeForm(), "no activity yet")
	r.emit(progress(`[]`, `["Reading the tree\nmore"]`))
	assert.Equal(t, "Reading the tree", activeForm(), "the first line of the latest output")
	r.emit(progress(`[{"tool":"read","args":"src/main.go"}]`, `["x"]`))
	assert.Equal(t, "read src/main.go", activeForm(), "a tool call wins over output")
	r.emit(`{"type":"subagent_progress","payload":{"progress":{"id":"Stranger","recentOutput":["z"]}}}`, `{"type":"subagent_progress","payload":7}`)
	assert.Equal(t, "read src/main.go", activeForm(), "another subagent's progress and a malformed frame change nothing")
	assert.Equal(t, []bgtask.Status{bgtask.StatusRunning}, r.sink.BackgroundTaskStatuses(rowKey))
}

// probeTaskLine is the description that the row of "Probe" shows before omp labels
// the task: the first line of the task that frameTaskStart states.
const probeTaskLine = "SUBAGENT-PROBE-MARKER: reply with ok and yield the result."

// labeledProgress is a subagent_progress frame of one subagent in the shape that
// omp 18.6.0 sends. The progress object carries `description` once omp's tiny
// model labels the task, and every later frame repeats it. omp omits the field
// before then, which an empty description here models.
func labeledProgress(t *testing.T, id, description string, recentOutput ...string) string {
	t.Helper()
	progress := map[string]any{"id": id, "status": "running", "recentTools": []any{}, "recentOutput": recentOutput}
	if recentOutput == nil {
		progress["recentOutput"] = []string{}
	}
	if description != "" {
		progress["description"] = description
	}
	return mustJSON(t, map[string]any{"type": "subagent_progress", "payload": map[string]any{"index": 0, "agent": "task", "progress": progress}})
}

// registryWriteSink counts the registry writes that a provider makes, on top of
// the recording sink, so a test can tell an unchanged frame from a repeated write.
type registryWriteSink struct {
	*agenttest.ControlSink
	mu       sync.Mutex
	upserts  []bgtask.Upsert
	statuses int
}

func (s *registryWriteSink) UpsertBackgroundTask(task bgtask.Upsert) error {
	s.mu.Lock()
	s.upserts = append(s.upserts, task)
	s.mu.Unlock()
	return s.ControlSink.UpsertBackgroundTask(task)
}

func (s *registryWriteSink) UpdateBackgroundTaskStatus(rowKey string, status bgtask.Status, activeForm string) error {
	s.mu.Lock()
	s.statuses++
	s.mu.Unlock()
	return s.ControlSink.UpdateBackgroundTaskStatus(rowKey, status, activeForm)
}

// writes returns how many upserts and status updates the provider made so far.
func (s *registryWriteSink) writes() (upserts []bgtask.Upsert, statuses int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.upserts), s.statuses
}

// newRegistryWriteRig is a rig whose registry writes a test can count.
func newRegistryWriteRig(t *testing.T) (*rig, *registryWriteSink) {
	t.Helper()
	r := newRig(t)
	sink := &registryWriteSink{ControlSink: r.sink}
	r.agent.sink = agent.NewProviderServices(sink)
	return r, sink
}

// omp labels a task with its tiny model after the subagent started, and states the
// label in the next progress frame. omp's own task view then shows the label in
// place of the assignment, and the row follows it.
func TestATaskLabelReplacesTheRowDescription(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	before := subagentRow(t, r, "Probe")
	require.Equal(t, probeTaskLine, before.Description, "the row states the task until omp labels it")

	r.emit(labeledProgress(t, "Probe", "Probe the subagent storage path"))

	row := subagentRow(t, r, "Probe")
	assert.Equal(t, "Probe the subagent storage path", row.Description)
	assert.Equal(t, "Probe", row.Title, "the label replaces the description, not omp's id")
	assert.Equal(t, before.ChildAgentID, row.ChildAgentID, "the row keeps its child transcript")
	assert.Equal(t, bgtask.KindSubagent, row.Kind)
	assert.Equal(t, []bgtask.Status{bgtask.StatusRunning}, r.sink.BackgroundTaskStatuses(subagentRowKey(r.agent.sessionID, "Probe")))
}

// With no tiny model, omp never labels the task, so the first task line stays.
func TestTheTaskLineStaysWhenNoLabelArrives(t *testing.T) {
	t.Parallel()
	r, sink := newRegistryWriteRig(t)
	r.emit(frameTaskStart, frameStarted)
	r.emit(labeledProgress(t, "Probe", ""), labeledProgress(t, "Probe", "", "Reading the tree"))

	row := subagentRow(t, r, "Probe")
	assert.Equal(t, probeTaskLine, row.Description)
	assert.Equal(t, "Reading the tree", row.ActiveForm, "the activity still reaches the row")
	upserts, _ := sink.writes()
	assert.Len(t, upserts, 1, "only the start wrote the row")
}

// omp sets the label only to a nonempty title, so an empty or blank description
// states no label. The row keeps the description that it shows.
func TestABlankLabelKeepsTheDescription(t *testing.T) {
	t.Parallel()
	for name, description := range map[string]string{
		"a blank label":               "   ",
		"a label of blank lines":      "\n \n\t",
		"a label of a no-break space": " ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, sink := newRegistryWriteRig(t)
			r.emit(frameTaskStart, frameStarted, labeledProgress(t, "Probe", description))

			assert.Equal(t, probeTaskLine, subagentRow(t, r, "Probe").Description)
			upserts, statuses := sink.writes()
			assert.Len(t, upserts, 1, "only the start wrote the row")
			assert.Zero(t, statuses)
		})
	}
	// A description of another type states no label. The rest of the frame still
	// counts, so the activity reaches the row.
	t.Run("a description that is not a string", func(t *testing.T) {
		t.Parallel()
		r, sink := newRegistryWriteRig(t)
		r.emit(frameTaskStart, frameStarted,
			`{"type":"subagent_progress","payload":{"progress":{"id":"Probe","description":7,"recentOutput":["Reading the tree"]}}}`)

		row := subagentRow(t, r, "Probe")
		assert.Equal(t, probeTaskLine, row.Description)
		assert.Equal(t, "Reading the tree", row.ActiveForm)
		upserts, statuses := sink.writes()
		assert.Len(t, upserts, 1, "only the start wrote the row")
		assert.Equal(t, 1, statuses)
	})
}

// omp repeats the label in every progress frame after it set it. The row is
// written once for it, and the activity of the later frames still reaches it.
func TestARepeatedLabelWritesTheRowOnce(t *testing.T) {
	t.Parallel()
	r, sink := newRegistryWriteRig(t)
	r.emit(frameTaskStart, frameStarted)
	r.emit(
		labeledProgress(t, "Probe", "Probe the subagent storage path"),
		labeledProgress(t, "Probe", "Probe the subagent storage path"),
		labeledProgress(t, "Probe", "Probe the subagent storage path", "Reading the tree"),
	)

	upserts, statuses := sink.writes()
	require.Len(t, upserts, 2, "the start and the first frame with the label")
	assert.Equal(t, "Probe the subagent storage path", upserts[1].Description)
	assert.Equal(t, 1, statuses, "the later activity is a status update alone")
	row := subagentRow(t, r, "Probe")
	assert.Equal(t, "Probe the subagent storage path", row.Description)
	assert.Equal(t, "Reading the tree", row.ActiveForm)
}

// A label and an activity in one frame reach the row in one write, and a later
// label that differs replaces the earlier one.
func TestALabelAndAnActivityInOneFrameWriteTheRowOnce(t *testing.T) {
	t.Parallel()
	r, sink := newRegistryWriteRig(t)
	r.emit(frameTaskStart, frameStarted)
	r.emit(labeledProgress(t, "Probe", "Probe the subagent storage path\nand report", "Reading the tree"))

	upserts, statuses := sink.writes()
	require.Len(t, upserts, 2)
	assert.Zero(t, statuses, "the upsert carries the activity")
	row := subagentRow(t, r, "Probe")
	assert.Equal(t, "Probe the subagent storage path", row.Description, "the first line of the label")
	assert.Equal(t, "Reading the tree", row.ActiveForm)

	r.emit(labeledProgress(t, "Probe", "Check the storage path", "Reading the tree"))
	assert.Equal(t, "Check the storage path", subagentRow(t, r, "Probe").Description)
	upserts, _ = sink.writes()
	assert.Len(t, upserts, 3)
}

// A label that the start already stated, as a caller-supplied label does, writes
// nothing again.
func TestALabelThatTheStartStatedWritesNothing(t *testing.T) {
	t.Parallel()
	r, sink := newRegistryWriteRig(t)
	r.emit(frameTaskStart, `{"type":"subagent_lifecycle","payload":{"id":"Probe","parentToolCallId":"call_task","status":"started","description":"Probe the subagent storage path","index":0}}`)
	require.Equal(t, "Probe the subagent storage path", subagentRow(t, r, "Probe").Description)

	r.emit(labeledProgress(t, "Probe", "Probe the subagent storage path"))

	upserts, statuses := sink.writes()
	assert.Len(t, upserts, 1)
	assert.Zero(t, statuses)
}

// omp drops a progress frame of a subagent that did not start or that ended. A
// label for one changes no row, and a finished row keeps its status.
func TestALabelForAnUnknownOrFinishedSubagentChangesNothing(t *testing.T) {
	t.Parallel()
	r, sink := newRegistryWriteRig(t)
	r.emit(labeledProgress(t, "Stranger", "Do something else"))
	assert.Empty(t, r.sink.BackgroundTasks(), "a label opens no row")

	r.emit(frameTaskStart, frameStarted, frameCompleted)
	r.emit(labeledProgress(t, "Probe", "Probe the subagent storage path"))

	row := subagentRow(t, r, "Probe")
	assert.Equal(t, probeTaskLine, row.Description)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	upserts, statuses := sink.writes()
	assert.Len(t, upserts, 1, "only the start wrote the row")
	assert.Zero(t, statuses)
}

func TestAnEventOfAnUnknownSubagentIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(subagentEvent("Ghost", `{"type":"message_end","message":{"role":"assistant","content":[]}}`), `{"type":"subagent_event","payload":{"id":"Ghost"}}`)
	assert.Empty(t, r.sink.Messages())
	assert.Empty(t, r.sink.ChildAgentIDs())
}

func TestCloseSubagentsEndsEveryOpenSubagent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted,
		`{"type":"subagent_lifecycle","payload":{"id":"Other","parentToolCallId":"call_task","status":"started","index":1}}`)
	r.agent.closeSubagents(bgtask.StatusStopped)
	assert.Equal(t, bgtask.StatusStopped, subagentRow(t, r, "Probe").Status)
	assert.Equal(t, bgtask.StatusStopped, subagentRow(t, r, "Other").Status)
	r.emit(frameCompleted)
	assert.Equal(t, bgtask.StatusStopped, subagentRow(t, r, "Probe").Status, "a closed row stays closed")
}

func TestTheSubagentRowKeyIncludesTheSession(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "s1/Probe", subagentRowKey("s1", "Probe"))
	assert.Equal(t, "Probe", subagentRowKey("", "Probe"))
	assert.Equal(t, "bash:s1/job-3", shellRowKey("s1", "job-3"))
}

func TestSpawnsAreForgottenWhenTheyCannotStart(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, `{"type":"tool_execution_end","toolCallId":"call_task","toolName":"task","result":{"content":[{"type":"text","text":"Invalid task"}]},"isError":true}`)
	r.agent.Mu.Lock()
	_, kept := r.agent.spawns["call_task"]
	r.agent.Mu.Unlock()
	assert.False(t, kept, "a failed call starts nothing more")

	r.emit(frameTaskStart, frameTaskEnd)
	r.agent.Mu.Lock()
	_, kept = r.agent.spawns["call_task"]
	r.agent.Mu.Unlock()
	assert.True(t, kept, "a background subagent starts after its call ended")
	r.emit(frameStarted)
	r.agent.Mu.Lock()
	_, kept = r.agent.spawns["call_task"]
	r.agent.Mu.Unlock()
	assert.False(t, kept, "every task started")
}

func TestASingleTaskCallLabelsItsRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"tool_execution_start","toolCallId":"call_task","toolName":"task","args":{"agent":"task","task":"Summarize the README.\nIn detail."}}`, frameStarted)
	assert.Equal(t, "Summarize the README.", subagentRow(t, r, "Probe").Description)
}

func TestABackgroundShellGetsARow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameBackgroundBashStart, frameBackgroundBashEnd)
	rowKey := shellRowKey(r.agent.sessionID, "bash-1")
	row, ok := r.sink.BackgroundTask(rowKey)
	require.True(t, ok)
	assert.Equal(t, bgtask.KindShell, row.Kind)
	assert.Equal(t, "npm run build", row.Title, "the command comes from the call's start frame")
	assert.True(t, row.TitleIsCommand, "the title is the command itself")
	assert.Equal(t, "Background job bash-1 of call call_b", row.Description)
	assert.Equal(t, bgtask.StatusRunning, row.Status)

	r.emit(`{"type":"message_end","message":{"role":"custom","customType":"async-result","content":"Job bash-1 finished.","display":true,"details":{"jobs":[{"jobId":"bash-1"}]}}}`)
	row, _ = r.sink.BackgroundTask(rowKey)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status, "the delivered result closes the row")
}

func TestAForegroundShellGetsNoRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameBashStart, frameBashEnd,
		`{"type":"tool_execution_start","toolCallId":"call_c","toolName":"bash","args":{"command":"x"}}`,
		`{"type":"tool_execution_end","toolCallId":"call_c","toolName":"bash","result":{"content":[],"details":{"async":{"state":"completed","jobId":"bash-2","type":"bash"}}},"isError":false}`,
	)
	assert.Empty(t, r.sink.BackgroundTasks())
}

func TestCloseAllShellsStopsEveryShell(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameBackgroundBashStart, frameBackgroundBashEnd)
	r.agent.closeAllShells()
	row, ok := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-1"))
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusStopped, row.Status)
}

// failingChildSink is a sink whose store cannot create a child transcript.
type failingChildSink struct {
	*agenttest.ControlSink
}

func (failingChildSink) EnsureChildAgent(agent.ChildAgentSpec) (string, error) {
	return "", errors.New("the store is gone")
}

// A subagent whose transcript cannot be created still gets its registry row,
// so the reader sees that it runs. A subagent started without a parent tool
// call still gets a child transcript keyed by its provider key.
func TestASubagentWithNoTranscriptStillGetsARow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		failing        bool
		wantTranscript bool
		started        string
	}{
		{name: "a subagent that no call started", wantTranscript: true, started: `{"type":"subagent_lifecycle","payload":{"id":"Probe","status":"started","description":"Scout the repo\nin detail","index":0}}`},
		{name: "a transcript the store refused", failing: true, started: frameStarted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			if tc.failing {
				r.agent.sink = agent.NewProviderServices(failingChildSink{r.sink})
			}
			r.emit(frameTaskStart, tc.started)
			row := subagentRow(t, r, "Probe")
			assert.Equal(t, bgtask.StatusRunning, row.Status)
			if tc.wantTranscript {
				require.NotEmpty(t, row.ChildAgentID, "parentless subagent receives a child transcript")
				assert.Contains(t, r.sink.ChildAgentIDs(), row.ChildAgentID)
			} else {
				assert.Empty(t, row.ChildAgentID)
				assert.Empty(t, r.sink.ChildAgentIDs())
			}
			parentRows := len(r.sink.Messages())

			r.emit(
				subagentEvent("Probe", `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"stopReason":"stop"}}`),
				subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"y","toolName":"yield","result":{"content":[],"details":{"data":"The answer."}},"isError":false}`),
				frameCompleted,
			)
			assert.Len(t, r.sink.Messages(), parentRows, "no event of the subagent reaches the parent transcript")
			assert.Equal(t, bgtask.StatusSucceeded, subagentRow(t, r, "Probe").Status)
			if tc.wantTranscript {
				child := r.sink.Child(row.ChildAgentID)
				assert.Equal(t, []string{"message_end", "tool_execution_end"}, persistedTypes(child.Messages()))
				reports := subagentReports(r, row.ChildAgentID)
				require.Len(t, reports, 1)
				assert.Equal(t, "The answer.", reports[0]["text"])
			}
		})
	}
}

func TestTheLifecycleDescriptionWinsOverTheTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, `{"type":"subagent_lifecycle","payload":{"id":"Probe","parentToolCallId":"call_task","status":"started","description":"\n  Probe the storage  \nand report","index":0}}`)
	assert.Equal(t, "Probe the storage", subagentRow(t, r, "Probe").Description)
}

// A lifecycle index outside the call's task list states no task, and the start
// still counts toward the call.
func TestALifecycleIndexOutsideTheTasksLabelsNothing(t *testing.T) {
	t.Parallel()
	for _, index := range []string{"-1", "1", "99"} {
		t.Run(index, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frameTaskStart, `{"type":"subagent_lifecycle","payload":{"id":"Probe","parentToolCallId":"call_task","status":"started","index":`+index+`}}`)
			assert.Empty(t, subagentRow(t, r, "Probe").Description)
			r.agent.Mu.Lock()
			defer r.agent.Mu.Unlock()
			assert.NotContains(t, r.agent.spawns, "call_task", "the call's one task started")
		})
	}
}

// A subagent that a message from its parent wakes runs again. Each run ends with
// its own turn-end row, timed and counted on its own.
func TestEachSubagentRunEndsWithItsOwnTimedRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := testutil.DeadlineContext(t)
	start := time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC)
	r.clock.Set(start).MustWait(ctx)
	r.emit(frameTaskStart, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID

	r.emit(
		subagentEvent("Probe", `{"type":"agent_start"}`),
		subagentEvent("Probe", `{"type":"tool_execution_start","toolCallId":"b1","toolName":"bash","args":{"command":"ls"}}`),
		subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"b1","toolName":"bash","result":{"content":[]},"isError":false}`),
	)
	r.clock.Set(start.Add(3 * time.Second)).MustWait(ctx)
	r.emit(subagentEvent("Probe", `{"type":"agent_end","messages":[]}`))
	r.clock.Set(start.Add(10 * time.Second)).MustWait(ctx)
	r.emit(subagentEvent("Probe", `{"type":"agent_start"}`))
	r.clock.Set(start.Add(11 * time.Second)).MustWait(ctx)
	r.emit(subagentEvent("Probe", `{"type":"agent_end","messages":[]}`))
	// An end whose run start the worker never saw states no duration.
	r.emit(subagentEvent("Probe", `{"type":"agent_end","messages":[]}`))

	ends := turnEndRows(r.sink.Child(childID).Messages())
	require.Len(t, ends, 3)
	for i, want := range []map[string]json.Number{
		{contracts.MessageMetadataFieldDurationMs: "3000", contracts.MessageMetadataFieldToolUses: "1"},
		{contracts.MessageMetadataFieldDurationMs: "1000", contracts.MessageMetadataFieldToolUses: "0"},
		{contracts.MessageMetadataFieldToolUses: "0"},
	} {
		var metadata map[string]json.Number
		require.NoError(t, json.Unmarshal(ends[i].Metadata, &metadata))
		assert.Equal(t, want, metadata, "run %d", i+1)
	}
	assert.Empty(t, turnEndRows(r.sink.Messages()), "the parent's turn does not end with the subagent's run")
	assert.Equal(t, bgtask.StatusRunning, subagentRow(t, r, "Probe").Status, "only the lifecycle frame ends the row")
}

// A subagent's injected messages and its background jobs belong to the
// subagent: none of them reaches the child transcript or the registry.
func TestASubagentsCustomMessagesAndBackgroundJobsStayWithTheSubagent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"message_end","message":{"role":"custom","customType":"async-result","content":"Job done.","display":true,"details":{"jobs":[]}}}`),
		subagentEvent("Probe", frameBackgroundBashStart),
		subagentEvent("Probe", frameBackgroundBashEnd),
	)
	assert.Equal(t, []string{"tool_execution_start", "tool_execution_end"}, persistedTypes(r.sink.Child(childID).Messages()))
	assert.Len(t, r.sink.BackgroundTasks(), 1, "the subagent's own row, and no shell row")
}

func TestASubagentsPromptOpensItsTranscriptOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"message_end","message":{"role":"user","content":"   "}}`),
		subagentEvent("Probe", `{"type":"message_end","message":{"role":"user","content":"Do the work."}}`),
		subagentEvent("Probe", `{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"A later message."}]}}`),
	)
	messages := r.sink.Child(childID).Messages()
	require.Len(t, messages, 1, "a blank prompt opens nothing, and a later message is not the prompt")
	assert.JSONEq(t, `{"content":"Do the work."}`, string(messages[0].Content))
}

// omp's end frame carries no arguments, so the shell's title comes from the
// start frame. With no start frame and no command, the job id is the title.
func TestABackgroundShellWithNoCommandIsTitledByItsJob(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"tool_execution_end","toolCallId":"call_x","toolName":"bash","result":{"content":[],"details":{"async":{"state":"running","jobId":"bash-7","type":"bash"}}},"isError":false}`)
	row, ok := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-7"))
	require.True(t, ok)
	assert.Equal(t, "bash-7", row.Title)
	assert.False(t, row.TitleIsCommand, "a job id is not a command")
}

func TestABashCallThatOpensNoShell(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]string{
		"a failed call":         `{"type":"tool_execution_end","toolCallId":"call_b","toolName":"bash","result":{"content":[],"details":{"async":{"state":"running","jobId":"bash-1","type":"bash"}}},"isError":true}`,
		"a job of another type": `{"type":"tool_execution_end","toolCallId":"call_b","toolName":"bash","result":{"content":[],"details":{"async":{"state":"running","jobId":"bash-1","type":"task"}}},"isError":false}`,
		"a job with no id":      `{"type":"tool_execution_end","toolCallId":"call_b","toolName":"bash","result":{"content":[],"details":{"async":{"state":"running","type":"bash"}}},"isError":false}`,
		"a garbled result":      `{"type":"tool_execution_end","toolCallId":"call_b","toolName":"bash","result":"moved","isError":false}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frameBackgroundBashStart, end)
			assert.Empty(t, r.sink.BackgroundTasks())
		})
	}
}

func TestAnAsyncResultClosesOnlyTheJobsItDelivers(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameBackgroundBashStart, frameBackgroundBashEnd)
	rowKey := shellRowKey(r.agent.sessionID, "bash-1")
	r.emit(
		`{"type":"message_end","message":{"role":"custom","customType":"async-result","content":"Job ghost done.","display":true,"details":{"jobs":[{"jobId":"ghost"}]}}}`,
		`{"type":"message_end","message":{"role":"custom","customType":"async-result","content":"?","display":true,"details":"garbled"}}`,
	)
	row, ok := r.sink.BackgroundTask(rowKey)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)

	// A result that omp hides still closes the row of the job it delivers.
	r.emit(`{"type":"message_end","message":{"role":"custom","customType":"async-result","content":"Job bash-1 done.","display":false,"details":{"jobs":[{"jobId":"bash-1"}]}}}`)
	row, _ = r.sink.BackgroundTask(rowKey)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

func TestSubagentStatusForCompletion(t *testing.T) {
	t.Parallel()
	assert.Equal(t, bgtask.StatusFailed, subagentStatusForCompletion(agent.MessageCompletionError))
	assert.Equal(t, bgtask.StatusSucceeded, subagentStatusForCompletion(agent.MessageCompletionComplete))
	assert.Equal(t, bgtask.StatusStopped, subagentStatusForCompletion(agent.MessageCompletionInterrupted))
	assert.Equal(t, agent.MessageCompletionError, completionForStatus(bgtask.StatusFailed))
	assert.Equal(t, agent.MessageCompletionInterrupted, completionForStatus(bgtask.StatusStopped))
}

func TestSubagentCompletionMapperPreservesFinishedFinality(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		completion agent.MessageCompletion
		status     bgtask.Status
	}{
		{agent.MessageCompletionComplete, bgtask.StatusSucceeded},
		{agent.MessageCompletionError, bgtask.StatusFailed},
		{agent.MessageCompletionInterrupted, bgtask.StatusStopped},
		{agent.MessageCompletionFinished, bgtask.StatusEndedWithUnknownOutcome},
		{"", bgtask.StatusStopped},
		{"future", bgtask.StatusStopped},
	} {
		t.Run(string(tc.completion), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.status, subagentStatusForCompletion(tc.completion))
		})
	}
}

func TestSubagentStatusMapperPreservesFinishedFinality(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		status     bgtask.Status
		completion agent.MessageCompletion
	}{
		{"unspecified", bgtask.StatusUnspecified, agent.MessageCompletionInterrupted},
		{"pending", bgtask.StatusPending, agent.MessageCompletionInterrupted},
		{"running", bgtask.StatusRunning, agent.MessageCompletionInterrupted},
		{"paused", bgtask.StatusPaused, agent.MessageCompletionInterrupted},
		{"completed", bgtask.StatusSucceeded, agent.MessageCompletionInterrupted},
		{"failed", bgtask.StatusFailed, agent.MessageCompletionError},
		{"stopped", bgtask.StatusStopped, agent.MessageCompletionInterrupted},
		{"interrupted", bgtask.StatusInterrupted, agent.MessageCompletionInterrupted},
		{"finished", bgtask.StatusEndedWithUnknownOutcome, agent.MessageCompletionFinished},
		{"unknown", bgtask.Status(99), agent.MessageCompletionInterrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.completion, completionForStatus(tc.status))
		})
	}
}

func TestSubagentEventPersistsChildNotices(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	for _, kind := range []string{"auto_retry_start", "auto_retry_end", "notice", "extension_error", "command_output", "ttsr_triggered"} {
		frame := `{"type":"` + kind + `","message":"child notice"}`
		r.emit(subagentEvent("Probe", frame))
	}
	assert.Len(t, child.PersistedNotifications(), 6)
	assert.Empty(t, r.sink.PersistedNotifications())
}

func TestSubagentAutoCompactionIsLiveStateOnTheChildSink(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	r.emit(subagentEvent("Probe", `{"type":"auto_compaction_start","reason":"threshold"}`))
	assert.Empty(t, child.PersistedNotifications())
	require.NotEmpty(t, child.SessionInfos())
	assert.Equal(t, map[string]any{"trigger": "threshold"}, child.SessionInfos()[0]["compaction"])
	r.emit(subagentEvent("Probe", `{"type":"auto_compaction_end","aborted":true}`))
	require.Len(t, child.PersistedNotifications(), 1)
	infos := child.SessionInfos()
	assert.Contains(t, infos[len(infos)-1], "compaction")
	assert.Nil(t, infos[len(infos)-1]["compaction"])
	assert.Empty(t, r.sink.PersistedNotifications())
}

func TestSubagentEventPersistsAnUnknownChildFrame(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	frame := `{"type":"future_notice","value":7}`
	r.emit(subagentEvent("Probe", frame))
	rows := child.Messages()
	require.Len(t, rows, 1)
	assert.JSONEq(t, frame, string(rows[0].Content))
}

func TestSubagentEventDiscardsOnlyTheChildsTtsrAttempt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	partial := `{"type":"message_end","message":{"role":"assistant","stopReason":"aborted","content":[{"type":"text","text":"partial"}]}}`
	r.emit(subagentEvent("Probe", `{"type":"ttsr_triggered","rules":[]}`), subagentEvent("Probe", partial), partial)
	assert.Empty(t, child.Messages())
	assert.NotEmpty(t, r.sink.Messages())
	r.emit(subagentEvent("Probe", partial))
	require.Len(t, child.Messages(), 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, child.Messages()[0].Completion)
}

func TestSubagentEventConsumesRedundantFrames(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	for _, kind := range []string{"message_update", "message_start", "turn_start", "turn_end", "tool_stream_update", "queue_update", "session_settled", "cache_warming_start", "cache_warming_end", "advisor_cost_changed"} {
		r.emit(subagentEvent("Probe", `{"type":"`+kind+`"}`))
	}
	assert.Empty(t, child.Messages())
	assert.Empty(t, child.PersistedNotifications())
}

func TestUnknownFramesPersistOnTheChild(t *testing.T) {
	t.Parallel()
	frame := `{"type":"probe_future_frame","value":1}`
	agenttest.AssertUnknownFramePersists(t, []agenttest.UnknownFrameCase{
		{Name: "child", Frame: []byte(subagentEvent("Probe", frame)), Stored: []byte(frame)},
	}, func(t *testing.T, tc agenttest.UnknownFrameCase) *agenttest.Sink {
		t.Helper()
		r := newRig(t)
		r.emit(frameTaskStart, frameStarted)
		child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
		r.emit(string(tc.Frame))
		assert.Empty(t, r.sink.PersistedNotifications())
		assert.Equal(t, []string{"tool_execution_start"}, persistedTypes(r.sink.Messages()))
		return child
	})
}

func TestOhMyPiChildTurnEndPreservesOpenToolsAndFinishSubagentResetsSpans(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameTaskStart, frameStarted)
	child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
	r.emit(
		subagentEvent("Probe", `{"type":"agent_start"}`),
		subagentEvent("Probe", `{"type":"tool_execution_start","toolCallId":"child_tool","toolName":"bash","args":{"command":"sleep 30"}}`),
		subagentEvent("Probe", `{"type":"agent_end","isTerminal":true,"messages":[{"role":"assistant","stopReason":"stop"}]}`),
	)
	assert.Empty(t, child.ClosedSpans(), "normal child agent_end keeps open child tools alive")
	assert.Equal(t, 0, child.ResetSpanCount())

	r.emit(frameCompleted)
	assert.Contains(t, child.ClosedSpans(), "child_tool")
	assert.Equal(t, 1, child.ResetSpanCount())
	assert.Contains(t, child.ProgressUpdates(), agent.ResetProgress())
}

func TestAsyncResultMapsRealShellStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status string
		want   bgtask.Status
	}{
		{name: "empty defaults to succeeded", status: "", want: bgtask.StatusSucceeded},
		{name: "completed maps to succeeded", status: "completed", want: bgtask.StatusSucceeded},
		{name: "failed maps to failed", status: "failed", want: bgtask.StatusFailed},
		{name: "error maps to failed", status: "error", want: bgtask.StatusFailed},
		{name: "aborted maps to stopped", status: "aborted", want: bgtask.StatusStopped},
		{name: "cancelled maps to stopped", status: "cancelled", want: bgtask.StatusStopped},
		{name: "killed maps to stopped", status: "killed", want: bgtask.StatusStopped},
		{name: "stopped maps to stopped", status: "stopped", want: bgtask.StatusStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frameBackgroundBashStart, frameBackgroundBashEnd)
			rowKey := shellRowKey(r.agent.sessionID, "bash-1")
			job := map[string]any{"jobId": "bash-1"}
			if tc.status != "" {
				job["status"] = tc.status
			}
			frame := mustJSON(t, map[string]any{
				"type": "message_end",
				"message": map[string]any{
					"role":       "custom",
					"customType": "async-result",
					"content":    "done",
					"display":    true,
					"details":    map[string]any{"jobs": []any{job}},
				},
			})
			r.emit(frame)
			row, ok := r.sink.BackgroundTask(rowKey)
			require.True(t, ok)
			assert.Equal(t, tc.want, row.Status)
		})
	}
}

func TestWaitAndProcKillCloseTrackedShells(t *testing.T) {
	t.Parallel()

	t.Run("wait closes tracked shells from details.jobs and leaves running jobs open", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(
			frameBackgroundBashStart,
			frameBackgroundBashEnd,
			`{"type":"tool_execution_start","toolCallId":"call_b2","toolName":"bash","args":{"command":"sleep 60"}}`,
			`{"type":"tool_execution_end","toolCallId":"call_b2","toolName":"bash","result":{"content":[],"details":{"async":{"state":"running","jobId":"bash-2","type":"bash"}}},"isError":false}`,
			`{"type":"tool_execution_start","toolCallId":"call_wait","toolName":"wait","args":{"jobIds":["bash-1","bash-2"]}}`,
			`{"type":"tool_execution_end","toolCallId":"call_wait","toolName":"wait","result":{"content":[],"details":{"jobs":[{"jobId":"bash-1","status":"failed"},{"jobId":"bash-2","status":"running"}]}},"isError":false}`,
		)
		row1, ok := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-1"))
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusFailed, row1.Status)
		row2, ok := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-2"))
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, row2.Status, "still-running job stays open")
	})

	t.Run("wait closes tracked shell from details.jobId and args fallback", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(
			frameBackgroundBashStart,
			frameBackgroundBashEnd,
			`{"type":"tool_execution_start","toolCallId":"call_b2","toolName":"bash","args":{"command":"make"}}`,
			`{"type":"tool_execution_end","toolCallId":"call_b2","toolName":"bash","result":{"content":[],"details":{"async":{"state":"running","jobId":"bash-2","type":"bash"}}},"isError":false}`,
			`{"type":"tool_execution_start","toolCallId":"call_w1","toolName":"wait","args":{"jobId":"bash-1"}}`,
			`{"type":"tool_execution_end","toolCallId":"call_w1","toolName":"wait","result":{"content":[],"details":{"jobId":"bash-1","status":"completed"}},"isError":false}`,
			`{"type":"tool_execution_start","toolCallId":"call_w2","toolName":"wait","args":{"jobId":"bash-2"}}`,
			`{"type":"tool_execution_end","toolCallId":"call_w2","toolName":"wait","result":{"content":[{"type":"text","text":"done"}]},"isError":false}`,
		)
		row1, _ := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-1"))
		assert.Equal(t, bgtask.StatusSucceeded, row1.Status)
		row2, _ := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-2"))
		assert.Equal(t, bgtask.StatusSucceeded, row2.Status)
	})

	t.Run("write to proc kill closes tracked shell as stopped", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(
			frameBackgroundBashStart,
			frameBackgroundBashEnd,
			// A failed kill write must not close the shell.
			`{"type":"tool_execution_start","toolCallId":"call_kill_err","toolName":"write","args":{"path":"proc://bash-1/kill","content":""}}`,
			`{"type":"tool_execution_end","toolCallId":"call_kill_err","toolName":"write","result":{"content":[]},"isError":true}`,
		)
		row, _ := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-1"))
		assert.Equal(t, bgtask.StatusRunning, row.Status, "failed write must not close shell")

		r.emit(
			`{"type":"tool_execution_start","toolCallId":"call_kill","toolName":"write","args":{"path":"proc://bash-1/kill","content":""}}`,
			`{"type":"tool_execution_end","toolCallId":"call_kill","toolName":"write","result":{"content":[]},"isError":false}`,
		)
		row, _ = r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-1"))
		assert.Equal(t, bgtask.StatusStopped, row.Status)
	})

	t.Run("write to proc kill via uri closes tracked shell", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(
			frameBackgroundBashStart,
			frameBackgroundBashEnd,
			`{"type":"tool_execution_start","toolCallId":"call_kill_uri","toolName":"write","args":{"uri":"proc://bash-1/kill"}}`,
			`{"type":"tool_execution_end","toolCallId":"call_kill_uri","toolName":"write","result":{"content":[]},"isError":false}`,
		)
		row, _ := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-1"))
		assert.Equal(t, bgtask.StatusStopped, row.Status)
	})

	t.Run("write to proc kill with JSON-escaped slashes closes tracked shell", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(
			frameBackgroundBashStart,
			frameBackgroundBashEnd,
			`{"type":"tool_execution_start","toolCallId":"call_kill_esc","toolName":"write","args":{"path":"proc:\/\/bash-1\/kill"}}`,
			`{"type":"tool_execution_end","toolCallId":"call_kill_esc","toolName":"write","result":{"content":[]},"isError":false}`,
		)
		row, _ := r.sink.BackgroundTask(shellRowKey(r.agent.sessionID, "bash-1"))
		assert.Equal(t, bgtask.StatusStopped, row.Status, "RFC 8259 escaped slashes in proc:// kill URI must close the shell")
	})
}

func TestReusedSubagentRevivesRowAndWritesDistinctReport(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	rowKey := subagentRowKey(r.agent.sessionID, "Probe")

	// Job 1 starts, yields report 1, and finishes.
	r.emit(frameTaskStart, frameStarted)
	childID := subagentRow(t, r, "Probe").ChildAgentID
	r.emit(
		subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"y1","toolName":"yield","result":{"content":[],"details":{"data":"First answer."}},"isError":false}`),
		frameCompleted,
	)
	assert.Equal(t, bgtask.StatusSucceeded, subagentRow(t, r, "Probe").Status)

	// Job 2 starts under the same subagent id, revives the finished row, yields report 2, and completes.
	r.emit(
		`{"type":"subagent_lifecycle","payload":{"id":"Probe","agent":"task","parentToolCallId":"call_task_2","status":"started","description":"Second run","index":0}}`,
	)
	assert.Equal(t, []string{rowKey}, r.sink.RevivedTasks(), "Job 2 revives the finished row")
	row2 := subagentRow(t, r, "Probe")
	assert.Equal(t, bgtask.StatusRunning, row2.Status)
	assert.Equal(t, childID, row2.ChildAgentID, "Job 2 reuses the existing child transcript")

	r.emit(
		subagentEvent("Probe", `{"type":"tool_execution_end","toolCallId":"y2","toolName":"yield","result":{"content":[],"details":{"data":"Second answer."}},"isError":false}`),
		`{"type":"subagent_lifecycle","payload":{"id":"Probe","parentToolCallId":"call_task_2","status":"completed","index":0}}`,
	)
	assert.Equal(t, bgtask.StatusSucceeded, subagentRow(t, r, "Probe").Status)
	reports := subagentReports(r, childID)
	require.Len(t, reports, 2, "Job 2 report uses a distinct ReportID")
	assert.Equal(t, "First answer.", reports[0]["text"])
	assert.Equal(t, "Second answer.", reports[1]["text"])
}

func TestPDFChildDelivery(t *testing.T) {
	t.Parallel()
	for _, active := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("active=%t/mixed=%t", active, mixed), func(t *testing.T) {
				t.Parallel()
				r := newRig(t)
				a := r.agent
				a.workingDir = t.TempDir()
				a.steerBridge = ompSteerBridge{Capability: "pdf", ChildPrefix: "child:"}
				r.emit(`{"type":"available_commands_update","commands":[{"name":"pdf","source":"extension"}]}`, frameTaskStart, frameStarted)
				key := subagentRowKey(a.sessionID, "Probe")
				if active {
					r.emit(subagentEvent("Probe", `{"type":"agent_start"}`))
				}
				send := func(text string, files []*leapmuxv1.Attachment) error {
					var receipt agent.NativeInputReceipt
					var err error
					if active {
						receipt, err = a.SteerChildInput(key, agent.SteerRequest{Content: text, Attachments: files, InputID: "input", AttemptID: "attempt"})
					} else {
						var result agent.ChildInputResult
						result, err = a.SendChildInput(key, agent.ChildInput{Content: text, Attachments: files, InputID: "input"})
						receipt = result.NativeReceipt
					}
					if err != nil {
						assert.Empty(t, receipt)
						assert.Empty(t, r.commandsOfType(CommandSteerSubagent))
						assert.Empty(t, r.commandsOfType(CommandPrompt))
						a.Mu.Lock()
						child := a.childForKeyLocked(key)
						if assert.NotNil(t, child) {
							assert.Equal(t, active, child.conv.childLoopActive())
							assert.Empty(t, child.conv.childInputs)
							assert.Nil(t, child.conv.childReply)
						}
						a.Mu.Unlock()
					}
					return err
				}
				require.Error(t, send("", []*leapmuxv1.Attachment{agenttest.PDFAttachment(), {Filename: "shot.png", Data: []byte{1}}}))
				require.NoDirExists(t, filepath.Join(a.workingDir, ".leapmux"))
				observed := observeOMPPDF(r, CommandSteerSubagent, a.workingDir)
				agenttest.PDFDispatch(t, a.workingDir, mixed, send)
				calls := r.commandsOfType(CommandSteerSubagent)
				require.Len(t, calls, 1)
				require.Len(t, observed, 1)
				require.NoError(t, <-observed)
				assert.Equal(t, "Probe", calls[0].Payload["subagentId"])
				text := calls[0].Payload["message"].(string)
				assert.True(t, strings.HasPrefix(text, "child:"))
				assert.Equal(t, mixed, strings.Contains(text, "KEEP_TEXT"))
				assert.Empty(t, r.commandsOfType(CommandPrompt))
			})
		}
	}
}

func TestPDFChildInputRequiresOriginalTurn(t *testing.T) {
	t.Parallel()
	const start = `{"type":"agent_start"}`
	const end = `{"type":"agent_end","isTerminal":true,"messages":[]}`
	const yield = `{"type":"agent_end","isTerminal":false,"yielded":true,"awaiting":true,"messages":[]}`
	for _, tc := range []struct {
		name   string
		steer  bool
		events []string
		err    error
	}{
		{name: "idle child wakes", events: []string{start}, err: agent.ErrAgentBusy},
		{name: "idle child wakes and ends", events: []string{start, end}, err: agent.ErrAgentBusy},
		{name: "active child ends", steer: true, events: []string{end}, err: agent.ErrNoActiveTurn},
		{name: "active child is replaced", steer: true, events: []string{end, start}, err: agent.ErrNoActiveTurn},
		{name: "active child yields and wakes", steer: true, events: []string{yield, start}, err: agent.ErrNoActiveTurn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			a := r.agent
			a.workingDir = testutil.NewGitRepo(t)
			a.steerBridge = ompSteerBridge{Capability: "pdf", ChildPrefix: "child:"}
			r.emit(`{"type":"available_commands_update","commands":[{"name":"pdf","source":"extension"}]}`, frameTaskStart, frameStarted)
			key := subagentRowKey(a.sessionID, "Probe")
			if tc.steer {
				r.emit(subagentEvent("Probe", start))
			}
			request := agent.SteerRequest{Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}, InputID: "input", AttemptID: "attempt"}
			t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
				for _, event := range tc.events {
					r.emit(subagentEvent("Probe", event))
				}
			}))
			receipt, err := a.sendChildInput(key, request, tc.steer)
			assert.ErrorIs(t, err, tc.err)
			assert.Empty(t, receipt)
			assert.Empty(t, r.commandsOfType(CommandSteerSubagent))
			a.Mu.Lock()
			child := a.childForKeyLocked(key)
			if assert.NotNil(t, child) {
				assert.Empty(t, child.conv.childInputs)
				assert.Nil(t, child.conv.childReply)
			}
			a.Mu.Unlock()
		})
	}
}

func TestChildPDFUploadChecksStoppedBeforeWriteAndReleasesSessionMu(t *testing.T) {
	t.Parallel()

	t.Run("stopped agent writes no PDFs", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		a := r.agent
		a.workingDir = t.TempDir()
		r.emit(frameTaskStart, frameStarted)
		key := subagentRowKey(a.sessionID, "Probe")
		a.SetStoppedForTest(true)
		_, err := a.sendChildInput(key, agent.SteerRequest{Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}}, false)
		require.ErrorContains(t, err, "agent is stopped")
		assert.NoDirExists(t, filepath.Join(a.workingDir, ".leapmux"))
	})

	t.Run("releases sessionMu during child PDF upload", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		a := r.agent
		a.workingDir = t.TempDir()
		r.emit(frameTaskStart, frameStarted)
		key := subagentRowKey(a.sessionID, "Probe")
		lockedDuringUpload := true
		t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
			if a.sessionMu.TryLock() {
				lockedDuringUpload = false
				a.sessionMu.Unlock()
			}
		}))
		_, err := a.sendChildInput(key, agent.SteerRequest{Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}}, false)
		require.NoError(t, err)
		assert.False(t, lockedDuringUpload, "child PDF upload must not hold sessionMu")
	})
}

func TestRestartChildRoute(t *testing.T) {
	t.Parallel()

	r := newRig(t)
	assert.False(t, r.agent.ChildRouteReady("missing"))
	r.emit(frameTaskStart, frameStarted, subagentEvent("Probe", `{"type":"agent_start"}`))
	key := subagentRowKey(r.agent.sessionID, "Probe")
	assert.True(t, r.agent.ChildRouteReady(key))
	assert.Empty(t, r.commandsOfType("steer_subagent"))
	r.agent.Mu.Lock()
	r.agent.childForKeyLocked(key).conv = nil
	r.agent.Mu.Unlock()
	assert.False(t, r.agent.ChildRouteReady(key))

}
