package zcode

import (
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from ZCode session.updated and
// tool.updated envelopes.
func (zcodeProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	if text, ok := (zcodeProvider{}).ReplyText(message); ok && agent.TrimJavaScriptSpace(text) != "" {
		return []agent.SearchPart{{Field: agent.SearchFieldReply, Text: text}}
	}
	event, ok := parseZCodeEvent(message.Original)
	if !ok {
		return nil
	}
	if event.Type != contracts.ZCodeEventToolUpdated {
		return nil
	}
	payload, ok := providerkit.RawObject(event.Payload)
	if !ok {
		return nil
	}
	spanID := providerkit.ObjectString(payload, "toolCallId")
	if spanID == "" {
		return nil
	}
	kind := providerkit.ObjectString(payload, "kind")
	toolName := providerkit.ObjectString(payload, "toolName")
	toolKind := zcodeToolKind(toolName)

	switch kind {
	case contracts.ZCodeToolKindScheduled:
		if callText := providerkit.ToolCallSummary(toolName, payload["input"]); callText != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolCall,
				Text:     callText,
				ToolKind: toolKind,
				SpanID:   spanID,
			}}
		}
	case contracts.ZCodeToolKindResult, contracts.ZCodeToolKindError:
		resObj, _ := providerkit.RawObject(payload["result"])
		errObj, hasErrObj := providerkit.RawObject(payload["error"])
		isError := kind == contracts.ZCodeToolKindError ||
			hasErrObj ||
			(resObj != nil && providerkit.RawPresent(resObj["success"]) && !providerkit.RawBool(resObj["success"]))

		var text string
		if isError {
			if hasErrObj {
				text = providerkit.ObjectString(errObj, "message")
			}
			if text == "" {
				text = providerkit.ObjectString(payload, "error")
			}
			if text == "" && resObj != nil {
				text = providerkit.ObjectString(resObj, "content")
			}
		} else if resObj != nil {
			text = providerkit.ObjectString(resObj, "content")
		}
		if text == "" {
			return nil
		}
		truncated := false
		if resObj != nil {
			truncated = providerkit.RawBool(resObj["truncated"])
			if display, ok := providerkit.RawObject(resObj["display"]); ok && providerkit.RawBool(display["truncated"]) {
				truncated = true
			}
		}
		field := agent.SearchFieldToolOutput
		if isError {
			field = agent.SearchFieldError
		}
		return []agent.SearchPart{{
			Field:     field,
			Text:      text,
			ToolKind:  toolKind,
			SpanID:    spanID,
			Truncated: truncated,
		}}
	case contracts.ZCodeToolKindProgress:
		if message.Completion == "" {
			return nil
		}
		if text := providerkit.JoinSearchLines(
			providerkit.ObjectString(payload, "stdoutTail"),
			providerkit.ObjectString(payload, "stderrTail"),
		); text != "" {
			return []agent.SearchPart{{
				Field:    agent.SearchFieldToolOutput,
				Text:     text,
				ToolKind: toolKind,
				SpanID:   spanID,
			}}
		}
	}
	return nil
}

func zcodeToolKind(name string) contracts.ToolKind {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case contracts.ZCodeToolNameBash,
		contracts.ZCodeToolNameJs,
		contracts.ZCodeToolNameJsAddNodeModuleDir,
		contracts.ZCodeToolNameJsReset,
		contracts.ZCodeToolNameEvalWorkflowSnippet:
		return contracts.ToolKindExecute
	case contracts.ZCodeToolNameRead,
		contracts.ZCodeToolNameGoalRead,
		contracts.ZCodeToolNameReadSessionContext:
		return contracts.ToolKindRead
	case contracts.ZCodeToolNameEdit, contracts.ZCodeToolNameApplyPatch:
		return contracts.ToolKindEdit
	case contracts.ZCodeToolNameWrite:
		return contracts.ToolKindWrite
	case contracts.ZCodeToolNameGrep:
		return contracts.ToolKindGrep
	case contracts.ZCodeToolNameGlob:
		return contracts.ToolKindGlob
	case contracts.ZCodeToolNameWebFetch:
		return contracts.ToolKindFetch
	case contracts.ZCodeToolNameWebSearch, contracts.ZCodeToolNameServerWebSearch:
		return contracts.ToolKindWebSearch
	case contracts.ZCodeToolNameAgent, contracts.ZCodeToolNameTask:
		return contracts.ToolKindAgent
	case contracts.ZCodeToolNameTodoWrite, contracts.ZCodeToolNameTodoRead:
		return contracts.ToolKindTodo
	case contracts.ZCodeToolNameAskUserQuestion:
		return contracts.ToolKindQuestion
	case contracts.ZCodeToolNameEnterPlanMode, contracts.ZCodeToolNameExitPlanMode:
		return contracts.ToolKindSwitchMode
	case contracts.ZCodeToolNameTaskOutput,
		contracts.ZCodeToolNameTaskStop,
		contracts.ZCodeToolNameCreateWorkflow,
		contracts.ZCodeToolNameAmendWorkflow,
		contracts.ZCodeToolNameSaveWorkflow,
		contracts.ZCodeToolNameListSavedWorkflows,
		contracts.ZCodeToolNameListModels,
		contracts.ZCodeToolNameListWorkflowRuns,
		contracts.ZCodeToolNameGetWorkflowRun,
		contracts.ZCodeToolNameResumeWorkflowRun,
		contracts.ZCodeToolNameResolveWorkflowQuestion:
		return contracts.ToolKindTask
	case contracts.ZCodeToolNameSendMessage, contracts.ZCodeToolNameRespondToCoordinator:
		return contracts.ToolKindMessage
	case contracts.ZCodeToolNameCronCreate,
		contracts.ZCodeToolNameCronList,
		contracts.ZCodeToolNameCronUpdate,
		contracts.ZCodeToolNameCronDelete:
		return contracts.ToolKindTrigger
	case contracts.ZCodeToolNameSkill:
		return contracts.ToolKindSkill
	default:
		if strings.HasPrefix(trimmed, "mcp__") {
			return contracts.ToolKindMCP
		}
		return contracts.ToolKindOther
	}
}
