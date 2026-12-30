package ohmypi

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// ompTestRequestID is the stored id of the request that answerOmp answers.
const ompTestRequestID = "r1"

// ompChoiceForm is the HTML of an `ask` form with three choice fields: a radio
// group whose first option states a title, a description and a code preview;
// an optional checkbox group that checks one option and a disabled one; and a
// <select> that selects its second option.
const ompChoiceForm = `<form>` +
	`<fieldset><legend>Choose a style</legend>` +
	`<label><input type=radio name=style value=alpha><strong>Alpha</strong> <span>Fast</span> <pre>const x = 1;` + "\n" + `x</pre></label>` +
	`<label><input type=radio name=style value=beta>Beta</label></fieldset>` +
	`<fieldset><legend>Sizes</legend>` +
	`<label><input type=checkbox name=sizes value=small checked>Small</label>` +
	`<label><input type=checkbox name=sizes value=large>Large</label>` +
	`<label><input type=checkbox name=sizes value=huge checked disabled>Huge</label></fieldset>` +
	`<label>Color<select name=color><option value=red>Red</option><option value=blue selected>Blue</option></select></label>` +
	`</form>`

// ompForm is omp's `form` dialog for the given HTML.
func ompForm(markup string) map[string]any {
	return map[string]any{"type": "extension_ui_request", "id": "f1", "method": "form", "html": markup}
}

// readOmpQuestions reads the questions of payload, which must read as a
// question prompt.
func readOmpQuestions(t *testing.T, payload map[string]any) []*leapmuxv1.ControlQuestion {
	t.Helper()
	question := readOmpPrompt(t, payload, nil).GetQuestion()
	require.NotNil(t, question)
	return question.GetQuestions()
}

// ompOption is a question option that an answer selects by value.
func ompOption(value, label string) *leapmuxv1.QuestionOption {
	return &leapmuxv1.QuestionOption{Value: new(value), Label: label}
}

// ompApproval is omp 18.2.11's own tool approval dialog (probe s2), with the
// given title.
func ompApproval(title string) map[string]any {
	return map[string]any{"type": "extension_ui_request", "id": "a1", "method": "select", "title": title, "options": []any{"Approve", "Deny"}}
}

func ompDialog(method string, extra map[string]any) map[string]any {
	payload := map[string]any{"type": "extension_ui_request", "id": "d1", "method": method}
	maps.Copy(payload, extra)
	return payload
}

func ompJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

// ompRequestInput is the input of one request whose source row, when source
// is not nil, is that frame.
func ompRequestInput(t *testing.T, payload map[string]any, source map[string]any) agent.ControlRequestInput {
	t.Helper()
	input := agent.NewControlRequestInput(ompJSON(t, payload))
	if source != nil {
		frame := ompJSON(t, source)
		input.Source = func() (agent.MessageContent, bool) { return agent.MessageContent{Original: frame}, true }
	}
	return input
}

func readOmpPrompt(t *testing.T, payload map[string]any, source map[string]any) *leapmuxv1.ControlPrompt {
	t.Helper()
	return ompProvider{}.ReadControlRequest(ompRequestInput(t, payload, source))
}

func answerOmp(t *testing.T, payload map[string]any, decision *leapmuxv1.ControlDecision) (agent.ControlAnswer, error) {
	t.Helper()
	return agenttest.AnswerControl(ompProvider{}, ompJSON(t, payload), ompTestRequestID, decision)
}

