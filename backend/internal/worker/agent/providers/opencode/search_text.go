package opencode

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from OpenCode native user, live tool
// event, and recovered tool projection frames. Assistant text/reasoning rows
// arrive as assembled_message envelopes handled by agent.SearchText.
func (opencodeProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	frameType := providerkit.ObjectString(frame, "type")
	switch frameType {
	case contracts.OpenCodeNativeMessageTypeUser:
		var fragments []string
		if text := providerkit.ObjectString(frame, "text"); text != "" {
			fragments = append(fragments, text)
		}
		if files, ok := providerkit.RawArray(frame["files"]); ok {
			for _, rawFile := range files {
				if fileObj, ok := providerkit.RawObject(rawFile); ok {
					if name := providerkit.ObjectString(fileObj, "name"); name != "" {
						fragments = append(fragments, name)
					}
				}
			}
		}
		if joined := providerkit.JoinSearchLines(fragments...); joined != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldPrompt, Text: joined}}
		}
	case contracts.OpenCodeNativePartTypeTool:
		return extractOpenCodeProjectedTool(frame, message.Completion)
	case contracts.OpenCodeNativeEventToolCalled,
		contracts.OpenCodeNativeEventToolProgress,
		contracts.OpenCodeNativeEventToolSuccess,
		contracts.OpenCodeNativeEventToolFailed:
		return extractOpenCodeLiveTool(frameType, frame, message.Completion)
	}
	return nil
}

func extractOpenCodeProjectedTool(frame map[string]json.RawMessage, completion agent.MessageCompletion) []agent.SearchPart {
	id := providerkit.ObjectString(frame, "id")
	name := providerkit.ObjectString(frame, "name")
	state, ok := providerkit.RawObject(frame["state"])
	if id == "" || name == "" || !ok {
		return nil
	}
	if _, ok := providerkit.RawObject(state["input"]); !ok {
		return nil
	}
	status := providerkit.ObjectString(state, "status")
	switch status {
	case contracts.OpenCodeNativeToolStatusRunning,
		contracts.OpenCodeNativeToolStatusCompleted,
		contracts.OpenCodeNativeToolStatusError:
	default:
		return nil
	}
	isFinal := completion != ""
	metadata, _ := providerkit.RawObject(state["metadata"])
	errorObj, _ := providerkit.RawObject(state["error"])
	return buildOpenCodeToolParts(id, name, status, state["input"], metadata, state["content"], errorObj, isFinal)
}

func extractOpenCodeLiveTool(frameType string, frame map[string]json.RawMessage, completion agent.MessageCompletion) []agent.SearchPart {
	var status string
	switch frameType {
	case contracts.OpenCodeNativeEventToolCalled, contracts.OpenCodeNativeEventToolProgress:
		status = contracts.OpenCodeNativeToolStatusRunning
	case contracts.OpenCodeNativeEventToolSuccess:
		status = contracts.OpenCodeNativeToolStatusCompleted
	case contracts.OpenCodeNativeEventToolFailed:
		status = contracts.OpenCodeNativeToolStatusError
	default:
		return nil
	}
	data, ok := providerkit.RawObject(frame["data"])
	if !ok {
		return nil
	}
	id := providerkit.ObjectString(data, "id")
	name := providerkit.ObjectString(data, "name")
	assistantMessageID := providerkit.ObjectString(data, "assistantMessageID")
	sessionID := providerkit.ObjectString(data, "sessionID")
	if id == "" || name == "" || assistantMessageID == "" || sessionID == "" {
		return nil
	}
	if _, ok := providerkit.RawObject(data["input"]); !ok {
		return nil
	}
	isFinal := completion != "" || status != contracts.OpenCodeNativeToolStatusRunning
	metadata, _ := providerkit.RawObject(data["metadata"])
	errorObj, _ := providerkit.RawObject(data["error"])
	return buildOpenCodeToolParts(id, name, status, data["input"], metadata, data["content"], errorObj, isFinal)
}

func buildOpenCodeToolParts(
	id, name, status string,
	inputRaw json.RawMessage,
	metadata map[string]json.RawMessage,
	contentRaw json.RawMessage,
	errorObj map[string]json.RawMessage,
	isFinal bool,
) []agent.SearchPart {
	toolKind := opencodeToolKind(name)
	var parts []agent.SearchPart
	if callText := providerkit.ToolCallSummary(name, inputRaw); callText != "" {
		parts = append(parts, agent.SearchPart{
			Field:    agent.SearchFieldToolCall,
			Text:     callText,
			ToolKind: toolKind,
			SpanID:   id,
		})
	}
	if !isFinal {
		return parts
	}
	output := extractOpenCodeContentText(contentRaw)
	if output == "" {
		output = providerkit.ObjectString(metadata, "output")
	}
	errMsg := providerkit.ObjectString(errorObj, "message")
	text := joinOpenCodeParagraphs(output, errMsg)
	failed := status == contracts.OpenCodeNativeToolStatusError ||
		(name == "execute" && providerkit.RawBool(metadata["error"]))
	if text != "" {
		field := agent.SearchFieldToolOutput
		if failed {
			field = agent.SearchFieldError
		}
		parts = append(parts, agent.SearchPart{
			Field:     field,
			Text:      text,
			ToolKind:  toolKind,
			SpanID:    id,
			Truncated: providerkit.RawBool(metadata["truncated"]),
		})
	}
	return parts
}

func extractOpenCodeContentText(raw json.RawMessage) string {
	items, ok := providerkit.RawArray(raw)
	if !ok {
		return ""
	}
	var lines []string
	for _, item := range items {
		obj, ok := providerkit.RawObject(item)
		if !ok || providerkit.ObjectString(obj, "type") != "text" {
			continue
		}
		if text, ok := providerkit.RawString(obj["text"]); ok {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "\n")
}

func joinOpenCodeParagraphs(a, b string) string {
	switch {
	case a != "" && b != "":
		return a + "\n\n" + b
	case a != "":
		return a
	default:
		return b
	}
}

func opencodeToolKind(name string) contracts.ToolKind {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case contracts.OpenCodeNativeToolShell, "execute":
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
	case "webfetch":
		return contracts.ToolKindFetch
	case "websearch":
		return contracts.ToolKindWebSearch
	case contracts.OpenCodeNativeToolSubagent:
		return contracts.ToolKindAgent
	case contracts.OpenCodeNativeToolTodoWrite:
		return contracts.ToolKindTodo
	case "question":
		return contracts.ToolKindQuestion
	case "skill":
		return contracts.ToolKindSkill
	default:
		return contracts.ToolKindMCP
	}
}
