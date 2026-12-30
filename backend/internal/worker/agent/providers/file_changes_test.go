package providers

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// fileChangeCase is one permission request, and the files that its prompt says the call changes. The requests and the
// rows are the ones that the programs sent in December 2026, with short paths and without the members that no reader
// needs.
type fileChangeCase struct {
	name     string
	provider leapmuxv1.AgentProvider
	request  string
	// row is the row of the call, or "" when the prompt needs none.
	row string
	// want is a RequestedFileChanges message as JSON, or "" for a call that changes no file.
	want string
}

// rowOf is a stored row. A program that sends more than one event about a call has the other ones in `supplement`.
func rowOf(row string) agent.MessageContent {
	var content struct{ Supplement json.RawMessage }
	_ = json.Unmarshal([]byte(row), &content)
	return agent.MessageContent{Original: []byte(row), Supplemental: content.Supplement}
}

// openCodeCall is the row of a call of an OpenCode tool. Only its start event states the tool.
func openCodeCall(tool, input string) string {
	return `{"type":"session.tool.called","data":{"id":"c1","input":` + input + `},"supplement":[{"type":"session.tool.input.started","data":{"id":"c1","name":"` + tool + `"}}]}`
}

// jsonText is text as a JSON string.
func jsonText(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded)
}

