package commandcode

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Command Code event envelopes
// (message_end, tool_use, tool_result, error).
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
	switch providerkit.ObjectString(event, "type") {
	case contracts.CommandCodeEventThinkingEnd:
		if text := nativeText(event["content"]); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
		}
	case contracts.CommandCodeEventToolQueued:
		toolName := providerkit.ObjectString(event, "toolName")
		if toolName == "" {
			toolName = providerkit.ObjectString(event, "name")
		}
		spanID := providerkit.ObjectString(event, "toolCallId")
		if spanID == "" {
			spanID = providerkit.ObjectString(event, "id")
		}
		inputRaw := event["input"]
		if len(inputRaw) == 0 {
			inputRaw = event["args"]
		}
		if summary := providerkit.ToolCallSummary(toolName, inputRaw); summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: commandCodeToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.CommandCodeEventToolCompleted, contracts.CommandCodeEventToolErrored:
		toolName := providerkit.ObjectString(event, "toolName")
		if toolName == "" {
			toolName = providerkit.ObjectString(event, "name")
		}
		spanID := providerkit.ObjectString(event, "toolCallId")
		if spanID == "" {
			spanID = providerkit.ObjectString(event, "id")
		}
		text := providerkit.JoinSearchLines(
			providerkit.ExtractContentText(event["result"]),
			providerkit.ExtractContentText(event["output"]),
			providerkit.ObjectString(event, "error"),
		)
		if text != "" {
			field := agent.SearchFieldToolOutput
			if providerkit.ObjectString(event, "type") == contracts.CommandCodeEventToolErrored || providerkit.RawBool(event["isError"]) || providerkit.ObjectString(event, "error") != "" {
				field = agent.SearchFieldError
			}
			return []agent.SearchPart{{
				Field:    field,
				Text:     text,
				ToolKind: commandCodeToolKind(toolName),
				SpanID:   spanID,
			}}
		}
	case contracts.CommandCodeEventRunError, contracts.CommandCodeEventModError:
		if msg := providerkit.JoinSearchLines(
			providerkit.ObjectString(event, "message"),
			providerkit.ObjectString(event, "error"),
		); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldError, Text: msg}}
		}
	}
	return nil
}

func commandCodeToolKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell", "command":
		return "execute"
	case "read", "read_file":
		return "read"
	case "edit", "edit_file":
		return "edit"
	case "write", "write_file":
		return "write"
	case "grep", "search":
		return "search"
	case "glob":
		return "glob"
	default:
		return "other"
	}
}