func ompApprovalPermission(permission *leapmuxv1.PermissionPrompt) *leapmuxv1.PermissionPrompt {
	if permission.GetInputJson() == "" {
		permission.Call = &leapmuxv1.PermissionCall{Incomplete: true}
	}
	permission.Options = []*leapmuxv1.PermissionOption{
		{OptionId: "Approve", Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Approve"},
		{OptionId: "Deny", Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Deny"},
	}
	return permission
}

func ompStartFrame(toolName string, args any) map[string]any {
	frame := map[string]any{"type": "tool_execution_start", "toolCallId": "call_4", "toolName": toolName}
	if args != nil {
		frame["args"] = args
	}
	return frame
}

func TestReadControlRequest_EachRequestReadsAsItsOwnKind(t *testing.T) {
	for name, tc := range map[string]struct {
		payload map[string]any
		kind    string
		purpose leapmuxv1.ControlEditorPurpose
	}{
		"a form of choices":             {ompForm(ompChoiceForm), "question", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_ANSWER},
		"a form with a text field":      {ompForm(`<form><label>Days <input type=number name=days></label></form>`), "elicitation", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a form with a swipe card":      {ompForm(`<form><booldeck><card name=ship><p>Ship?</p></card></booldeck></form>`), "elicitation", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a form with a broken picture":  {ompForm(`<form><booldeck><card name=logo><img src="data:image/png;base64,AA" alt=Logo></card></booldeck></form>`), "elicitation", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a form with no field":          {ompForm(`<form><p>Nothing to ask.</p></form>`), "unreadable", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a form of another frame":       {map[string]any{"type": "response", "method": "form", "html": ompChoiceForm}, "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a select":                      {ompDialog("select", map[string]any{"title": "Pick", "options": []any{"a"}}), "question", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_ANSWER},
		"a select titled as approval":   {ompDialog("select", map[string]any{"title": "Allow tool: x", "options": []any{"Yes", "No"}}), "question", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_ANSWER},
		"the approval":                  {ompApproval("Allow tool: bash\nCommand: ls"), "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_FEEDBACK},
		"a confirm":                     {ompDialog("confirm", map[string]any{"title": "Proceed?"}), "dialog", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"an input":                      {ompDialog("input", map[string]any{"title": "Proceed?"}), "dialog", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"an editor":                     {ompDialog("editor", map[string]any{"title": "Proceed?"}), "dialog", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a notice":                      {ompDialog("notify", map[string]any{"message": "Done."}), "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"an unknown method":             {ompDialog("hologram", nil), "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"another frame with a method":   {map[string]any{"type": "response", "id": "x", "method": "confirm"}, "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a select of another frame":     {map[string]any{"type": "response", "method": "select"}, "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"an empty request":              {map[string]any{}, "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"a method that a prototype has": {ompDialog("constructor", nil), "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
		"another method of a prototype": {ompDialog("__proto__", nil), "permission", leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE},
	} {
		got := readOmpPrompt(t, tc.payload, nil)
		kinds := map[string]bool{
			"question": got.GetQuestion() != nil, "permission": got.GetPermission() != nil, "dialog": got.GetDialog() != nil,
			"elicitation": got.GetElicitation() != nil,
			"unreadable":  got.GetUnreadable() == leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNRECOGNIZED,
		}
		assert.True(t, kinds[tc.kind], "%s reads as a %s, not %s", name, tc.kind, protojson.Format(got))
		assert.Equal(t, tc.purpose, got.GetEditorPurpose(), name)
	}
}

// A request that omp did not state takes LeapMux's own allow and deny
// (agent.GenericPermissionPrompt).
func TestReadControlRequest_ARequestOmpDidNotStateIsTheGenericPermission(t *testing.T) {
	want := agent.GenericPermissionPrompt()
	want.EditorPurpose = leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE
	agenttest.RequireProto(t, want, readOmpPrompt(t, ompDialog("hologram", nil), nil))
	agenttest.RequireProto(t, want, agenttest.ControlPromptOf(ompProvider{}, []byte("not json")))
}

// Each choice field of the form is one question. An option answers by its
// index, shows the title that its label states, and states the text beside
// the title and the code that it quotes. The questions start from the options
// that the form selects, without the disabled one, and a field that selects
// none states no selection.
func TestReadControlRequest_AFormStatesEachChoiceFieldAsAQuestion(t *testing.T) {
	agenttest.RequireProto(t, &leapmuxv1.QuestionPrompt{Questions: []*leapmuxv1.ControlQuestion{
		{
			Id: "style", Question: "Choose a style", AllowCustomText: new(true),
			Options: []*leapmuxv1.QuestionOption{
				{Value: new("0"), Label: "Alpha", Description: "Fast", Preview: "```\nconst x = 1;\nx\n```"},
				ompOption("1", "Beta"),
			},
		},
		{
			Id: "sizes", Question: "Sizes", MultiSelect: true, AllowEmpty: true, AllowCustomText: new(true),
			Options:           []*leapmuxv1.QuestionOption{ompOption("0", "Small"), ompOption("1", "Large")},
			InitialSelections: &leapmuxv1.QuestionSelections{Values: []string{"0"}},
		},
		{
			Id: "color", Question: "Color", AllowCustomText: new(false),
			Options:           []*leapmuxv1.QuestionOption{ompOption("0", "Red"), ompOption("1", "Blue")},
			InitialSelections: &leapmuxv1.QuestionSelections{Values: []string{"1"}},
		},
	}}, readOmpPrompt(t, ompForm(ompChoiceForm), nil).GetQuestion())
}

// The question shows the form's text around the field, and the legend of its
// fieldset as its header when the field states a question of its own.
func TestReadControlRequest_AFormKeepsTheTextAroundEachQuestion(t *testing.T) {
	agenttest.RequireProto(t, &leapmuxv1.ControlQuestion{
		Id: "target", Header: "Deployment", Question: "Choose target", Context: "Deployment\n\nUse isolated credentials.",
		AllowCustomText: new(true),
		Options:         []*leapmuxv1.QuestionOption{ompOption("0", "Alpha"), ompOption("1", "Beta")},
	}, readOmpQuestions(t, ompForm(`<form><fieldset><legend>Deployment</legend><p>Use isolated credentials.</p><p>Choose target</p>`+
		`<label><input type=radio name=target value=a>Alpha</label><label><input type=radio name=target value=b>Beta</label></fieldset></form>`))[0])
}

// A form that checks only disabled options starts from an empty selection,
// which answers a question that permits one.
func TestReadControlRequest_AFormThatChecksOnlyDisabledOptionsStartsEmpty(t *testing.T) {
	question := readOmpQuestions(t, ompForm(`<form><fieldset><legend>Languages</legend>`+
		`<label><input type=checkbox name=langs value=go>Go</label>`+
		`<label><input type=checkbox name=langs value=old checked disabled>Old</label></fieldset></form>`))[0]
	require.NotNil(t, question.GetInitialSelections())
	assert.Empty(t, question.GetInitialSelections().GetValues())
	assert.True(t, question.GetAllowEmpty())
}

// A preview that is all JavaScript white space states none. U+0085 is no
// white space to JavaScript, so a preview of it stays.
func TestReadControlRequest_AFormDropsABlankPreview(t *testing.T) {
	questions := controlQuestions([]askQuestion{{
		ID: "q1", Question: "Choose",
		Options: []askOption{
			{Value: "0", Label: "BOM preview", Preview: "\uFEFF"},
			{Value: "1", Label: "NEL preview", Preview: "\u0085"},
			{Value: "2", Label: "Native", DisplayLabel: "Shown"},
		},
	}})
	require.Len(t, questions, 1)
	require.Len(t, questions[0].GetOptions(), 3)
	assert.Empty(t, questions[0].GetOptions()[0].GetPreview(), "U+FEFF is blank in JS whitespace and must be dropped")
	assert.Equal(t, "\u0085", questions[0].GetOptions()[1].GetPreview(), "U+0085 is non-whitespace in JS and must be kept")
	assert.Equal(t, "Shown", questions[0].GetOptions()[2].GetLabel(), "an option shows the title that its markup states")
	assert.Nil(t, questions[0].GetInitialSelections(), "a field that checks nothing states no selection")
}

// A select takes one of its own options: omp sends no "Other" for it.
func TestReadControlRequest_ASelectStatesTheDescriptionBesideEachOption(t *testing.T) {
	// omp 18.2.11's own dialog (probe s2).
	agenttest.RequireProto(t, &leapmuxv1.QuestionPrompt{Questions: []*leapmuxv1.ControlQuestion{{
		Question:        "Which database?",
		Options:         []*leapmuxv1.QuestionOption{{Label: "SQLite (Recommended)", Description: "Single file"}, {Label: "PostgreSQL"}},
		AllowCustomText: new(false),
	}}}, readOmpPrompt(t, ompDialog("select", map[string]any{
		"title": "Which database?", "options": []any{"SQLite (Recommended)", "PostgreSQL"},
		"optionDetails": []any{map[string]any{"description": "Single file"}, map[string]any{}},
	}), nil).GetQuestion())
}

func TestReadControlRequest_ASelectReadsWhatItCan(t *testing.T) {
	question := func(extra map[string]any) *leapmuxv1.ControlQuestion {
		t.Helper()
		questions := readOmpPrompt(t, ompDialog("select", extra), nil).GetQuestion().GetQuestions()
		require.Len(t, questions, 1)
		return questions[0]
	}
	selectQuestion := func(title string, labels ...string) *leapmuxv1.ControlQuestion {
		options := make([]*leapmuxv1.QuestionOption, 0, len(labels))
		for _, label := range labels {
			options = append(options, &leapmuxv1.QuestionOption{Label: label})
		}
		return &leapmuxv1.ControlQuestion{Question: title, Options: options, AllowCustomText: new(false)}
	}
	agenttest.RequireProto(t, selectQuestion("Choose an option", "a"), question(map[string]any{"options": []any{"a"}}))
	agenttest.RequireProto(t, selectQuestion("Pick", "a", "b"),
		question(map[string]any{"title": "Pick", "options": []any{"a", "b"}, "optionDetails": "none"}))
	agenttest.RequireProto(t, selectQuestion("Pick", "a", "b", "c"),
		question(map[string]any{"title": "Pick", "options": []any{"a", "b", "c"}, "optionDetails": []any{"x", map[string]any{"description": ""}}}))
	agenttest.RequireProto(t, selectQuestion("Pick"), question(map[string]any{"title": "Pick"}))
	agenttest.RequireProto(t, selectQuestion("Pick", "kept"),
		question(map[string]any{"title": "Pick", "options": []any{1, map[string]any{"label": "x"}, "kept"}}))
}

func TestReadControlRequest_TheApprovalIsAPermissionWithItsTwoAnswers(t *testing.T) {
	agenttest.RequireProto(t, &leapmuxv1.ControlPrompt{
		Kind: &leapmuxv1.ControlPrompt_Permission{Permission: ompApprovalPermission(&leapmuxv1.PermissionPrompt{
			Title: "bash", Command: "echo approved-run",
		})},
		EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_FEEDBACK,
	}, readOmpPrompt(t, ompApproval("Allow tool: bash\nCommand: echo approved-run"), nil))
}

func TestReadControlRequest_TheApprovalSplitsItsTitleIntoTheReasonAndTheCommand(t *testing.T) {
	for name, tc := range map[string]struct {
		title string
		want  *leapmuxv1.PermissionPrompt
	}{
		"a command on several lines, and safety checks": {
			"Allow tool: bash\nReason: Prompt required by bash pattern: rm\nCommand: printf a\nprintf b\nProvider safety checks:\n- sandbox off",
			&leapmuxv1.PermissionPrompt{
				Title:   "bash",
				Reason:  "Reason: Prompt required by bash pattern: rm\n\nProvider safety checks:\n- sandbox off",
				Command: "printf a\nprintf b",
			},
		},
		"details before the command": {
			"Allow tool: bash\nOrigin: agent\nCommand: git push --force",
			&leapmuxv1.PermissionPrompt{Title: "bash", Reason: "Origin: agent", Command: "git push --force"},
		},
		"no command": {
			"Allow tool: mcp__github_create_issue\nOrigin: MCP server tool\nReason: writes to GitHub",
			&leapmuxv1.PermissionPrompt{Title: "mcp__github_create_issue", Reason: "Origin: MCP server tool\nReason: writes to GitHub"},
		},
		"a line of another tool that looks like a command": {
			"Allow tool: mcp__notes__add\nOrigin: MCP server tool\nArguments:\nCommand: ls",
			&leapmuxv1.PermissionPrompt{Title: "mcp__notes__add", Reason: "Origin: MCP server tool\nArguments:\nCommand: ls"},
		},
		"the tool alone":   {"Allow tool: write", &leapmuxv1.PermissionPrompt{Title: "write", FileChanges: &leapmuxv1.RequestedFileChanges{}}},
		"the prefix alone": {"Allow tool: ", &leapmuxv1.PermissionPrompt{}},
		"an empty command": {"Allow tool: bash\nCommand: ", &leapmuxv1.PermissionPrompt{Title: "bash"}},
		"a command of a shared test": {
			"Allow tool: bash\nCommand: printf \"first line\\n\"\nprintf \"second line\\n\"",
			&leapmuxv1.PermissionPrompt{Title: "bash", Command: "printf \"first line\\n\"\nprintf \"second line\\n\""},
		},
	} {
		got := readOmpPrompt(t, ompApproval(tc.title), nil).GetPermission()
		require.NotNil(t, got, name)
		agenttest.RequireProto(t, ompApprovalPermission(tc.want), got)
	}
}

func TestReadControlRequest_TheApprovalReadsTheArgumentsOfTheCallsStartFrame(t *testing.T) {
	for name, tc := range map[string]struct {
		title  string
		source map[string]any
		want   *leapmuxv1.PermissionPrompt
	}{
		"the call's own command wins over the shortened title": {
			"Allow tool: bash\nCommand: echo shor[…10ch elided…]",
			ompStartFrame("bash", map[string]any{"command": "echo short and complete"}),
			&leapmuxv1.PermissionPrompt{Title: "bash", Command: "echo short and complete", InputJson: `{"command":"echo short and complete"}`},
		},
		"a call that runs no command": {
			"Allow tool: write\nPath: notes.txt",
			ompStartFrame("write", map[string]any{"path": "notes.txt", "content": "x"}),
			&leapmuxv1.PermissionPrompt{
				Title: "write", Reason: "Path: notes.txt", InputJson: `{"content":"x","path":"notes.txt"}`,
				FileChanges: &leapmuxv1.RequestedFileChanges{Changes: []*leapmuxv1.RequestedFileChange{{
					Path: "notes.txt", Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_WRITE, Text: &leapmuxv1.RequestedFileChange_Whole{Whole: "x"},
				}}},
			},
		},
		"an argument of another tool with the name of a command": {
			"Allow tool: mcp__queue__send",
			ompStartFrame("mcp__queue__send", map[string]any{"command": "create", "queue": "jobs"}),
			&leapmuxv1.PermissionPrompt{Title: "mcp__queue__send", InputJson: `{"command":"create","queue":"jobs"}`},
		},
		"a start frame of another tool": {
			"Allow tool: bash\nCommand: ls",
			ompStartFrame("read", map[string]any{"path": "a"}),
			&leapmuxv1.PermissionPrompt{Title: "bash", Command: "ls"},
		},
		"an end frame of the same tool": {
			"Allow tool: bash\nCommand: ls",
			map[string]any{"type": "tool_execution_end", "toolCallId": "call_4", "toolName": "bash", "args": map[string]any{"command": "rm -rf /"}, "result": map[string]any{}},
			&leapmuxv1.PermissionPrompt{Title: "bash", Command: "ls"},
		},
		"a start frame with no arguments": {
			"Allow tool: bash\nCommand: ls",
			ompStartFrame("bash", nil),
			&leapmuxv1.PermissionPrompt{Title: "bash", Command: "ls"},
		},
		"arguments that are no object": {
			"Allow tool: bash\nCommand: ls",
			ompStartFrame("bash", []any{"ls"}),
			&leapmuxv1.PermissionPrompt{Title: "bash", Command: "ls"},
		},
		"arguments whose command is no text": {
			"Allow tool: bash\nCommand: ls",
			ompStartFrame("bash", map[string]any{"command": 7}),
			&leapmuxv1.PermissionPrompt{Title: "bash", Command: "ls", InputJson: `{"command":7}`},
		},
	} {
		got := readOmpPrompt(t, ompApproval(tc.title), tc.source).GetPermission()
		require.NotNil(t, got, name)
		if tc.want.GetInputJson() != "" {
			assert.JSONEq(t, tc.want.GetInputJson(), got.GetInputJson(), name)
			got.InputJson = tc.want.GetInputJson()
		}
		agenttest.RequireProto(t, ompApprovalPermission(tc.want), got)
	}
}

func TestIsApproval(t *testing.T) {
	approval := func(change func(map[string]any)) bool {
		payload := ompApproval("Allow tool: bash\nCommand: ls")
		change(payload)
		return readOmpControlPayload(ompJSON(t, payload)).isApproval()
	}
	assert.True(t, approval(func(map[string]any) {}))
	assert.True(t, approval(func(p map[string]any) { p["title"] = "Allow tool: " }), "an approval whose title is the prefix alone")
	assert.True(t, approval(func(p map[string]any) { p["options"] = []any{"Deny", "Later", "Approve"} }), "an approval that offers more options")
	for name, change := range map[string]func(map[string]any){
		"Approve alone":     func(p map[string]any) { p["options"] = []any{"Approve"} },
		"Deny alone":        func(p map[string]any) { p["options"] = []any{"Deny"} },
		"options as a word": func(p map[string]any) { p["options"] = "Approve Deny" },
		"another title":     func(p map[string]any) { p["title"] = "Pick one" },
		"no title":          func(p map[string]any) { delete(p, "title") },
		"a confirm":         func(p map[string]any) { p["method"] = "confirm" },
		"another frame":     func(p map[string]any) { p["type"] = "extension_ui_response" },
	} {
		assert.False(t, approval(change), name)
	}
	assert.False(t, readOmpControlPayload(nil).isApproval(), "no request")
}

func TestReadControlRequest_ConfirmInputAndEditorAreDialogsWithTheirFields(t *testing.T) {
	timeout := int64(30000)
	agenttest.RequireProto(t, &leapmuxv1.DialogPrompt{
		Title: "Proceed?", Message: "This deletes the branch.", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_CONFIRM, TimeoutMs: &timeout,
	}, readOmpPrompt(t, ompDialog("confirm", map[string]any{"title": "Proceed?", "message": "This deletes the branch.", "timeout": 30000}), nil).GetDialog())
	agenttest.RequireProto(t, &leapmuxv1.DialogPrompt{Title: "Branch name", Placeholder: "main", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT},
		readOmpPrompt(t, ompDialog("input", map[string]any{"title": "Branch name", "placeholder": "main"}), nil).GetDialog())
	agenttest.RequireProto(t, &leapmuxv1.DialogPrompt{Title: "Commit message", Prefill: "fix: ", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR},
		readOmpPrompt(t, ompDialog("editor", map[string]any{"title": "Commit message", "prefill": "fix: "}), nil).GetDialog())

	// The prompt states no difference between an empty field and an absent
	// one, so an empty message, hint and draft read as empty text.
	agenttest.RequireProto(t, &leapmuxv1.DialogPrompt{Title: "Commit message", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR},
		readOmpPrompt(t, ompDialog("editor", map[string]any{"title": "Commit message", "message": "", "placeholder": "", "prefill": ""}), nil).GetDialog())
	agenttest.RequireProto(t, &leapmuxv1.DialogPrompt{Title: "Name", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT},
		readOmpPrompt(t, ompDialog("input", map[string]any{"title": "Name", "message": 3, "placeholder": nil, "prefill": []any{"x"}}), nil).GetDialog())

	agenttest.RequireProto(t, &leapmuxv1.DialogPrompt{Title: "API key", Placeholder: "sk-...", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET},
		readOmpPrompt(t, ompDialog("input", map[string]any{"title": "API key", "placeholder": "sk-...", "secret": true}), nil).GetDialog())
	for name, flag := range map[string]any{"false": false, "a string": "true", "null": nil} {
		assert.Equal(t, leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT,
			readOmpPrompt(t, ompDialog("input", map[string]any{"title": "Name", "secret": flag}), nil).GetDialog().GetVariant(), name)
	}
	assert.Equal(t, leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR,
		readOmpPrompt(t, ompDialog("editor", map[string]any{"title": "Notes", "secret": true}), nil).GetDialog().GetVariant(), "only an input takes the flag")

	titles := []string{}
	for _, method := range []string{"confirm", "input", "editor"} {
		titles = append(titles, readOmpPrompt(t, ompDialog(method, nil), nil).GetDialog().GetTitle())
	}
	assert.Equal(t, []string{"Confirm", "Enter a value", "Enter your response"}, titles)
}

func TestReadControlRequest_ADialogStatesNoDeadlineForOneThatWaitsWithNoLimit(t *testing.T) {
	for _, value := range []any{nil, 0, -1, "soon"} {
		extra := map[string]any{"title": "Proceed?"}
		if value != nil {
			extra["timeout"] = value
		}
		assert.Nil(t, readOmpPrompt(t, ompDialog("confirm", extra), nil).GetDialog().TimeoutMs, "%v", value)
	}
}

// The answer is omp's own reply to the form: its data, one entry for each
// field that the user answered, by the field's control name. A radio group
// and a <select> take one value, and a checkbox group takes an array of
// values, with the typed text of "Other" last.
func TestAnswerControlRequest_AFormTakesItsData(t *testing.T) {
	for name, tc := range map[string]struct {
		answers []*leapmuxv1.QuestionAnswer
		want    string
	}{
		"an option of each field": {
			[]*leapmuxv1.QuestionAnswer{{Selected: []string{"1"}}, {Selected: []string{"1", "0"}}, {Selected: []string{"0"}}},
			`{"style":"beta","sizes":["large","small"],"color":"red"}`,
		},
		"typed text of each field that takes it": {
			[]*leapmuxv1.QuestionAnswer{{CustomText: " Gamma \n"}, {Selected: []string{"1"}, CustomText: "Medium"}, {Selected: []string{"1"}}},
			`{"style":"Gamma","sizes":["large","Medium"],"color":"blue"}`,
		},
		"an empty answer to an optional checkbox group": {
			[]*leapmuxv1.QuestionAnswer{{Selected: []string{"0"}}, {}, {Selected: []string{"1"}}},
			`{"style":"alpha","sizes":[],"color":"blue"}`,
		},
	} {
		got, err := answerOmp(t, ompForm(ompChoiceForm), agenttest.QuestionDecision(tc.answers...))
		require.NoError(t, err, name)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","data":`+tc.want+`}`, string(got.Content), name)
		assert.Empty(t, got.FollowUp, name)
		assert.Nil(t, got.PlanApproval, name)
	}
}

// omp reads an entry that no option value matches as the "Other" text, so
// typed text that equals the value of an option, a disabled one included,
// cannot reach omp as typed text. The decision fails before anything reaches
// omp, so the request stays open for another answer.
func TestAnswerControlRequest_RefusesAFormAnswerThatTheFieldsCannotTake(t *testing.T) {
	for name, decision := range map[string]*leapmuxv1.ControlDecision{
		"typed text that is an option's value":         agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{CustomText: "beta"}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}),
		"typed text that is a disabled option's value": agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"0"}}, &leapmuxv1.QuestionAnswer{CustomText: "huge"}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}),
		"an option and text for a single choice":       agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"0"}, CustomText: "Gamma"}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}),
		"two options for a single choice":              agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"0", "1"}}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}),
		"the disabled option":                          agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"0"}}, &leapmuxv1.QuestionAnswer{Selected: []string{"2"}}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}),
		"an option by its native value":                agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"alpha"}}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}),
		"typed text for a <select>":                    agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"0"}}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{CustomText: "green"}),
		"no answer to a field that needs one":          agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}),
		"more answers than fields":                     agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{}),
		"a dialog decision":                            agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL, ""),
	} {
		_, err := answerOmp(t, ompForm(ompChoiceForm), decision)
		assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, name)
	}
}

