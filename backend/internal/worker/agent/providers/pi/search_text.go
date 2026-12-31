package pi

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Pi message_end, entry_appended,
// and tool_execution_start/end frames.
func (piProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if text, ok := (piProvider{}).ReplyText(message); ok && agent.TrimJavaScriptSpace(text) != "" {
		return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
	}
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	switch providerkit.ObjectString(frame, "type") {
	case contracts.PiEventToolExecutionStart, contracts.PiEventToolExecutionEnd:
		toolCallID := providerkit.ObjectString(frame, "toolCallId")
		toolName := providerkit.ObjectString(frame, "toolName")
		if toolCallID == "" {
			return nil
		}
		if toolName == contracts.PiToolPlanComplete {
			var args struct {
				Plan string `json:"plan"`
			}
			if json.Unmarshal(frame["args"], &args) == nil && agent.TrimJavaScriptSpace(args.Plan) != "" {
				return []agent.SearchPart{{Field: agent.SearchFieldPlan, Text: args.Plan, SpanID: toolCallID}}
			}
		}
		toolKind := piToolKind(toolName)
		var parts []agent.SearchPart
		if providerkit.ObjectString(frame, "type") == contracts.PiEventToolExecutionStart {
			if summary := providerkit.ToolCallSummary(toolName, frame["args"]); summary != "" {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldToolCall,
					Text:     summary,
					ToolKind: toolKind,
					SpanID:   toolCallID,
				})
			}
		}
		res, hasRes := piToolResultOf(frame["result"])
		if !hasRes {
			res, hasRes = piToolResultOf(frame["partialResult"])
		}
		if hasRes && res.text != "" {
			field := agent.SearchFieldToolOutput
			if providerkit.RawBool(frame["isError"]) {
				field = agent.SearchFieldError
			}
			parts = append(parts, agent.SearchPart{
				Field:    field,
				Text:     res.text,
				ToolKind: toolKind,
				SpanID:   toolCallID,
			})
		}
		return parts

	case contracts.PiEventMessageEnd:
		msgObj, ok := providerkit.RawObject(frame["message"])
		if !ok || providerkit.ObjectString(msgObj, "role") != contracts.PiRoleAssistant {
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

func piToolKind(name string) contracts.ToolKind {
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
	case "find", "ls":
		return contracts.ToolKindGlob
	default:
		return contracts.ToolKindOther
	}
}
