package ohmypi

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The frames follow omp 19.6.0, whose `ask` tool asks its whole form in one
// `form` dialog in RPC mode.

const languagesForm = `<form><fieldset><legend>Which languages?</legend>` +
	`<label><input type=checkbox name=langs value=go required>Go</label>` +
	`<label><input type=checkbox name=langs value=rust>Rust</label>` +
	`<label><input type=checkbox name=langs value=ts>TypeScript</label></fieldset></form>`

// askFormStart is the start frame of an `ask` call whose form is markup.
func askFormStart(t *testing.T, toolCallID, markup string) string {
	t.Helper()
	return mustJSON(t, map[string]any{
		"type": "tool_execution_start", "toolCallId": toolCallID, "toolName": "ask",
		"args": map[string]any{"html": markup},
	})
}

func askEnd(toolCallID string) string {
	return `{"type":"tool_execution_end","toolCallId":"` + toolCallID + `","toolName":"ask","result":{"content":[{"type":"text","text":"User answered"}],"details":{}},"isError":false}`
}

// formDialog is omp's `form` dialog that asks markup.
func formDialog(t *testing.T, id, markup string) string {
	t.Helper()
	return mustJSON(t, map[string]any{"type": "extension_ui_request", "id": id, "method": "form", "html": markup})
}

// formReply is omp's reply to a form: its data.
func formReply(t *testing.T, id string, data map[string]any) []byte {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"type": "extension_ui_response", "id": id, "data": data})
	require.NoError(t, err)
	return encoded
}

// dialogAnswers returns the payload of each extension_ui_response the agent
// wrote, in order.
func (r *rig) dialogAnswers() []map[string]any {
	var out []map[string]any
	for _, command := range r.commandsOfType(contracts.OhMyPiEventExtensionUIResponse) {
		out = append(out, command.Payload)
	}
	return out
}

func (r *rig) waitForDialogAnswers(n int) []map[string]any {
	r.t.Helper()
	r.waitForCommand(contracts.OhMyPiEventExtensionUIResponse, n)
	return r.dialogAnswers()
}

// The form is published as omp sent it, beside the `ask` call that asks it.
func TestAFormIsPublishedWithItsAskCall(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	frame := formDialog(t, "form-1", languagesForm)
	r.emit(askFormStart(t, "call_ask", languagesForm), frame)

	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	assert.Equal(t, "form-1", controls[0].RequestID)
	assert.JSONEq(t, frame, string(controls[0].Payload), "the whole dialog is the published request, which ReadControlRequest reads")
	assert.Equal(t, "call_ask", controls[0].SpanID, "the question belongs to the row of its call")
	assert.Equal(t, int64(1), controls[0].SourceSeq, "the request points at the row of its call, which states the instruction")
	agenttest.AssertPublishedControlKeys(t, ompProvider{}, r.sink)
	assert.Empty(t, r.dialogAnswers(), "omp waits on the form until the reader answers")
}

// The row that a published form points at is the start of its `ask` call, so
// the form's message reads the instruction of that call.
func TestAFormReadsTheInstructionFromTheRowOfItsCall(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	markup := `<form><label>Name <input name=name></label></form>`
	start := mustJSON(t, map[string]any{
		"type": "tool_execution_start", "toolCallId": "call_ask", "toolName": "ask",
		"args": map[string]any{"i": "Name the project.", "html": markup},
	})
	r.emit(start, formDialog(t, "form-1", markup))

	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	seq := controls[0].SourceSeq
	messages := r.sink.Messages()
	require.Positive(t, seq)
	require.LessOrEqual(t, seq, int64(len(messages)))
	row := messages[seq-1].Content
	input := agent.NewControlRequestInput(controls[0].Payload)
	input.Source = func() (agent.MessageContent, bool) { return agent.MessageContent{Original: row}, true }
	elicitation := ompProvider{}.ReadControlRequest(input).GetElicitation()
	require.NotNil(t, elicitation)
	assert.Equal(t, "Name the project.", elicitation.GetMessage())
}