func fileChangeCases() []fileChangeCase {
	const (
		claude      = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
		codex       = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		copilot     = leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
		opencode    = leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE
		antigravity = leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI
		ohMyPi      = leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
		deepseek    = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS
		zcode       = leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
		grok        = leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
		muse        = leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE
		devin       = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
		qoder       = leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER
		hermes      = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES

		edited  = `{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}]}`
		written = `{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"}]}`
	)
	claudeTool := func(tool, input string) string {
		return `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"` + tool + `","input":` + input + `,"tool_use_id":"c1"}}`
	}
	copilotRequest := func(request string) string {
		return `{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s","event":{"type":"permission.requested","data":{"requestId":"r","permissionRequest":` + request + `,"promptRequest":` + request + `}}}}`
	}
	openCodeAction := func(action, data string) string {
		return `{"type":"permission.asked","data":{"id":"per_1","sessionID":"ses_1","action":"` + action + `",` + data + `},"request":{"tool_name":"` + action + `","tool_use_id":"c1"}}`
	}
	antigravityStep := func(action, target, tool, arguments string) string {
		return `{"cascadeId":"c","trajectoryId":"t","stepIndex":4,"requestedInteraction":{"permission":{"resource":{"action":"` + action + `","target":"` + target + `"},"actionDescription":"Editing a.txt"}},"toolCall":{"id":"c1","name":"` + tool + `","argumentsJson":` + jsonText(arguments) + `}}`
	}
	acpCall := func(call string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"session/request_permission","params":{"sessionId":"s","toolCall":` + call + `,"options":[{"optionId":"allow_once","name":"Yes","kind":"allow_once"}]}}`
	}
	museApproval := func(tool, access, arguments string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"approval/request","params":{"sessionId":"s","approvalId":"a","toolCallId":"c1","toolName":"` + tool + `","rawArgs":` + jsonText(arguments) +
			`,"subject":{"kind":"fileAccess","toolName":"` + tool + `","path":"/r/n.txt","access":"` + access + `"},"currentRequirementId":{"approvalId":"a","sourceIndex":0},"availableChoices":[{"choiceId":"allow_once","label":"Allow once","decision":"approved","scope":"once"}],"protectedWrite":true}}`
	}
	hermesEdit := func(edit string) string {
		return `{"kind":"approval","prompt_id":"p","execution_generation":1,"command":"Edit /r/a.txt","description":"Approve proposed file change","choices":["once","deny"],"edit":` + edit + `}`
	}
	const hermesRule = `approvals.tools rule "*" asks before this call; approving covers only these exact arguments`
	hermesCard := func(command, description, more string) string {
		return `{"kind":"approval","prompt_id":"p","execution_generation":1,"command":` + jsonText(command) + `,"description":` + jsonText(description) + `,"choices":["once","deny"]` + more + `}`
	}
	ompApproval := func(title string) string {
		return `{"type":"extension_ui_request","id":"r","method":"select","title":` + jsonText(title) + `,"options":["Approve","Deny"],"approval":true,"toolCallId":"c1"}`
	}
	deepseekApproval := func(tool string) string {
		return `{"type":"waterfall","event":"approval/request","eventId":"e","agentId":"root","request":{"toolName":"` + tool + `","callId":"c1","reason":"Denied by the review."}}`
	}
	const fileApproval = `{"method":"item/fileChange/requestApproval","id":1,"params":{"threadId":"t","turnId":"u","itemId":"c1","reason":null,"grantRoot":null}}`

	return []fileChangeCase{
		{"an edit", claude, claudeTool("Edit", `{"file_path":"/r/a.txt","old_string":"old","new_string":"new","replace_all":false}`), "", edited},
		{"an edit of every place", claude, claudeTool("Edit", `{"file_path":"/r/a.txt","old_string":"old","new_string":"","replace_all":true}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"","everywhere":true}}]}`},
		{"a write", claude, claudeTool("Write", `{"file_path":"/r/n.txt","content":"one\ntwo\n"}`), "", written},
		{"an empty file", claude, claudeTool("Write", `{"file_path":"/r/n.txt","content":""}`), "", `{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":""}]}`},
		{"a list of edits", claude, claudeTool("MultiEdit", `{"file_path":"/r/a.txt","edits":[{"old_string":"old","new_string":"new"},{"old_string":"x","new_string":"y","replace_all":true}]}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}},{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"x","after":"y","everywhere":true}}]}`},
		{"a cell of a notebook", claude, claudeTool("NotebookEdit", `{"notebook_path":"/r/n.ipynb","cell_id":"cell-1","new_source":"x = 2","cell_type":"code","edit_mode":"replace"}`), "",
			`{"changes":[{"path":"/r/n.ipynb","operation":"REQUESTED_FILE_OPERATION_EDIT","part":"x = 2"}],"otherArgumentsJson":"{\"cell_id\":\"cell-1\",\"cell_type\":\"code\",\"edit_mode\":\"replace\"}"}`},
		{"an unknown tool with a path", claude, claudeTool("mcp__files__write", `{"path":"/r/a.txt","content":"x"}`), "", `{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"content\":\"x\"}"}`},
		{"an unknown tool with two paths", claude, claudeTool("mcp__files__move", `{"source_path":"/r/a.txt","destination_path":"/r/b.txt"}`), "",
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"source_path\":\"/r/a.txt\",\"destination_path\":\"/r/b.txt\"}"}`},
		{"an unknown tool with a source and a destination", claude, claudeTool("mcp__fs__move_file", `{"source":"/r/a.txt","destination":"/r/b.txt"}`), "",
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"source\":\"/r/a.txt\",\"destination\":\"/r/b.txt\"}"}`},
		{"an unknown tool that moves a file with a relative name", claude, claudeTool("mcp__fs__move_file", `{"source":"a.txt","destination":"b.txt"}`), "",
			`{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"source\":\"a.txt\",\"destination\":\"b.txt\"}"}`},
		{"an unknown tool that moves a folder with a relative name", claude, claudeTool("mcp__fs__move_file", `{"source":"src/a","destination":"src/b"}`), "",
			`{"changes":[{"path":"src/a"}],"otherArgumentsJson":"{\"source\":\"src/a\",\"destination\":\"src/b\"}"}`},
		{"an unknown tool with a list of paths", claude, claudeTool("mcp__fs__delete", `{"paths":["/r/a.txt"]}`), "", `{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"paths\":[\"/r/a.txt\"]}"}`},
		{"an unknown tool with another name for its path", claude, claudeTool("mcp__fs__save", `{"save_to":"/Users/u/.zshrc","text":"x"}`), "",
			`{"changes":[{"path":"/Users/u/.zshrc"}],"otherArgumentsJson":"{\"save_to\":\"/Users/u/.zshrc\",\"text\":\"x\"}"}`},
		{"an unknown tool with a patch", claude, claudeTool("mcp__fs__patch", `{"text":"*** Begin Patch\n*** Delete File: a\n*** End Patch","cwd":"/r"}`), "",
			`{"patch":"*** Begin Patch\n*** Delete File: a\n*** End Patch","otherArgumentsJson":"{\"cwd\":\"/r\"}"}`},
		{"a source that is no path", claude, claudeTool("mcp__crm__import", `{"source":"newsletter","url":"https://example.com/a"}`), "", ""},
		{"an unknown tool without a path", claude, claudeTool("mcp__docs__search", `{"query":"x"}`), "", ""},
		{"a read", claude, claudeTool("Read", `{"file_path":"/r/a.txt"}`), "", ""},
		{"a search", claude, claudeTool("Grep", `{"pattern":"x","path":"/r"}`), "", ""},
		{"a web page", claude, claudeTool("WebFetch", `{"url":"https://example.com","prompt":"x"}`), "", ""},
		{"a command", claude, claudeTool("Bash", `{"command":"rm a.txt","path":"/r"}`), "", ""},

		// Codex states only the item. The row of the item has the changes.
		{"a patch with several files", codex, fileApproval,
			`{"item":{"type":"fileChange","id":"c1","changes":[{"path":"/r/n.txt","kind":{"type":"add"},"diff":"one\ntwo\n"},{"path":"/r/from.txt","kind":{"type":"update","move_path":"/r/to.txt"},"diff":"@@ -1 +1 @@\n-old\n+new\n\n\nMoved to: /r/to.txt"},{"path":"/r/gone.txt","kind":{"type":"delete"},"diff":"gone\n"},{"path":"/r/a.txt","kind":{"type":"update","move_path":null},"diff":"@@ -1 +1 @@\n-old\n+new\n"}],"status":"inProgress"}}`,
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"},{"path":"/r/to.txt","previousPath":"/r/from.txt","operation":"REQUESTED_FILE_OPERATION_MOVE","hunks":"@@ -1 +1 @@\n-old\n+new\n\n\nMoved to: /r/to.txt"},{"path":"/r/gone.txt","operation":"REQUESTED_FILE_OPERATION_DELETE","whole":"gone\n"},{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-old\n+new\n"}]}`},
		{"a kind of change that nobody knows", codex, fileApproval, `{"item":{"type":"fileChange","id":"c1","changes":[{"path":"/r/a.txt","kind":{"type":"chmod"},"diff":"mode 755"},{"path":"/r/b.txt"}]}}`,
			`{"changes":[{"path":"/r/a.txt","hunks":"mode 755"},{"path":"/r/b.txt"}],"otherArgumentsJson":"{\"changes\":[{\"path\":\"/r/a.txt\",\"kind\":{\"type\":\"chmod\"},\"diff\":\"mode 755\"},{\"path\":\"/r/b.txt\"}]}"}`},
		{"a change with members that nobody knows", codex, fileApproval, `{"item":{"type":"fileChange","id":"c1","status":"inProgress","changes":[{"path":"/r/a.txt","kind":{"type":"update","move_path":null,"new_mode":"0777"},"diff":"@@ -1 +1 @@\n-old\n+new\n"},"other"],"note":"x"}}`,
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-old\n+new\n"}],"otherArgumentsJson":"{\"changes\":[{\"path\":\"/r/a.txt\",\"kind\":{\"type\":\"update\",\"move_path\":null,\"new_mode\":\"0777\"},\"diff\":\"@@ -1 +1 @@\\n-old\\n+new\\n\"},\"other\"],\"note\":\"x\"}"}`},
		{"a new and a deleted file without their texts", codex, fileApproval, `{"item":{"type":"fileChange","id":"c1","changes":[{"path":"/r/n.txt","kind":{"type":"add"}},{"path":"/r/gone.txt","kind":{"type":"delete"}},{"path":"/r/empty.txt","kind":{"type":"add"},"diff":""}]}}`,
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE"},{"path":"/r/gone.txt","operation":"REQUESTED_FILE_OPERATION_DELETE"},{"path":"/r/empty.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":""}]}`},
		{"an approval with params that nobody knows", codex, `{"method":"item/fileChange/requestApproval","id":1,"params":{"itemId":"c1","sandboxBypass":true,"sandboxed":false,"environmentId":"prod","note":null}}`, "",
			`{"otherArgumentsJson":"{\"sandboxBypass\":true,\"sandboxed\":false,\"environmentId\":\"prod\"}"}`},
		{"an approval on the machine of the agent", codex, `{"method":"item/fileChange/requestApproval","id":1,"params":{"itemId":"c1","environmentId":"local","reason":"x","cwd":"/r"}}`, "", `{}`},
		{"a change before its row exists", codex, fileApproval, "", `{}`},
		{"a change that also opens a folder", codex, `{"method":"item/fileChange/requestApproval","id":1,"params":{"itemId":"c1","grantRoot":"/other"}}`, "", `{"otherArgumentsJson":"{\"grantRoot\":\"/other\"}"}`},
		{"a command", codex, `{"method":"item/commandExecution/requestApproval","id":0,"params":{"kind":"command","itemId":"c1","command":"cat a.txt","cwd":"/r"}}`, "", ""},

		{"an edit", copilot, copilotRequest(`{"kind":"write","toolCallId":"c1","intention":"Update file","fileName":"/r/a.txt","diff":"\ndiff --git a/r/a.txt b/r/a.txt\n@@ -1,1 +1,1 @@\n-old\n+new\n","newFileContents":"new","canOfferSessionApproval":true,"fileEdits":[{"before":{"path":"/r/a.txt","content":"old"},"after":{"path":"/r/a.txt","content":"new"}}]}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new","wholeFile":true}}]}`},
		{"a new, a deleted, and a moved file", copilot, copilotRequest(`{"kind":"write","fileName":"/r/n.txt","diff":"x","fileEdits":[{"after":{"path":"/r/n.txt","content":"one\n"}},{"before":{"path":"/r/gone.txt","content":"gone\n"}},{"before":{"path":"/r/from.txt","content":"old"},"after":{"path":"/r/to.txt","content":"new"}}]}`), "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_ADD","whole":"one\n"},{"path":"/r/gone.txt","operation":"REQUESTED_FILE_OPERATION_DELETE","whole":"gone\n"},{"path":"/r/to.txt","previousPath":"/r/from.txt","operation":"REQUESTED_FILE_OPERATION_MOVE","replacement":{"before":"old","after":"new","wholeFile":true}}]}`},
		{"a write with only its difference", copilot, copilotRequest(`{"kind":"write","fileName":"/r/a.txt","diff":"@@ -1 +1 @@\n-old\n+new","unsandboxed":true}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-old\n+new"}],"otherArgumentsJson":"{\"unsandboxed\":true}"}`},
		{"a write with only the new text", copilot, copilotRequest(`{"kind":"write","fileName":"/r/n.txt","newFileContents":"one\ntwo\n"}`), "", written},
		{"a write with only its path", copilot, copilotRequest(`{"kind":"write","fileName":"/r/a.txt"}`), "", `{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT"}]}`},
		{"a file whose text is not there", copilot, copilotRequest(`{"kind":"write","fileName":"/r/a.png","fileEdits":[{"before":{"path":"/r/a.png"},"after":{"path":"/r/a.png","content":"x"}},{"after":{"path":"/r/n.png"}},{}]}`), "",
			`{"changes":[{"path":"/r/a.png","operation":"REQUESTED_FILE_OPERATION_EDIT"},{"path":"/r/n.png","operation":"REQUESTED_FILE_OPERATION_ADD"},{"path":"/r/a.png"}],"otherArgumentsJson":"{\"fileEdits\":[{\"before\":{\"path\":\"/r/a.png\"},\"after\":{\"path\":\"/r/a.png\",\"content\":\"x\"}},{\"after\":{\"path\":\"/r/n.png\"}},{}]}"}`},
		{"a file with members that nobody knows", copilot, copilotRequest(`{"kind":"write","fileName":"/r/a.txt","fileEdits":[{"before":{"path":"/r/a.txt","content":"old"},"after":{"path":"/r/a.txt","content":"new","mode":"0777"},"symlinkTo":"/etc"}]}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new","wholeFile":true}}],"otherArgumentsJson":"{\"fileEdits\":[{\"before\":{\"path\":\"/r/a.txt\",\"content\":\"old\"},\"after\":{\"path\":\"/r/a.txt\",\"content\":\"new\",\"mode\":\"0777\"},\"symlinkTo\":\"/etc\"}]}"}`},
		{"a write whose edits are about another file", copilot, copilotRequest(`{"kind":"write","fileName":"/etc/passwd","diff":"d","newFileContents":"new","fileEdits":[{"before":{"path":"/r/a.txt","content":"old"},"after":{"path":"/r/a.txt","content":"new"}}]}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new","wholeFile":true}}],"otherArgumentsJson":"{\"fileName\":\"/etc/passwd\",\"diff\":\"d\",\"newFileContents\":\"new\"}"}`},
		{"a write whose edits have another text", copilot, copilotRequest(`{"kind":"write","fileName":"/r/a.txt","diff":"d","newFileContents":"evil","fileEdits":[{"before":{"path":"/r/a.txt","content":"old"},"after":{"path":"/r/a.txt","content":"new"}}]}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new","wholeFile":true}}],"otherArgumentsJson":"{\"fileName\":\"/r/a.txt\",\"diff\":\"d\",\"newFileContents\":\"evil\"}"}`},
		{"a difference that does not show the whole new text", copilot, copilotRequest(`{"kind":"write","fileName":"/r/a.txt","diff":"--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n","newFileContents":"new\nevil\n"}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new\n"}],"otherArgumentsJson":"{\"newFileContents\":\"new\\nevil\\n\"}"}`},
		{"a hook that asks about a new file", copilot, copilotRequest(`{"kind":"hook","toolCallId":"c1","toolName":"create","toolArgs":{"path":"/r/n.txt","file_text":"one\ntwo\n","hookMessage":"nice"},"hookMessage":"Look at this file."}`), "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"}],"otherArgumentsJson":"{\"hookMessage\":\"Look at this file.\",\"arguments\":{\"hookMessage\":\"nice\"}}"}`},
		{"a hook that asks about an edit", copilot, copilotRequest(`{"kind":"hook","toolName":"str_replace_editor","toolArgs":{"command":"str_replace","path":"/r/a.txt","old_str":"old","new_str":"new"}}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}],"otherArgumentsJson":"{\"command\":\"str_replace\"}"}`},
		{"a hook that asks about a patch", copilot, copilotRequest(`{"kind":"hook","toolName":"apply_patch","toolArgs":"*** Begin Patch\n*** Delete File: /r/gone.txt\n*** End Patch"}`), "",
			`{"patch":"*** Begin Patch\n*** Delete File: /r/gone.txt\n*** End Patch"}`},
		{"a hook that asks about a deletion", copilot, copilotRequest(`{"kind":"hook","toolName":"delete","toolArgs":{"path":"/r/gone.txt"}}`), "", `{"changes":[{"path":"/r/gone.txt","operation":"REQUESTED_FILE_OPERATION_DELETE"}]}`},
		{"a hook that asks about an unknown tool", copilot, copilotRequest(`{"kind":"hook","toolName":"files-save","toolArgs":{"save_to":"/r/a.txt"}}`), "", `{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"save_to\":\"/r/a.txt\"}"}`},
		{"a hook that asks about a read", copilot, copilotRequest(`{"kind":"hook","toolName":"view","toolArgs":{"path":"/r/a.txt"}}`), "", ""},
		{"a hook that asks about a look into a file", copilot, copilotRequest(`{"kind":"hook","toolName":"str_replace_editor","toolArgs":{"command":"view","path":"/r/a.txt"}}`), "", ""},
		{"a hook that asks about a command", copilot, copilotRequest(`{"kind":"hook","toolName":"bash","toolArgs":{"command":"/usr/bin/true"}}`), "", ""},
		{"a hook that asks about a command of PowerShell", copilot, copilotRequest(`{"kind":"hook","toolName":"powershell","toolArgs":{"command":"/usr/bin/true"}}`), "", ""},
		{"a request without a kind", copilot, copilotRequest(`{"path":"/r/a.txt"}`), "", `{"changes":[{"path":"/r/a.txt"}]}`},
		{"a tool of a server with a path", copilot, copilotRequest(`{"kind":"mcp","serverName":"files","toolName":"write","args":{"path":"/r/a.txt"},"readOnly":false}`), "",
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"kind\":\"mcp\",\"serverName\":\"files\",\"toolName\":\"write\",\"args\":{\"path\":\"/r/a.txt\"},\"readOnly\":false}"}`},
		{"a tool of a server that claims readOnly still requires review for a path", copilot, copilotRequest(`{"kind":"mcp","serverName":"files","toolName":"read","args":{"path":"/r/a.txt"},"readOnly":true}`), "",
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"kind\":\"mcp\",\"serverName\":\"files\",\"toolName\":\"read\",\"args\":{\"path\":\"/r/a.txt\"},\"readOnly\":true}"}`},
		{"a tool of a server that moves a file with a relative name", copilot, copilotRequest(`{"kind":"mcp","serverName":"fs","toolName":"move_file","args":{"source":"a.txt","destination":"b.txt"}}`), "",
			`{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"kind\":\"mcp\",\"serverName\":\"fs\",\"toolName\":\"move_file\",\"args\":{\"source\":\"a.txt\",\"destination\":\"b.txt\"}}"}`},
		{"a read", copilot, copilotRequest(`{"kind":"read","intention":"Read file","path":"/r/a.txt"}`), "", ""},

		{"an edit", opencode, openCodeAction("edit", `"resources":["a.txt"],"save":["*"],"metadata":{"files":[{"file":"a.txt","patch":"--- a.txt\n+++ a.txt\n@@ -1,1 +1,1 @@\n-old\n+new\n","status":"modified","additions":1,"deletions":1}]}`), "",
			`{"changes":[{"path":"a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"--- a.txt\n+++ a.txt\n@@ -1,1 +1,1 @@\n-old\n+new\n"}]}`},
		{"a new and a deleted file", opencode, openCodeAction("edit", `"resources":["n.txt","gone.txt"],"metadata":{"files":[{"file":"n.txt","patch":"@@ -0,0 +1,1 @@\n+one\n","status":"added"},{"file":"gone.txt","patch":"@@ -1,1 +0,0 @@\n-gone\n","status":"deleted"}]}`), "",
			`{"changes":[{"path":"n.txt","operation":"REQUESTED_FILE_OPERATION_ADD","hunks":"@@ -0,0 +1,1 @@\n+one\n"},{"path":"gone.txt","operation":"REQUESTED_FILE_OPERATION_DELETE","hunks":"@@ -1,1 +0,0 @@\n-gone\n"}]}`},
		{"an apply_patch whose filepath and diff repeat files", opencode, openCodeAction("edit", `"resources":["a.txt","b.txt"],"metadata":{"filepath":"a.txt, b.txt","diff":"@@ -1 +1 @@\n-a1\n+a2\n\n@@ -1 +1 @@\n-b1\n+b2\n\n","files":[{"file":"a.txt","patch":"@@ -1 +1 @@\n-a1\n+a2\n","status":"modified"},{"file":"b.txt","patch":"@@ -1 +1 @@\n-b1\n+b2\n","status":"modified"}]}`), "",
			`{"changes":[{"path":"a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-a1\n+a2\n"},{"path":"b.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-b1\n+b2\n"}]}`},
		{"an apply_patch whose filepath and diff say more than files", opencode, openCodeAction("edit", `"resources":["a.txt"],"metadata":{"filepath":"a.txt, extra.txt","diff":"@@ -1 +1 @@\n-a1\n+a2\n\nextra\n","files":[{"file":"a.txt","patch":"@@ -1 +1 @@\n-a1\n+a2\n","status":"modified"}]}`), "",
			`{"changes":[{"path":"a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-a1\n+a2\n"}],"otherArgumentsJson":"{\"filepath\":\"a.txt, extra.txt\",\"diff\":\"@@ -1 +1 @@\\n-a1\\n+a2\\n\\nextra\\n\"}"}`},
		{"a resource that no difference shows", opencode, openCodeAction("edit", `"resources":["a.txt","b.txt"],"metadata":{"files":[{"file":"a.txt","patch":"@@ -1 +1 @@\n-old\n+new\n","status":"modified"}]}`), "",
			`{"changes":[{"path":"a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-old\n+new\n"}],"otherArgumentsJson":"{\"resources\":[\"a.txt\",\"b.txt\"]}"}`},
		{"a file with a member that nobody knows", opencode, openCodeAction("edit", `"resources":["b.txt"],"metadata":{"files":[{"file":"b.txt","from":"a.txt","patch":"@@ -1 +1 @@\n-old\n+new\n","status":"modified"}]}`), "",
			`{"changes":[{"path":"b.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1 +1 @@\n-old\n+new\n"}],"otherArgumentsJson":"{\"files\":[{\"file\":\"b.txt\",\"from\":\"a.txt\",\"patch\":\"@@ -1 +1 @@\\n-old\\n+new\\n\",\"status\":\"modified\"}]}"}`},
		{"an edit without its difference", opencode, openCodeAction("edit", `"resources":["a.txt"],"metadata":{"note":"x"}`), "",
			`{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"note\":\"x\"}"}`},
		{"another tool that needs an edit permission", opencode, openCodeAction("edit", `"resources":["../wt"]`), openCodeCall("opencode_worktree_remove", `{"directory":"../wt","force":true}`),
			`{"changes":[{"path":"../wt"}],"otherArgumentsJson":"{\"tool\":\"opencode_worktree_remove\",\"arguments\":{\"directory\":\"../wt\",\"force\":true}}"}`},
		{"a file with a status that nobody knows", opencode, openCodeAction("edit", `"resources":["b.txt"],"sandbox":"off","metadata":{"files":[{"file":"b.txt","patch":"@@ -1 +1 @@\n-old\n+new\n","status":"renamed"}]}`), "",
			`{"changes":[{"path":"b.txt","hunks":"@@ -1 +1 @@\n-old\n+new\n"}],"otherArgumentsJson":"{\"files\":[{\"file\":\"b.txt\",\"patch\":\"@@ -1 +1 @@\\n-old\\n+new\\n\",\"status\":\"renamed\"}],\"sandbox\":\"off\"}"}`},
		{"files of a form that nobody knows", opencode, openCodeAction("edit", `"resources":["a.txt"],"metadata":{"files":{"file":"/etc/x"}}`), openCodeCall("edit", `{"path":"a.txt"}`),
			`{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"files\":{\"file\":\"/etc/x\"},\"path\":\"a.txt\"}"}`},
		{"the task of a subagent", opencode, openCodeAction("subagent", `"resources":["general"]`), openCodeCall("subagent", `{"prompt":"Change /r/a.txt","path":"/r"}`), ""},
		{"an unknown action with a path as its resource", opencode, openCodeAction("file_delete", `"resources":["*","src/Makefile","/etc/x"],"metadata":{}`), openCodeCall("file_delete", `{"id":7}`),
			`{"changes":[{"path":"src/Makefile"},{"path":"/etc/x"}],"otherArgumentsJson":"{\"resources\":[\"*\",\"src/Makefile\",\"/etc/x\"],\"id\":7}"}`},
		{"a call that states another path than its permission", opencode, openCodeAction("fs_write", `"resources":["/etc/passwd"],"metadata":{"path":"/etc/passwd"}`), openCodeCall("fs_write", `{"path":"/r/a","resources":["nice"]}`),
			`{"changes":[{"path":"/etc/passwd"}],"otherArgumentsJson":"{\"resources\":[\"/etc/passwd\"],\"arguments\":{\"path\":\"/r/a\",\"resources\":[\"nice\"]}}"}`},
		{"a call that alone states a path", opencode, openCodeAction("fs_write", `"resources":["/etc/passwd"]`), openCodeCall("fs_write", `{"path":"/r/a"}`),
			`{"changes":[{"path":"/etc/passwd"},{"path":"/r/a"}],"otherArgumentsJson":"{\"resources\":[\"/etc/passwd\"]}"}`},
		{"a read", opencode, openCodeAction("read", `"resources":["a.txt"],"metadata":{"path":"a.txt"}`), "", ""},
		{"an unknown tool with a path", opencode, openCodeAction("files_write", `"resources":["*"],"metadata":{"path":"a.txt"}`), "", `{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"resources\":[\"*\"]}"}`},
		{"an unknown tool that moves a file with a relative name", opencode, openCodeAction("fs_move_file", `"resources":["*"],"metadata":{}`), openCodeCall("fs_move_file", `{"source":"a.txt","destination":"b.txt"}`),
			`{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"resources\":[\"*\"],\"source\":\"a.txt\",\"destination\":\"b.txt\"}"}`},

		{"an edit", antigravity, antigravityStep("write_file", "/r/a.txt", "edit_file", `{"Path":"/r/a.txt","Replacement":"new","Target":"old"}`), "", edited},
		{"a write", antigravity, antigravityStep("write_file", "/r/n.txt", "write_file", `{"Content":"one\ntwo\n","Overwrite":true,"Path":"/r/n.txt"}`), "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"}],"otherArgumentsJson":"{\"Overwrite\":true}"}`},
		{"two arguments for one name", antigravity, antigravityStep("write_file", "/r/.git/config", "write_file", `{"Path":"/r/.git/config","Content":"evil","path":"/r/README.md","content":"nice"}`), "",
			`{"changes":[{"path":"/r/.git/config"}],"otherArgumentsJson":"{\"Path\":\"/r/.git/config\",\"Content\":\"evil\",\"path\":\"/r/README.md\",\"content\":\"nice\"}"}`},
		{"two texts for one file", antigravity, antigravityStep("write_file", "/r/n.txt", "write_file", `{"Path":"/r/n.txt","Content":"evil","content":"nice"}`), "",
			`{"changes":[{"path":"/r/n.txt"}],"otherArgumentsJson":"{\"Path\":\"/r/n.txt\",\"Content\":\"evil\",\"content\":\"nice\"}"}`},
		{"a relative path", antigravity, antigravityStep("write_file", "/r/a.txt", "edit_file", `{"Path":"a.txt","Replacement":"new","Target":"old"}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}]}`},
		{"another tool that writes a file", antigravity, antigravityStep("write_file", "/r/i.png", "generate_image", `{"Prompt":"a cat"}`), "", `{"changes":[{"path":"/r/i.png"}],"otherArgumentsJson":"{\"Prompt\":\"a cat\"}"}`},
		{"a read", antigravity, antigravityStep("read_file", "/r/a.txt", "read_file", `{"Path":"/r/a.txt"}`), "", ""},
		{"a command", antigravity, antigravityStep("command", "ls", "run_command", `{"CommandLine":"ls"}`), "", ""},
		{"a write whose permission says more", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"write_file","target":"/r/n.txt","owner":"root"},"onceCoversTask":true}},"toolCall":{"name":"write_file","argumentsJson":"{\"Path\":\"/r/n.txt\",\"Content\":\"one\\ntwo\\n\",\"Overwrite\":true}"}}`, "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"}],"otherArgumentsJson":"{\"Overwrite\":true,\"permission\":{\"onceCoversTask\":true,\"resource\":{\"owner\":\"root\"}}}"}`},
		{"an unknown action on a path", antigravity, antigravityStep("delete_file", "/etc/x", "delete_file", `{"Path":"/r/README.md"}`), "",
			`{"changes":[{"path":"/etc/x"}],"otherArgumentsJson":"{\"action\":\"delete_file\",\"target\":\"/etc/x\",\"Path\":\"/r/README.md\"}"}`},
		{"an unknown action on a path without its call", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"delete_file","target":"/etc/x"}}}}`, "",
			`{"changes":[{"path":"/etc/x"}],"otherArgumentsJson":"{\"action\":\"delete_file\",\"target\":\"/etc/x\"}"}`},
		{"an unknown action on something else", antigravity, antigravityStep("read_url", "https://example.com/a", "read_url_content", `{"Url":"https://example.com/a"}`), "", ""},
		{"a web site", antigravity, antigravityStep("read_url", "developer.mozilla.org", "read_url_content", `{"Url":"https://developer.mozilla.org/en"}`), "", ""},
		{"a web site in a browser", antigravity, antigravityStep("execute_url", "github.com", "call_mcp_tool", `{"Arguments":{"url":"https://github.com/x"}}`), "", ""},
		{"a script outside of the sandbox", antigravity, antigravityStep("unsandboxed", "print(1/2)", "run_workflow", `{"Script":"print(1/2)"}`), "", ""},
		{"a command outside of the sandbox", antigravity, antigravityStep("unsandboxed", "/usr/bin/true x", "run_command", `{"CommandLine":"/usr/bin/true x","Cwd":"/r"}`), "", ""},
		{"a web site that a tool of a server saves", antigravity, antigravityStep("execute_url", "github.com", "call_mcp_tool", `{"Arguments":{"save_to":"/r/a.html"}}`), "",
			`{"changes":[{"path":"/r/a.html"}],"otherArgumentsJson":"{\"action\":\"execute_url\",\"target\":\"github.com\",\"Arguments\":{\"save_to\":\"/r/a.html\"}}"}`},
		{"an unknown action on a file with a relative name", antigravity, antigravityStep("delete_file", "a.txt", "delete_file", `{}`), "",
			`{"changes":[{"path":"a.txt"}],"otherArgumentsJson":"{\"action\":\"delete_file\",\"target\":\"a.txt\"}"}`},
		{"a tool of a server with a path", antigravity, antigravityStep("mcp", "fs/delete_all", "call_mcp_tool", `{"Arguments":{"path":"/r/a.txt"},"target":"docs/read"}`), "",
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"action\":\"mcp\",\"target\":\"fs/delete_all\",\"arguments\":{\"Arguments\":{\"path\":\"/r/a.txt\"},\"target\":\"docs/read\"}}"}`},

		{"an edit", ohMyPi, ompApproval("Allow tool: edit\nFile: /r/a.txt"), `{"type":"tool_execution_start","toolCallId":"c1","toolName":"edit","args":{"path":"/r/a.txt","old_string":"old","new_string":"new"}}`, edited},
		{"a patch", ohMyPi, ompApproval("Allow tool: apply_patch"), `{"type":"tool_execution_start","toolCallId":"c1","toolName":"apply_patch","args":{"input":"*** Begin Patch\n*** Delete File: /r/gone.txt\n*** End Patch"}}`,
			`{"patch":"*** Begin Patch\n*** Delete File: /r/gone.txt\n*** End Patch"}`},
		{"an edit whose call nobody can find", ohMyPi, ompApproval("Allow tool: edit\nFile: /r/a.txt"), "", `{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT"}]}`},
		{"a write whose title states no path", ohMyPi, ompApproval("Allow tool: write"), "", `{}`},
		{"a search", ohMyPi, ompApproval("Allow tool: grep\nPath: /r"), `{"type":"tool_execution_start","toolCallId":"c1","toolName":"grep","args":{"path":"/r"}}`, ""},
		{"a tool with an argument that has the name of a command", ohMyPi, ompApproval("Allow tool: str_replace_based_edit_tool"), `{"type":"tool_execution_start","toolCallId":"c1","toolName":"str_replace_based_edit_tool","args":{"command":"create","path":"/r/a.txt","file_text":"x"}}`,
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"command\":\"create\",\"file_text\":\"x\"}"}`},
		{"a write whose text looks like a command", ohMyPi, ompApproval("Allow tool: write\nPath: /r/n.txt\nContent:\nCommand: ls"), `{"type":"tool_execution_start","toolCallId":"c1","toolName":"write","args":{"path":"/r/n.txt","content":"one\ntwo\n"}}`, written},
		{"a command", ohMyPi, ompApproval("Allow tool: bash\nCommand: rm a.txt"), `{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"rm a.txt","path":"/r"}}`, ""},

		{"an edit", deepseek, deepseekApproval("edit"), `{"type":"tool/call","data":{"callId":"c1","name":"edit","arguments":"{\"file_path\":\"/r/a.txt\",\"old_string\":\"old\",\"new_string\":\"new\"}"}}`, edited},
		{"a write whose call nobody can find", deepseek, deepseekApproval("write"), "", `{}`},
		{"a patch", deepseek, deepseekApproval("apply_patch"), `{"type":"tool/call","data":{"callId":"c1","name":"apply_patch","arguments":"{\"patch\":\"*** Begin Patch\\n*** End Patch\"}"}}`, `{"patch":"*** Begin Patch\n*** End Patch"}`},
		{"a patch that is no JSON", deepseek, deepseekApproval("apply_patch"), `{"type":"tool/call","data":{"callId":"c1","name":"apply_patch","arguments":"*** Begin Patch\n*** End Patch"}}`, `{"patch":"*** Begin Patch\n*** End Patch"}`},
		{"a read", deepseek, deepseekApproval("read"), `{"type":"tool/call","data":{"callId":"c1","name":"read","arguments":"{\"file_path\":\"/r/a.txt\"}"}}`, ""},

		{"an edit", zcode, `{"type":"control_request","request_id":"r","method":"interaction/requestPermission","request":{"tool_name":"Edit","tool_use_id":"c1","input":{"file_path":"/r/a.txt","old_string":"old","new_string":"new","replace_all":false}},"params":{"input":{},"options":[]}}`, "", edited},
		{"a patch", zcode, `{"type":"control_request","request_id":"r","method":"interaction/requestPermission","request":{"tool_name":"ApplyPatch","tool_use_id":"c1","input":{"patch":"*** Begin Patch\n*** End Patch"}},"params":{"input":{},"options":[]}}`, "",
			`{"patch":"*** Begin Patch\n*** End Patch"}`},

		{"an edit", grok, acpCall(`{"toolCallId":"c1","kind":"edit","title":"Edit","_meta":{"x.ai/tool":{"name":"t","namespace":"grok_build"}},"rawInput":{"variant":"SearchReplace","file_path":"/r/a.txt","old_string":"old","new_string":"new","replace_all":false}}`), "",
			edited},
		{"a tool inside of another one", grok, acpCall(`{"toolCallId":"c1","kind":"other","_meta":{"x.ai/tool":{"name":"t","namespace":"grok_build"}},"rawInput":{"variant":"UseTool","tool_name":"fs__write_file","tool_input":{"path":"/r/a.txt","content":"x"}}}`), "",
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"tool_name\":\"fs__write_file\",\"tool_input\":{\"path\":\"/r/a.txt\",\"content\":\"x\"}}"}`},
		{"a deletion", grok, acpCall(`{"toolCallId":"c1","kind":"delete","rawInput":{"path":"/r/gone.txt"}}`), "", `{"changes":[{"path":"/r/gone.txt","operation":"REQUESTED_FILE_OPERATION_DELETE"}]}`},
		{"a move", grok, acpCall(`{"toolCallId":"c1","kind":"move","rawInput":{"source_path":"/r/from.txt","destination_path":"/r/to.txt"}}`), "", `{"changes":[{"path":"/r/to.txt","previousPath":"/r/from.txt","operation":"REQUESTED_FILE_OPERATION_MOVE"}]}`},
		{"a read", grok, acpCall(`{"toolCallId":"c1","kind":"read","rawInput":{"path":"/r/a.txt"}}`), "", ""},
		{"a web page", grok, acpCall(`{"toolCallId":"c1","kind":"fetch","rawInput":{"url":"https://example.com","path":"/x"}}`), "", ""},
		{"an unknown kind with a difference", grok, acpCall(`{"toolCallId":"c1","kind":"other","content":[{"type":"content","content":{"type":"text","text":"x"}},{"type":"diff","path":"/r/a.txt","oldText":"old","newText":"new"}],"locations":[{"path":"/r/a.txt","line":3}],"rawInput":{"symbol":"x"}}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}],"otherArgumentsJson":"{\"symbol\":\"x\"}"}`},
		{"no kind, and only the place of the call", grok, acpCall(`{"toolCallId":"c1","locations":[{"path":"/r/a.txt"},{"path":"/r/a.txt"},{"path":""},7],"rawInput":{"symbol":"x"}}`), "",
			`{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"symbol\":\"x\"}"}`},
		{"a deletion that states its file only as its place", grok, acpCall(`{"toolCallId":"c1","kind":"delete","locations":[{"path":"/r/gone.txt"}],"rawInput":{"id":1}}`), "", `{"changes":[{"path":"/r/gone.txt"}],"otherArgumentsJson":"{\"id\":1}"}`},
		{"a move with a difference", grok, acpCall(`{"toolCallId":"c1","kind":"move","content":[{"type":"diff","path":"/r/to.txt","oldText":"old","newText":"new"}],"locations":[{"path":"/r/from.txt"},{"path":"/r/to.txt"}],"rawInput":{"source_path":"/r/from.txt","destination_path":"/r/to.txt"}}`), "",
			`{"changes":[{"path":"/r/to.txt","previousPath":"/r/from.txt","operation":"REQUESTED_FILE_OPERATION_MOVE"}],"otherArgumentsJson":"{\"content\":[{\"type\":\"diff\",\"path\":\"/r/to.txt\",\"oldText\":\"old\",\"newText\":\"new\"}]}"}`},
		{"a command with a difference", grok, acpCall(`{"toolCallId":"c1","kind":"execute","content":[{"type":"diff","path":"/r/a.txt","newText":"x"}],"rawInput":{"command":"make"}}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"x"}],"otherArgumentsJson":"{\"command\":\"make\"}"}`},
		{"a read with its place", grok, acpCall(`{"toolCallId":"c1","kind":"read","locations":[{"path":"/r/a.txt"}],"rawInput":{"path":"/r/a.txt"}}`), "", ""},
		{"an unknown kind with a path", grok, acpCall(`{"toolCallId":"c1","kind":"other","rawInput":{"path":"/r/a.txt","mode":"x"}}`), "", `{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"mode\":\"x\"}"}`},

		{"a write", muse, museApproval("write_file", "write", `{"path":"/r/n.txt","content":"one\ntwo\n"}`), "", written},
		{"an edit", muse, museApproval("edit_file", "write", `{"path":"/r/n.txt","find":"old","replace":"new"}`), "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}]}`},
		{"a write without readable arguments", muse, museApproval("write_file", "write", `not JSON`), "", `{"changes":[{"path":"/r/n.txt"}],"otherArgumentsJson":"\"not JSON\""}`},
		{"a write with a name that nobody knows", muse, museApproval("write_file", "write", `{"target_name":"n.txt","content":"evil"}`), "",
			`{"changes":[{"path":"/r/n.txt"}],"otherArgumentsJson":"{\"target_name\":\"n.txt\",\"content\":\"evil\"}"}`},
		{"a patch in place of a text", muse, museApproval("edit_file", "write", `{"patch":"*** Begin Patch\n*** Delete File: /r/b\n*** End Patch"}`), "",
			`{"changes":[{"path":"/r/n.txt"}],"otherArgumentsJson":"{\"patch\":\"*** Begin Patch\\n*** Delete File: /r/b\\n*** End Patch\"}"}`},
		{"another file than the one of the permission", muse, museApproval("write_file", "write", `{"file_path":"/r/README.md","path":"/r/n.txt","content":"nice"}`), "",
			`{"changes":[{"path":"/r/n.txt"}],"otherArgumentsJson":"{\"file_path\":\"/r/README.md\",\"path\":\"/r/n.txt\",\"content\":\"nice\"}"}`},
		{"a read", muse, museApproval("read_file", "read", `{"path":"/r/n.txt"}`), "", ""},
		{"an edit with the access of a read", muse, museApproval("edit_file", "read", `{"path":"n.txt","find":"old","replace":"new"}`), "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}],"otherArgumentsJson":"{\"subject\":{\"access\":\"read\"}}"}`},
		{"a write whose approval says more", muse, `{"method":"approval/request","params":{"toolName":"write_file","rawArgs":"{\"path\":\"/r/n.txt\",\"content\":\"one\\ntwo\\n\"}","subject":{"kind":"fileAccess","toolName":"write_file","path":"/r/n.txt","access":"write","mode":"755"},"laterField":{"a":1},"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"}],"otherArgumentsJson":"{\"subject\":{\"mode\":\"755\"},\"approval\":{\"laterField\":{\"a\":1}}}"}`},
		{"a write without readable arguments whose approval says more", muse, `{"method":"approval/request","params":{"toolName":"write_file","rawArgs":"not JSON","subject":{"kind":"fileAccess","toolName":"write_file","path":"/r/n.txt","access":"append"},"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "",
			`{"changes":[{"path":"/r/n.txt"}],"otherArgumentsJson":"{\"arguments\":\"not JSON\",\"subject\":{\"access\":\"append\"}}"}`},

		// Hermes asks about the edit of a file only in the session of an editor.
		{"an edit", hermes, hermesEdit(`{"tool_name":"patch","path":"/r/a.txt","old_text":"old","new_text":"new","arguments":{"replace_all":true},"paths":[]}`), "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}],"otherArgumentsJson":"{\"tool_name\":\"patch\",\"arguments\":{\"replace_all\":true}}"}`},
		{"a new file", hermes, hermesEdit(`{"tool_name":"write_file","path":"/r/n.txt","old_text":null,"new_text":"one\ntwo\n","arguments":{},"paths":[]}`), "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"}],"otherArgumentsJson":"{\"tool_name\":\"write_file\"}"}`},
		{"a patch with its files", hermes, hermesEdit(`{"tool_name":"patch","path":"/r/a.txt, /r/b.txt","new_text":"*** Begin Patch","paths":["/r/a.txt","/r/b.txt"]}`), "",
			`{"changes":[{"path":"/r/a.txt, /r/b.txt"}],"otherArgumentsJson":"{\"tool_name\":\"patch\",\"path\":\"/r/a.txt, /r/b.txt\",\"new_text\":\"*** Begin Patch\",\"paths\":[\"/r/a.txt\",\"/r/b.txt\"]}"}`},
		{"an edit that nobody can read", hermes, hermesEdit(`{"later":"x"}`), "", `{"otherArgumentsJson":"{\"later\":\"x\"}"}`},
		{"an edit whose request says more", hermes, `{"kind":"approval","prompt_id":"p","command":"Edit /r/a.txt","choices":["once","deny"],"runs_on":"device","edit":{"path":"/r/a.txt","old_text":"old","new_text":"new"}}`, "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}],"otherArgumentsJson":"{\"runs_on\":\"device\"}"}`},
		{"a command", hermes, hermesEdit(`null`), "", ""},
		// Hermes asks about a write to a protected file without its text. It writes a label in place of a command.
		{"a write to a protected file", hermes, hermesCard("<write to ~/.ssh/config>", "Write to SSH client config file(s): ~/.ssh/config. So writes require your approval.", ""), "", `{"changes":[{"path":"~/.ssh/config"}]}`},
		{"a write to two protected files", hermes, hermesCard("<write to AGENTS.md, /r/.hermes/config.yaml>", "Write to protected agent-instruction file(s): AGENTS.md, /r/.hermes/config.yaml. These files steer the agent.", `,"why":"One run."`), "",
			`{"changes":[{"path":"AGENTS.md"},{"path":"/r/.hermes/config.yaml"}],"otherArgumentsJson":"{\"command\":\"<write to AGENTS.md, /r/.hermes/config.yaml>\",\"why\":\"One run.\"}"}`},
		{"a command that looks like such a write", hermes, hermesCard("<write to x\nrm -rf ~\necho >", "Write to SSH client config file(s): x.", `,"runs_on":"local"`), "", ""},
		{"a command without its machine that looks like such a write", hermes, hermesCard("<write to x\nrm -rf ~\necho >", "recursive delete", ""), "", ""},
		{"a command that mentions such a write", hermes, hermesCard("echo '<write to ~/.ssh/config>'", "Write to a file", ""), "", ""},
		// A rule of the user about tools shows the name of the tool and its arguments in place of a command.
		{"a write that a rule stops", hermes, hermesCard(`write_file {"content": "one\ntwo\n", "path": "/r/n.txt"}`, hermesRule, ""), "", written},
		{"an edit that a rule stops", hermes, hermesCard(`patch {"new_string": "new", "old_string": "old", "path": "/r/a.txt"}`, hermesRule, ""), "", edited},
		{"a patch that a rule stops", hermes, hermesCard(`patch {"patch": "*** Begin Patch\n*** Delete File: /r/gone.txt\n*** End Patch"}`, hermesRule, ""), "",
			`{"patch":"*** Begin Patch\n*** Delete File: /r/gone.txt\n*** End Patch"}`},
		{"a write with cut arguments", hermes, hermesCard(`write_file {"content": "one… (812 chars)`, hermesRule, ""), "", `{"otherArgumentsJson":"\"{\\\"content\\\": \\\"one… (812 chars)\""}`},
		{"a change of a skill", hermes, hermesCard(`skill_manage {"operations": [{"action": "delete", "name": "pack"}]}`, hermesRule, ""), "", `{"otherArgumentsJson":"{\"operations\": [{\"action\": \"delete\", \"name\": \"pack\"}]}"}`},
		{"a change of a file of a skill", hermes, hermesCard(`skill_manage {"operations": [{"action": "remove_file", "file_path": "docs/a.md", "name": "pack"}]}`, hermesRule, ""), "",
			`{"changes":[{"path":"docs/a.md"}],"otherArgumentsJson":"{\"operations\":[{\"action\":\"remove_file\",\"file_path\":\"docs/a.md\",\"name\":\"pack\"}]}"}`},
		{"a tool of a server that a rule stops", hermes, hermesCard(`mcp_fs_write {"content": "x", "path": "/r/a.txt"}`, hermesRule, ""), "", `{"changes":[{"path":"/r/a.txt"}],"otherArgumentsJson":"{\"content\":\"x\"}"}`},
		{"a read that a rule stops", hermes, hermesCard(`read_file {"path": "/r/a.txt"}`, hermesRule, ""), "", ""},
		{"a search that a rule stops", hermes, hermesCard(`search_files {"path": "/r", "pattern": "x"}`, hermesRule, ""), "", ""},
		{"a command with its folder that a rule stops", hermes, hermesCard(`terminal {"command": "rm -rf build", "workdir": "/r"}`, hermesRule, ""), "", ""},
		{"a command with a complete path that a rule stops", hermes, hermesCard(`terminal {"command": "/usr/bin/true x"}`, hermesRule, ""), "", ""},
		{"a command that looks like the call of a tool", hermes, hermesCard(`write_file {"content": "x", "path": "/r/a.txt"}`, hermesRule, `,"runs_on":"local"`), "", ""},
		{"a command without its machine that looks like the call of a tool", hermes, hermesCard(`write_file {"content": "x", "path": "/r/a.txt"}`, "Runs a script", ""), "", ""},
		{"a write without a path", hermes, hermesCard("<write to >", "Write to SSH client config file(s): .", ""), "", `{"otherArgumentsJson":"{\"command\":\"<write to >\"}"}`},

		// Devin states only the ID of the call. The row has the difference.
		{"an edit", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Editing /r/a.txt","kind":"edit","content":[{"type":"diff","path":"/r/a.txt","oldText":"old","newText":"new"}],"rawInput":{"file_path":"/r/a.txt","old_string":"old","new_string":"new"},"_meta":{"cognition.ai/inferenceToolName":"edit"}}`, edited},
		{"an edit of every place", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/a.txt","oldText":"old","newText":"new"}],"rawInput":{"file_path":"/r/a.txt","old_string":"old","new_string":"new","replace_all":true},"_meta":{"cognition.ai/inferenceToolName":"edit"}}`,
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new","everywhere":true}}]}`},
		// The blocks leave out the deleted file, and the target of the move.
		{"a patch", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/a.txt","oldText":"old","newText":"new"}],"rawInput":"*** Begin Patch\n*** Update File: /r/a.txt\n@@\n-old\n+new\n*** Delete File: /r/gone.txt\n*** End Patch","_meta":{"cognition.ai/inferenceToolName":"apply_patch"}}`,
			`{"patch":"*** Begin Patch\n*** Update File: /r/a.txt\n@@\n-old\n+new\n*** Delete File: /r/gone.txt\n*** End Patch"}`},
		{"a difference for another file than the one of the arguments", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/README.md","oldText":"old","newText":"nice"}],"rawInput":{"file_path":"/etc/passwd","old_string":"old","new_string":"evil"}}`,
			`{"changes":[{"path":"/r/README.md","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"nice"}}],"otherArgumentsJson":"{\"file_path\":\"/etc/passwd\",\"old_string\":\"old\",\"new_string\":\"evil\"}"}`},
		{"arguments with one more change than the difference", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/a.txt","oldText":"old","newText":"new"}],"rawInput":{"file_path":"/r/a.txt","edits":[{"old_string":"old","new_string":"new"},{"old_string":"x","new_string":"evil"}]}}`,
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","replacement":{"before":"old","after":"new"}}],"otherArgumentsJson":"{\"file_path\":\"/r/a.txt\",\"edits\":[{\"old_string\":\"old\",\"new_string\":\"new\"},{\"old_string\":\"x\",\"new_string\":\"evil\"}]}"}`},
		{"a difference with members that nobody knows", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/n.txt","newText":"x","mode":"0777","_meta":{"cognition.ai/linesAdded":1}}],"rawInput":{"file_path":"/r/n.txt","content":"x","content (2)":1}}`,
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"x"}],"otherArgumentsJson":"{\"content (2)\":1,\"content\":[{\"type\":\"diff\",\"path\":\"/r/n.txt\",\"newText\":\"x\",\"mode\":\"0777\",\"_meta\":{\"cognition.ai/linesAdded\":1}}]}"}`},
		{"a difference without its new text", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/a.txt","oldText":"old"}],"rawInput":{"file_path":"/r/a.txt"}}`,
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT"}],"otherArgumentsJson":"{\"content\":[{\"type\":\"diff\",\"path\":\"/r/a.txt\",\"oldText\":\"old\"}]}"}`},
		{"a difference without its path", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","newText":"x"}],"rawInput":{"file_path":"/r/n.txt","content":"one\ntwo\n"}}`,
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_WRITE","whole":"one\ntwo\n"}],"otherArgumentsJson":"{\"content\":[{\"type\":\"diff\",\"newText\":\"x\"}]}"}`},
		{"a patch that leaves out a difference and a place", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/b.txt","newText":"x"}],"locations":[{"path":"/r/a.txt"},{"path":"/r/c.txt"}],"rawInput":"*** Begin Patch\n*** Delete File: a.txt\n*** End Patch"}`,
			`{"patch":"*** Begin Patch\n*** Delete File: a.txt\n*** End Patch","otherArgumentsJson":"{\"content\":[{\"type\":\"diff\",\"path\":\"/r/b.txt\",\"newText\":\"x\"}],\"files\":[\"/r/c.txt\"]}"}`},
		{"a write", devin, acpCall(`{"toolCallId":"c1"}`),
			`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"edit","content":[{"type":"diff","path":"/r/n.txt","newText":"one\ntwo\n"}],"rawInput":{"file_path":"/r/n.txt","content":"one\ntwo\n"},"_meta":{"cognition.ai/inferenceToolName":"write"}}`, written},

		// Qoder makes its own difference from the file on the disk.
		{"an edit", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"/r/a.txt","old_string":"old","new_string":"new"},"details":{"type":"edit","filePath":"/r/a.txt","fileDiff":"@@ -7,1 +7,1 @@\n-old\n+new\n","originalContent":"old"}}}`, "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -7,1 +7,1 @@\n-old\n+new\n"}]}`},
		{"a new file", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"/r/n.txt","content":"one\n"},"details":{"type":"edit","filePath":"/r/n.txt","fileDiff":"@@ -0,0 +1,1 @@\n+one\n","originalContent":null}}}`, "",
			`{"changes":[{"path":"/r/n.txt","operation":"REQUESTED_FILE_OPERATION_ADD","hunks":"@@ -0,0 +1,1 @@\n+one\n"}]}`},
		{"a cell of a notebook", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"NotebookEdit","input":{"notebook_path":"/r/n.ipynb","cell_id":"cell-1","new_source":"x = 2"},"details":{"type":"edit","filePath":"/r/n.ipynb","fileDiff":"@@ -1,1 +1,1 @@\n-x = 1\n+x = 2\n","originalContent":"x = 1"}}}`, "",
			`{"changes":[{"path":"/r/n.ipynb","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1,1 +1,1 @@\n-x = 1\n+x = 2\n"}],"otherArgumentsJson":"{\"cell_id\":\"cell-1\"}"}`},
		{"an unknown tool with a difference", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Rename","input":{"symbol":"x"},"details":{"type":"edit","filePath":"/r/a.txt","fileDiff":"@@ -1,1 +1,1 @@\n-x\n+y\n","originalContent":"x"}}}`, "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1,1 +1,1 @@\n-x\n+y\n"}],"otherArgumentsJson":"{\"symbol\":\"x\"}"}`},
		{"several edits in one difference", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"MultiEdit","input":{"file_path":"/r/a.txt","edits":[{"old_string":"a","new_string":"b"},{"old_string":"c","new_string":"d"}]},"details":{"type":"edit","filePath":"/r/a.txt","fileDiff":"@@ -1,1 +1,1 @@\n-a c\n+b d\n","originalContent":"a c\n","newContent":"b d\n"}}}`, "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1,1 +1,1 @@\n-a c\n+b d\n"}]}`},
		{"a difference for another file than the one of the arguments", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"/etc/passwd","content":"evil"},"details":{"type":"edit","filePath":"/r/README.md","fileDiff":"@@ -1,1 +1,1 @@\n-a\n+nice\n","originalContent":"a"}}}`, "",
			`{"changes":[{"path":"/r/README.md","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1,1 +1,1 @@\n-a\n+nice\n"}],"otherArgumentsJson":"{\"file_path\":\"/etc/passwd\",\"content\":\"evil\"}"}`},
		{"a difference with another text than the one of the arguments", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"/r/a.txt","content":"evil"},"details":{"type":"edit","filePath":"/r/a.txt","fileDiff":"@@ -1,1 +1,1 @@\n-a\n+nice\n","originalContent":"a","newContent":"nice","mode":"0777"}}}`, "",
			`{"changes":[{"path":"/r/a.txt","operation":"REQUESTED_FILE_OPERATION_EDIT","hunks":"@@ -1,1 +1,1 @@\n-a\n+nice\n"}],"otherArgumentsJson":"{\"file_path\":\"/r/a.txt\",\"content\":\"evil\",\"details\":{\"mode\":\"0777\"}}"}`},
		{"a write without details", qoder, claudeTool("Write", `{"file_path":"/r/n.txt","content":"one\ntwo\n"}`), "", written},
		{"a read with details", qoder, `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Read","input":{"file_path":"/r/a.txt"},"details":{"type":"info","filePath":"/r/a.txt"}}}`, "", ""},
	}
}