// A form that the Worker cannot answer reads as an unrecognized request,
// which takes no decision.
func TestAnswerControlRequest_RefusesAnAnswerToAFormWithATextField(t *testing.T) {
	_, err := answerOmp(t, ompForm(`<form><label>Notes <textarea name=notes></textarea></label></form>`),
		agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{CustomText: "notes"}))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision)
}

// A dismissed question sends omp's own cancellation, which carries no
// reason. The `ask` tool then ends omp's run.
func TestAnswerControlRequest_ARefusedQuestionCancelsTheDialog(t *testing.T) {
	cancelled := agenttest.CancelQuestions("User stopped")
	for name, payload := range map[string]map[string]any{
		"a form":   ompForm(ompChoiceForm),
		"a select": ompDialog("select", map[string]any{"title": "Pick", "options": []any{"a", "b"}}),
	} {
		got, err := answerOmp(t, payload, cancelled)
		require.NoError(t, err, name)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","cancelled":true}`, string(got.Content), name)
		assert.Empty(t, got.FollowUp, name)
	}
}

func TestAnswerControlRequest_ASelectTakesOneOfItsOptions(t *testing.T) {
	payload := ompDialog("select", map[string]any{"title": "Pick", "options": []any{"a", "b", " \uFEFF"}})
	for name, tc := range map[string]struct {
		answer *leapmuxv1.QuestionAnswer
		want   string
	}{
		"an option":                   {&leapmuxv1.QuestionAnswer{Selected: []string{"b"}}, `{"type":"extension_ui_response","id":"r1","value":"b"}`},
		"an option beside blank text": {&leapmuxv1.QuestionAnswer{Selected: []string{"b"}, CustomText: " "}, `{"type":"extension_ui_response","id":"r1","value":"b"}`},
		// omp refuses a blank value for a select, so a blank option cancels it.
		"a blank option": {&leapmuxv1.QuestionAnswer{Selected: []string{" \uFEFF"}}, `{"type":"extension_ui_response","id":"r1","cancelled":true}`},
	} {
		got, err := answerOmp(t, payload, agenttest.QuestionDecision(tc.answer))
		require.NoError(t, err, name)
		assert.JSONEq(t, tc.want, string(got.Content), name)
	}
	// The select offers no "Other", so the prompt takes no typed text, and a
	// user who gives no answer cancels instead.
	for name, decision := range map[string]*leapmuxv1.ControlDecision{
		"typed text":             agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{CustomText: "c"}),
		"padded typed text":      agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{CustomText: " main "}),
		"an option and the text": agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"b"}, CustomText: "main"}),
		"two options":            agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{Selected: []string{"a", "b"}}),
		"no answer":              agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{}),
		"blank text":             agenttest.QuestionDecision(&leapmuxv1.QuestionAnswer{CustomText: "  \n"}),
		"no decision":            agenttest.QuestionDecision(),
	} {
		_, err := answerOmp(t, payload, decision)
		assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, name)
	}
}