// A form states its call only when exactly one call in progress asks it. A
// form that an extension raised, a call of another form, two calls of the
// same form, and a subagent's call all state none.
func TestAFormStatesNoCallThatItCannotTellApart(t *testing.T) {
	t.Parallel()
	for name, frames := range map[string]func(t *testing.T) []string{
		"no call in progress": func(*testing.T) []string { return nil },
		"a call of another form": func(t *testing.T) []string {
			return []string{askFormStart(t, "call_other", `<form><label><input type=checkbox name=x>X</label></form>`)}
		},
		"two calls of the same form": func(t *testing.T) []string {
			return []string{askFormStart(t, "call_a", languagesForm), askFormStart(t, "call_b", languagesForm)}
		},
		"a call that ended": func(t *testing.T) []string {
			return []string{askFormStart(t, "call_done", languagesForm), askEnd("call_done")}
		},
		"a subagent's call": func(t *testing.T) []string {
			return []string{frameTaskStart, frameStarted, subagentEvent("Probe", askFormStart(t, "call_s", languagesForm))}
		},
		"a call whose arguments state no form": func(*testing.T) []string {
			return []string{`{"type":"tool_execution_start","toolCallId":"call_bad","toolName":"ask","args":{"html":false}}`}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(append(frames(t), formDialog(t, "form-1", languagesForm))...)
			controls := r.sink.PublishedControls()
			require.Len(t, controls, 1)
			assert.Empty(t, controls[0].SpanID)
			assert.Zero(t, controls[0].SourceSeq)
		})
	}
}

// omp 19.6.0 sends the form of an `ask` call before the call's
// tool_execution_start. The form is published at once with no call, and is
// published again with the row of its call when the call starts, so the
// form's message reads the call's instruction.
func TestAFormThatArrivesBeforeItsCallStatesTheCallWhenTheCallStarts(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	markup := `<form><label>Name <input name=name></label></form>`
	r.emit(formDialog(t, "form-1", markup))
	controls := r.sink.PublishedControls()
	require.Len(t, controls, 1)
	assert.Empty(t, controls[0].SpanID, "no call asks the form yet")
	assert.Zero(t, controls[0].SourceSeq)

	r.emit(mustJSON(t, map[string]any{
		"type": "tool_execution_start", "toolCallId": "call_ask", "toolName": "ask",
		"args": map[string]any{"i": "Name the project.", "html": markup},
	}))
	controls = r.sink.PublishedControls()
	require.Len(t, controls, 2)
	assert.Equal(t, "form-1", controls[1].RequestID, "the same request, published again")
	assert.Equal(t, controls[0].Payload, controls[1].Payload)
	assert.Equal(t, "call_ask", controls[1].SpanID)
	messages := r.sink.Messages()
	require.Len(t, messages, 1)
	assert.Equal(t, int64(1), controls[1].SourceSeq, "the request points at the row of its call")
	input := agent.NewControlRequestInput(controls[1].Payload)
	input.Source = func() (agent.MessageContent, bool) { return agent.MessageContent{Original: messages[0].Content}, true }
	assert.Equal(t, "Name the project.", ompProvider{}.ReadControlRequest(input).GetElicitation().GetMessage())
	assert.Empty(t, r.sink.CanceledControls())

	r.emit(askFormStart(t, "call_later", markup))
	assert.Len(t, r.sink.PublishedControls(), 2, "a form that states its call keeps it")

	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: formReply(t, "form-1", map[string]any{"name": "leapmux"})}))
	answers := r.waitForDialogAnswers(1)
	assert.Equal(t, map[string]any{"name": "leapmux"}, answers[0]["data"])
}

// Only a form that omp still waits on, and that the reader has not answered,
// is published again when its call starts.
func TestAFormThatOmpNoLongerWaitsOnIsNotPublishedAgain(t *testing.T) {
	t.Parallel()
	for name, settle := range map[string]func(r *rig){
		"an answered form": func(r *rig) {
			require.NoError(r.t, r.agent.SendRawInput(agent.RawInput{Data: formReply(r.t, "form-1", map[string]any{"langs": []any{"go"}})}))
			r.waitForDialogAnswers(1)
		},
		"a dismissed form": func(r *rig) {
			require.NoError(r.t, r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"form-1","cancelled":true}`)}))
			r.waitForDialogAnswers(1)
		},
		"a withdrawn form": func(r *rig) {
			r.emit(`{"type":"extension_ui_request","id":"c","method":"cancel","targetId":"form-1"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(formDialog(t, "form-1", languagesForm))
			settle(r)
			r.emit(askFormStart(t, "call_ask", languagesForm))
			assert.Equal(t, 1, r.sink.PublishedControlCount())
		})
	}
}

