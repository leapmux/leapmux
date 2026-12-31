package claude

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Claude Code assistant and user
// (tool_result) envelopes. Unknown/hidden/result frames return nil.
func (claudeProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	var frame providerkit.AnthropicMessage
	if json.Unmarshal(message.Original, &frame) != nil {
		return nil
	}
	switch frame.Type {
	case contracts.ClaudeFrameKindAssistant:
		blocks := providerkit.ReadAnthropicSearchBlocks(frame.Message.Content)
		var parts []agent.SearchPart
		if len(blocks.ToolUses) > 0 {
			if plan := claudeExitPlanText(blocks.ToolUses[0]); plan != "" {
				return []agent.SearchPart{{
					Field: agent.SearchFieldPlan,
					Text:  plan,
				}}
			}
			if len(blocks.Texts) > 0 {
				parts = append(parts, agent.SearchPart{
					Field: agent.SearchFieldReply,
					Text:  providerkit.JoinParagraphs(blocks.Texts),
				})
			}
			for _, tu := range blocks.ToolUses {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldToolCall,
					Text:     providerkit.ToolCallSummary(tu.Name, tu.Input),
					ToolKind: claudeToolKind(tu.Name),
					SpanID:   tu.ID,
				})
			}
			return parts
		}
		if len(blocks.Texts) > 0 {
			parts = append(parts, agent.SearchPart{
				Field: agent.SearchFieldReply,
				Text:  providerkit.JoinParagraphs(blocks.Texts),
			})
			return parts
		}
		if len(blocks.Thinkings) > 0 {
			parts = append(parts, agent.SearchPart{
				Field: agent.SearchFieldThinking,
				Text:  providerkit.JoinParagraphs(blocks.Thinkings),
			})
		}
		return parts

	case contracts.ClaudeFrameKindUser:
		blocks := providerkit.ReadAnthropicSearchBlocks(frame.Message.Content)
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

	default:
		return nil
	}
}

func claudeExitPlanText(tu providerkit.AnthropicToolUse) string {
	if tu.Name != ToolNameExitPlanMode {
		return ""
	}
	input, ok := providerkit.RawObject(tu.Input)
	if !ok {
		return ""
	}
	return agent.TrimJavaScriptSpace(providerkit.ObjectString(input, "plan"))
}

func claudeToolKind(name string) contracts.ToolKind {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash":
		return contracts.ToolKindExecute
	case "read":
		return contracts.ToolKindRead
	case "edit", "multiedit", "notebookedit":
		return contracts.ToolKindEdit
	case "write":
		return contracts.ToolKindWrite
	case "grep":
		return contracts.ToolKindGrep
	case "glob":
		return contracts.ToolKindGlob
	case "webfetch":
		return contracts.ToolKindFetch
	case "websearch":
		return contracts.ToolKindWebSearch
	case "todowrite", "taskcreate", "taskupdate", "tasklist", "taskget":
		return contracts.ToolKindTodo
	case "agent", "task":
		return contracts.ToolKindAgent
	default:
		if strings.HasPrefix(strings.ToLower(name), "mcp__") {
			return contracts.ToolKindMCP
		}
		return contracts.ToolKindOther
	}
}
