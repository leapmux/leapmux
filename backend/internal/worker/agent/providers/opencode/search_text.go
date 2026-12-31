package opencode

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from OpenCode native tool and user
// frames. Assistant text/reasoning rows arrive as assembled_message envelopes
// handled by agent.SearchText.
func (opencodeProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	frameType := providerkit.ObjectString(frame, "type")
	switch frameType {
	case contracts.OpenCodeNativeMessageTypeUser:
		if text := providerkit.ObjectString(frame, "content"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldPrompt, Text: text}}
		}
	case contracts.OpenCodeNativeEventToolCalled, contracts.OpenCodeNativeEventToolSuccess, contracts.OpenCodeNativeEventToolFailed:
		toolObj := frame
		if nested, ok := providerkit.RawObject(frame["part"]); ok {
			toolObj = nested
		}
		toolName := providerkit.ObjectString(toolObj, "tool")
		if toolName == "" {
			toolName = providerkit.ObjectString(toolObj, "name")
		}
		spanID := providerkit.ObjectString(toolObj, "callID")
		if spanID == "" {
			spanID = providerkit.ObjectString(toolObj, "id")
		}
		state, _ := providerkit.RawObject(toolObj["state"])
		status := strings.ToLower(providerkit.ObjectString(state, "status"))
		toolKind := opencodeToolKind(toolName)

		var parts []agent.SearchPart
		inputRaw := state["input"]
		if len(inputRaw) == 0 {
			inputRaw = toolObj["input"]
		}
		if callText := providerkit.ToolCallSummary(toolName, inputRaw); callText != "" && status != "completed" && status != "error" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     callText,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
		outputText := providerkit.JoinSearchLines(
			providerkit.ObjectString(state, "output"),
			providerkit.ObjectString(toolObj, "output"),
		)
		errText := providerkit.JoinSearchLines(
			providerkit.ObjectString(state, "error"),
			providerkit.ObjectString(toolObj, "error"),
		)
		if errText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldError,
				Text:     errText,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		} else if outputText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolOutput,
				Text:     outputText,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
		return parts
	}
	return nil
}

func opencodeToolKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell":
		return "execute"
	case "read":
		return "read"
	case "edit", "patch":
		return "edit"
	case "write":
		return "write"
	case "grep":
		return "search"
	case "glob", "list":
		return "glob"
	case "webfetch":
		return "web_fetch"
	case "websearch":
		return "web_search"
	default:
		return "other"
	}
}
