package zcode

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from ZCode session.updated and
// tool.updated envelopes.
func (zcodeProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if text, ok := (zcodeProvider{}).ReplyText(message); ok && agent.TrimJavaScriptSpace(text) != "" {
		return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
	}
	event, ok := parseZCodeEvent(message.Original)
	if !ok {
		return nil
	}
	switch event.Type {
	case contracts.ZCodeEventToolUpdated:
		payload, ok := providerkit.RawObject(event.Payload)
		if !ok {
			return nil
		}
		toolName := providerkit.ObjectString(payload, "tool")
		if toolName == "" {
			toolName = providerkit.ObjectString(payload, "name")
		}
		spanID := providerkit.ObjectString(payload, "toolCallId")
		if spanID == "" {
			spanID = providerkit.ObjectString(payload, "callId")
		}
		status := strings.ToLower(providerkit.ObjectString(payload, "status"))
		toolKind := zcodeToolKind(toolName)
		var parts []agent.SearchPart
		if callText := providerkit.ToolCallSummary(toolName, payload["input"]); callText != "" && status != "completed" && status != "error" && status != "failed" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     callText,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
		if errText := providerkit.ObjectString(payload, "error"); errText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldError,
				Text:     errText,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		} else if outText := providerkit.ExtractContentText(payload["output"]); outText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolOutput,
				Text:     outText,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
		return parts
	}
	return nil
}

func zcodeToolKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell":
		return "execute"
	case "read":
		return "read"
	case "edit":
		return "edit"
	case "write":
		return "write"
	case "grep":
		return "search"
	case "glob":
		return "glob"
	default:
		return "other"
	}
}
