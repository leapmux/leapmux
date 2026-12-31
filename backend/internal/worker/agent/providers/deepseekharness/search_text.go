package deepseekharness

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from DeepSeek Harness block rows
// (assistant text/thinking/tool_use selected by blockIndex, and tool results).
func (deepseekHarnessProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if text, ok := (deepseekHarnessProvider{}).ReplyText(message); ok && agent.TrimJavaScriptSpace(text) != "" {
		return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
	}
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	eventType := providerkit.ObjectString(frame, contracts.DeepseekHarnessFieldType)
	data, ok := providerkit.RawObject(frame[contracts.DeepseekHarnessFieldData])
	if !ok {
		return nil
	}
	switch eventType {
	case contracts.DeepseekHarnessEventAssistantMessage:
		assistant, ok := providerkit.RawObject(data[contracts.DeepseekHarnessFieldMessage])
		if !ok {
			return nil
		}
		blocks, ok := providerkit.RawArray(assistant[contracts.DeepseekHarnessFieldContent])
		if !ok {
			return nil
		}
		index, ok := providerkit.RawWholeNumber(frame[contracts.DeepseekHarnessSupplementBlockIndex])
		if !ok || index < 0 || index >= int64(len(blocks)) {
			return nil
		}
		block, ok := providerkit.RawObject(blocks[index])
		if !ok {
			return nil
		}
		switch providerkit.ObjectString(block, contracts.DeepseekHarnessFieldType) {
		case contracts.DeepseekHarnessContentTypeReasoning:
			text := providerkit.ObjectString(block, "thinking")
			if text == "" {
				text = providerkit.ObjectString(block, "text")
			}
			if text != "" {
				return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
			}
		case contracts.DeepseekHarnessContentTypeToolCall:
			name := providerkit.ObjectString(block, "name")
			spanID := providerkit.ObjectString(block, "id")
			if summary := providerkit.ToolCallSummary(name, block["input"]); summary != "" {
				return []agent.SearchPart{{
					Field:    agent.SearchFieldToolCall,
					Text:     summary,
					ToolKind: deepseekToolKind(name),
					SpanID:   spanID,
				}}
			}
		}
	case contracts.DeepseekHarnessEventToolResult:
		spanID := providerkit.ObjectString(data, "tool_use_id")
		text := providerkit.JoinSearchLines(
			providerkit.ExtractContentText(data["content"]),
			providerkit.ExtractContentText(data["output"]),
		)
		if text != "" {
			field := agent.SearchFieldToolOutput
			if providerkit.RawBool(data["is_error"]) {
				field = agent.SearchFieldError
			}
			return []agent.SearchPart{{
				Field:  field,
				Text:   text,
				SpanID: spanID,
			}}
		}
	}
	return nil
}

func deepseekToolKind(name string) string {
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