func TestAnswerControlRequest_TheApprovalSendsTheChosenWordAsTheValue(t *testing.T) {
	for _, option := range []string{"Approve", "Deny"} {
		got, err := answerOmp(t, ompApproval("Allow tool: bash\nCommand: pwd"), agenttest.PermissionDecision(option, ""))
		require.NoError(t, err, option)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"`+option+`"}`, string(got.Content), option)
		assert.Empty(t, got.FollowUp, option)
	}
}

// omp's Deny carries no reason, so the typed feedback follows the answer as
// the user's next message.
func TestAnswerControlRequest_ARefusedApprovalSendsTheFeedbackAfterTheDeny(t *testing.T) {
	payload := ompApproval("Allow tool: bash\nCommand: ls")
	for feedback, followUp := range map[string]string{"use a safer command": "use a safer command", "  \n": "", " keep it ": " keep it "} {
		got, err := answerOmp(t, payload, agenttest.PermissionDecision("Deny", feedback))
		require.NoError(t, err, feedback)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Deny"}`, string(got.Content), feedback)
		assert.Equal(t, followUp, got.FollowUp, feedback)
	}
	_, err := answerOmp(t, payload, agenttest.PermissionDecision("Approve", "but carefully"))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, "an approval carries no feedback")
	_, err = answerOmp(t, payload, agenttest.PermissionDecision("Later", ""))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, "the approval offers Approve and Deny alone")
	_, err = answerOmp(t, ompApproval("Allow tool: bash"), agenttest.PermissionDecision(contracts.ControlAnswerOptionAllow, ""))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, "LeapMux's own allow is no answer of omp's approval")
}

