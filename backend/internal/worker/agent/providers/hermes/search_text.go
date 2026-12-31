package hermes

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Hermes native tool call/result and
// error notice frames. Assistant text and reasoning rows arrive as assembled
// envelopes handled by agent.SearchText.
func (hermesProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	eventType := providerkit.ObjectString(frame, "type")
	switch eventType {
	case contracts.HermesEventToolStart:
		toolName := providerkit.ObjectString(frame, "tool")
		if toolName == "" {
			toolName = providerkit.ObjectString(frame, "name")
		}
		spanID := providerkit.ObjectString(frame, "call_id")
		if spanID == "" {
			spanID = providerkit.ObjectString(frame, "tool_call_id")
		}
		argsRaw := frame["arguments"]
		if len(argsRaw) == 0 {
			argsRaw = frame["args"]
		}
		if summary := providerkit.ToolCallSummary(toolName, argsRaw); summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: hermesToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.HermesEventToolComplete:
		toolName := providerkit.ObjectString(frame, "tool")
		if toolName == "" {
			toolName = providerkit.ObjectString(frame, "name")
		}
		spanID := providerkit.ObjectString(frame, "call_id")
		if spanID == "" {
			spanID = providerkit.ObjectString(frame, "tool_call_id")
		}
		text := providerkit.JoinSearchLines(
			providerkit.ExtractContentText(frame["result"]),
			providerkit.ExtractContentText(frame["output"]),
			providerkit.ObjectString(frame, "error"),
		)
		if text != "" {
			field := agent.SearchFieldToolOutput
			if providerkit.ObjectString(frame, "error") != "" {
				field = agent.SearchFieldError
			}
			return []agent.SearchPart{{
				Field:    field,
				Text:     text,
				ToolKind: hermesToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.HermesEventNoticeShown:
		if msg := providerkit.JoinSearchLines(
			providerkit.ObjectString(frame, "title"),
			providerkit.ObjectString(frame, "message"),
		); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: msg}}
		}
	}
	return nil
}

func hermesToolKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "terminal", "bash", "shell", "execute":
		return "execute"
	case "read_file", "read":
		return "read"
	case "patch", "edit_file", "edit":
		return "edit"
	case "write_file", "write":
		return "write"
	case "search_files", "grep":
		return "search"
	case "web_extract", "web_fetch":
		return "web_fetch"
	case "web_search":
		return "web_search"
	default:
		return "other"
	}
}