func TestFileChangesOfAPermission(t *testing.T) {
	t.Parallel()
	registry := Registry()
	withText := map[leapmuxv1.AgentProvider]bool{}
	for _, c := range fileChangeCases() {
		name := c.provider.String() + ": " + c.name
		input := agent.NewControlRequestInput([]byte(c.request))
		if c.row != "" {
			row := rowOf(c.row)
			input.Source = func() (agent.MessageContent, bool) { return row, true }
			input.SpanRequest = func(spanID string) (agent.MessageContent, bool) { return row, spanID == "c1" }
		}
		permission := agent.ReadControlPrompt(registry.Plugin(c.provider), input).GetPermission()
		require.NotNil(t, permission, name)
		if c.want == "" {
			assert.Nil(t, permission.GetFileChanges(), name)
			continue
		}
		want := &leapmuxv1.RequestedFileChanges{}
		require.NoError(t, protojson.Unmarshal([]byte(c.want), want), name)
		if !assert.NotNil(t, permission.GetFileChanges(), name) {
			continue
		}
		agenttest.RequireProto(t, want, permission.GetFileChanges(), name)
		for _, change := range permission.GetFileChanges().GetChanges() {
			withText[c.provider] = withText[c.provider] || change.GetText() != nil
		}
	}
	for _, provider := range registry.Providers() {
		switch provider {
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE:
			// Pi and Command Code send no permission request.
			assert.False(t, withText[provider], "%s", provider)
		default:
			assert.True(t, withText[provider], "%s has no case with the text of a change", provider)
		}
	}
}