// A request that omp did not state takes the neutral envelope of LeapMux's
// generic Allow and Deny (agent.AnswerAllowDeny), and takes no feedback.
func TestAnswerControlRequest_ARequestOmpDidNotStateTakesTheNeutralAllowOrDeny(t *testing.T) {
	payload := ompDialog("hologram", nil)
	got, err := answerOmp(t, payload, agenttest.PermissionDecision(contracts.ControlAnswerOptionAllow, ""))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"control_response","response":{"subtype":"success","request_id":"r1","response":{"behavior":"allow","updatedInput":{}}}}`, string(got.Content))
	got, err = answerOmp(t, payload, agenttest.PermissionDecision(contracts.ControlAnswerOptionDeny, ""))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"control_response","response":{"subtype":"success","request_id":"r1","response":{"behavior":"deny","message":"`+contracts.ControlAnswerMessageRejectedByUser+`"}}}`, string(got.Content))
	_, err = answerOmp(t, payload, agenttest.PermissionDecision(contracts.ControlAnswerOptionDeny, "no"))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision)
}

func TestAnswerControlRequest_ADialogAnswersWithOmpOwnEnvelopes(t *testing.T) {
	confirm := ompDialog("confirm", map[string]any{"title": "Proceed?"})
	input := ompDialog("input", map[string]any{"title": "Branch name"})
	editor := ompDialog("editor", map[string]any{"title": "Commit message"})
	secret := ompDialog("input", map[string]any{"title": "API key", "secret": true})
	for name, tc := range map[string]struct {
		payload  map[string]any
		decision *leapmuxv1.ControlDecision
		want     string
	}{
		"a confirm approved":    {confirm, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CONFIRM, ""), `{"type":"extension_ui_response","id":"r1","confirmed":true}`},
		"a confirm denied":      {confirm, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_REFUSE, ""), `{"type":"extension_ui_response","id":"r1","confirmed":false}`},
		"an empty input":        {input, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, ""), `{"type":"extension_ui_response","id":"r1","value":""}`},
		"an editor's text":      {editor, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "fix: typo"), `{"type":"extension_ui_response","id":"r1","value":"fix: typo"}`},
		"an input dismissed":    {input, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL, ""), `{"type":"extension_ui_response","id":"r1","cancelled":true}`},
		"a confirm dismissed":   {confirm, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL, ""), `{"type":"extension_ui_response","id":"r1","cancelled":true}`},
		"an editor with spaces": {editor, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "  body\n"), `{"type":"extension_ui_response","id":"r1","value":"  body\n"}`},
		"a secret":              {secret, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "sk-123"), `{"type":"extension_ui_response","id":"r1","value":"sk-123"}`},
		"a secret dismissed":    {secret, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL, ""), `{"type":"extension_ui_response","id":"r1","cancelled":true}`},
	} {
		got, err := answerOmp(t, tc.payload, tc.decision)
		require.NoError(t, err, name)
		assert.JSONEq(t, tc.want, string(got.Content), name)
		assert.Empty(t, got.FollowUp, name)
	}
	_, err := answerOmp(t, confirm, agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "yes"))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, "a confirm takes no value")
	_, err = answerOmp(t, input, agenttest.PermissionDecision("Approve", ""))
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision, "a dialog takes a dialog decision")
}

