package muse

import (
	"encoding/json"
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
		text := providerkit.JoinParagraphs(providerkit.RawStrings(item["summary"]))
		if text == "" {
			text = providerkit.ObjectString(item, "text")
		}
		if text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
		}
	case contracts.MuseItemKindUserMessage:
		if text := providerkit.ObjectString(item, "text"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldPrompt, Text: text}}
		}
	case contracts.MuseItemKindToolCall, contracts.MuseItemKindUserShell:
		toolName := providerkit.ObjectString(item, "tool")
		toolKind := museToolKind(toolName)
		argsRaw := decodeMuseArgsObject(item["args"])
		var parts []agent.SearchPart
		if callText := providerkit.ToolCallSummary(toolName, argsRaw); callText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     callText,
				ToolKind: toolKind,
				SpanID:   itemID,
			})
		}
		status := providerkit.ObjectString(item, "status")
		isFinal := status != contracts.MuseItemStatusInProgress || message.Completion != ""
		if !isFinal {
			return parts
		}
		preview := providerkit.ObjectString(item, "visibleOutput")
		if preview == "" {
			preview = providerkit.ObjectString(item, "failureReason")
		}
		if preview != "" {
			field := agent.SearchFieldToolOutput
			switch status {
			case contracts.MuseItemStatusFailed, contracts.MuseItemStatusTimedOut, contracts.MuseItemStatusRejected:
				field = agent.SearchFieldError
			}
			parts = append(parts, agent.SearchPart{
				Field:    field,
				Text:     preview,
				ToolKind: toolKind,
				SpanID:   itemID,
			})
		}
		return parts
	}
	return nil
}

func decodeMuseArgsObject(raw json.RawMessage) json.RawMessage {
	if s, ok := providerkit.RawString(raw); ok {
		trimmed := strings.TrimSpace(s)
		if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			return json.RawMessage(trimmed)
		}
		return nil
	}
	if _, ok := providerkit.RawObject(raw); ok {
		return raw
	}
	return nil
}

func museToolKind(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case "bash", "bash_input":
		return "execute"
	case "read_file":
		return "read"
	case "edit_file":
		return "edit"
	case "write_file":
		return "write"
	case "search":
		return "grep"
	case "write_todos":
		return "todo"
	case "subagent_spawn":
		return "agent"
	case "subagent_read_result", "subagent_wait":
		return "task"
	case "web_fetch":
		return "fetch"
	case "web_search":
		return "web_search"
	case "read_skill":
		return "skill"
	default:
		if strings.HasPrefix(trimmed, "mcp__") {
			return "mcp"
		}
		return "other"
	}
}
