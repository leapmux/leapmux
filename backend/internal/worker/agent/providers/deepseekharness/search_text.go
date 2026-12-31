package deepseekharness

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from DeepSeek Harness session events
// (assistant text/reasoning selected by blockIndex, user messages, tool/call,
// and tool/result).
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
		if providerkit.ObjectString(block, contracts.DeepseekHarnessFieldType) == contracts.DeepseekHarnessContentTypeReasoning {
			text := providerkit.ObjectString(block, "text")
			if text == "" {
				text = providerkit.ObjectString(block, "thinking")
			}
			if text != "" {
				return []agent.SearchPart{{Field: agent.SearchFieldThinking, Text: text}}
			}
		}
	case contracts.DeepseekHarnessEventUserMessage:
		blocks, ok := providerkit.RawArray(data[contracts.DeepseekHarnessFieldContent])
		if !ok {
			return nil
		}
		var fragments []string
		if text := deepseekContentText(blocks); text != "" {
			fragments = append(fragments, text)
		}
		for _, rawBlock := range blocks {
			block, ok := providerkit.RawObject(rawBlock)
			if !ok || providerkit.ObjectString(block, contracts.DeepseekHarnessFieldType) == contracts.DeepseekHarnessContentTypeText {
				continue
			}
			if ref, ok := providerkit.RawObject(block["attachment"]); ok {
				if name := providerkit.ObjectString(ref, "name"); name != "" {
					fragments = append(fragments, name)
				}
			}
		}
		if joined := providerkit.JoinSearchLines(fragments...); joined != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldPrompt, Text: joined}}
		}
	case contracts.DeepseekHarnessEventToolCall:
		spanID := providerkit.ObjectString(data, "callId")
		if spanID == "" {
			return nil
		}
		name := providerkit.ObjectString(data, "name")
		argsRaw := decodeDeepseekArgsObject(data["arguments"])
		if summary := providerkit.ToolCallSummary(name, argsRaw); summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: deepseekToolKind(name),
				SpanID:   spanID,
			}}
		}
	case contracts.DeepseekHarnessEventToolResult:
		msgObj, ok := providerkit.RawObject(data[contracts.DeepseekHarnessFieldMessage])
		if !ok {
			return nil
		}
		spanID := providerkit.ObjectString(msgObj, "toolCallId")
		if spanID == "" {
			spanID = providerkit.ObjectString(data, "callId")
		}
		if spanID == "" {
			return nil
		}
		blocks, ok := providerkit.RawArray(msgObj[contracts.DeepseekHarnessFieldContent])
		if !ok {
			return nil
		}
		text := deepseekContentText(blocks)
		if text != "" {
			field := agent.SearchFieldToolOutput
			if providerkit.RawBool(msgObj["isError"]) {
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

func deepseekContentText(blocks []json.RawMessage) string {
	var b strings.Builder
	for _, rawBlock := range blocks {
		block, ok := providerkit.RawObject(rawBlock)
		if !ok || providerkit.ObjectString(block, contracts.DeepseekHarnessFieldType) != contracts.DeepseekHarnessContentTypeText {
			continue
		}
		if text, ok := providerkit.RawString(block["text"]); ok {
			b.WriteString(text)
		}
	}
	return b.String()
}

func decodeDeepseekArgsObject(raw json.RawMessage) json.RawMessage {
	if s, ok := providerkit.RawString(raw); ok {
		trimmed := strings.TrimSpace(s)
		if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			return json.RawMessage(trimmed)
		}
		return nil
	}
	if _, ok := providerkit.RawObject(raw); ok {
		return raw
	}
	return nil
}

func deepseekToolKind(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case contracts.DeepseekHarnessToolBash, contracts.DeepseekHarnessToolWorkflow, contracts.DeepseekHarnessToolRunCode:
		return "execute"
	case contracts.DeepseekHarnessToolRead, contracts.DeepseekHarnessToolReadImage:
		return "read"
	case contracts.DeepseekHarnessToolEdit:
		return "edit"
	case contracts.DeepseekHarnessToolWrite:
		return "write"
	case contracts.DeepseekHarnessToolAskUserQuestion:
		return "question"
	case contracts.DeepseekHarnessToolExitPlanMode:
		return "switch_mode"
	case contracts.DeepseekHarnessToolTodoWrite:
		return "todo"
	case contracts.DeepseekHarnessToolSubagent, contracts.DeepseekHarnessToolSubagentFork:
		return "agent"
	case contracts.DeepseekHarnessToolSendMessage, contracts.DeepseekHarnessToolInterruptAgent:
		return "message"
	case contracts.DeepseekHarnessToolListAgents:
		return "agents"
	default:
		return "mcp"
	}
}