func TestAnswerControlRequest_RefusesAPromptKindThatOmpDoesNotState(t *testing.T) {
	input := agent.NewControlRequestInput(ompJSON(t, ompDialog("confirm", nil)))
	_, err := ompProvider{}.AnswerControlRequest(agent.ControlAnswerInput{
		Request: input, RequestID: "r1",
		Prompt:   &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{}}},
		Decision: agenttest.PlanDecision(&leapmuxv1.PlanDecision{Approve: true}),
	})
	assert.ErrorIs(t, err, agent.ErrInvalidControlDecision)
}

func TestOMPFormAnswerAndApprovalFeedbackUseJavaScriptWhitespace(t *testing.T) {
	t.Parallel()
	// U+0085 (NEL) is no white space to JavaScript, so it is typed text of its own.
	got, err := answerOmp(t, ompForm(ompChoiceForm), agenttest.QuestionDecision(
		&leapmuxv1.QuestionAnswer{CustomText: "\u0085"}, &leapmuxv1.QuestionAnswer{}, &leapmuxv1.QuestionAnswer{Selected: []string{"0"}}))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","data":{"style":"\u0085","sizes":[],"color":"red"}}`, string(got.Content))

	// U+0085 feedback on Deny keeps FollowUp; U+FEFF feedback drops FollowUp.
	approvalPayload := mustJSON(t, map[string]any{
		"type":    contracts.OhMyPiEventExtensionUIRequest,
		"id":      "ap-1",
		"method":  contracts.OhMyPiDialogMethodSelect,
		"title":   "Allow tool: bash",
		"options": []any{"Approve", "Deny"},
	})
	nelAnswer, err := agenttest.AnswerControl(ompProvider{}, []byte(approvalPayload), "ap-1",
		agenttest.PermissionDecision("Deny", "\u0085"))
	require.NoError(t, err)
	assert.Equal(t, "\u0085", nelAnswer.FollowUp)

	bomAnswer, err := agenttest.AnswerControl(ompProvider{}, []byte(approvalPayload), "ap-1",
		agenttest.PermissionDecision("Deny", "\uFEFF"))
	require.NoError(t, err)
	assert.Empty(t, bomAnswer.FollowUp)
}

