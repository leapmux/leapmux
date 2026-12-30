package ohmypi

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// readerApprovalAnswer is the reader's answer to the approval of frameApprovalDialog.
func readerApprovalAnswer(t *testing.T) []byte {
	t.Helper()
	return []byte(mustJSON(t, map[string]any{"type": "extension_ui_response", "id": "158b2ba5001bfb93", "value": contracts.OhMyPiApprovalDialogApprove}))
}

// An approval that arrives before its call starts is published with no call.
// When exactly one call of its tool starts, the approval is published again
// with the call and its row, so its prompt reads the call's arguments.
func TestALateCallStatesTheApprovalThatAwaitsIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(frameApprovalDialog)
	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	assert.Empty(t, controls[0].SpanID)
	assert.Zero(t, controls[0].SourceSeq)

	r.emit(frameApprovedBashStart)
	controls = r.sink.PublishedControls()
	require.Len(t, controls, 2)
	assert.Equal(t, "158b2ba5001bfb93", controls[1].RequestID, "the same request, published again")
	assert.Equal(t, controls[0].Payload, controls[1].Payload)
	assert.Equal(t, "call_4", controls[1].SpanID)
	messages := r.sink.Messages()
	require.Len(t, messages, 1)
	assert.Equal(t, int64(1), controls[1].SourceSeq, "the request points at the row of its call")
	input := agent.NewControlRequestInput(controls[1].Payload)
	input.Source = func() (agent.MessageContent, bool) { return agent.MessageContent{Original: messages[0].Content}, true }
	assert.Equal(t, "echo approved-run", ompProvider{}.ReadControlRequest(input).GetPermission().GetCommand())

	r.emit(`{"type":"tool_execution_start","toolCallId":"call_9","toolName":"bash","args":{"command":"echo other"}}`)
	assert.Len(t, r.sink.PublishedControls(), 2, "an approval that states its call keeps it")
	assert.Empty(t, r.sink.CanceledControls())
}

// An approval states only the name of its tool, so a late call attaches only
// when exactly one open approval of that tool and exactly one call of it
// exist. Otherwise the approval keeps no call.
func TestALateCallStatesNoApprovalThatItCannotTellApart(t *testing.T) {
	t.Parallel()
	second := `{"type":"extension_ui_request","id":"second","method":"select","title":"Allow tool: bash\nCommand: echo other","options":["Approve","Deny"]}`
	for name, frames := range map[string][]string{
		"two open approvals of the tool": {frameApprovalDialog, second, frameApprovedBashStart},
		"a call of another tool": {frameApprovalDialog,
			`{"type":"tool_execution_start","toolCallId":"call_r","toolName":"read","args":{"path":"a"}}`},
		"a third call of the tool while two run": {
			`{"type":"tool_execution_start","toolCallId":"call_a","toolName":"bash","args":{"command":"a"}}`,
			`{"type":"tool_execution_start","toolCallId":"call_b","toolName":"bash","args":{"command":"b"}}`,
			frameApprovalDialog, frameApprovedBashStart},
		"a subagent's call":            {frameTaskStart, frameStarted, frameApprovalDialog, subagentEvent("Probe", frameApprovedBashStart)},
		"a dialog that is no approval": {`{"type":"extension_ui_request","id":"c1","method":"confirm","title":"Allow tool: bash"}`, frameApprovedBashStart},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frames...)
			for _, control := range r.sink.PublishedControls() {
				assert.Empty(t, control.SpanID)
				assert.Zero(t, control.SourceSeq)
			}
		})
	}
}

// An approval that states the ID of its call needs no search: it attaches to that call alone, also
// while another call of the tool runs.
func TestAnApprovalStatesTheIDOfItsCall(t *testing.T) {
	t.Parallel()
	const other = `{"type":"tool_execution_start","toolCallId":"call_9","toolName":"bash","args":{"command":"echo other"}}`
	approval := func(callID string) string {
		return fmt.Sprintf(`{"type":"extension_ui_request","id":"a1","method":"select","title":"Allow tool: bash\nCommand: x","options":["Approve","Deny"],"toolCallId":%q}`, callID)
	}
	for name, frames := range map[string][]string{
		"two calls run":          {other, frameApprovedBashStart, approval("call_4")},
		"the call starts later":  {other, approval("call_4"), frameApprovedBashStart},
		"two approvals are open": {frameApprovalDialog, approval("call_4"), other, frameApprovedBashStart},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frames...)
			spans := map[string]string{}
			for _, control := range r.sink.PublishedControls() {
				spans[control.RequestID] = control.SpanID
			}
			assert.Equal(t, "call_4", spans["a1"])
		})
	}
	r := newRig(t)
	r.emit(other, `{"type":"tool_execution_start","toolCallId":"call_4","toolName":"read","args":{}}`, approval("call_4"))
	assert.Empty(t, r.sink.LastPublishedControl().SpanID, "the call belongs to another tool")
}

// Only an approval that omp still waits on, and that the reader has not
// answered, is published again when its call starts.
func TestAnApprovalThatOmpNoLongerWaitsOnIsNotPublishedAgain(t *testing.T) {
	t.Parallel()
	for name, settle := range map[string]func(r *rig){
		"an answered approval": func(r *rig) {
			require.NoError(r.t, r.agent.SendRawInput(agent.RawInput{Data: readerApprovalAnswer(r.t)}))
			r.waitForDialogAnswers(1)
		},
		"a withdrawn approval": func(r *rig) {
			r.emit(`{"type":"extension_ui_request","id":"c","method":"cancel","targetId":"158b2ba5001bfb93"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frameApprovalDialog)
			settle(r)
			r.emit(frameApprovedBashStart)
			assert.Equal(t, 1, r.sink.PublishedControlCount())
		})
	}
}

// The reader answers an approval while its call starts. The lock of the
// approval orders the two, so a publication that states the call either
// precedes the answer or never happens: none follows the answer.
func TestALateCallNeverPublishesAnApprovalAfterItsAnswer(t *testing.T) {
	t.Parallel()
	for attempt := range 20 {
		t.Run(fmt.Sprint(attempt), func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frameApprovalDialog)
			var answered int
			var group sync.WaitGroup
			group.Go(func() { r.emit(frameApprovedBashStart) })
			group.Go(func() {
				assert.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: readerApprovalAnswer(t)}))
				answered = r.sink.PublishedControlCount()
			})
			group.Wait()
			assert.Equal(t, answered, r.sink.PublishedControlCount(), "no publication follows the answer")
			agenttest.AssertPublishedControlKeys(t, ompProvider{}, r.sink)
		})
	}
}
