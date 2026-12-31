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
				Text:     providerkit.JoinSearchLines(contracts.CodexItemTypeCommandExecution, cmd),
				ToolKind: contracts.ToolKindExecute,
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
				ToolKind: contracts.ToolKindExecute,
				SpanID:   spanID,
			})
		}
		return parts
	case contracts.CodexItemTypeFileChange:
		return extractCodexFileChangeParts(item, spanID, message.Completion)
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
				ToolKind: contracts.ToolKindMCP,
				SpanID:   spanID,
			})
		}
		if res := providerkit.ExtractContentText(item["result"]); res != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolOutput,
				Text:     res,
				ToolKind: contracts.ToolKindMCP,
				SpanID:   spanID,
			})
		}
		if errObj, ok := providerkit.RawObject(item["error"]); ok {
			if msg := providerkit.ObjectString(errObj, "message"); msg != "" {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldError,
					Text:     msg,
					ToolKind: contracts.ToolKindMCP,
					SpanID:   spanID,
				})
			}
		}
		return parts
	case contracts.CodexItemTypeWebSearch:
		return extractCodexWebSearchParts(item, spanID)
	}
	return nil
}

func extractCodexFileChangeParts(item map[string]json.RawMessage, spanID string, completion agent.MessageCompletion) []agent.SearchPart {
	var paths []string
	var diffLines []string
	var ops []contracts.ToolKind
	if changes, ok := providerkit.RawArray(item["changes"]); ok {
		for _, rawChange := range changes {
			change, ok := providerkit.RawObject(rawChange)
			if !ok {
				continue
			}
			kindObj, _ := providerkit.RawObject(change["kind"])
			kindType := providerkit.ObjectString(kindObj, "type")
			if kindType == "" {
				kindType = providerkit.ObjectString(change, "kind")
			}
			movePath := providerkit.ObjectString(kindObj, "move_path")
			filePath := movePath
			if filePath == "" {
				filePath = providerkit.ObjectString(change, "path")
			}
			if filePath == "" {
				continue
			}
			op := contracts.ToolKindEdit
			switch {
			case kindType == "add":
				op = contracts.ToolKindWrite
			case kindType == "delete":
				op = contracts.ToolKindDelete
			case movePath != "":
				op = contracts.ToolKindMove
			}
			ops = append(ops, op)
			paths = append(paths, filePath)
			diffLines = append(diffLines, providerkit.JoinSearchLines(filePath, providerkit.ObjectString(change, "diff")))
		}
	}
	toolKind := contracts.ToolKindEdit
	if len(ops) > 0 {
		firstOp := ops[0]
		allSame := true
		for _, op := range ops[1:] {
			if op != firstOp {
				allSame = false
				break
			}
		}
		if allSame {
			toolKind = firstOp
		}
	}

	var parts []agent.SearchPart
	if len(paths) > 0 {
		reqArgs := append([]string{contracts.CodexItemTypeFileChange}, paths...)
		if reqText := providerkit.JoinSearchLines(reqArgs...); reqText != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolCall,
				Text:     reqText,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
	}
	status := providerkit.ObjectString(item, "status")
	if status == "completed" {
		if text := providerkit.JoinSearchLines(diffLines...); text != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldToolOutput,
				Text:     text,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
		return parts
	}
	finished := (status != "" && status != "inProgress") || completion != ""
	if finished {
		if failure := agent.TrimJavaScriptSpace(providerkit.ObjectString(item, "aggregatedOutput")); failure != "" {
			parts = append(parts, agent.SearchPart{
				Field:    agent.SearchFieldError,
				Text:     failure,
				ToolKind: toolKind,
				SpanID:   spanID,
			})
		}
	}
	return parts
}

func extractCodexWebSearchParts(item map[string]json.RawMessage, spanID string) []agent.SearchPart {
	action, _ := providerkit.RawObject(item["action"])
	actionType := providerkit.ObjectString(action, "type")
	query := providerkit.ObjectString(item, "query")

	toolKind := contracts.ToolKindWebSearch
	var lines []string
	switch actionType {
	case "openPage":
		toolKind = contracts.ToolKindFetch
		url := providerkit.ObjectString(action, "url")
		if url == "" {
			url = query
		}
		if url != "" {
			lines = append(lines, url)
		}
	case "findInPage":
		if pat := providerkit.ObjectString(action, "pattern"); pat != "" {
			lines = append(lines, pat)
		}
	case "search":
		seen := make(map[string]struct{})
		addQ := func(raw string) {
			if t := agent.TrimJavaScriptSpace(raw); t != "" {
				if _, dup := seen[t]; !dup {
					seen[t] = struct{}{}
					lines = append(lines, t)
				}
			}
		}
		addQ(providerkit.ObjectString(action, "query"))
		for _, q := range providerkit.RawStrings(action["queries"]) {
			addQ(q)
		}
		if len(lines) == 0 {
			addQ(query)
		}
	default:
		if q := agent.TrimJavaScriptSpace(query); q != "" {
			lines = append(lines, q)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	all := append([]string{contracts.CodexItemTypeWebSearch}, lines...)
	return []agent.SearchPart{{
		Field:    agent.SearchFieldToolCall,
		Text:     providerkit.JoinSearchLines(all...),
		ToolKind: toolKind,
		SpanID:   spanID,
	}}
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
