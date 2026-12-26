package agenttest

import (
	"encoding/json"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// ShellCommandCase is one permission request, and the command that the provider reads from it
// (agent.Provider.ShellCommandOf).
type ShellCommandCase struct {
	Provider leapmuxv1.AgentProvider
	Name     string
	Request  string
	// Row is the row of the call that the request asks about (ShellCallID), as SpanRequest and Source
	// return it. An empty Row means that the row does not exist yet.
	Row agent.MessageContent
	// Command is the command, or "" for a request that LeapMux must not answer by itself.
	Command string
}

// Input is the provider input of the case.
func (c ShellCommandCase) Input() agent.ControlRequestInput {
	input := agent.NewControlRequestInput([]byte(c.Request))
	if len(c.Row.Original) > 0 {
		input.Source = func() (agent.MessageContent, bool) { return c.Row, true }
		input.SpanRequest = func(spanID string) (agent.MessageContent, bool) { return c.Row, spanID == ShellCallID }
	}
	return input
}

// ShellCallID is the ID of the call that each case asks about.
const ShellCallID = "c1"

// PlainMemoryCommand is the command of the cases: a plain command of the shared memory.
const PlainMemoryCommand = `leapmux memory create "Use the port 4327" --title=Port`

// ShellCommandCases returns one accepted request for each provider that asks before it runs a shell
// command, and one request for each reason to refuse it. The command is always plain
// (memory.PlainCommand), so only the provider can refuse a case.
func ShellCommandCases() []ShellCommandCase {
	quoted, _ := json.Marshal(PlainMemoryCommand)
	command := string(quoted)
	encodedArguments, _ := json.Marshal(`{"command":` + command + `,"timeout":5}`)
	var cases []ShellCommandCase
	add := func(provider leapmuxv1.AgentProvider, name, request, row, want string) {
		c := ShellCommandCase{Provider: provider, Name: name, Request: request, Command: want}
		if row != "" {
			c.Row = agent.MessageContent{Original: []byte(row)}
		}
		cases = append(cases, c)
	}

	claudeShaped := func(fields string) string {
		return `{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool",` + fields + `}}`
	}
	for _, provider := range []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER} {
		add(provider, "a command", claudeShaped(`"tool_name":"Bash","requires_user_interaction":false,"input":{"command":`+command+`,"description":"Save a fact","run_in_background":false}`), "", PlainMemoryCommand)
		add(provider, "a person must answer", claudeShaped(`"tool_name":"Bash","requires_user_interaction":true,"input":{"command":`+command+`}`), "", "")
		add(provider, "PowerShell", claudeShaped(`"tool_name":"PowerShell","input":{"command":`+command+`}`), "", "")
		add(provider, "another tool", claudeShaped(`"tool_name":"mcp__x__run","input":{"command":`+command+`}`), "", "")
		add(provider, "another environment", claudeShaped(`"tool_name":"Bash","input":{"command":`+command+`,"env":{"PATH":"/tmp"}}`), "", "")
		add(provider, "no command", claudeShaped(`"tool_name":"Bash","input":{"command":7}`), "", "")
	}

	zcode := func(method, tool string) string {
		return `{"type":"control_request","request_id":"p1","id":"s1","method":"` + method + `","request":{"tool_name":"` + tool + `","tool_use_id":"c1","input":{"command":` + command + `}},"params":{}}`
	}
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, "a command", zcode(contracts.ZCodeMethodRequestPermission, "Bash"), "", PlainMemoryCommand)
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, "PowerShell", zcode(contracts.ZCodeMethodRequestPermission, "PowerShell"), "", "")
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, "a question", zcode(contracts.ZCodeMethodRequestUserInput, "Bash"), "", "")

	codex := func(command, fields string) string {
		text, _ := json.Marshal(command)
		return `{"id":7,"method":"item/commandExecution/requestApproval","params":{"itemId":"i1","command":` + string(text) + fields + `}}`
	}
	const codexCommand = `/bin/zsh -lc 'leapmux memory create "Use the port 4327" --title=Port'`
	codexProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	add(codexProvider, "a command", codex(codexCommand, `,"kind":"command","networkApprovalContext":null`), "", PlainMemoryCommand)
	add(codexProvider, "an older program", codex(codexCommand, ``), "", PlainMemoryCommand)
	add(codexProvider, "without a shell", codex(PlainMemoryCommand, ``), "", PlainMemoryCommand)
	add(codexProvider, "double quotes", codex(`/usr/bin/bash -lc "leapmux memory create \"Use the port 4327\" --title=Port"`, ``), "", PlainMemoryCommand)
	add(codexProvider, "a host", codex(codexCommand, `,"networkApprovalContext":{"host":"example.com","protocol":"https"}`), "", "")
	add(codexProvider, "the input of a running command", codex(codexCommand, `,"kind":"stdin"`), "", "")
	add(codexProvider, "an unreadable kind", codex(codexCommand, `,"kind":7`), "", "")
	add(codexProvider, "a shell of the repository", codex(`/work/repo/bin/zsh -lc 'leapmux memory list'`, ``), "", "")
	add(codexProvider, "one more word", codex(codexCommand+" more", ``), "", "")
	add(codexProvider, "an interactive shell", codex(`/bin/zsh -ic 'leapmux memory list'`, ``), "", "")
	add(codexProvider, "an expansion", codex(`/bin/zsh -lc "leapmux memory get $X"`, ``), "", "")
	add(codexProvider, "a file change", `{"id":7,"method":"item/fileChange/requestApproval","params":{"itemId":"i1","command":`+command+`}}`, "", "")

	copilot := func(request, prompt string) string {
		return `{"method":"session.event","params":{"sessionId":"s1","event":{"type":"permission.requested","data":{"requestId":"r1","permissionRequest":{` + request + `},"promptRequest":{` + prompt + `}}}}}`
	}
	shell := `"kind":"shell","fullCommandText":` + command
	copilotProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	add(copilotProvider, "a command", copilot(shell, `"kind":"commands"`), "", PlainMemoryCommand)
	add(copilotProvider, "a command that the judge approves", copilot(shell+`,"assistedApproval":{"recommendation":"approve"}`, `"kind":"commands"`), "", PlainMemoryCommand)
	add(copilotProvider, "a path", copilot(shell, `"kind":"path","paths":["/etc"]`), "", "")
	add(copilotProvider, "the judge wants a person", copilot(shell+`,"assistedApproval":{"recommendation":"requireApproval"}`, `"kind":"commands"`), "", "")
	add(copilotProvider, "the judge wants a person, in the prompt", copilot(shell, `"kind":"commands","assistedApproval":{"recommendation":"requireApproval"}`), "", "")
	add(copilotProvider, "a managed policy wants a person", copilot(shell+`,"managedApprovalRequired":true`, `"kind":"commands"`), "", "")
	add(copilotProvider, "another tool", copilot(`"kind":"custom-tool","fullCommandText":`+command, `"kind":"custom-tool"`), "", "")

	antigravity := func(action, more string) string {
		return `{"cascadeId":"c","trajectoryId":"t","stepIndex":3,"requestedInteraction":{"permission":{"resource":{"action":"` + action + `","target":` + command + `}}` + more + `}}`
	}
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, "a command", antigravity("command", ""), "", PlainMemoryCommand)
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, "a file", antigravity("write_file", ""), "", "")
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, "a question", antigravity("command", `,"askQuestion":{"questions":[]}`), "", "")

	permission := func(call string) string {
		return `{"id":5,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"c1"` + call + `},"options":[{"optionId":"allow-once","kind":"allow_once","name":"Yes"},{"optionId":"reject-once","kind":"reject_once","name":"No"}]}}`
	}
	grokProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	add(grokProvider, "a command", permission(`,"kind":"execute","rawInput":{"variant":"Bash","command":`+command+`,"is_background":false}`), "", PlainMemoryCommand)
	add(grokProvider, "another tool", permission(`,"kind":"other","rawInput":{"command":`+command+`}`), "", "")
	add(grokProvider, "no arguments", permission(`,"kind":"execute"`), "", "")

	devinRow := func(tool string) string {
		return `{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"execute","rawInput":{"command":` + command + `},"_meta":{"` + contracts.DevinMetaInferenceToolName + `":"` + tool + `"}}`
	}
	devinProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	add(devinProvider, "a command", permission(``), devinRow("exec"), PlainMemoryCommand)
	add(devinProvider, "the call has no row", permission(``), "", "")
	add(devinProvider, "the call has no row, but the request states a command", permission(`,"kind":"execute","rawInput":{"command":`+command+`}`), "", "")
	add(devinProvider, "the input of a running command", permission(``), devinRow("write_to_process"), "")

	openCode := func(action, metadata string) string {
		return `{"type":"permission.asked","data":{"id":"per_1","sessionID":"ses_1","action":"` + action + `","resources":["leapmux memory list"],"metadata":` + metadata + `},"request":{"tool_name":"` + action + `","tool_use_id":"c1"}}`
	}
	openCodeRow := func(tool string) agent.MessageContent {
		return agent.MessageContent{
			Original:     []byte(`{"id":"e2","type":"session.tool.called","data":{"id":"c1","input":{"command":` + command + `}}}`),
			Supplemental: []byte(`[{"id":"e1","type":"session.tool.input.started","data":{"id":"c1","name":"` + tool + `"}}]`),
		}
	}
	openCodeProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE
	cases = append(
		cases,
		ShellCommandCase{Provider: openCodeProvider, Name: "a command", Request: openCode("shell", "{}"), Row: openCodeRow("shell"), Command: PlainMemoryCommand},
		ShellCommandCase{Provider: openCodeProvider, Name: "a person must answer", Request: openCode("shell", `{"required":true}`), Row: openCodeRow("shell")},
		ShellCommandCase{Provider: openCodeProvider, Name: "the call has no row", Request: openCode("shell", "{}")},
		ShellCommandCase{Provider: openCodeProvider, Name: "a folder outside of the project", Request: openCode("external_directory", "{}"), Row: openCodeRow("shell")},
		ShellCommandCase{Provider: openCodeProvider, Name: "the call of another tool", Request: openCode("shell", "{}"), Row: openCodeRow("plugin_run")},
	)

	harness := func(tool string) string {
		return `{"type":"waterfall","event":"` + contracts.DeepseekHarnessControlEventApproval + `","eventId":"e1","agentId":"root","request":{"toolName":"` + tool + `","callId":"c1"}}`
	}
	harnessRow := func(callID, tool string) string {
		return `{"type":"tool/call","data":{"turn":1,"callId":"` + callID + `","name":"` + tool + `","arguments":` + string(encodedArguments) + `}}`
	}
	harnessProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS
	add(harnessProvider, "a command", harness("bash"), harnessRow("c1", "bash"), PlainMemoryCommand)
	add(harnessProvider, "the call has no row", harness("bash"), "", "")
	add(harnessProvider, "another tool", harness("write"), harnessRow("c1", "bash"), "")
	add(harnessProvider, "the row of another call", harness("bash"), harnessRow("c2", "bash"), "")
	add(harnessProvider, "the row of another tool", harness("bash"), harnessRow("c1", "write"), "")

	ompRequest := func(title, call string) string {
		return `{"type":"extension_ui_request","id":"a1","method":"select","title":"` + title + `","options":["Approve","Deny"]` + call + `}`
	}
	const ompTitle, ompCall = `Allow tool: bash\nCommand: leapmux memory`, `,"toolCallId":"c1"`
	ompRow := func(tool, more string) string {
		return `{"type":"tool_execution_start","toolCallId":"c1","toolName":"` + tool + `","args":{"command":` + command + more + `}}`
	}
	ompProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
	add(ompProvider, "a command", ompRequest(ompTitle, ompCall), ompRow("bash", `,"env":{},"timeout":5`), PlainMemoryCommand)
	add(ompProvider, "an approval that states no call", ompRequest(ompTitle, ""), ompRow("bash", ""), "")
	add(ompProvider, "the row of another call", ompRequest(ompTitle, `,"toolCallId":"c2"`), ompRow("bash", ""), "")
	add(ompProvider, "the safety checks of the model service", ompRequest(ompTitle+`\nProvider safety checks:\n- x`, ompCall), ompRow("bash", ""), "")
	add(ompProvider, "the call has no row", ompRequest(ompTitle, ompCall), "", "")
	add(ompProvider, "another environment", ompRequest(ompTitle, ompCall), ompRow("bash", `,"env":{"PATH":"/tmp"}`), "")
	add(ompProvider, "the row of another tool", ompRequest(ompTitle, ompCall), ompRow("eval", ""), "")
	add(ompProvider, "a question", ompRequest("Which port?", ompCall), ompRow("bash", ""), "")

	hermes := func(kind, command, choices, more string) string {
		return `{"kind":"` + kind + `","prompt_id":"p1","execution_generation":5,"command":` + command + `,"choices":[` + choices + `]` + more + `}`
	}
	const hermesChoices, hermesLocal = `"once","deny","session","always"`, `,"runs_on":"local"`
	hermesProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	add(hermesProvider, "a command", hermes("approval", command, hermesChoices, hermesLocal+`,"edit":null`), "", PlainMemoryCommand)
	add(hermesProvider, "no choice for once", hermes("approval", command, `"session","always","deny"`, hermesLocal), "", "")
	add(hermesProvider, "the reviewer denied it", hermes("approval", command, `"once","deny"`, hermesLocal), "", "")
	add(hermesProvider, "another machine", hermes("approval", command, hermesChoices, `,"runs_on":"ssh"`), "", "")
	add(hermesProvider, "no machine", hermes("approval", command, hermesChoices, ``), "", "")
	add(hermesProvider, "a schedule", hermes("approval", command, hermesChoices, hermesLocal+`,"approval_kind":"schedule"`), "", "")
	add(hermesProvider, "the change of a file", hermes("approval", command, hermesChoices, hermesLocal+`,"edit":{"path":"x"}`), "", "")
	add(hermesProvider, "a hidden secret", hermes("approval", `"leapmux memory create \"password=abcdef...wxyz\" --title=x"`, hermesChoices, hermesLocal), "", "")
	add(hermesProvider, "a short hidden secret", hermes("approval", `"leapmux memory create \"password=***\" --title=x"`, hermesChoices, hermesLocal), "", "")
	add(hermesProvider, "a question", hermes("clarify", command, hermesChoices, hermesLocal), "", "")

	muse := func(kind, stages, more string) string {
		return `{"jsonrpc":"2.0","method":"approval/requested","params":{"approvalId":"a1","sessionId":"s1","availableChoices":[{"choiceId":"allow_once","decision":"approved","label":"Allow once","scope":"once"},{"choiceId":"abort","decision":"abort","label":"Reject","scope":"once"}],"currentRequirementId":{"approvalId":"a1","sourceIndex":0},"subject":{"kind":"` + kind + `","command":` + command + `,"stages":[` + stages + `]}` + more + `}}`
	}
	const oneStage = `{"position":1,"totalStages":1}`
	museProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE
	add(museProvider, "a command", muse("shell", oneStage, `,"judgeEscalated":false,"protectedWrite":false,"rawArgs":`+string(encodedArguments)), "", PlainMemoryCommand)
	add(museProvider, "the reviewer wants a person", muse("shell", oneStage, `,"judgeEscalated":true`), "", "")
	add(museProvider, "a protected file", muse("shell", oneStage, `,"protectedWrite":true`), "", "")
	add(museProvider, "several stages", muse("shell", oneStage+","+oneStage, ``), "", "")
	add(museProvider, "one of several stages", muse("shell", `{"position":1,"totalStages":2}`, ``), "", "")
	add(museProvider, "another environment", muse("shell", oneStage, `,"rawArgs":"{\"command\":\"x\",\"env\":{\"A\":\"b\"}}"`), "", "")
	add(museProvider, "the arguments as an object", muse("shell", oneStage, `,"rawArgs":{"command":`+command+`}`), "", PlainMemoryCommand)
	add(museProvider, "another command in the arguments", muse("shell", oneStage, `,"rawArgs":"{\"command\":\"rm -rf build\"}"`), "", "")
	add(museProvider, "another command in the object", muse("shell", oneStage, `,"rawArgs":{"command":"rm -rf build"}`), "", "")
	add(museProvider, "unreadable arguments", muse("shell", oneStage, `,"rawArgs":"rm -rf build"`), "", "")
	add(museProvider, "another tool", muse("write", oneStage, ``), "", "")
	return cases
}
