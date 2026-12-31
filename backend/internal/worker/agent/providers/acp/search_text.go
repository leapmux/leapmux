package acp

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from ACP session update frames
// (tool_call, tool_call_update, plan). Text and thinking chunks are assembled
// into shared assembled_message envelopes before reaching this method.
func (Provider) SearchText(message agent.MessageContent) []agent.SearchPart {
	return ExtractSearchText(message)
}

// ExtractSearchText extracts searchable parts from an ACP frame. Concrete ACP
// providers (Devin, Grok) call this and add any provider-specific frames.
func ExtractSearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	update := providerkit.ObjectString(frame, "sessionUpdate")
	switch update {
	case contracts.ACPUpdateToolCall, contracts.ACPUpdateToolCallUpdate:
		return extractACPToolCallParts(frame, update == contracts.ACPUpdateToolCallUpdate)
	case contracts.ACPUpdatePlan:
		return extractACPPlanParts(frame)
	default:
		return nil
	}
}

func extractACPToolCallParts(frame map[string]json.RawMessage, isUpdate bool) []agent.SearchPart {
	status := strings.ToLower(providerkit.ObjectString(frame, "status"))
	if isUpdate && status != "completed" && status != "failed" && status != "cancelled" && status != "error" {
		return nil
	}
	toolKind := normalizeACPToolKind(providerkit.ObjectString(frame, "kind"))
	spanID := providerkit.ObjectString(frame, "toolCallId")
	title := providerkit.ObjectString(frame, "title")

	var parts []agent.SearchPart
	if !isUpdate {
		summary := providerkit.ToolCallSummary(title, frame["rawInput"])
		if summary != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
	}

	output := providerkit.JoinSearchLines(
		providerkit.ExtractContentText(frame["content"]),
		providerkit.ExtractContentText(frame["rawOutput"]),
	)
	if output != "" {
		field := agent.SearchFieldToolOutput
		if status == "failed" || status == "error" {
			field = agent.SearchFieldError
		}
		parts = append(parts, agent.SearchPart{
			Field:    field,
			Text:     output,
			ToolKind: toolKind,
			SpanID:   spanID,
		})
	}
	return parts
}

func extractACPPlanParts(frame map[string]json.RawMessage) []agent.SearchPart {
	entries, ok := providerkit.RawArray(frame["entries"])
	if !ok {
		return nil
	}
	var lines []string
	for _, raw := range entries {
		entry, ok := providerkit.RawObject(raw)
		if !ok {
			continue
		}
		if content := providerkit.ObjectString(entry, "content"); content != "" {
			lines = append(lines, content)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	joined := strings.Join(lines, "\n")
	return []agent.SearchPart{
		{
			Field:    agent.SearchFieldToolCall,
			Text:     providerkit.JoinSearchLines(contracts.ACPUpdatePlan, joined),
			ToolKind: contracts.ToolKindTodo,
		},
		{
			Field:    agent.SearchFieldToolOutput,
			Text:     joined,
			ToolKind: contracts.ToolKindTodo,
		},
	}
}

func normalizeACPToolKind(raw string) contracts.ToolKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "execute", "command", "bash", "shell":
		return contracts.ToolKindExecute
	case "read":
		return contracts.ToolKindRead
	case "edit":
		return contracts.ToolKindEdit
	case "write":
		return contracts.ToolKindWrite
	case "delete":
		return contracts.ToolKindDelete
	case "move":
		return contracts.ToolKindMove
	case "search":
		return contracts.ToolKindSearch
	case "fetch":
		return contracts.ToolKindFetch
	case "think":
		return contracts.ToolKindThink
	default:
		return contracts.ToolKindOther
	}
}
