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

func claudeToolKind(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash":
		return "execute"
	case "read":
		return "read"
	case "edit", "multiedit", "notebookedit":
		return "edit"
	case "write":
		return "write"
	case "grep":
		return "search"
	case "glob":
		return "glob"
	case "webfetch":
		return "web_fetch"
	case "websearch":
		return "web_search"
	case "todowrite", "taskcreate", "taskupdate", "tasklist", "taskget":
		return "todo"
	case "agent", "task":
		return "agent"
	default:
		if strings.HasPrefix(strings.ToLower(name), "mcp__") {
			return "mcp"
		}
		return "other"
	}
}
