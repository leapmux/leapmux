package commandcode

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Command Code event envelopes
// (message_end, thinking_end, tool_queued, tool_completed/errored/denied/
// hook_blocked, notice, run_error, mod_error).
func (commandcodeProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if text, ok := (commandcodeProvider{}).ReplyText(message); ok && agent.TrimJavaScriptSpace(text) != "" {
		return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
	}
	frame, ok := providerkit.RawObject(message.Original)
	if !ok || providerkit.ObjectString(frame, "type") != contracts.CommandCodeFrameKindEvent {
		return nil
	}
	event, ok := providerkit.RawObject(frame["event"])
	if !ok {
		return nil
	}
	eventType := providerkit.ObjectString(event, "type")
	switch eventType {
	case contracts.CommandCodeEventThinkingEnd:
		if text := providerkit.ObjectString(event, "text"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
		}
	case contracts.CommandCodeEventToolQueued:
		spanID := providerkit.ObjectString(event, "toolCallId")
		if spanID == "" {
			return nil
		}
		toolName := providerkit.ObjectString(event, "toolName")
		if summary := providerkit.ToolCallSummary(toolName, event["input"]); summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: commandCodeToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.CommandCodeEventToolCompleted,
		contracts.CommandCodeEventToolErrored,
		contracts.CommandCodeEventToolDenied,
		contracts.CommandCodeEventToolHookBlocked:
		spanID := providerkit.ObjectString(event, "toolCallId")
		if spanID == "" {
			return nil
		}
		toolName := providerkit.ObjectString(event, "toolName")
		text := nativeText(event["result"])
		if text == "" {
			text = commandCodeErrorText(event["error"])
		}
		if text == "" {
			text = providerkit.ObjectString(event, "hookOutput")
		}
		if text == "" {
			text = providerkit.ObjectString(event, "message")
		}
		if text != "" {
			field := agent.SearchFieldToolOutput
			if eventType == contracts.CommandCodeEventToolErrored ||
				eventType == contracts.CommandCodeEventToolDenied ||
				eventType == contracts.CommandCodeEventToolHookBlocked ||
				providerkit.RawBool(event["isError"]) {
				field = agent.SearchFieldError
			}
			return []agent.SearchPart{{
				Field:    field,
				Text:     text,
				ToolKind: commandCodeToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.CommandCodeEventNotice:
		msg := providerkit.ObjectString(event, "message")
		if msg == "" {
			return nil
		}
		if providerkit.ObjectString(event, "level") == "warning" {
			msg = "Warning: " + msg
		}
		return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: msg}}
	case contracts.CommandCodeEventRunError, contracts.CommandCodeEventModError:
		if msg := providerkit.JoinSearchLines(
			commandCodeErrorText(event["error"]),
			providerkit.ObjectString(event, "message"),
		); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldError, Text: msg}}
		}
	}
	return nil
}

func commandCodeErrorText(raw json.RawMessage) string {
	if s, ok := providerkit.RawString(raw); ok {
		return s
	}
	if obj, ok := providerkit.RawObject(raw); ok {
		return providerkit.ObjectString(obj, "message")
	}
	return ""
}

func commandCodeToolKind(name string) contracts.ToolKind {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case contracts.CommandCodeToolShellCommand, "powershell", contracts.CommandCodeToolMonitorCommand:
		return contracts.ToolKindExecute
	case "read_file":
		return contracts.ToolKindRead
	case "edit_file":
		return contracts.ToolKindEdit
	case "write_file":
		return contracts.ToolKindWrite
	case "read_directory":
		return contracts.ToolKindList
	case "grep":
		return contracts.ToolKindGrep
	case "glob":
		return contracts.ToolKindGlob
	case "activate_skill":
		return contracts.ToolKindSkill
	case "sleep":
		return contracts.ToolKindWait
	case "web_search":
		return contracts.ToolKindWebSearch
	case "web_fetch":
		return contracts.ToolKindFetch
	case contracts.CommandCodeToolAgent:
		return contracts.ToolKindAgent
	case contracts.CommandCodeToolTodoWrite,
		contracts.CommandCodeToolTaskCreate,
		contracts.CommandCodeToolTaskUpdate,
		"task_list",
		"task_get":
		return contracts.ToolKindTodo
	case contracts.CommandCodeToolShellOutput,
		contracts.CommandCodeToolKillShell,
		contracts.CommandCodeToolAgentOutput,
		"shell_tasks":
		return contracts.ToolKindTask
	default:
		if strings.HasPrefix(trimmed, "mcp__") {
			return contracts.ToolKindMCP
		}
		return contracts.ToolKindOther
	}
}
