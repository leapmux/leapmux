package hermes

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Hermes gateway events (wrapped
// inside frame["payload"]) and stored subagent assistant/tool rows. Assistant
// text and reasoning rows arrive as assembled envelopes handled by
// agent.SearchText.
func (hermesProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	if eventType := providerkit.ObjectString(frame, "type"); eventType != "" {
		return extractHermesGatewayEvent(eventType, frame)
	}
	return extractHermesStoredSubagentRow(frame)
}

func extractHermesGatewayEvent(eventType string, frame map[string]json.RawMessage) []agent.SearchPart {
	if eventType == contracts.HermesEventCommandOutput {
		if output := providerkit.ObjectString(frame, "output"); output != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: output}}
		}
		return nil
	}
	payload, ok := providerkit.RawObject(frame["payload"])
	if !ok {
		return nil
	}
	switch eventType {
	case contracts.HermesEventToolStart:
		toolID := providerkit.ObjectString(payload, "tool_id")
		toolName := providerkit.ObjectString(payload, "name")
		if toolID == "" || toolName == "" {
			return nil
		}
		argsObj, _ := providerkit.RawObject(payload["args"])
		if summary := providerkit.ToolCallSummary(toolName, payload["args"]); summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: hermesToolKind(toolName, argsObj),
				SpanID:   toolID,
			}}
		}
	case contracts.HermesEventToolComplete:
		toolID := providerkit.ObjectString(payload, "tool_id")
		if toolID == "" {
			return nil
		}
		toolName := providerkit.ObjectString(payload, "name")
		argsObj, _ := providerkit.RawObject(payload["args"])
		toolKind := hermesToolKind(toolName, argsObj)
		var parts []agent.SearchPart
		if len(argsObj) > 0 {
			if summary := providerkit.ToolCallSummary(toolName, payload["args"]); summary != "" {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldToolCall,
					Text:     summary,
					ToolKind: toolKind,
					SpanID:   toolID,
				})
			}
		}
		isErr := providerkit.RawBool(payload["is_error"])
		if out, failed, truncated := extractHermesAnswer(toolName, toolKind, payload["result"], isErr); out != "" {
			field := agent.SearchFieldToolOutput
			if failed {
				field = agent.SearchFieldError
			}
			parts = append(parts, agent.SearchPart{
				Field:     field,
				Text:      out,
				ToolKind:  toolKind,
				SpanID:    toolID,
				Truncated: truncated,
			})
		}
		return parts
	case contracts.HermesEventNoticeShown:
		if msg := providerkit.JoinSearchLines(
			providerkit.ObjectString(payload, "text"),
			providerkit.ObjectString(payload, "detail"),
		); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: msg}}
		}
	case contracts.HermesEventReviewSummary,
		contracts.HermesEventPluginCard,
		contracts.HermesEventBackgroundAnswer,
		contracts.HermesEventSideAnswer,
		contracts.HermesEventAdvisorAnswer:
		if text := providerkit.ObjectString(payload, "text"); text != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: text}}
		}
	case contracts.HermesEventFreeTierChallenge:
		if msg := providerkit.JoinSearchLines(
			providerkit.ObjectString(payload, "message"),
			providerkit.ObjectString(payload, "url"),
		); msg != "" {
			return []agent.SearchPart{{Field: agent.SearchFieldNotification, Text: msg}}
		}
	}
	return nil
}

func extractHermesStoredSubagentRow(frame map[string]json.RawMessage) []agent.SearchPart {
	switch providerkit.ObjectString(frame, "role") {
	case "assistant":
		index, ok := providerkit.RawWholeNumber(frame[contracts.HermesSupplementToolCallIndex])
		if !ok || index < 0 {
			return nil
		}
		toolCalls, ok := providerkit.RawArray(frame["tool_calls"])
		if !ok || index >= int64(len(toolCalls)) {
			return nil
		}
		callObj, ok := providerkit.RawObject(toolCalls[index])
		if !ok {
			return nil
		}
		id := providerkit.ObjectString(callObj, "id")
		fnObj, ok := providerkit.RawObject(callObj["function"])
		if !ok || id == "" {
			return nil
		}
		name := providerkit.ObjectString(fnObj, "name")
		if name == "" {
			return nil
		}
		argsRaw := providerkit.DecodeJSONObject(fnObj["arguments"])
		argsObj, _ := providerkit.RawObject(argsRaw)
		name, argsObj, argsRaw = unwrapHermesToolCall(name, argsObj, argsRaw)
		if summary := providerkit.ToolCallSummary(name, argsRaw); summary != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     summary,
				ToolKind: hermesToolKind(name, argsObj),
				SpanID:   id,
			}}
		}
	case "tool":
		id := providerkit.ObjectString(frame, "tool_call_id")
		if id == "" {
			return nil
		}
		toolName := providerkit.ObjectString(frame, "tool_name")
		toolKind := hermesToolKind(toolName, nil)
		if out, failed, truncated := extractHermesAnswer(toolName, toolKind, frame["content"], false); out != "" {
			field := agent.SearchFieldToolOutput
			if failed {
				field = agent.SearchFieldError
			}
			return []agent.SearchPart{{
				Field:     field,
				Text:      out,
				ToolKind:  toolKind,
				SpanID:    id,
				Truncated: truncated,
			}}
		}
	}
	return nil
}

