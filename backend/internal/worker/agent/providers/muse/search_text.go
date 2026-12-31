package muse

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Muse item notifications while
// respecting isMuseViewProjectionUnavailable so unprojected frames stay hidden.
func (museProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	params, ok := providerkit.RawObject(frame["params"])
	if !ok {
		return nil
	}
	if isMuseViewProjectionUnavailable(params, message.Supplemental) {
		return nil
	}
	switch providerkit.ObjectString(frame, "method") {
	case contracts.MuseMethodItemStarted, contracts.MuseMethodItemUpdated, contracts.MuseMethodItemCompleted:
	default:
		return nil
	}
	item, ok := providerkit.RawObject(params["item"])
	if !ok {
		return nil
	}
	itemID := providerkit.ObjectString(item, "itemId")
	if itemID == "" {
		return nil
	}
	kind := providerkit.ObjectString(item, "kind")
	switch kind {
	case contracts.MuseItemKindAgentMessage:
		if text := providerkit.ObjectString(item, "text"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
		}
	case contracts.MuseItemKindReasoning:
		if text := providerkit.ObjectString(item, "text"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
		}
	case contracts.MuseItemKindToolCall:
		toolName := providerkit.ObjectString(item, "toolName")
		if toolName == "" {
			toolName = providerkit.ObjectString(item, "name")
		}
		toolKind := museToolKind(toolName)
		var parts []agent.SearchPart
		if callText := providerkit.ToolCallSummary(toolName, item["input"]); callText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     callText,
				ToolKind: toolKind,
				SpanID:   itemID,
			})
		}
		if errText := providerkit.ObjectString(item, "error"); errText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldError,
				Text:     errText,
				ToolKind: toolKind,
				SpanID:   itemID,
			})
		} else if outText := providerkit.JoinSearchLines(
			providerkit.ExtractContentText(item["output"]),
			providerkit.ExtractContentText(item["result"]),
		); outText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolOutput,
				Text:     outText,
				ToolKind: toolKind,
				SpanID:   itemID,
			})
		}
		return parts
	}
	return nil
}

func museToolKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell", "command":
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