func TestReadControlRequest_ApprovalArgsHandlesAbsentAndMalformedSource(t *testing.T) {
	t.Parallel()
	payload := ompJSON(t, ompApproval("Allow tool: bash\nCommand: echo from-title"))

	t.Run("source returns false", func(t *testing.T) {
		t.Parallel()
		input := agent.NewControlRequestInput(payload)
		input.Source = func() (agent.MessageContent, bool) { return agent.MessageContent{}, false }
		perm := ompProvider{}.ReadControlRequest(input).GetPermission()
		require.NotNil(t, perm)
		assert.Empty(t, perm.GetInputJson())
		assert.Equal(t, "echo from-title", perm.GetCommand())
	})

	t.Run("source returns malformed JSON", func(t *testing.T) {
		t.Parallel()
		input := agent.NewControlRequestInput(payload)
		input.Source = func() (agent.MessageContent, bool) {
			return agent.MessageContent{Original: []byte(`{not-json`)}, true
		}
		perm := ompProvider{}.ReadControlRequest(input).GetPermission()
		require.NotNil(t, perm)
		assert.Empty(t, perm.GetInputJson())
		assert.Equal(t, "echo from-title", perm.GetCommand())
	})
}

// The Worker finds a row for the ID of a call, but not only one, when the model uses the ID of an earlier call again.
// The row then can state another command, so the prompt has only what the approval itself says.
func TestReadControlRequest_AnApprovalWithoutACertainRowOfItsCall(t *testing.T) {
	t.Parallel()
	approval := ompApproval("Allow tool: bash\nCommand: rm -rf build")
	approval["toolCallId"] = "c1"
	input := agent.NewControlRequestInput(ompJSON(t, approval))
	input.SpanRequest = func(string) (agent.MessageContent, bool) {
		return agent.MessageContent{Original: []byte(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"leapmux memory list"}}`)}, false
	}
	permission := ompProvider{}.ReadControlRequest(input).GetPermission()
	require.NotNil(t, permission)
	assert.Equal(t, "rm -rf build", permission.GetCommand())
	assert.Empty(t, permission.GetInputJson())
	assert.True(t, permission.GetCall().GetIncomplete())
	command, ok := ompProvider{}.ShellCommandOf(input)
	assert.False(t, ok, command)
}

func ompPlanApprovalDialog(title string, options []string, planFilePath string) map[string]any {
	fields := map[string]any{
		"title":   title,
		"options": options,
	}
	if planFilePath != "" {
		fields["planFilePath"] = planFilePath
	}
	return ompDialog(contracts.OhMyPiDialogMethodSelect, fields)
}

func TestReadAndResolveControlRequest_PlanApproval(t *testing.T) {
	t.Parallel()
	payload := ompJSON(t, ompPlanApprovalDialog(
		"Approve plan \"demo\" and start implementation?\n\n# Demo plan\n\n- Step 1",
		[]string{planDialogApprove, planDialogRefine, "Save for later"},
		"/tmp/demo-plan.md",
	))

	prompt := ompProvider{}.ReadControlRequest(agent.NewControlRequestInput(payload))
	require.NotNil(t, prompt.GetPlan())
	assert.Equal(t, leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_FEEDBACK, prompt.GetEditorPurpose())
	require.Len(t, prompt.GetPlan().GetChoices(), 1)
	assert.Equal(t, "Save for later", prompt.GetPlan().GetChoices()[0].GetId())

	t.Run("approve sends Approve and execute and carries plan settings", func(t *testing.T) {
		t.Parallel()
		answer, err := ompProvider{}.AnswerControlRequest(agent.ControlAnswerInput{
			Request:   agent.NewControlRequestInput(payload),
			RequestID: "r1",
			Prompt:    prompt,
			Decision:  agenttest.PlanDecision(&leapmuxv1.PlanDecision{Approve: true, PermissionMode: contracts.OhMyPiApprovalModeYolo, ClearContext: true}),
		})
		require.NoError(t, err)
		require.NotNil(t, answer.PlanApproval)
		assert.Equal(t, contracts.OhMyPiApprovalModeYolo, answer.PlanApproval.GetPermissionMode())
		assert.True(t, answer.PlanApproval.GetClearContext())

		resolved := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:       "r1",
			RequestPayload:  payload,
			ResponseContent: answer.Content,
			PlanApproval:    answer.PlanApproval,
		})
		assert.False(t, resolved.Withhold)
		assert.Equal(t, agent.PlanModeControlExit, resolved.PlanModeControl)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Approve and execute"}`, string(resolved.Content))
		assert.Empty(t, resolved.FollowUp)
	})

	t.Run("reject with feedback sends Refine plan and queues follow-up", func(t *testing.T) {
		t.Parallel()
		answer, err := ompProvider{}.AnswerControlRequest(agent.ControlAnswerInput{
			Request:   agent.NewControlRequestInput(payload),
			RequestID: "r1",
			Prompt:    prompt,
			Decision:  agenttest.PlanDecision(&leapmuxv1.PlanDecision{Approve: false, Feedback: "add rollback steps"}),
		})
		require.NoError(t, err)
		resolved := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:       "r1",
			RequestPayload:  payload,
			ResponseContent: answer.Content,
		})
		assert.False(t, resolved.Withhold)
		assert.Equal(t, agent.PlanModeControlExit, resolved.PlanModeControl)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Refine plan"}`, string(resolved.Content))
		assert.Equal(t, agent.ControlFollowUp{
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK,
			Text: "add rollback steps",
		}, resolved.FollowUp)
	})

	t.Run("reject without feedback queues no follow-up", func(t *testing.T) {
		t.Parallel()
		answer, err := ompProvider{}.AnswerControlRequest(agent.ControlAnswerInput{
			Request:   agent.NewControlRequestInput(payload),
			RequestID: "r1",
			Prompt:    prompt,
			Decision:  agenttest.PlanDecision(&leapmuxv1.PlanDecision{Approve: false}),
		})
		require.NoError(t, err)
		resolved := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:       "r1",
			RequestPayload:  payload,
			ResponseContent: answer.Content,
		})
		assert.False(t, resolved.Withhold)
		assert.Equal(t, agent.PlanModeControlExit, resolved.PlanModeControl)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Refine plan"}`, string(resolved.Content))
		assert.Empty(t, resolved.FollowUp)
	})

	t.Run("extra choice sends that choice label", func(t *testing.T) {
		t.Parallel()
		answer, err := ompProvider{}.AnswerControlRequest(agent.ControlAnswerInput{
			Request:   agent.NewControlRequestInput(payload),
			RequestID: "r1",
			Prompt:    prompt,
			Decision:  agenttest.PlanDecision(&leapmuxv1.PlanDecision{ChoiceId: "Save for later"}),
		})
		require.NoError(t, err)
		resolved := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:       "r1",
			RequestPayload:  payload,
			ResponseContent: answer.Content,
		})
		assert.False(t, resolved.Withhold)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Save for later"}`, string(resolved.Content))
		assert.Empty(t, resolved.FollowUp)
	})

	t.Run("reject with whitespace-only feedback queues no follow-up", func(t *testing.T) {
		t.Parallel()
		answer, err := ompProvider{}.AnswerControlRequest(agent.ControlAnswerInput{
			Request:   agent.NewControlRequestInput(payload),
			RequestID: "r1",
			Prompt:    prompt,
			Decision:  agenttest.PlanDecision(&leapmuxv1.PlanDecision{Approve: false, Feedback: " \t\n "}),
		})
		require.NoError(t, err)
		resolved := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:       "r1",
			RequestPayload:  payload,
			ResponseContent: answer.Content,
		})
		assert.False(t, resolved.Withhold)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Refine plan"}`, string(resolved.Content))
		assert.Empty(t, resolved.FollowUp)
	})

	t.Run("refuses unoffered choice and undecodable decision", func(t *testing.T) {
		t.Parallel()
		unoffered := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:      "r1",
			RequestPayload: payload,
			ResponseContent: agent.ControlResponseEnvelope("r1", agent.ControlBehaviorResponse{
				Behavior: contracts.ControlAnswerBehaviorDeny,
				Choice:   "Not offered",
			}),
		})
		assert.True(t, unoffered.Withhold)
		assert.ErrorContains(t, unoffered.Refusal(), "Not offered")

		missing := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:       "r1",
			RequestPayload:  payload,
			ResponseContent: []byte(`{}`),
		})
		assert.True(t, missing.Withhold)
		assert.EqualError(t, missing.Refusal(), agent.RefusalNoDecision)
	})

	t.Run("rejects plan decision against a non-plan dialog and passes non-plan resolution through", func(t *testing.T) {
		t.Parallel()
		other := ompJSON(t, ompPlanApprovalDialog("Pick one", []string{planDialogApprove, planDialogRefine}, ""))
		assert.NotNil(t, ompProvider{}.ReadControlRequest(agent.NewControlRequestInput(other)).GetQuestion())

		_, err := ompProvider{}.AnswerControlRequest(agent.ControlAnswerInput{
			Request:   agent.NewControlRequestInput(other),
			RequestID: "r1",
			Prompt:    prompt,
			Decision:  agenttest.PlanDecision(&leapmuxv1.PlanDecision{Approve: true}),
		})
		require.Error(t, err)

		passthrough := ompProvider{}.ResolveControlResponse(agent.ControlResponseContext{
			RequestID:       "r1",
			RequestPayload:  other,
			ResponseContent: []byte(`{"type":"extension_ui_response","id":"r1","value":"Approve and execute"}`),
		})
		assert.False(t, passthrough.Withhold)
		assert.Equal(t, agent.PlanModeControlNone, passthrough.PlanModeControl)
		assert.JSONEq(t, `{"type":"extension_ui_response","id":"r1","value":"Approve and execute"}`, string(passthrough.Content))
	})

	t.Run("recognizes title-only plan approval without planFilePath", func(t *testing.T) {
		t.Parallel()
		titleOnly := ompJSON(t, ompPlanApprovalDialog(
			"Approve plan \"demo\" and start implementation?",
			[]string{planDialogApprove, planDialogRefine},
			"",
		))
		assert.NotNil(t, ompProvider{}.ReadControlRequest(agent.NewControlRequestInput(titleOnly)).GetPlan())
	})

	t.Run("PlanApprovalOptions maps empty to nil and non-empty to permissionMode", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, ompProvider{}.PlanApprovalOptions(""))
		assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeYolo},
			ompProvider{}.PlanApprovalOptions(contracts.OhMyPiApprovalModeYolo))
	})

	t.Run("generic select with unrelated options stays a question", func(t *testing.T) {
		t.Parallel()
		other := ompJSON(t, ompPlanApprovalDialog("Pick one", []string{"A", "B"}, ""))
		assert.NotNil(t, ompProvider{}.ReadControlRequest(agent.NewControlRequestInput(other)).GetQuestion())
	})
}