func unwrapHermesToolCall(name string, argsObj map[string]json.RawMessage, argsRaw json.RawMessage) (string, map[string]json.RawMessage, json.RawMessage) {
	if name != contracts.HermesToolWrapperToolCall || argsObj == nil {
		return name, argsObj, argsRaw
	}
	calls, ok := providerkit.RawArray(argsObj["calls"])
	if !ok || len(calls) != 1 {
		return name, argsObj, argsRaw
	}
	inner, ok := providerkit.RawObject(calls[0])
	if !ok {
		return name, argsObj, argsRaw
	}
	innerName := providerkit.ObjectString(inner, "name")
	if innerName == "" {
		return name, argsObj, argsRaw
	}
	innerArgs, _ := providerkit.RawObject(inner["arguments"])
	return innerName, innerArgs, inner["arguments"]
}

func extractHermesAnswer(toolName string, toolKind contracts.ToolKind, raw json.RawMessage, isErr bool) (text string, failed bool, truncated bool) {
	rawText, isStr := providerkit.RawString(raw)
	var value map[string]json.RawMessage
	if isStr {
		trimmed := strings.TrimSpace(rawText)
		if strings.HasPrefix(trimmed, "{") {
			value, _ = providerkit.RawObject(json.RawMessage(trimmed))
		}
	} else {
		value, _ = providerkit.RawObject(raw)
		if value == nil {
			rawText = providerkit.ExtractContentText(raw)
		}
	}

	if value != nil {
		// Hermes wraps oversized event payloads as {output, truncated: true}
		// without exit_code or status.
		if providerkit.RawBool(value["truncated"]) &&
			providerkit.RawPresent(value["output"]) &&
			!providerkit.RawPresent(value["exit_code"]) &&
			!providerkit.RawPresent(value["status"]) {
			return providerkit.ObjectString(value, "output"), isErr, true
		}

		refused := providerkit.ObjectString(value, "status") == "blocked"
		failed = isErr || refused
		if failed {
			msg := providerkit.ObjectString(value, "user_summary")
			if msg == "" {
				msg = providerkit.ObjectString(value, "error")
			}
			if msg == "" {
				msg = providerkit.ObjectString(value, "message")
			}
			if msg == "" {
				msg = rawText
			}
			return msg, true, false
		}

		switch toolKind {
		case contracts.ToolKindExecute:
			out := providerkit.JoinSearchLines(
				providerkit.ObjectString(value, "output"),
				providerkit.ObjectString(value, "error"),
			)
			exitCode, hasExit := providerkit.RawWholeNumber(value["exit_code"])
			isBackground := providerkit.ObjectString(value, "session_id") != ""
			cmdFailed := !isBackground && hasExit && exitCode != 0
			return out, cmdFailed, providerkit.RawPresent(value["output_total_chars"])
		case contracts.ToolKindRead:
			if toolName == contracts.HermesToolVisionAnalyze {
				if analysis := providerkit.ObjectString(value, "analysis"); analysis != "" {
					return analysis, false, false
				}
			}
			if content := providerkit.ObjectString(value, "content"); content != "" {
				return content, false, false
			}
		case contracts.ToolKindMemory, contracts.ToolKindMessage, contracts.ToolKindTrigger:
			if msg := providerkit.ObjectString(value, "message"); msg != "" {
				return msg, false, false
			}
		case contracts.ToolKindMCP:
			if res := providerkit.ObjectString(value, "result"); res != "" {
				return res, false, false
			}
			if errStr := providerkit.ObjectString(value, "error"); errStr != "" {
				return errStr, false, false
			}
		default:
		}
		if out := providerkit.JoinSearchLines(
			providerkit.ObjectString(value, "output"),
			providerkit.ObjectString(value, "content"),
			providerkit.ObjectString(value, "message"),
			providerkit.ObjectString(value, "result"),
		); out != "" {
			return out, false, providerkit.RawBool(value["truncated"])
		}
	}

	return rawText, isErr, false
}

func hermesToolKind(name string, args map[string]json.RawMessage) contracts.ToolKind {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	if trimmed == contracts.HermesToolSearchFiles && providerkit.ObjectString(args, "target") == "files" {
		return contracts.ToolKindGlob
	}
	if trimmed == contracts.HermesToolDelegateTask {
		switch providerkit.ObjectString(args, "action") {
		case "list":
			return contracts.ToolKindAgents
		case "steer", "continue":
			return contracts.ToolKindMessage
		case "stop":
			return contracts.ToolKindTask
		default:
			return contracts.ToolKindAgent
		}
	}
	switch trimmed {
	case contracts.HermesToolTerminal, contracts.HermesToolBrowserExec, contracts.HermesToolExecuteCode:
		return contracts.ToolKindExecute
	case contracts.HermesToolProcessManage:
		return contracts.ToolKindTask
	case contracts.HermesToolReadFile, contracts.HermesToolVisionAnalyze:
		return contracts.ToolKindRead
	case contracts.HermesToolWriteFile:
		return contracts.ToolKindWrite
	case contracts.HermesToolPatch:
		return contracts.ToolKindEdit
	case contracts.HermesToolSearchFiles:
		return contracts.ToolKindGrep
	case contracts.HermesToolWebSearch:
		return contracts.ToolKindWebSearch
	case contracts.HermesToolWebExtract:
		return contracts.ToolKindFetch
	case contracts.HermesToolTodoList:
		return contracts.ToolKindTodo
	case contracts.HermesToolClarify:
		return contracts.ToolKindQuestion
	case contracts.HermesToolImageGenerate:
		return contracts.ToolKindImage
	case contracts.HermesToolSkillsList, contracts.HermesToolSkillView, contracts.HermesToolSkillManage:
		return contracts.ToolKindSkill
	case contracts.HermesToolMemory:
		return contracts.ToolKindMemory
	case contracts.HermesToolSessionSearch, contracts.HermesToolToolSearch, contracts.HermesToolToolDescribe:
		return contracts.ToolKindSearch
	case contracts.HermesToolCronjobManage:
		return contracts.ToolKindTrigger
	default:
		return contracts.ToolKindMCP
	}
}
