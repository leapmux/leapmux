package copilot

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Copilot session events
// (assistant.message, assistant.reasoning, tool.execution_start,
// tool.execution_complete, session.error/warning/info).
func (copilotProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok || providerkit.ObjectString(frame, "method") != contracts.CopilotMethodSessionEvent {
		return nil
	}
	params, ok := providerkit.RawObject(frame["params"])
	if !ok {
		return nil
	}
	event, ok := providerkit.RawObject(params["event"])
	if !ok {
		return nil
	}
	data, _ := providerkit.RawObject(event["data"])
	eventType := providerkit.ObjectString(event, "type")
	switch eventType {
	case contracts.CopilotEventAssistantMessage:
		if text := providerkit.ObjectString(data, "content"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
		}
	case contracts.CopilotEventAssistantReasoning:
		if text := providerkit.ObjectString(data, "content"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
		}
	case contracts.CopilotEventToolStarted:
		toolName := providerkit.ObjectString(data, "toolName")
		spanID := providerkit.ObjectString(data, "toolCallId")
		summary := providerkit.ToolCallSummary(toolName, data["arguments"])
		if summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: copilotToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.CopilotEventToolCompleted:
		toolName := providerkit.ObjectString(data, "toolName")
		spanID := providerkit.ObjectString(data, "toolCallId")
		success := !providerkit.RawPresent(data["success"]) || providerkit.RawBool(data["success"])
		var outText string
		if resObj, ok := providerkit.RawObject(data["result"]); ok {
			outText = providerkit.JoinSearchLines(
				providerkit.ObjectString(resObj, "content"),
				providerkit.ObjectString(resObj, "detailedContent"),
			)
		} else {
			outText = providerkit.ExtractContentText(data["result"])
		}
		if errObj, ok := providerkit.RawObject(data["error"]); ok {
			outText = providerkit.JoinSearchLines(outText, providerkit.ObjectString(errObj, "message"))
			success = false
		}
		if outText != "" {
			field := agent.SearchFieldToolOutput
			if !success {
				field = agent.SearchFieldError
			}
			return []agent.SearchPart{{
				Field:    field,
				Text:     outText,
				ToolKind: copilotToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.CopilotEventSessionError:
		if msg := providerkit.ObjectString(data, "message"); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldError, Text: msg}}
		}
	case contracts.CopilotEventSessionWarning, contracts.CopilotEventSessionInfo:
		if msg := providerkit.ObjectString(data, "message"); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: msg}}
		}
	}
	return nil
}

func copilotToolKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell", "powershell", "run_in_terminal":
		return "execute"
	case "view", "read_file":
		return "read"
	case "edit", "replace_string_in_file":
		return "edit"
	case "create", "create_file":
		return "write"
	case "grep", "grep_search":
		return "search"
	case "glob", "file_search":
		return "glob"
	case "web_fetch":
		return "web_fetch"
	case "web_search":
		return "web_search"
	default:
		return "other"
	}
}
