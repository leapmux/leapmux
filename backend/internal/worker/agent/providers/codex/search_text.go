package codex

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Codex item envelopes
// (agentMessage, reasoning, plan, commandExecution, fileChange, mcpToolCall,
// webSearch) and error/warning notifications.
func (codexProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	if method := providerkit.ObjectString(frame, "method"); method != "" {
		if codexNonReplyMethods[method] {
			return extractCodexNoticeParts(method, frame["params"])
		}
	}
	if turnObj, ok := providerkit.RawObject(frame["turn"]); ok {
		if providerkit.ObjectString(turnObj, "status") != "" {
			return nil
		}
	}
	item, ok := codexRawItemOf(frame)
	if !ok {
		return nil
	}
	itemType := providerkit.ObjectString(item, "type")
	spanID := providerkit.ObjectString(item, "id")
	switch itemType {
	case contracts.CodexItemTypeAgentMessage:
		if text := providerkit.ObjectString(item, "text"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
		}
	case contracts.CodexItemTypeReasoning:
		var summaryLines []string
		for _, s := range providerkit.RawStrings(item["summary"]) {
			if t := agent.TrimJavaScriptSpace(s); t != "" {
				summaryLines = append(summaryLines, "- "+t)
			}
		}
		text := providerkit.JoinSearchLines(
			providerkit.ObjectString(item, "text"),
			strings.Join(summaryLines, "\n"),
			strings.Join(providerkit.RawStrings(item["content"]), "\n"),
		)
		if text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
		}
	case contracts.CodexItemTypePlan:
		if text := providerkit.ObjectString(item, "text"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldPlan, Text: text}}
		}
	case contracts.CodexItemTypeCommandExecution:
		var parts []agent.SearchPart
		if cmd := providerkit.ObjectString(item, "command"); cmd != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     cmd,
				ToolKind: "execute",
				SpanID:   spanID,
			})
		}
		if out := providerkit.ObjectString(item, "aggregatedOutput"); out != "" {
			field := agent.SearchFieldToolOutput
			if status := providerkit.ObjectString(item, "status"); status == "failed" {
				field = agent.SearchFieldError
			}
			parts = append(parts, agent.SearchPart{
				Field:    field,
				Text:     out,
				ToolKind: "execute",
				SpanID:   spanID,
			})
		}
		return parts
	case contracts.CodexItemTypeFileChange:
		var lines []string
		if changes, ok := providerkit.RawArray(item["changes"]); ok {
			for _, rawChange := range changes {
				change, ok := providerkit.RawObject(rawChange)
				if !ok {
					continue
				}
				lines = append(lines, providerkit.JoinSearchLines(
					providerkit.ObjectString(change, "path"),
					providerkit.ObjectString(change, "diff"),
				))
			}
		}
		if text := providerkit.JoinSearchLines(lines...); text != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolOutput,
				Text:     text,
				ToolKind: "edit",
				SpanID:   spanID,
			}}
		}
	case contracts.CodexItemTypeMcpToolCall:
		var parts []agent.SearchPart
		name := providerkit.JoinSearchLines(
			providerkit.ObjectString(item, "server"),
			providerkit.ObjectString(item, "tool"),
		)
		if callText := providerkit.ToolCallSummary(name, item["arguments"]); callText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     callText,
				ToolKind: "mcp",
				SpanID:   spanID,
			})
		}
		if res := providerkit.ExtractContentText(item["result"]); res != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolOutput,
				Text:     res,
				ToolKind: "mcp",
				SpanID:   spanID,
			})
		}
		if errObj, ok := providerkit.RawObject(item["error"]); ok {
			if msg := providerkit.ObjectString(errObj, "message"); msg != "" {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldError,
					Text:     msg,
					ToolKind: "mcp",
					SpanID:   spanID,
				})
			}
		}
		return parts
	case contracts.CodexItemTypeWebSearch:
		if q := providerkit.ObjectString(item, "query"); q != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     q,
				ToolKind: "web_search",
				SpanID:   spanID,
			}}
		}
	}
	return nil
}

func codexRawItemOf(frame map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	if item, ok := providerkit.RawObject(frame["item"]); ok {
		return item, true
	}
	if params, ok := providerkit.RawObject(frame["params"]); ok {
		if item, ok := providerkit.RawObject(params["item"]); ok {
			return item, true
		}
	}
	if providerkit.ObjectString(frame, "type") != "" {
		return frame, true
	}
	return nil, false
}

func extractCodexNoticeParts(method string, rawParams json.RawMessage) []agent.SearchPart {
	if method != contracts.CodexMethodError && method != contracts.CodexMethodWarning && method != contracts.CodexMethodConfigWarning {
		return nil
	}
	params, ok := providerkit.RawObject(rawParams)
	if !ok {
		return nil
	}
	msg := providerkit.ObjectString(params, "message")
	if msg == "" && bytes.HasPrefix(bytes.TrimSpace(params["error"]), []byte("{")) {
		if errObj, ok := providerkit.RawObject(params["error"]); ok {
			msg = providerkit.ObjectString(errObj, "message")
		}
	}
	if msg == "" {
		return nil
	}
	field := agent.SearchFieldNotification
	if method == contracts.CodexMethodError {
		field = agent.SearchFieldError
	}
	return []agent.SearchPart{{Field: field, Text: msg}}
}