// A call states no form that it cannot tell apart: two open forms of the same
// markup, a call of another form, and a subagent's call all leave the form
// with no call.
func TestALateCallStatesNoFormThatItCannotTellApart(t *testing.T) {
	t.Parallel()
	for name, frames := range map[string]func(t *testing.T) []string{
		"two forms of the same markup": func(t *testing.T) []string {
			return []string{formDialog(t, "form-1", languagesForm), formDialog(t, "form-2", languagesForm), askFormStart(t, "call_ask", languagesForm)}
		},
		"a call of another form": func(t *testing.T) []string {
			return []string{formDialog(t, "form-1", languagesForm), askFormStart(t, "call_other", `<form><label><input type=checkbox name=x>X</label></form>`)}
		},
		"a subagent's call": func(t *testing.T) []string {
			return []string{frameTaskStart, frameStarted, formDialog(t, "form-1", languagesForm), subagentEvent("Probe", askFormStart(t, "call_s", languagesForm))}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frames(t)...)
			for _, control := range r.sink.PublishedControls() {
				assert.Empty(t, control.SpanID)
				assert.Zero(t, control.SourceSeq)
			}
		})
	}
}

// The form still reaches the reader when the row of its call cannot be read.
// It states no row rather than a wrong one.
func TestAFormWhoseCallRowCannotBeReadStatesNoRow(t *testing.T) {
	t.Parallel()
	for name, sink := range map[string]toolRequestSink{
		"a store that fails":     {err: errors.New("the store is gone")},
		"a call with no row yet": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			sink.ControlSink = r.sink
			r.agent.sink = agent.NewProviderServices(sink)
			r.emit(askFormStart(t, "call_ask", languagesForm), formDialog(t, "form-1", languagesForm))
			controls := r.sink.PublishedControls()
			require.Len(t, controls, 1)
			assert.Equal(t, "form-1", controls[0].RequestID)
			assert.Equal(t, "call_ask", controls[0].SpanID)
			assert.Zero(t, controls[0].SourceSeq)
		})
	}
}

// The answer that AnswerControlRequest builds reaches omp once, as omp's own
// reply to the form.
func TestAFormAnswerReachesOmpOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(askFormStart(t, "call_ask", languagesForm), formDialog(t, "form-1", languagesForm))
	published := r.sink.PublishedControls()
	require.Len(t, published, 1)
	agenttest.RequireProto(t, &leapmuxv1.ControlQuestion{
		Id: "langs", Question: "Which languages?", MultiSelect: true, AllowCustomText: proto.Bool(true),
		Options: []*leapmuxv1.QuestionOption{ompOption("0", "Go"), ompOption("1", "Rust"), ompOption("2", "TypeScript")},
	}, agenttest.ControlPromptOf(ompProvider{}, published[0].Payload).GetQuestion().GetQuestions()[0])

	answer, err := agenttest.AnswerControl(ompProvider{}, published[0].Payload, published[0].RequestID,
		agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"0", "1"}, CustomText: "Zig too"}))
	require.NoError(t, err)
	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: answer.Content}))
	answers := r.waitForDialogAnswers(1)
	assert.Equal(t, "form-1", answers[0]["id"])
	assert.Equal(t, map[string]any{"langs": []any{"go", "rust", "Zig too"}}, answers[0]["data"])

	err = r.agent.SendRawInput(agent.RawInput{Data: answer.Content})
	require.ErrorIs(t, err, agent.ErrControlRequestNotPending, "omp no longer waits on the form")
	assert.Len(t, r.dialogAnswers(), 1)
	r.emit(askEnd("call_ask"))
	assert.Empty(t, r.sink.CanceledControls(), "an answered form is not withdrawn when its call ends")
}

// The reader dismisses the form: omp reads the cancellation and ends its run.
func TestADismissedFormCancelsOmpsDialog(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(askFormStart(t, "call_ask", languagesForm), formDialog(t, "form-1", languagesForm))
	require.NoError(t, r.agent.SendRawInput(agent.RawInput{Data: []byte(`{"type":"extension_ui_response","id":"form-1","cancelled":true}`)}))
	answers := r.waitForDialogAnswers(1)
	assert.Equal(t, true, answers[0]["cancelled"])
	err := r.agent.SendRawInput(agent.RawInput{Data: formReply(t, "form-1", map[string]any{"langs": []any{"go"}})})
	require.ErrorIs(t, err, agent.ErrControlRequestNotPending)
}

