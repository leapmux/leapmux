package qoder

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Qoder assistant and user
// (tool_result) envelopes.
func (qoderProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	inner, ok := providerkit.RawObject(frame["message"])
	if !ok {
		return nil
	}
	rawBlocks, ok := providerkit.RawArray(inner["content"])
	if !ok {
		return nil
	}
	blocks := providerkit.ReadAnthropicSearchBlocks(rawBlocks)
	switch providerkit.ObjectString(frame, "type") {
	case contracts.QoderFrameKindAssistant:
		var parts []agent.SearchPart
		if len(blocks.ToolUses) > 0 {
			if len(blocks.Texts) > 0 {
				parts = append(parts, agent.SearchPart{
					Field: agent.SearchFieldReply,
					Text:  strings.Join(blocks.Texts, ""),
				})
			}
			for _, tu := range blocks.ToolUses {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldToolCall,
					Text:     providerkit.ToolCallSummary(tu.Name, tu.Input),
					ToolKind: qoderToolKind(tu.Name),
					SpanID:   tu.ID,
				})
			}
			return parts
		}
		if len(blocks.Texts) > 0 {
			return []agent.SearchPart{{
				Field: agent.SearchFieldReply,
				Text:  strings.Join(blocks.Texts, ""),
			}}
		}
		if len(blocks.Thinkings) > 0 {
			return []agent.SearchPart{{
				Field: agent.SearchFieldThinking,
				Text:  providerkit.JoinParagraphs(blocks.Thinkings),
			}}
		}
	case contracts.QoderFrameKindUser:
		if len(blocks.ToolResults) == 0 {
			return nil
		}
		parts := make([]agent.SearchPart, 0, len(blocks.ToolResults))
		for _, tr := range blocks.ToolResults {
			field := agent.SearchFieldToolOutput
			if tr.IsError {
				field = agent.SearchFieldError
			}
			parts = append(parts, agent.SearchPart{
				Field:  field,
				Text:   tr.Text,
				SpanID: tr.ToolUseID,
			})
		}
		return parts
	}
	return nil
}

func qoderToolKind(name string) contracts.ToolKind {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "shell":
		return contracts.ToolKindExecute
	case "read":
		return contracts.ToolKindRead
	case "edit":
		return contracts.ToolKindEdit
	case "write":
		return contracts.ToolKindWrite
	case "grep":
		return contracts.ToolKindGrep
	case "glob":
		return contracts.ToolKindGlob
	default:
		return contracts.ToolKindOther
	}
}
