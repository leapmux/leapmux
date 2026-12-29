package cmd

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func fileChangePrompt(t *testing.T, changes string) *leapmuxv1.ControlPrompt {
	t.Helper()
	permission := &leapmuxv1.PermissionPrompt{Title: "Edit", InputJson: `{"file_path":"/r/a.ts"}`, FileChanges: &leapmuxv1.RequestedFileChanges{}}
	require.NoError(t, protojson.Unmarshal([]byte(changes), permission.GetFileChanges()))
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: permission}}
}

func TestControlRequestList_RenderTextOfFileChanges(t *testing.T) {
	const head = "request c1 of agent ag-1: permission\n  title: Edit\n  changes:\n"
	for name, tc := range map[string]struct{ changes, want string }{
		"an edit": {`{"changes":[{"path":"/r/a.ts","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"a\n\nb","after":"c"}}]}`,
			"    edit /r/a.ts\n      -a\n      -\n      -b\n      +c\n"},
		"an edit of every place, with another argument": {`{"changes":[{"path":"/r/a.ts","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"a","after":"","everywhere":true}}],"otherArgumentsJson":"{\"x\":1}"}`,
			"    edit /r/a.ts (every place with this text)\n      -a\n  other arguments: {\"x\":1}\n"},
		"a line break that goes away": {`{"changes":[{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"# admins only\n","after":"# admins only"}}]}`,
			"    edit a\n      -# admins only\n      +# admins only\n      \\ No line break at the end of this text\n"},
		"a change that no screen shows": {`{"changes":[{"path":"a\u202e","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"x\r\ny","after":"x\ny\u200b"}}]}`,
			"    edit a\\u{202e}\n      -x\\r\n      -y\n      +x\n      +y\\u{200b}\n"},
		"every other operation": {`{"changes":[
			{"path":"w","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"},
			{"path":"empty","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":""},
			{"path":"n","operation":"REQUESTED_FILE_OPERATION_ADD","whole":"one"},
			{"path":"gone","operation":"REQUESTED_FILE_OPERATION_DELETE","whole":"last\n"},
			{"path":"gone too","operation":"REQUESTED_FILE_OPERATION_DELETE"},
			{"path":"to","previousPath":"from","operation":"REQUESTED_FILE_OPERATION_MOVE"},
			{"path":"h","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-a\n+b\n"},
			{"path":"nb","operation":"REQUESTED_FILE_OPERATION_EDIT","part":"x = 1"},
			{"path":"u"}]}`,
			"    write w (replaces the whole text of a file that exists)\n      +one\n      +two\n" +
				"    write empty (replaces the whole text of a file that exists)\n" +
				"    add n\n      +one\n" +
				"    delete gone\n      -last\n" +
				"    delete gone too\n" +
				"    move from -> to\n" +
				"    edit h\n      @@ -1 +1 @@\n      -a\n      +b\n" +
				"    edit nb (the agent does not send the old text)\n      +x = 1\n" +
				"    unknown u (the agent does not say what changes)\n"},
		"a patch":               {`{"patch":"*** Begin Patch\n*** End Patch"}`, "    *** Begin Patch\n    *** End Patch\n"},
		"a change without file": {`{}`, "    The agent does not say which files it changes.\n"},
	} {
		assert.Equal(t, head+tc.want+"  options:\n", renderRequests(t, pendingRequest("c1", fileChangePrompt(t, tc.changes))), name)
	}
}

func TestControlRequestRowOf_FileChanges(t *testing.T) {
	row := controlRequestRowOf("ag-1", pendingRequest("c1", fileChangePrompt(t, `{"changes":[
		{"path":"a","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"","after":"x"}},
		{"path":"b","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":""},{"path":"c"}],"otherArgumentsJson":"{\"x\":1}"}`)))
	got, err := json.Marshal(row.Permission.FileChanges)
	require.NoError(t, err)
	assert.JSONEq(t, `{"changes":[{"operation":"edit","path":"a","before":"","after":"x"},{"operation":"write","path":"b","whole":""},{"operation":"unknown","path":"c"}],"other_arguments":{"x":1}}`, string(got),
		"an empty text is a text, and no text is absent")
	assert.JSONEq(t, `{"file_path":"/r/a.ts"}`, string(row.Permission.Input), "the arguments stay complete in JSON")
	assert.Nil(t, controlRequestRowOf("ag-1", pendingRequest("c1", permissionPrompt())).Permission.FileChanges)
}