// omp withdraws a form that it no longer waits on, as when a message of the
// user closes it.
func TestAFormWithdrawnByOmp(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(askFormStart(t, "call_ask", languagesForm), formDialog(t, "form-1", languagesForm),
		`{"type":"extension_ui_request","id":"c","method":"cancel","targetId":"form-1"}`)
	assert.Equal(t, []string{"form-1"}, r.sink.CanceledControls())
	err := r.agent.SendRawInput(agent.RawInput{Data: formReply(t, "form-1", map[string]any{"langs": []any{"go"}})})
	require.ErrorIs(t, err, agent.ErrControlRequestNotPending, "omp no longer waits for the answer")
	assert.Empty(t, r.dialogAnswers())
}

// A form that cannot be published would block omp for good, so the Worker
// cancels it.
func TestAFormPublishFailureCancelsTheForm(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.sink.PublicationError = errors.New("the store is gone")
	r.emit(askFormStart(t, "call_ask", languagesForm), formDialog(t, "form-1", languagesForm))
	answers := r.waitForDialogAnswers(1)
	assert.Equal(t, "form-1", answers[0]["id"])
	assert.Equal(t, true, answers[0]["cancelled"])
}

// A form with no id cannot be answered, so it is not published.
func TestAFormWithNoIDIsNotPublished(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(mustJSON(t, map[string]any{"type": "extension_ui_request", "method": "form", "html": languagesForm}))
	assert.Zero(t, r.sink.PublishedControlCount())
}

// formQuestion is a question of the given shape whose options have the given
// native values, all of them enabled.
func formQuestion(array, custom bool, values ...string) askQuestion {
	question := askQuestion{ID: "q", AllowCustomText: custom, nativeValues: values, array: array}
	for index := range values {
		question.Options = append(question.Options, askOption{Value: string(rune('0' + index))})
	}
	return question
}

func TestAskFormValue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		question askQuestion
		answer   *leapmuxv1.QuestionAnswer
		want     any
		present  bool
	}{
		"an option of a radio group":             {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{Selected: []string{"1"}}, "b", true},
		"typed text of a radio group":            {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{CustomText: " c \n"}, "c", true},
		"an unanswered radio group":              {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{}, nil, false},
		"blank text of a radio group":            {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{CustomText: " \uFEFF"}, nil, false},
		"options and text of a checkbox group":   {formQuestion(true, true, "a", "b"), &leapmuxv1.QuestionAnswer{Selected: []string{"1", "0"}, CustomText: "c"}, []string{"b", "a", "c"}, true},
		"no option of a checkbox group":          {formQuestion(true, true, "a", "b"), &leapmuxv1.QuestionAnswer{}, []string{}, true},
		"two options that share a value":         {formQuestion(true, false, "a", "a"), &leapmuxv1.QuestionAnswer{Selected: []string{"0", "1"}}, []string{"a"}, true},
		"a lone checkbox that the reader checks": {formQuestion(false, false, "on"), &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}, "on", true},
		"a lone checkbox that the reader clears": {formQuestion(false, false, "on"), &leapmuxv1.QuestionAnswer{}, nil, false},
		"an empty option value":                  {formQuestion(false, false, "", "b"), &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			value, present, err := tc.question.formValue(1, tc.answer)
			require.NoError(t, err)
			assert.Equal(t, tc.present, present)
			assert.Equal(t, tc.want, value)
		})
	}
}

func TestAskFormValueRefusesWhatOmpReadsAsAnotherAnswer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		question askQuestion
		answer   *leapmuxv1.QuestionAnswer
	}{
		"typed text that is an option's value":   {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{CustomText: " b "}},
		"typed text that is a value of an array": {formQuestion(true, true, "a", "b"), &leapmuxv1.QuestionAnswer{Selected: []string{"0"}, CustomText: "a"}},
		"an option that is no index":             {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{Selected: []string{"a"}}},
		"an index past the options":              {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{Selected: []string{"2"}}},
		"a negative index":                       {formQuestion(false, true, "a", "b"), &leapmuxv1.QuestionAnswer{Selected: []string{"-1"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, err := tc.question.formValue(1, tc.answer)
			assert.ErrorIs(t, err, agent.ErrInvalidControlDecision)
		})
	}
}

// The data holds an entry only for each field that the reader answered.
func TestAskFormDataLeavesOutAnUnansweredSingleChoice(t *testing.T) {
	t.Parallel()
	radio := formQuestion(false, true, "a", "b")
	radio.ID = "radio"
	boxes := formQuestion(true, true, "x", "y")
	boxes.ID = "boxes"
	data, err := askFormData([]askQuestion{radio, boxes}, &leapmuxv1.QuestionDecision{})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"boxes": []string{}}, data)
}
