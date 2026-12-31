package ohmypi

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Oh My Pi assistant messages and
// tool execution events.
func (ompProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if text, ok := (ompProvider{}).ReplyText(message); ok && agent.TrimJavaScriptSpace(text) != "" {
		return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
	}
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	switch providerkit.ObjectString(frame, "type") {
	case contracts.OhMyPiEventToolExecutionStart:
		toolName := providerkit.ObjectString(frame, "toolName")
		spanID := providerkit.ObjectString(frame, "toolCallId")
		if summary := providerkit.ToolCallSummary(toolName, frame["args"]); summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: ompToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.OhMyPiEventToolExecutionEnd:
		toolName := providerkit.ObjectString(frame, "toolName")
		spanID := providerkit.ObjectString(frame, "toolCallId")
		text := providerkit.ExtractContentText(frame["result"])
		if text != "" {
			field := agent.SearchFieldToolOutput
			if providerkit.RawBool(frame["isError"]) {
				field = agent.SearchFieldError
			}
			return []agent.SearchPart{{
				Field:    field,
				Text:     text,
				ToolKind: ompToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.OhMyPiEventMessageEnd:
		msgObj, ok := providerkit.RawObject(frame["message"])
		if !ok || providerkit.ObjectString(msgObj, "role") != contracts.OhMyPiRoleAssistant {
			return nil
		}
		rawBlocks, ok := providerkit.RawArray(msgObj["content"])
		if !ok {
			return nil
		}
		blocks := providerkit.ReadAnthropicSearchBlocks(rawBlocks)
		if len(blocks.Thinkings) > 0 {
			return []agent.SearchPart{{
				Field: agent.SearchFieldThinking,
				Text:  providerkit.JoinParagraphs(blocks.Thinkings),
			}}
		}
	}
	return nil
}

func ompToolKind(name string) string {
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
	case "find", "ls":
		return "glob"
	default:
		return "other"
	}
}