// A path with a line break must not look like the options of the request, or like a second request.
func TestControlRequestList_RenderTextOfAPathWithALineBreak(t *testing.T) {
	got := renderRequests(t, pendingRequest("c1", fileChangePrompt(t, `{"changes":[
		{"path":"/r/a  b\n  options:\n    1  allow_once  Allow\nrequest c2 of agent ag-1: permission","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"x"},
		{"path":"/r/new\r\nname","previousPath":"/r/old\nname","operation":"REQUESTED_FILE_OPERATION_MOVE"}]}`)))
	assert.Contains(t, got, `    write /r/a  b\u{a}  options:\u{a}    1  allow_once  Allow\u{a}request c2 of agent ag-1: permission (replaces the whole text of a file that exists)`+"\n      +x\n")
	assert.Contains(t, got, `    move /r/old\u{a}name -> /r/new\r\u{a}name`+"\n")
	assert.Equal(t, 1, strings.Count(got, "\n  options:\n"))
	assert.Equal(t, 1, strings.Count("\n"+got, "\nrequest "))
}

// The command line has no chat, so it prints what the request leaves to the row of the call.
func TestControlRequestRowOf_Call(t *testing.T) {
	prompt := func(call *leapmuxv1.PermissionCall) *leapmuxv1.ControlPrompt {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{Title: "bash", InputJson: `{"a":1}`, Call: call}}}
	}
	assert.Equal(t, "request c1 of agent ag-1: permission\n  title:   bash\n  command: rm x\n  input:   {\"timeout\":5}\n  options:\n",
		renderRequests(t, pendingRequest("c1", prompt(&leapmuxv1.PermissionCall{Command: "rm x", InputJson: `{"timeout":5}`}))))
	assert.Contains(t, renderRequests(t, pendingRequest("c1", prompt(&leapmuxv1.PermissionCall{Command: "ls \u202e\x1b[2Kx 👩‍💻"}))), "  command: ls \\u{202e}\\u{1b}[2Kx 👩‍💻\n", "the user approves what the terminal does not show")
	assert.Equal(t, "request c1 of agent ag-1: permission\n  title: bash\n  input: {\"a\":1}\n  LeapMux does not know every argument of this call.\n  options:\n",
		renderRequests(t, pendingRequest("c1", prompt(&leapmuxv1.PermissionCall{Incomplete: true}))))
}

