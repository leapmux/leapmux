package agenttest

import (
	"encoding/json"
	"maps"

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

func mustMarshalJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func mergeJSONObject(base, extra map[string]any) map[string]any {
	out := maps.Clone(base)
	maps.Copy(out, extra)
	return out
}

// ShellCommandCases returns one accepted request for each provider that asks before it runs a shell
// command, and one request for each reason to refuse it. The command is always plain
// (memory.PlainCommand), so only the provider can refuse a case.
func ShellCommandCases() []ShellCommandCase {
	encodedArguments := mustMarshalJSON(map[string]any{"command": PlainMemoryCommand, "timeout": 5})
	var cases []ShellCommandCase
	add := func(provider leapmuxv1.AgentProvider, name, request, row, want string) {
		c := ShellCommandCase{Provider: provider, Name: name, Request: request, Command: want}
		if row != "" {
			c.Row = agent.MessageContent{Original: []byte(row)}
		}
		cases = append(cases, c)
	}

	claudeShaped := func(fields map[string]any) string {
		req := mergeJSONObject(map[string]any{"subtype": "can_use_tool"}, fields)
		return mustMarshalJSON(map[string]any{"type": "control_request", "request_id": "r1", "request": req})
	}
	for _, provider := range []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER} {
		add(provider, "a command", claudeShaped(map[string]any{
			"tool_name":                 "Bash",
			"requires_user_interaction": false,
			"input":                     map[string]any{"command": PlainMemoryCommand, "description": "Save a fact", "run_in_background": false},
		}), "", PlainMemoryCommand)
		add(provider, "a person must answer", claudeShaped(map[string]any{
			"tool_name":                 "Bash",
			"requires_user_interaction": true,
			"input":                     map[string]any{"command": PlainMemoryCommand},
		}), "", "")
		add(provider, "PowerShell", claudeShaped(map[string]any{
			"tool_name": "PowerShell",
			"input":     map[string]any{"command": PlainMemoryCommand},
		}), "", "")
		add(provider, "another tool", claudeShaped(map[string]any{
			"tool_name": "mcp__x__run",
			"input":     map[string]any{"command": PlainMemoryCommand},
		}), "", "")
		add(provider, "another environment", claudeShaped(map[string]any{
			"tool_name": "Bash",
			"input":     map[string]any{"command": PlainMemoryCommand, "env": map[string]any{"PATH": "/tmp"}},
		}), "", "")
		add(provider, "no command", claudeShaped(map[string]any{
			"tool_name": "Bash",
			"input":     map[string]any{"command": 7},
		}), "", "")
	}

	zcode := func(method, tool string) string {
		return mustMarshalJSON(map[string]any{
			"type":       "control_request",
			"request_id": "p1",
			"id":         "s1",
			"method":     method,
			"request": map[string]any{
				"tool_name":   tool,
				"tool_use_id": "c1",
				"input":       map[string]any{"command": PlainMemoryCommand},
			},
			"params": map[string]any{},
		})
	}
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, "a command", zcode(contracts.ZCodeMethodRequestPermission, "Bash"), "", PlainMemoryCommand)
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, "PowerShell", zcode(contracts.ZCodeMethodRequestPermission, "PowerShell"), "", "")
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE, "a question", zcode(contracts.ZCodeMethodRequestUserInput, "Bash"), "", "")

	codex := func(command string, extra map[string]any) string {
		params := mergeJSONObject(map[string]any{"itemId": "i1", "command": command}, extra)
		return mustMarshalJSON(map[string]any{"id": 7, "method": "item/commandExecution/requestApproval", "params": params})
	}
	const codexCommand = `/bin/zsh -lc 'leapmux memory create "Use the port 4327" --title=Port'`
	codexProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	add(codexProvider, "a command", codex(codexCommand, map[string]any{"kind": "command", "networkApprovalContext": nil}), "", PlainMemoryCommand)
	add(codexProvider, "an older program", codex(codexCommand, nil), "", PlainMemoryCommand)
	add(codexProvider, "without a shell", codex(PlainMemoryCommand, nil), "", PlainMemoryCommand)
	add(codexProvider, "double quotes", codex(`/usr/bin/bash -lc "leapmux memory create \"Use the port 4327\" --title=Port"`, nil), "", PlainMemoryCommand)
	add(codexProvider, "a host", codex(codexCommand, map[string]any{"networkApprovalContext": map[string]any{"host": "example.com", "protocol": "https"}}), "", "")
	add(codexProvider, "the input of a running command", codex(codexCommand, map[string]any{"kind": "stdin"}), "", "")
	add(codexProvider, "an unreadable kind", codex(codexCommand, map[string]any{"kind": 7}), "", "")
	add(codexProvider, "a shell of the repository", codex(`/work/repo/bin/zsh -lc 'leapmux memory list'`, nil), "", "")
	add(codexProvider, "one more word", codex(codexCommand+" more", nil), "", "")
	add(codexProvider, "an interactive shell", codex(`/bin/zsh -ic 'leapmux memory list'`, nil), "", "")
	add(codexProvider, "an expansion", codex(`/bin/zsh -lc "leapmux memory get $X"`, nil), "", "")
	add(codexProvider, "a file change", mustMarshalJSON(map[string]any{
		"id":     7,
		"method": "item/fileChange/requestApproval",
		"params": map[string]any{"itemId": "i1", "command": PlainMemoryCommand},
	}), "", "")

	copilot := func(request, prompt map[string]any) string {
		return mustMarshalJSON(map[string]any{
			"method": "session.event",
			"params": map[string]any{
				"sessionId": "s1",
				"event": map[string]any{
					"type": "permission.requested",
					"data": map[string]any{
						"requestId":         "r1",
						"permissionRequest": request,
						"promptRequest":     prompt,
					},
				},
			},
		})
	}
	shellReq := func(extra map[string]any) map[string]any {
		return mergeJSONObject(map[string]any{"kind": "shell", "fullCommandText": PlainMemoryCommand}, extra)
	}
	copilotProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT
	add(copilotProvider, "a command", copilot(shellReq(nil), map[string]any{"kind": "commands"}), "", PlainMemoryCommand)
	add(copilotProvider, "a command that the judge approves", copilot(shellReq(map[string]any{"assistedApproval": map[string]any{"recommendation": "approve"}}), map[string]any{"kind": "commands"}), "", PlainMemoryCommand)
	add(copilotProvider, "a path", copilot(shellReq(nil), map[string]any{"kind": "path", "paths": []string{"/etc"}}), "", "")
	add(copilotProvider, "the judge wants a person", copilot(shellReq(map[string]any{"assistedApproval": map[string]any{"recommendation": "requireApproval"}}), map[string]any{"kind": "commands"}), "", "")
	add(copilotProvider, "the judge wants a person, in the prompt", copilot(shellReq(nil), map[string]any{"kind": "commands", "assistedApproval": map[string]any{"recommendation": "requireApproval"}}), "", "")
	add(copilotProvider, "a managed policy wants a person", copilot(shellReq(map[string]any{"managedApprovalRequired": true}), map[string]any{"kind": "commands"}), "", "")
	add(copilotProvider, "another tool", copilot(map[string]any{"kind": "custom-tool", "fullCommandText": PlainMemoryCommand}, map[string]any{"kind": "custom-tool"}), "", "")

	antigravity := func(action string, extra map[string]any) string {
		interaction := mergeJSONObject(map[string]any{
			"permission": map[string]any{
				"resource": map[string]any{"action": action, "target": PlainMemoryCommand},
			},
		}, extra)
		return mustMarshalJSON(map[string]any{
			"cascadeId":            "c",
			"trajectoryId":         "t",
			"stepIndex":            3,
			"requestedInteraction": interaction,
		})
	}
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, "a command", antigravity("command", nil), "", PlainMemoryCommand)
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, "a file", antigravity("write_file", nil), "", "")
	add(leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI, "a question", antigravity("command", map[string]any{"askQuestion": map[string]any{"questions": []any{}}}), "", "")

	permission := func(extra map[string]any) string {
		toolCall := mergeJSONObject(map[string]any{"toolCallId": "c1"}, extra)
		return mustMarshalJSON(map[string]any{
			"id":     5,
			"method": "session/request_permission",
			"params": map[string]any{
				"sessionId": "s",
				"toolCall":  toolCall,
				"options": []map[string]any{
					{"optionId": "allow-once", "kind": "allow_once", "name": "Yes"},
					{"optionId": "reject-once", "kind": "reject_once", "name": "No"},
				},
			},
		})
	}
	grokProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	add(grokProvider, "a command", permission(map[string]any{"kind": "execute", "rawInput": map[string]any{"variant": "Bash", "command": PlainMemoryCommand, "is_background": false}}), "", PlainMemoryCommand)
	add(grokProvider, "another tool", permission(map[string]any{"kind": "other", "rawInput": map[string]any{"command": PlainMemoryCommand}}), "", "")
	add(grokProvider, "no arguments", permission(map[string]any{"kind": "execute"}), "", "")

	devinRow := func(tool string) string {
		return mustMarshalJSON(map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "c1",
			"kind":          "execute",
			"rawInput":      map[string]any{"command": PlainMemoryCommand},
			"_meta":         map[string]any{contracts.DevinMetaInferenceToolName: tool},
		})
	}
	devinProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	add(devinProvider, "a command", permission(nil), devinRow("exec"), PlainMemoryCommand)
	add(devinProvider, "the call has no row", permission(nil), "", "")
	add(devinProvider, "the call has no row, but the request states a command", permission(map[string]any{"kind": "execute", "rawInput": map[string]any{"command": PlainMemoryCommand}}), "", "")
	add(devinProvider, "the input of a running command", permission(nil), devinRow("write_to_process"), "")

	openCode := func(action string, metadata map[string]any) string {
		return mustMarshalJSON(map[string]any{
			"type": "permission.asked",
			"data": map[string]any{
				"id":        "per_1",
				"sessionID": "ses_1",
				"action":    action,
				"resources": []string{"leapmux memory list"},
				"metadata":  metadata,
			},
			"request": map[string]any{"tool_name": action, "tool_use_id": "c1"},
		})
	}
	openCodeRow := func(tool string) agent.MessageContent {
		return agent.MessageContent{
			Original: []byte(mustMarshalJSON(map[string]any{
				"id":   "e2",
				"type": "session.tool.called",
				"data": map[string]any{"id": "c1", "input": map[string]any{"command": PlainMemoryCommand}},
			})),
			Supplemental: []byte(mustMarshalJSON([]map[string]any{
				{"id": "e1", "type": "session.tool.input.started", "data": map[string]any{"id": "c1", "name": tool}},
			})),
		}
	}
	openCodeProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE
	cases = append(
		cases,
		ShellCommandCase{Provider: openCodeProvider, Name: "a command", Request: openCode("shell", map[string]any{}), Row: openCodeRow("shell"), Command: PlainMemoryCommand},
		ShellCommandCase{Provider: openCodeProvider, Name: "a person must answer", Request: openCode("shell", map[string]any{"required": true}), Row: openCodeRow("shell")},
		ShellCommandCase{Provider: openCodeProvider, Name: "the call has no row", Request: openCode("shell", map[string]any{})},
		ShellCommandCase{Provider: openCodeProvider, Name: "a folder outside of the project", Request: openCode("external_directory", map[string]any{}), Row: openCodeRow("shell")},
		ShellCommandCase{Provider: openCodeProvider, Name: "the call of another tool", Request: openCode("shell", map[string]any{}), Row: openCodeRow("plugin_run")},
	)

	harness := func(tool string) string {
		return mustMarshalJSON(map[string]any{
			"type":    "waterfall",
			"event":   contracts.DeepseekHarnessControlEventApproval,
			"eventId": "e1",
			"agentId": "root",
			"request": map[string]any{"toolName": tool, "callId": "c1"},
		})
	}
	harnessRow := func(callID, tool string) string {
		return mustMarshalJSON(map[string]any{
			"type": "tool/call",
			"data": map[string]any{"turn": 1, "callId": callID, "name": tool, "arguments": encodedArguments},
		})
	}
	harnessProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS
	add(harnessProvider, "a command", harness("bash"), harnessRow("c1", "bash"), PlainMemoryCommand)
	add(harnessProvider, "the call has no row", harness("bash"), "", "")
	add(harnessProvider, "another tool", harness("write"), harnessRow("c1", "bash"), "")
	add(harnessProvider, "the row of another call", harness("bash"), harnessRow("c2", "bash"), "")
	add(harnessProvider, "the row of another tool", harness("bash"), harnessRow("c1", "write"), "")

	ompRequest := func(title, callID string) string {
		payload := map[string]any{
			"type":    "extension_ui_request",
			"id":      "a1",
			"method":  "select",
			"title":   title,
			"options": []string{"Approve", "Deny"},
		}
		if callID != "" {
			payload["toolCallId"] = callID
		}
		return mustMarshalJSON(payload)
	}
	const ompTitle = "Allow tool: bash\nCommand: leapmux memory"
	ompRow := func(tool string, extra map[string]any) string {
		args := mergeJSONObject(map[string]any{"command": PlainMemoryCommand}, extra)
		return mustMarshalJSON(map[string]any{
			"type":       "tool_execution_start",
			"toolCallId": "c1",
			"toolName":   tool,
			"args":       args,
		})
	}
	ompProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI
	add(ompProvider, "a command", ompRequest(ompTitle, "c1"), ompRow("bash", map[string]any{"env": map[string]any{}, "timeout": 5}), PlainMemoryCommand)
	add(ompProvider, "an approval that states no call", ompRequest(ompTitle, ""), ompRow("bash", nil), "")
	add(ompProvider, "the row of another call", ompRequest(ompTitle, "c2"), ompRow("bash", nil), "")
	add(ompProvider, "the safety checks of the model service", ompRequest(ompTitle+"\nProvider safety checks:\n- x", "c1"), ompRow("bash", nil), "")
	add(ompProvider, "the call has no row", ompRequest(ompTitle, "c1"), "", "")
	add(ompProvider, "another environment", ompRequest(ompTitle, "c1"), ompRow("bash", map[string]any{"env": map[string]any{"PATH": "/tmp"}}), "")
	add(ompProvider, "the row of another tool", ompRequest(ompTitle, "c1"), ompRow("eval", nil), "")
	add(ompProvider, "a question", ompRequest("Which port?", "c1"), ompRow("bash", nil), "")

	hermes := func(kind, cmd string, choices []string, extra map[string]any) string {
		payload := mergeJSONObject(map[string]any{
			"kind":                 kind,
			"prompt_id":            "p1",
			"execution_generation": 5,
			"command":              cmd,
			"choices":              choices,
		}, extra)
		return mustMarshalJSON(payload)
	}
	hermesChoices := []string{"once", "deny", "session", "always"}
	hermesLocal := map[string]any{"runs_on": "local"}
	hermesProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	add(hermesProvider, "a command", hermes("approval", PlainMemoryCommand, hermesChoices, mergeJSONObject(hermesLocal, map[string]any{"edit": nil})), "", PlainMemoryCommand)
	add(hermesProvider, "no choice for once", hermes("approval", PlainMemoryCommand, []string{"session", "always", "deny"}, hermesLocal), "", "")
	add(hermesProvider, "the reviewer denied it", hermes("approval", PlainMemoryCommand, []string{"once", "deny"}, hermesLocal), "", "")
	add(hermesProvider, "another machine", hermes("approval", PlainMemoryCommand, hermesChoices, map[string]any{"runs_on": "ssh"}), "", "")
	add(hermesProvider, "no machine", hermes("approval", PlainMemoryCommand, hermesChoices, nil), "", "")
	add(hermesProvider, "a write to a protected file", hermes("approval", "<write to leapmux memory>", hermesChoices, nil), "", "")
	add(hermesProvider, "a call that a rule of the user stops", hermes("approval", `terminal {"command": "leapmux memory list"}`, hermesChoices, nil), "", "")
	add(hermesProvider, "a rule of a plugin", hermes("approval", "<leapmux memory> (plugin approval rule)", hermesChoices, nil), "", "")
	add(hermesProvider, "a schedule", hermes("approval", PlainMemoryCommand, hermesChoices, mergeJSONObject(hermesLocal, map[string]any{"approval_kind": "schedule"})), "", "")
	add(hermesProvider, "the change of a file", hermes("approval", PlainMemoryCommand, hermesChoices, mergeJSONObject(hermesLocal, map[string]any{"edit": map[string]any{"path": "x"}})), "", "")
	add(hermesProvider, "a hidden secret", hermes("approval", `leapmux memory create "password=abcdef...wxyz" --title=x`, hermesChoices, hermesLocal), "", "")
	add(hermesProvider, "a short hidden secret", hermes("approval", `leapmux memory create "password=***" --title=x`, hermesChoices, hermesLocal), "", "")
	add(hermesProvider, "a question", hermes("clarify", PlainMemoryCommand, hermesChoices, hermesLocal), "", "")

	muse := func(kind string, stages []map[string]any, extra map[string]any) string {
		params := mergeJSONObject(map[string]any{
			"approvalId": "a1",
			"sessionId":  "s1",
			"availableChoices": []map[string]any{
				{"choiceId": "allow_once", "decision": "approved", "label": "Allow once", "scope": "once"},
				{"choiceId": "abort", "decision": "abort", "label": "Reject", "scope": "once"},
			},
			"currentRequirementId": map[string]any{"approvalId": "a1", "sourceIndex": 0},
			"subject":              map[string]any{"kind": kind, "command": PlainMemoryCommand, "stages": stages},
		}, extra)
		return mustMarshalJSON(map[string]any{"jsonrpc": "2.0", "method": "approval/requested", "params": params})
	}
	oneStage := map[string]any{"position": 1, "totalStages": 1}
	singleStage := []map[string]any{oneStage}
	museProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE
	add(museProvider, "a command", muse("shell", singleStage, map[string]any{"judgeEscalated": false, "protectedWrite": false, "rawArgs": encodedArguments}), "", PlainMemoryCommand)
	add(museProvider, "the reviewer wants a person", muse("shell", singleStage, map[string]any{"judgeEscalated": true}), "", "")
	add(museProvider, "a protected file", muse("shell", singleStage, map[string]any{"protectedWrite": true}), "", "")
	add(museProvider, "several stages", muse("shell", []map[string]any{oneStage, oneStage}, nil), "", "")
	add(museProvider, "one of several stages", muse("shell", []map[string]any{{"position": 1, "totalStages": 2}}, nil), "", "")
	add(museProvider, "another environment", muse("shell", singleStage, map[string]any{"rawArgs": mustMarshalJSON(map[string]any{"command": "x", "env": map[string]any{"A": "b"}})}), "", "")
	add(museProvider, "the arguments as an object", muse("shell", singleStage, map[string]any{"rawArgs": map[string]any{"command": PlainMemoryCommand}}), "", PlainMemoryCommand)
	add(museProvider, "another command in the arguments", muse("shell", singleStage, map[string]any{"rawArgs": mustMarshalJSON(map[string]any{"command": "rm -rf build"})}), "", "")
	add(museProvider, "another command in the object", muse("shell", singleStage, map[string]any{"rawArgs": map[string]any{"command": "rm -rf build"}}), "", "")
	add(museProvider, "unreadable arguments", muse("shell", singleStage, map[string]any{"rawArgs": "rm -rf build"}), "", "")
	add(museProvider, "another tool", muse("write", singleStage, nil), "", "")
	return cases
}