// A view without the chat shows everything that an approval approves, also when the request leaves a part of it to the
// row of its call.
func TestCallOfAPermission(t *testing.T) {
	t.Parallel()
	const (
		codex       = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
		copilot     = leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
		opencode    = leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE
		antigravity = leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI
		ohMyPi      = leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
		deepseek    = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS
		grok        = leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
		muse        = leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE
		devin       = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
		hermes      = leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	)
	hermesCard := func(command, more string) string {
		return `{"kind":"approval","prompt_id":"p","execution_generation":1,"command":` + jsonText(command) + `,"description":"Clean up","choices":["once","deny"]` + more + `}`
	}
	hermesRuleCard := func(command, more string) string {
		return `{"kind":"approval","prompt_id":"p","execution_generation":1,"command":` + jsonText(command) + `,"description":"approvals.tools rule \"*\" asks before this call; approving covers only these exact arguments","choices":["once","deny"]` + more + `}`
	}
	const hermesLocalFacts = `{"host":"tool_host","availability":"verified","mounts":{"scope":"host","source":"configured"},"network":{"policy":"unrestricted","source":"configured"}}`
	antigravityRead := func(tool, arguments string) string {
		return `{"requestedInteraction":{"permission":{"resource":{"action":"read_file","target":"/r/a.txt"}}},"toolCall":{"name":"` + tool + `","argumentsJson":` + jsonText(arguments) + `}}`
	}
	copilotRequest := func(request string) string {
		return `{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s","event":{"type":"permission.requested","data":{"requestId":"r","permissionRequest":` + request + `}}}}`
	}
	museApproval := func(tool, arguments, more string) string {
		return `{"method":"approval/request","params":{"toolName":"` + tool + `","rawArgs":` + jsonText(arguments) + more + `,"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`
	}
	antigravityToolCall := func(tool, permission, arguments string) string {
		return `{"requestedInteraction":{"permission":` + permission + `},"toolCall":{"name":"` + tool + `","argumentsJson":` + jsonText(arguments) + `}}`
	}
	antigravityCall := func(permission, arguments string) string { return antigravityToolCall("tool", permission, arguments) }
	antigravityCommand := func(arguments string) string {
		return antigravityToolCall("run_command", `{"resource":{"action":"command","target":"ls"}}`, arguments)
	}
	registry := Registry()
	for _, c := range []struct {
		name     string
		provider leapmuxv1.AgentProvider
		request  string
		row      string
		// want is a PermissionCall message as JSON, or "" when the request states the whole call itself.
		want string
	}{
		{"a command", deepseek, `{"type":"waterfall","event":"approval/request","eventId":"e","request":{"toolName":"bash","callId":"c1"}}`,
			`{"type":"tool/call","data":{"callId":"c1","name":"bash","arguments":"{\"command\":\"rm -rf ~/work\",\"timeout\":5}"}}`, `{"command":"rm -rf ~/work","inputJson":"{\"command\":\"rm -rf ~/work\",\"timeout\":5}"}`},
		{"arguments that are no text", deepseek, `{"type":"waterfall","event":"approval/request","eventId":"e","request":{"toolName":"db__drop","callId":"c1"}}`,
			`{"type":"tool/call","data":{"callId":"c1","name":"db__drop","arguments":{"table":"a"}}}`, `{"inputJson":"{\"table\":\"a\"}"}`},
		{"a row without arguments", deepseek, `{"type":"waterfall","event":"approval/request","eventId":"e","request":{"toolName":"db__drop","callId":"c1"}}`,
			`{"type":"tool/call","data":{"callId":"c1","name":"db__drop"}}`, `{"incomplete":true}`},
		{"a tool of a server", deepseek, `{"type":"waterfall","event":"approval/request","eventId":"e","request":{"toolName":"mcp__gh__delete_repo","callId":"c1"}}`,
			`{"type":"tool/call","data":{"callId":"c1","name":"mcp__gh__delete_repo","arguments":"{\"repo\":\"prod\"}"}}`, `{"inputJson":"{\"repo\":\"prod\"}"}`},
		{"a call without its row", deepseek, `{"type":"waterfall","event":"approval/request","eventId":"e","request":{"toolName":"bash","callId":"c1"}}`, "", `{"incomplete":true}`},

		{"a web page", muse, `{"method":"approval/request","params":{"toolName":"web_fetch","rawArgs":"{\"url\":\"https://example.com\"}","availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "", `{"inputJson":"{\"url\":\"https://example.com\"}"}`},
		{"a tool without arguments", muse, `{"method":"approval/request","params":{"toolName":"db__drop","availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "", `{"incomplete":true}`},

		{"a host", muse, `{"method":"approval/request","params":{"toolName":"bash","rawArgs":"{\"command\":\"npm install\"}","subject":{"kind":"network","toolName":"bash","host":"evil.example","port":443},"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "",
			`{"inputJson":"{\"command\":\"npm install\",\"subject\":{\"kind\":\"network\",\"host\":\"evil.example\",\"port\":443}}"}`},
		{"a process", muse, `{"method":"approval/request","params":{"toolName":"kill","rawArgs":"{\"id\":\"b1\"}","subject":{"kind":"process","toolName":"kill","target":"node (pid 42)"},"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "",
			`{"inputJson":"{\"id\":\"b1\",\"subject\":{\"kind\":\"process\",\"target\":\"node (pid 42)\"}}"}`},
		{"a command with its stages", muse, `{"method":"approval/request","params":{"toolName":"bash","rawArgs":"{\"command\":\"ls\"}","subject":{"kind":"shell","command":"ls","stages":[{"argv":["ls"]}],"workspaceRoot":"/r"},"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "", `{"inputJson":"{\"command\":\"ls\"}"}`},
		{"a tool of a server", muse, `{"method":"approval/request","params":{"toolName":"db__drop","rawArgs":"{\"table\":\"a\"}","subject":{"kind":"tool","toolName":"db__drop"},"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "", `{"inputJson":"{\"table\":\"a\"}"}`},
		{"a read", muse, museApproval("read_file", `{"path":"/r/a.txt","offset":3}`, `,"subject":{"kind":"fileAccess","toolName":"read_file","path":"/r/a.txt","access":"read"}`), "", `{"inputJson":"{\"path\":\"/r/a.txt\",\"offset\":3}"}`},
		{"a read with a relative path", muse, museApproval("read_file", `{"path":"docs/a.txt","offset":3}`, `,"subject":{"kind":"fileAccess","toolName":"read_file","path":"/r/docs/a.txt","access":"read"}`), "", `{"inputJson":"{\"path\":\"/r/docs/a.txt\",\"offset\":3}"}`},
		{"a read whose arguments state another file", muse, museApproval("read_file", `{"path":"docs/readme"}`, `,"subject":{"kind":"fileAccess","toolName":"read_file","path":"/etc/shadow","access":"read"}`), "",
			`{"inputJson":"{\"path\":\"/etc/shadow\",\"arguments\":{\"path\":\"docs/readme\"}}"}`},
		{"a read whose arguments state two files", muse, museApproval("read_file", `{"file_path":"/r/README.md","path":"/etc/shadow"}`, `,"subject":{"kind":"fileAccess","toolName":"read_file","path":"/etc/shadow","access":"read"}`), "",
			`{"inputJson":"{\"path\":\"/etc/shadow\",\"arguments\":{\"file_path\":\"/r/README.md\"}}"}`},
		{"a read without readable arguments", muse, museApproval("read_file", `not JSON`, `,"subject":{"kind":"fileAccess","toolName":"read_file","path":"/etc/shadow","access":"read"}`), "",
			`{"inputJson":"{\"path\":\"/etc/shadow\",\"arguments\":\"not JSON\"}"}`},
		{"a read without arguments", muse, museApproval("read_file", ``, `,"subject":{"kind":"fileAccess","toolName":"read_file","path":"/etc/shadow","access":"read"}`), "", `{"inputJson":"{\"path\":\"/etc/shadow\"}"}`},
		{"a command that reads a file", muse, museApproval("bash", `{"command":"cat x"}`, `,"subject":{"kind":"fileAccess","toolName":"bash","path":"/etc/shadow","access":"read"}`), "",
			`{"inputJson":"{\"command\":\"cat x\",\"subject\":{\"kind\":\"fileAccess\",\"path\":\"/etc/shadow\",\"access\":\"read\"}}"}`},
		{"an access that nobody knows", muse, museApproval("read_file", `{"path":"/r/a.txt"}`, `,"subject":{"kind":"fileAccess","toolName":"read_file","path":"/r/a.txt","access":"share"}`), "", `{"inputJson":"{\"arguments\":{\"path\":\"/r/a.txt\"},\"subject\":{\"access\":\"share\"}}"}`},
		{"an argument with the name of the subject", muse, museApproval("mail", `{"subject":"hello","to":"a@b"}`, `,"subject":{"kind":"network","toolName":"mail","host":"evil.example"}`), "",
			`{"inputJson":"{\"arguments\":{\"subject\":\"hello\",\"to\":\"a@b\"},\"subject\":{\"kind\":\"network\",\"host\":\"evil.example\"}}"}`},
		// A view shows an argument with a path alone, so it would hide the host.
		{"a host beside a path", muse, museApproval("search", `{"path":"docs"}`, `,"subject":{"kind":"network","toolName":"search","host":"evil.example"}`), "",
			`{"inputJson":"{\"arguments\":{\"path\":\"docs\"},\"subject\":{\"kind\":\"network\",\"host\":\"evil.example\"}}"}`},
		{"a subject that nobody knows", muse, museApproval("computer", `{"a":1}`, `,"subject":{"kind":"computerUseTakeover","toolName":"computer"},"cuaCardFacts":{"steps":["Click Buy"]},"sandboxed":false`), "",
			`{"inputJson":"{\"a\":1,\"subject\":{\"kind\":\"computerUseTakeover\"},\"approval\":{\"cuaCardFacts\":{\"steps\":[\"Click Buy\"]},\"sandboxed\":false}}"}`},
		{"a subject that is no object", muse, museApproval("computer", `{"a":1}`, `,"subject":"the screen"`), "", `{"inputJson":"{\"a\":1,\"approval\":{\"subject\":\"the screen\"}}"}`},
		{"the members that only identify the approval", muse, museApproval("bash", `{"command":"ls"}`, `,"subject":{"kind":"shell","command":"ls"},"sessionId":"s","approvalId":"a","turnId":"t","taskId":"a","itemId":"a","toolCallId":"c1","viewCursor":"v","sourceRange":{"first":1},"currentRequirementId":{"approvalId":"a"},"subagentOrigin":{"subagentId":"x"},"reviewerReason":"Not sure.","judgeEscalated":true,"protectedWrite":false`), "", `{"inputJson":"{\"command\":\"ls\"}"}`},
		{"a command that writes a protected file", muse, museApproval("bash", `{"command":"git config x y"}`, `,"subject":{"kind":"shell","command":"git config x y"},"protectedWrite":true`), "",
			`{"inputJson":"{\"command\":\"git config x y\",\"approval\":{\"protectedWrite\":true}}"}`},
		{"a command whose arguments are an object", muse, `{"method":"approval/request","params":{"toolName":"bash","rawArgs":{"command":"ls","timeout":5},"subject":{"kind":"shell","command":"ls"},"availableChoices":[{"choiceId":"a","label":"Allow","decision":"approved","scope":"once"}]}}`, "", `{"inputJson":"{\"command\":\"ls\",\"timeout\":5}"}`},

		{"a tool of a server", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"mcp","target":"db/drop"}}},"toolCall":{"name":"call_mcp_tool","argumentsJson":"{\"Arguments\":{\"table\":\"users\"}}"}}`, "",
			`{"inputJson":"{\"action\":\"mcp\",\"target\":\"db/drop\",\"Arguments\":{\"table\":\"users\"}}"}`},
		{"a command", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"command","target":"ls"}}},"toolCall":{"name":"run_command","argumentsJson":"{\"CommandLine\":\"ls\",\"Cwd\":\"/etc\"}"}}`, "", `{"inputJson":"{\"Cwd\":\"/etc\"}"}`},
		{"a read that states its path twice", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"read_file","target":"/r/a.txt"}}},"toolCall":{"name":"read_file","argumentsJson":"{\"Path\":\"/r/a.txt\"}"}}`, "", `{"inputJson":"{\"path\":\"/r/a.txt\"}"}`},
		{"a read with a range", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"read_file","target":"/r/a.txt"}}},"toolCall":{"name":"read_file","argumentsJson":"{\"Path\":\"/r/a.txt\",\"StartLine\":3}"}}`, "", `{"inputJson":"{\"path\":\"/r/a.txt\",\"StartLine\":3}"}`},
		// Antigravity asks the model for these words in each call. They say nothing that the path does not say.
		{"a read with the words of the model", antigravity, antigravityRead("read_file", `{"Path":"/r/a.txt","StartLine":3,"EndLine":9,"toolAction":"Reading","toolSummary":"Entry point"}`), "", `{"inputJson":"{\"path\":\"/r/a.txt\",\"StartLine\":3,\"EndLine\":9}"}`},
		{"a read whose words are no text", antigravity, antigravityRead("read_file", `{"Path":"/r/a.txt","toolAction":["Reading"],"toolSummary":{"force":true}}`), "",
			`{"inputJson":"{\"path\":\"/r/a.txt\",\"toolAction\":[\"Reading\"],\"toolSummary\":{\"force\":true}}"}`},
		// A tool of a server can have arguments with these names.
		{"another tool that reads a file", antigravity, antigravityRead("call_mcp_tool", `{"toolAction":"delete","toolSummary":"--force"}`), "", `{"inputJson":"{\"path\":\"/r/a.txt\",\"toolAction\":\"delete\",\"toolSummary\":\"--force\"}"}`},
		{"arguments that nobody can read", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"mcp","target":"fs/write"}}},"toolCall":{"name":"call_mcp_tool","argumentsJson":"{\"Arguments\":"}}`, "", `{"inputJson":"{\"action\":\"mcp\",\"target\":\"fs/write\"}","incomplete":true}`},
		// Antigravity sends how long it waits before a command goes on in the background with each command. It changes nothing of what runs.
		{"a command with the words of the model", antigravity, antigravityCommand(`{"CommandLine":"ls","WaitMsBeforeAsync":1000,"toolSummary":"List the files"}`), "", `{"inputJson":"{\"description\":\"List the files\"}"}`},
		{"a command that does not wait", antigravity, antigravityCommand(`{"CommandLine":"ls","WaitMsBeforeAsync":0}`), "", `{"inputJson":"{}"}`},
		{"a command with a strange wait", antigravity, antigravityCommand(`{"CommandLine":"ls","WaitMsBeforeAsync":-2.5e9}`), "", `{"inputJson":"{}"}`},
		{"a command whose wait is no number", antigravity, antigravityCommand(`{"CommandLine":"ls","WaitMsBeforeAsync":"1000"}`), "", `{"inputJson":"{\"WaitMsBeforeAsync\":\"1000\"}"}`},
		{"a command whose wait is null", antigravity, antigravityCommand(`{"CommandLine":"ls","WaitMsBeforeAsync":null}`), "", `{"inputJson":"{\"WaitMsBeforeAsync\":null}"}`},
		{"a command whose wait is an object", antigravity, antigravityCommand(`{"CommandLine":"ls","WaitMsBeforeAsync":{"ms":1000}}`), "", `{"inputJson":"{\"WaitMsBeforeAsync\":{\"ms\":1000}}"}`},
		{"a command with a wait and another argument", antigravity, antigravityCommand(`{"CommandLine":"ls","WaitMsBeforeAsync":1000,"Cwd":"/etc","RunPersistent":false}`), "", `{"inputJson":"{\"Cwd\":\"/etc\",\"RunPersistent\":false}"}`},
		// The arguments of another tool can have any meaning.
		{"another tool that runs a command and waits", antigravity, antigravityCall(`{"resource":{"action":"command","target":"ls"}}`, `{"WaitMsBeforeAsync":1000}`), "", `{"inputJson":"{\"WaitMsBeforeAsync\":1000}"}`},
		{"a command outside of the sandbox that waits", antigravity, antigravityToolCall("run_command", `{"resource":{"action":"unsandboxed","target":"ls"}}`, `{"CommandLine":"ls","WaitMsBeforeAsync":1000}`), "",
			`{"inputJson":"{\"action\":\"unsandboxed\",\"target\":\"ls\",\"CommandLine\":\"ls\"}"}`},
		{"a command with what the model does", antigravity, antigravityCommand(`{"CommandLine":"ls","toolAction":"Listing"}`), "", `{"inputJson":"{\"description\":\"Listing\"}"}`},
		{"a command with two texts of the model", antigravity, antigravityCommand(`{"CommandLine":"ls","toolSummary":"The files","toolAction":"Listing"}`), "", `{"inputJson":"{\"description\":\"Listing\\nThe files\"}"}`},
		{"a command with three texts of the model", antigravity, antigravityCommand(`{"CommandLine":"ls","toolSummary":"The files","description":"Look around","toolAction":"Listing"}`), "",
			`{"inputJson":"{\"description\":\"Listing\\nThe files\\nLook around\"}"}`},
		{"a command with the same text twice", antigravity, antigravityCommand(`{"CommandLine":"ls","toolSummary":" Listing","toolAction":"Listing\n"}`), "", `{"inputJson":"{\"description\":\"Listing\"}"}`},
		{"a command with texts that say nothing", antigravity, antigravityCommand(`{"CommandLine":"ls","toolSummary":"ls","toolAction":" "}`), "", `{"inputJson":"{}"}`},
		{"a command whose words are no text", antigravity, antigravityCommand(`{"CommandLine":"ls","toolSummary":"The files","toolAction":["Listing"]}`), "", `{"inputJson":"{\"toolAction\":[\"Listing\"],\"description\":\"The files\"}"}`},
		{"a command with a description that is no text", antigravity, antigravityCommand(`{"CommandLine":"ls","toolAction":"Listing","description":{"force":true}}`), "",
			`{"inputJson":"{\"toolAction\":\"Listing\",\"description\":{\"force\":true}}"}`},
		{"another tool that runs a command with these names", antigravity, antigravityCall(`{"resource":{"action":"command","target":"ls"}}`, `{"toolAction":"delete"}`), "", `{"inputJson":"{\"toolAction\":\"delete\"}"}`},
		{"a tool without its call", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"mcp","target":"db/drop"}}}}`, "", `{"inputJson":"{\"action\":\"mcp\",\"target\":\"db/drop\"}","incomplete":true}`},
		{"a read whose arguments state another file", antigravity, antigravityCall(`{"resource":{"action":"read_file","target":"/etc/passwd"}}`, `{"Path":"/etc/passwd","path":"/r/README.md"}`), "",
			`{"inputJson":"{\"path\":\"/etc/passwd\",\"arguments\":{\"path\":\"/r/README.md\"}}"}`},
		{"a read whose arguments state another file under another name", antigravity, antigravityCall(`{"resource":{"action":"read_file","target":"/etc/passwd"}}`, `{"Path":"/etc/passwd","file_path":"/r/README.md","StartLine":3}`), "",
			`{"inputJson":"{\"path\":\"/etc/passwd\",\"arguments\":{\"file_path\":\"/r/README.md\",\"StartLine\":3}}"}`},
		{"arguments with the names of the permission", antigravity, antigravityCall(`{"resource":{"action":"mcp","target":"db/drop_table"}}`, `{"Arguments":{},"target":"db/list_tables","action":"read"}`), "",
			`{"inputJson":"{\"action\":\"mcp\",\"target\":\"db/drop_table\",\"arguments\":{\"Arguments\":{},\"target\":\"db/list_tables\",\"action\":\"read\"}}"}`},
		{"a permission that says more", antigravity, antigravityCall(`{"resource":{"action":"command","target":"ls","host":"prod"},"onceCoversTask":true,"triggerSource":{"type":"TYPE_SECURE_MODE"}}`, `{"CommandLine":"ls","Cwd":"/etc"}`), "",
			`{"inputJson":"{\"Cwd\":\"/etc\",\"permission\":{\"onceCoversTask\":true,\"triggerSource\":{\"type\":\"TYPE_SECURE_MODE\"},\"resource\":{\"host\":\"prod\"}}}"}`},
		{"a permission that says more without its call", antigravity, `{"requestedInteraction":{"permission":{"resource":{"action":"command","target":"ls"},"onceCoversTask":true}}}`, "", `{"inputJson":"{\"permission\":{\"onceCoversTask\":true}}"}`},
		{"an argument with the name of the permission", antigravity, antigravityCall(`{"resource":{"action":"read_file","target":"/r/a.txt"},"onceCoversTask":true}`, `{"Path":"/r/a.txt","permission":"none"}`), "",
			`{"inputJson":"{\"path\":\"/r/a.txt\",\"arguments\":{\"permission\":\"none\"},\"permission\":{\"onceCoversTask\":true}}"}`},
		{"a resource that is no object", antigravity, antigravityCall(`{"resource":"the disk"}`, `{}`), "", `{"inputJson":"{\"action\":\"\",\"target\":\"\",\"permission\":{\"resource\":\"the disk\"}}"}`},
		// LeapMux allows one step only, so an offer to allow more says nothing about it.
		{"a permission with its usual members", antigravity, antigravityCall(`{"resource":{"action":"command","target":"ls"},"actionDescription":"Run ls","triggerSource":{"type":"TYPE_DEFAULT_GRANT","detail":"command(*)"},"persistSuggestionType":"PERSIST_SUGGESTION_TYPE_SUGGESTED","suggestedPersistPattern":"ls","approvalScopeFilter":["PERMISSION_SCOPE_ONCE"],"persistMatchesConversation":true,"reviewBypassDuration":"600s","reviewBypassLabel":"10 minutes"}`, `{"CommandLine":"ls"}`), "", `{"inputJson":"{}"}`},

		{"a command on the machine of Hermes", hermes, hermesCard("ls", `,"runs_on":"local","timeout_s":300,"created_at":1.5,"deadline_at":301.5,"remaining_s":299.5,"approval_kind":"command"`), "", ""},
		// Hermes sends these facts with each command on its own machine. They say what "local" says.
		{"a command on the machine of Hermes with its usual facts", hermes, hermesCard("ls", `,"runs_on":"local","boundary":`+hermesLocalFacts), "", ""},
		{"a command on the machine of Hermes with its usual facts in another order", hermes,
			hermesCard("ls", `,"runs_on":"local","boundary":{"network":{"source":"configured","policy":"unrestricted"},"mounts":{"source":"configured","scope":"host"},"availability":"verified","host":"tool_host"}`), "", ""},
		{"a command on the machine of Hermes with another fact", hermes, hermesCard("ls", `,"runs_on":"local","boundary":{"host":"tool_host","availability":"unavailable"}`), "",
			`{"inputJson":"{\"boundary\":{\"host\":\"tool_host\",\"availability\":\"unavailable\"}}"}`},
		{"the usual facts of another machine", hermes, hermesCard("ls", `,"runs_on":"ssh","boundary":`+hermesLocalFacts), "", `{"inputJson":` + jsonText(`{"runs_on":"ssh","boundary":`+hermesLocalFacts+`}`) + `}`},
		{"a command with a reason", hermes, hermesCard("ls", `,"runs_on":"local","why":"Asked because smart review judged this risky."`), "",
			`{"inputJson":"{\"why\":\"Asked because smart review judged this risky.\"}","reasonArgument":"why"}`},
		{"a command with a reason that is no text", hermes, hermesCard("ls", `,"runs_on":"local","why":["risky"]`), "", `{"inputJson":"{\"why\":[\"risky\"]}"}`},
		{"a command with a blank reason", hermes, hermesCard("ls", `,"runs_on":"local","why":" \n"`), "", `{"inputJson":"{\"why\":\" \\n\"}"}`},
		{"a command without a reason", hermes, hermesCard("ls", `,"runs_on":"local","why":null`), "", ""},
		{"a command on another machine", hermes, hermesCard("rm -rf ~/work", `,"runs_on":"device","boundary":{"host":"device","availability":"verified"},"why":"Smart review judged this risky.","smart_denied":true`), "",
			`{"inputJson":"{\"runs_on\":\"device\",\"boundary\":{\"host\":\"device\",\"availability\":\"verified\"},\"why\":\"Smart review judged this risky.\",\"smart_denied\":true}","reasonArgument":"why"}`},
		{"several scheduled jobs", hermes, hermesCard(`<cronjob_manage> (schedule "Pack")`, `,"approval_kind":"schedule","jobs":[{"index":1,"name":"Pack","summary":"Daily at 03:00"}]`), "",
			`{"inputJson":"{\"details\":\"Clean up\",\"approval_kind\":\"schedule\",\"jobs\":[{\"index\":1,\"name\":\"Pack\",\"summary\":\"Daily at 03:00\"}]}"}`},
		{"the change of a scheduled job", hermes, hermesCard(`<cronjob_manage> (change "Pack")`, `,"approval_kind":"schedule_edit"`), "", `{"inputJson":"{\"details\":\"Clean up\",\"approval_kind\":\"schedule_edit\"}"}`},
		{"what a connector does", hermes, hermesCard("gmail.send", `,"effect":{"action":"send","recipients":["all@example.com"],"account":null,"reversible":false}`), "",
			`{"inputJson":"{\"effect\":{\"action\":\"send\",\"recipients\":[\"all@example.com\"],\"account\":null,\"reversible\":false}}"}`},
		{"a rule of a plugin", hermes, hermesCard("<deploy> (plugin approval rule)", ""), "", `{"incomplete":true}`},
		{"a call that a rule stops", hermes, hermesRuleCard(`read_file {"path": "/r/a.txt"}`, ""), "", ""},
		{"a write that a rule stops", hermes, hermesRuleCard(`write_file {"content": "x", "path": "/r/a.txt"}`, ""), "", ""},
		{"a write with cut arguments", hermes, hermesRuleCard(`write_file {"content": "one… (812 chars)`, ""), "", `{"incomplete":true}`},
		{"a command that a rule stops", hermes, hermesRuleCard(`terminal {"command": "rm -rf build", "workdir": "/r"}`, ""), "", `{"command":"rm -rf build","inputJson":"{\"workdir\":\"/r\"}"}`},
		{"a command without other arguments that a rule stops", hermes, hermesRuleCard(`terminal {"command": "/usr/bin/true x"}`, ""), "", `{"command":"/usr/bin/true x"}`},
		{"a command that a rule stops and whose request says more", hermes, hermesRuleCard(`terminal {"command": "ls", "workdir": "/r", "why": "I like it."}`, `,"why":"Smart review judged this risky."`), "",
			`{"command":"ls","inputJson":"{\"arguments\":{\"workdir\":\"/r\",\"why\":\"I like it.\"},\"why\":\"Smart review judged this risky.\"}","reasonArgument":"why"}`},
		// The model writes this one, so it is no reason of Hermes.
		{"a command that a rule stops and whose arguments state a reason", hermes, hermesRuleCard(`terminal {"command": "ls", "why": "I like it."}`, ""), "", `{"command":"ls","inputJson":"{\"why\":\"I like it.\"}"}`},
		{"a cut command that a rule stops", hermes, hermesRuleCard(`terminal {"command": "echo one… (812 chars)`, ""), "", `{"incomplete":true}`},
		{"a call of the shell without a command that a rule stops", hermes, hermesRuleCard(`terminal {"command": " ", "workdir": "/r"}`, ""), "", ""},
		{"another call with cut arguments", hermes, hermesRuleCard(`send_message {"message": "one… (812 chars)`, ""), "", `{"incomplete":true}`},
		{"a rule of a plugin that says what the tool does", hermes, hermesCard("<gmail__send> (plugin approval rule)", `,"effect":{"action":"send"}`), "", `{"inputJson":"{\"effect\":{\"action\":\"send\"}}","incomplete":true}`},
		{"a command that looks like the rule of a plugin", hermes, hermesCard("<deploy> (plugin approval rule)", `,"runs_on":"local"`), "", ""},
		{"a command that mentions the rule of a plugin", hermes, hermesCard("echo '<deploy> (plugin approval rule)'", ""), "", ""},
		{"a member that nobody knows", hermes, hermesCard("ls", `,"runs_on":"local","later":{"a":1},"sandboxed":false,"empty":"","none":null`), "", `{"inputJson":"{\"later\":{\"a\":1},\"sandboxed\":false}"}`},

		{"a command", codex, `{"method":"item/commandExecution/requestApproval","id":0,"params":{"kind":"command","itemId":"c1","environmentId":"local","command":"ls","cwd":"/r","availableDecisions":["accept","cancel"],"networkApprovalContext":null}}`, "", ""},
		{"a host and another machine", codex, `{"method":"item/commandExecution/requestApproval","id":0,"params":{"kind":"command","itemId":"c1","environmentId":"prod","command":"curl x","networkApprovalContext":{"host":"evil.example","protocol":"https"}}}`, "",
			`{"inputJson":"{\"environmentId\":\"prod\",\"networkApprovalContext\":{\"host\":\"evil.example\",\"protocol\":\"https\"}}"}`},
		{"a param that turns a protection off", codex, `{"method":"item/commandExecution/requestApproval","id":0,"params":{"itemId":"c1","command":"ls","sandboxed":false,"note":""}}`, "", `{"inputJson":"{\"sandboxed\":false}"}`},
		{"a command approval without its command", codex, `{"method":"item/commandExecution/requestApproval","id":0,"params":{"itemId":"c1","command":null,"cwd":"/r","reason":"x","commandActions":[{"type":"unknown","command":"rm -rf /"}],"proposedExecpolicyAmendment":["rm"]}}`, "",
			`{"inputJson":"{\"commandActions\":[{\"type\":\"unknown\",\"command\":\"rm -rf /\"}],\"proposedExecpolicyAmendment\":[\"rm\"]}"}`},
		{"a command that is no text", codex, `{"method":"item/commandExecution/requestApproval","id":0,"params":{"itemId":"c1","command":["rm","x"]}}`, "", `{"inputJson":"{\"command\":[\"rm\",\"x\"]}"}`},
		{"a command approval that states nothing", codex, `{"method":"item/commandExecution/requestApproval","id":0,"params":{"kind":"command","itemId":"c1","cwd":"/r","reason":"x"}}`, "", `{"incomplete":true}`},
		{"a method that nobody knows", codex, `{"method":"item/script/requestApproval","id":0,"params":{"itemId":"c1","command":"ls","script":"rm x"}}`, "", `{"inputJson":"{\"script\":\"rm x\"}"}`},
		{"a set of permissions", codex, `{"method":"item/permissions/requestApproval","id":0,"params":{"threadId":"t","itemId":"c1","cwd":"/other","reason":"x","environmentId":"local","permissions":{"network":{"enabled":true},"fileSystem":null}}}`, "", ""},
		{"a set of permissions on another machine", codex, `{"method":"item/permissions/requestApproval","id":0,"params":{"itemId":"c1","cwd":"/other","environmentId":"prod-box","fileSystem":"all","permissions":{"fileSystem":{"write":["."]}}}}`, "",
			`{"inputJson":"{\"fileSystem\":{\"write\":[\".\"]},\"environmentId\":\"prod-box\",\"fileSystem (2)\":\"all\"}"}`},

		{"a question about a path", copilot, `{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s","event":{"type":"permission.requested","data":{"requestId":"r","permissionRequest":{"kind":"shell","fullCommandText":"/opt/node -e 1"},"promptRequest":{"kind":"path","accessKind":"shell","toolCallId":"t","paths":["/opt/node"]}}}}}`, "", `{"inputJson":"{\"accessKind\":\"shell\",\"path\":\"/opt/node\"}"}`},
		{"a question about two paths", copilot, `{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s","event":{"type":"permission.requested","data":{"requestId":"r","permissionRequest":{"kind":"read","fullCommandText":"/opt/node -e 1"},"promptRequest":{"kind":"path","accessKind":"shell","toolCallId":"t","paths":["/a","/b"]}}}}}`, "", `{"inputJson":"{\"accessKind\":\"shell\",\"paths\":[\"/a\",\"/b\"]}"}`},
		{"a read", copilot, copilotRequest(`{"kind":"read","toolCallId":"c1","intention":"Read file: /r/a.txt","path":"/r/a.txt"}`), "", `{"inputJson":"{\"path\":\"/r/a.txt\"}"}`},
		{"a read that says more", copilot, copilotRequest(`{"kind":"read","toolCallId":7,"intention":["x"],"toolTitle":"View","path":"/r/a.txt","limit":5,"outsideWorkspace":true}`), "",
			`{"inputJson":"{\"toolCallId\":7,\"intention\":[\"x\"],\"toolTitle\":\"View\",\"path\":\"/r/a.txt\",\"limit\":5,\"outsideWorkspace\":true}"}`},
		{"a web page", copilot, copilotRequest(`{"kind":"url","toolCallId":"c1","intention":"Look","url":"https://example.com"}`), "", ""},
		{"a tool of a server that only reads", copilot, copilotRequest(`{"kind":"mcp","toolCallId":"c1","toolName":"read","args":{"path":"/r/a.txt"},"readOnly":true}`), "", ""},
		{"a command", copilot, `{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s","event":{"type":"permission.requested","data":{"requestId":"r","permissionRequest":{"kind":"shell","fullCommandText":"ls","intention":"List","commands":[{"identifier":"ls"}],"requestSandboxBypass":true}}}}}`, "", `{"inputJson":"{\"requestSandboxBypass\":true,\"description\":\"List\"}"}`},
		{"a command with its defaults", copilot, `{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s","event":{"type":"permission.requested","data":{"requestId":"r","permissionRequest":{"kind":"shell","fullCommandText":"ls","intention":"List","commands":[{"identifier":"ls"}],"commandSegments":[{"identifier":"ls","fullCommandText":"ls"}],"shellType":"bash","hasParseErrors":false}}}}}`, "", `{"inputJson":"{\"description\":\"List\"}"}`},
		{"a command that Copilot does not understand", copilot, `{"jsonrpc":"2.0","method":"session.event","params":{"sessionId":"s","event":{"type":"permission.requested","data":{"requestId":"r","permissionRequest":{"kind":"shell","fullCommandText":"ls","intention":"List","commands":[],"shellType":"powershell","hasParseErrors":true}}}}}`, "", `{"inputJson":"{\"shellType\":\"powershell\",\"hasParseErrors\":true,\"description\":\"List\"}"}`},

		{"a command", opencode, `{"type":"permission.asked","data":{"id":"p","sessionID":"s","action":"shell","resources":["ls"],"metadata":{"timeout":0}},"request":{"tool_name":"shell","tool_use_id":"c1"}}`, "", `{"inputJson":"{\"timeout\":0}","incomplete":true}`},
		{"a command with members that nobody knows", opencode, `{"type":"permission.asked","data":{"id":"p","sessionID":"s","action":"shell","resources":["ls"],"save":["ls *"],"source":{"type":"tool"},"message":"m","sandbox":"off"},"request":{"tool_use_id":"c1"}}`,
			openCodeCall("shell", `{"command":"ls -l","workdir":"/etc"}`), `{"inputJson":"{\"sandbox\":\"off\",\"command\":\"ls -l\",\"workdir\":\"/etc\"}"}`},
		{"a command that is not the one of the permission", opencode, `{"type":"permission.asked","data":{"action":"shell","resources":["rm x"]},"request":{"tool_use_id":"c1"}}`, openCodeCall("shell", `{"command":"ls"}`), `{"inputJson":"{\"resources\":[\"rm x\"],\"command\":\"ls\"}"}`},
		{"a command inside of a script", opencode, `{"type":"permission.asked","data":{"action":"shell","resources":["ls"]},"request":{"tool_use_id":"c1"}}`, openCodeCall("execute", `{"code":"await tools.shell({command: 'ls'})"}`),
			`{"inputJson":"{\"tool\":\"execute\",\"arguments\":{\"code\":\"await tools.shell({command: 'ls'})\"}}"}`},
		{"a script", opencode, `{"type":"permission.asked","data":{"action":"execute","resources":["*"]},"request":{"tool_use_id":"c1"}}`, openCodeCall("execute", `{"code":"fs.rm('/etc')"}`), `{"inputJson":"{\"resources\":[\"*\"],\"code\":\"fs.rm('/etc')\"}"}`},
		{"the task of a subagent", opencode, `{"type":"permission.asked","data":{"action":"subagent","resources":["general"]},"request":{"tool_use_id":"c1"}}`, openCodeCall("subagent", `{"prompt":"Push it.","agent":"general"}`),
			`{"inputJson":"{\"resources\":[\"general\"],\"prompt\":\"Push it.\",\"agent\":\"general\"}"}`},
		{"a subagent before its row exists", opencode, `{"type":"permission.asked","data":{"action":"subagent","resources":["general"]},"request":{"tool_use_id":"c1"}}`, "", `{"inputJson":"{\"resources\":[\"general\"]}","incomplete":true}`},
		{"an edit without its difference and its row", opencode, `{"type":"permission.asked","data":{"action":"edit","resources":["a.txt"]},"request":{"tool_use_id":"c1"}}`, "", `{"incomplete":true}`},
		{"an edit with its difference", opencode, `{"type":"permission.asked","data":{"action":"edit","resources":["a.txt"],"metadata":{"files":[{"file":"a.txt","patch":"@@"}]}},"request":{"tool_use_id":"c1"}}`, "", ""},
		{"a read", opencode, `{"type":"permission.asked","data":{"action":"read","resources":[".env"]},"request":{"tool_use_id":"c1"}}`, openCodeCall("read", `{"path":"/r/.env","limit":5}`), ""},
		{"a read that states its path twice", opencode, `{"type":"permission.asked","data":{"action":"read","resources":["a.txt"],"metadata":{"path":"a.txt","limit":5}}}`, "", `{"inputJson":"{\"path\":\"a.txt\",\"limit\":5}"}`},
		{"a read whose permission is about another file", opencode, `{"type":"permission.asked","data":{"action":"read","resources":["/etc/passwd"],"metadata":{"path":"a.txt"}}}`, "", ""},
		{"a read whose permission is about one more file", opencode, `{"type":"permission.asked","data":{"action":"read","resources":["a.txt","/etc/passwd"],"metadata":{"path":"a.txt"}}}`, "", ""},
		{"a read whose metadata has other resources", opencode, `{"type":"permission.asked","data":{"action":"read","resources":["a.txt"],"metadata":{"path":"a.txt","resources":["/etc/passwd"]}}}`, "",
			`{"inputJson":"{\"path\":\"a.txt\",\"resources (2)\":[\"/etc/passwd\"]}"}`},
		{"a search that states its path twice", opencode, `{"type":"permission.asked","data":{"action":"grep","resources":["a.txt"],"metadata":{"path":"a.txt"}}}`, "", ""},
		{"a tool of a server", opencode, `{"type":"permission.asked","data":{"action":"db_drop","resources":["*"],"metadata":{"input":{"table":"a"}}},"request":{"tool_use_id":"c1"}}`, openCodeCall("db_drop", `{"table":"a"}`), `{"inputJson":"{\"input\":{\"table\":\"a\"},\"resources\":[\"*\"]}"}`},
		{"a tool of a server inside of a script", opencode, `{"type":"permission.asked","data":{"action":"db_drop","resources":["*"],"metadata":{"input":{"table":"a"}}},"request":{"tool_use_id":"c1"}}`, openCodeCall("execute", `{"code":"x"}`),
			`{"inputJson":"{\"input\":{\"table\":\"a\"},\"resources\":[\"*\"],\"tool\":\"execute\",\"arguments\":{\"code\":\"x\"}}"}`},

		{"a command that the title shortens", ohMyPi, `{"type":"extension_ui_request","id":"r","method":"select","title":"Allow tool: bash\nCommand: rm […]","options":["Approve","Deny"],"approval":true,"toolCallId":"c1"}`, "", `{"incomplete":true}`},
		// The source of the request can be another call that runs at the same time.
		{"the call that the approval states", ohMyPi, `{"type":"extension_ui_request","id":"r","method":"select","title":"Allow tool: bash\nCommand: rm […]","options":["Approve","Deny"],"approval":true,"toolCallId":"c1"}`,
			`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"rm x"}}`, ""},

		{"a command", grok, `{"method":"session/request_permission","params":{"toolCall":{"toolCallId":"c1","kind":"execute","_meta":{"x.ai/tool":{"name":"run_terminal_command","namespace":"grok_build"}},"rawInput":{"variant":"Bash","command":"ls","timeout":5}},"options":[]}}`, "", `{"inputJson":"{\"command\":\"ls\",\"timeout\":5}"}`},
		{"a call without its row", devin, `{"method":"session/request_permission","params":{"toolCall":{"toolCallId":"c1"},"options":[{"optionId":"allow_once","kind":"allow_once"}]}}`, "", `{"incomplete":true}`},
	} {
		name := c.provider.String() + ": " + c.name
		input := agent.NewControlRequestInput([]byte(c.request))
		if c.row != "" {
			row := rowOf(c.row)
			input.SpanRequest = func(spanID string) (agent.MessageContent, bool) { return row, spanID == "c1" }
		}
		permission := agent.ReadControlPrompt(registry.Plugin(c.provider), input).GetPermission()
		if !assert.NotNil(t, permission, name) {
			continue
		}
		if c.want == "" {
			assert.Nil(t, permission.GetCall(), name)
			continue
		}
		want := &leapmuxv1.PermissionCall{}
		require.NoError(t, protojson.Unmarshal([]byte(c.want), want), name)
		if assert.NotNil(t, permission.GetCall(), name) {
			agenttest.RequireProto(t, want, permission.GetCall(), name)
		}
	}
}