// The table of hidden characters that the app shares with this command.
func TestVisibleText_Conformance(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "hidden_characters_conformance.json"))
	require.NoError(t, err)
	type visible struct{ Name, Text, Shown string }
	var corpus struct {
		Cases      []visible `json:"cases"`
		CodeCases  []visible `json:"code_cases"`
		PatchCases []visible `json:"patch_cases"`
		ProseFiles []string  `json:"prose_files"`
		CodeFiles  []string  `json:"code_files"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)
	require.NotEmpty(t, corpus.CodeCases)
	require.NotEmpty(t, corpus.PatchCases)
	for _, tc := range corpus.Cases {
		assert.Equal(t, tc.Shown, visibleText(tc.Text), tc.Name)
		assert.Equal(t, tc.Shown, visibleText(tc.Shown), "a text that has its signs stays the same: %s", tc.Name)
	}
	for _, tc := range append(corpus.Cases, corpus.CodeCases...) {
		assert.Equal(t, tc.Shown, visibleCode(tc.Text), tc.Name)
		assert.Equal(t, tc.Shown, visibleText(tc.Shown), "the whole output gets its signs after the parts: %s", tc.Name)
	}
	for _, tc := range corpus.PatchCases {
		assert.Equal(t, tc.Shown, visiblePatch(tc.Text), tc.Name)
	}
	require.NotEmpty(t, corpus.ProseFiles)
	require.NotEmpty(t, corpus.CodeFiles)
	for _, file := range corpus.ProseFiles {
		assert.True(t, isProseFile(file), file)
	}
	for _, file := range corpus.CodeFiles {
		assert.False(t, isProseFile(file), file)
	}
}

// A no-break space in a command is a part of a word. In a sentence, it is an ordinary part of the text.
func TestControlRequestList_RenderTextShowsSpacesInCode(t *testing.T) {
	t.Parallel()
	const bad, sign = "a\u00a0b", `a\u{a0}b`
	permission := func(p *leapmuxv1.PermissionPrompt) string {
		return renderRequests(t, pendingRequest("c1", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: p}}))
	}
	assert.Equal(t, "request c1 of agent ag-1: permission\n  title:             "+bad+"\n  reason:            "+bad+"\n  text:              "+bad+"\n  command:           "+sign+"\n  working directory: /"+sign+"\n  input:             {\"x\":\""+sign+"\"}\n  options:\n",
		permission(&leapmuxv1.PermissionPrompt{Title: bad, Reason: bad, Text: bad, Command: bad, WorkingDirectory: "/" + bad, InputJson: `{"x":"` + bad + `"}`}))

	change := func(path string) *leapmuxv1.RequestedFileChange {
		return &leapmuxv1.RequestedFileChange{Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT}
	}
	replacement, whole, hunks, part, prose := change(bad+".ts"), change("b.ts"), change("c.ts"), change("d.ts"), change(bad+".md")
	replacement.Text = &leapmuxv1.RequestedFileChange_Replacement{Replacement: &leapmuxv1.TextReplacement{Before: "x", After: bad}}
	whole.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: bad}
	hunks.Text = &leapmuxv1.RequestedFileChange_Hunks{Hunks: "@@ -1 +1 @@\n-x\n+" + bad}
	part.Text = &leapmuxv1.RequestedFileChange_Part{Part: bad}
	prose.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: bad}
	shown := permission(&leapmuxv1.PermissionPrompt{FileChanges: &leapmuxv1.RequestedFileChanges{
		Changes: []*leapmuxv1.RequestedFileChange{replacement, whole, hunks, part, prose}, OtherArgumentsJson: `{"x":"` + bad + `"}`,
	}})
	for _, line := range []string{"edit " + sign + ".ts\n      -x\n      +" + sign, "edit b.ts\n      +" + sign, "      +" + sign + "\n    edit d.ts", "edit " + sign + ".md\n      +" + bad + "\n", `other arguments: {"x":"` + sign + `"}`} {
		assert.Contains(t, shown, line)
	}

	patch := "*** Begin Patch\n*** Update File: " + bad + ".md\n@@\n+" + bad + "\n*** Update File: b.ts\n@@\n+" + bad + "\n*** Update File: c.md\n*** Move to: c.sh\n@@\n+" + bad + "\n*** Update File: d.sh\r\n*** Move to: d.md\r\n@@\n+" + bad + "\n*** End Patch\n"
	assert.Equal(t, "*** Begin Patch\n*** Update File: "+sign+".md\n@@\n+"+bad+"\n*** Update File: b.ts\n@@\n+"+sign+"\n*** Update File: c.md\n*** Move to: c.sh\n@@\n+"+sign+"\n*** Update File: d.sh\\r\n*** Move to: d.md\\r\n@@\n+"+bad+"\n*** End Patch\n", visiblePatch(patch))
	assert.Contains(t, permission(&leapmuxv1.PermissionPrompt{FileChanges: &leapmuxv1.RequestedFileChanges{Patch: patch}}), "    +"+sign+"\n    *** Update File: c.md\n")
	assert.Equal(t, sign, visiblePatch(bad), "nobody knows the file")
}

// Each text that a request brings can be the one that the user approves.
func TestControlRequestList_RenderTextShowsHiddenCharacters(t *testing.T) {
	const bad, sign = "a\u202eb\u2028c", `a\u{202e}b\u{2028}c`
	permission := &leapmuxv1.PermissionPrompt{
		Title: "title " + bad, Reason: "reason " + bad, Text: "text " + bad, Command: "command " + bad, WorkingDirectory: "/" + bad,
		Options: []*leapmuxv1.PermissionOption{{OptionId: "yes", Name: "option " + bad, ScopeLabel: "scope " + bad}},
	}
	question := questionPrompt(&leapmuxv1.ControlQuestion{
		Header: "header " + bad, Question: "question " + bad, Context: "context " + bad,
		Options: []*leapmuxv1.QuestionOption{{Label: "label " + bad, Description: "description " + bad}},
	})
	question.GetQuestion().Message = "message " + bad
	for name, tc := range map[string]struct {
		prompt *leapmuxv1.ControlPrompt
		want   []string
	}{
		"a permission": {&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: permission}},
			[]string{"title ", "reason ", "text ", "command ", "/", "option ", "(scope "}},
		"a plan": {&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{
			Text: "text " + bad, Details: []string{"detail " + bad},
			Permissions: []*leapmuxv1.PlanPermission{{Tool: "tool " + bad, Prompt: "prompt " + bad}},
			Choices:     []*leapmuxv1.PlanChoice{{Label: "label " + bad, Description: "description " + bad}},
		}}}, []string{"text ", "detail ", "tool ", "prompt ", "label ", "description "}},
		"a question": {question, []string{"message ", "header ", "question ", "context ", "label ", "description "}},
		"a form": {&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{
			Title: "title " + bad, Description: "description " + bad, Message: "message " + bad, Server: "server " + bad, Url: "https://" + bad, ArgumentNotice: "notice " + bad,
			AcceptChoices: []*leapmuxv1.ElicitationAcceptChoice{{Key: "k", Label: "label " + bad}},
		}}}, []string{"title ", "description ", "message ", "server ", "https://", "notice ", "label "}},
		"a dialog": {&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{
			Title: "title " + bad, Message: "message " + bad, Placeholder: "placeholder " + bad, Prefill: "prefill " + bad,
		}}}, []string{"title ", "message ", "placeholder ", "prefill "}},
	} {
		got := renderRequests(t, pendingRequest("c1", tc.prompt))
		for _, field := range tc.want {
			assert.Contains(t, got, field+sign, name)
		}
	}
	plan := &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{Text: "# Plan\r\n\r\n1. Test\r\n"}}}
	assert.Equal(t, "request c1 of agent ag-1: plan\n  plan:\n    # Plan\n\n    1. Test\n", renderRequests(t, pendingRequest("c1", plan)), "a line end of Windows is no hidden character of a plan")
}
