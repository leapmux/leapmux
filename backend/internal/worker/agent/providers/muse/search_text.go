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
		argsRaw := providerkit.DecodeJSONObject(item["args"])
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

func museToolKind(name string) contracts.ToolKind {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case "bash", "bash_input":
		return contracts.ToolKindExecute
	case "read_file":
		return contracts.ToolKindRead
	case "edit_file":
		return contracts.ToolKindEdit
	case "write_file":
		return contracts.ToolKindWrite
	case "search":
		return contracts.ToolKindGrep
	case "write_todos":
		return contracts.ToolKindTodo
	case "subagent_spawn":
		return contracts.ToolKindAgent
	case "subagent_read_result", "subagent_wait":
		return contracts.ToolKindTask
	case "web_fetch":
		return contracts.ToolKindFetch
	case "web_search":
		return contracts.ToolKindWebSearch
	case "read_skill":
		return contracts.ToolKindSkill
	default:
		if strings.HasPrefix(trimmed, "mcp__") {
			return contracts.ToolKindMCP
		}
		return contracts.ToolKindOther
	}
}
