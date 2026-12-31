package copilot

import (
	"encoding/json"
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
		errObj, hasErrObj := providerkit.RawObject(data["error"])
		resObj, hasResObj := providerkit.RawObject(data["result"])
		interrupted := hasErrObj && providerkit.ObjectString(errObj, "code") == contracts.CopilotToolErrorCodeInterrupted
		failed := !interrupted && !providerkit.RawBool(data["success"])

		var primary map[string]json.RawMessage
		if failed {
			if hasErrObj {
				primary = errObj
			} else if hasResObj {
				primary = resObj
			}
		} else {
			if hasResObj {
				primary = resObj
			} else if hasErrObj {
				primary = errObj
			}
		}

		var outText string
		if primary != nil {
			outText = copilotOutputText(primary)
		} else if !failed {
			outText = providerkit.ExtractContentText(data["result"])
		}
		if outText != "" {
			field := agent.SearchFieldToolOutput
			if failed {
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

func copilotOutputText(obj map[string]json.RawMessage) string {
	for _, key := range []string{"detailedContent", "content", "message"} {
		if s, ok := providerkit.RawString(obj[key]); ok {
			return s
		}
	}
	return ""
}

func copilotToolKind(name string) contracts.ToolKind {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case "bash", "shell", "powershell", "run_in_terminal":
		return contracts.ToolKindExecute
	case "view", "read_file":
		return contracts.ToolKindRead
	case "edit", "replace_string_in_file":
		return contracts.ToolKindEdit
	case "create", "create_file":
		return contracts.ToolKindWrite
	case "grep", "grep_search":
		return contracts.ToolKindGrep
	case "glob", "file_search":
		return contracts.ToolKindGlob
	case "web_fetch":
		return contracts.ToolKindFetch
	case "web_search":
		return contracts.ToolKindWebSearch
	default:
		return contracts.ToolKindOther
	}
}
