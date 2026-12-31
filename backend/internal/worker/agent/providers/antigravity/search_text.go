package antigravity

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var (
	agCommandOutputMarkerRe = regexp.MustCompile(`(?m)^Command output:\r?\n`)
	agCreatedAtLineRe       = regexp.MustCompile(`(?m)^Created At:[^\n]*\n`)
	agCompletedAtLineRe     = regexp.MustCompile(`(?m)^Completed At:[^\n]*\n`)
	agExitCodeLineRe        = regexp.MustCompile(`(?m)^Command exited with code[^\n]*\n`)
	agWorkingDirLineRe      = regexp.MustCompile(`(?m)^Working directory:[^\n]*\n`)
	agFileReadHeaderRe      = regexp.MustCompile(`^(?:Created At: [^\r\n]+\r?\n)?(?:Completed At: [^\r\n]+\r?\n)?Showing lines \d+-\d+ of \d+(?:\r?\n|$)`)
)

// SearchText extracts searchable parts from Antigravity CLI step frames
// (planner responses, thinking, run_command, view_file).
func (antigravityProvider) SearchText(message agent.MessageContent) []agent.SearchPart {
	frame, ok := providerkit.RawObject(message.Original)
	if !ok {
		return nil
	}
	name := providerkit.ObjectString(frame, "name")
	if name == contracts.AntigravityFrameTurnEnd || name == contracts.AntigravityFrameInteraction {
		return nil
	}
	stepType := providerkit.ObjectString(frame, "type")
	status := providerkit.ObjectString(frame, "status")
	toolID, toolName, args := antigravityStepToolMeta(frame)
	isOpen := antigravityStepIsOpen(status) && message.Completion == ""

	switch stepType {
	case contracts.AntigravityStepTypePlannerResponse:
		var planner antigravityPlannerResponse
		if pr, ok := providerkit.RawObject(frame["plannerResponse"]); ok {
			_ = json.Unmarshal(pr["modifiedResponse"], &planner.ModifiedResponse)
			_ = json.Unmarshal(pr["response"], &planner.Response)
			_ = json.Unmarshal(pr["thinking"], &planner.Thinking)
			text, thinking := planner.visibleContent()
			var parts []agent.SearchPart
			if thinking != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldThinking, Text: thinking})
			}
			if text != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldReply, Text: text})
			}
			return parts
		}
	case contracts.AntigravityStepTypeRunCommand:
		if rc, ok := providerkit.RawObject(frame["runCommand"]); ok {
			var parts []agent.SearchPart
			cmd := providerkit.ObjectString(args, "CommandLine")
			if cmd == "" {
				cmd = providerkit.ObjectString(rc, "commandLine")
			}
			if callText := providerkit.JoinSearchLines(toolName, cmd); callText != "" {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldToolCall,
					Text:     callText,
					ToolKind: contracts.ToolKindExecute,
					SpanID:   toolID,
				})
			}
			if isOpen {
				return parts
			}
			var rawOut string
			if combined, ok := providerkit.RawObject(rc["combinedOutput"]); ok {
				rawOut = providerkit.ObjectString(combined, "full")
			}
			if rawOut == "" {
				rawOut = providerkit.JoinSearchLines(
					providerkit.ObjectString(rc, "combinedOutput"),
					providerkit.ObjectString(rc, "output"),
				)
			}
			if out := cleanAntigravityCommandOutput(rawOut); out != "" {
				exitCode, hasExit := providerkit.RawWholeNumber(rc["exitCode"])
				failed := status == contracts.AntigravityStepStatusError ||
					status == contracts.AntigravityStepStatusCanceled ||
					(hasExit && exitCode != 0)
				field := agent.SearchFieldToolOutput
				if failed {
					field = agent.SearchFieldError
				}
				parts = append(parts, agent.SearchPart{
					Field:    field,
					Text:     out,
					ToolKind: contracts.ToolKindExecute,
					SpanID:   toolID,
				})
			}
			return parts
		}
	case contracts.AntigravityStepTypeViewFile:
		if vf, ok := providerkit.RawObject(frame["viewFile"]); ok {
			var parts []agent.SearchPart
			p := providerkit.ObjectString(args, "Path")
			if p == "" {
				uri := providerkit.ObjectString(vf, "absolutePathUri")
				p = antigravityFileURIToPath(uri)
			}
			if callText := providerkit.JoinSearchLines(toolName, p); callText != "" {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldToolCall,
					Text:     callText,
					ToolKind: contracts.ToolKindRead,
					SpanID:   toolID,
				})
			}
			if isOpen {
				return parts
			}
			if content := agFileReadHeaderRe.ReplaceAllString(providerkit.ObjectString(vf, "content"), ""); content != "" {
				parts = append(parts, agent.SearchPart{
					Field:    agent.SearchFieldToolOutput,
					Text:     content,
					ToolKind: contracts.ToolKindRead,
					SpanID:   toolID,
				})
			}
			return parts
		}
	}
	return nil
}

func antigravityStepToolMeta(frame map[string]json.RawMessage) (id, name string, args map[string]json.RawMessage) {
	meta, ok := providerkit.RawObject(frame["metadata"])
	if !ok {
		return "", "", nil
	}
	toolCall, ok := providerkit.RawObject(meta["toolCall"])
	if !ok {
		return "", "", nil
	}
	id = providerkit.ObjectString(toolCall, "id")
	name = providerkit.ObjectString(toolCall, "name")
	if rawArgs := providerkit.ObjectString(toolCall, "argumentsJson"); rawArgs != "" {
		args, _ = providerkit.RawObject(json.RawMessage(rawArgs))
	}
	return id, name, args
}

func antigravityStepIsOpen(status string) bool {
	switch status {
	case contracts.AntigravityStepStatusGenerating,
		contracts.AntigravityStepStatusQueued,
		contracts.AntigravityStepStatusPending,
		contracts.AntigravityStepStatusRunning,
		contracts.AntigravityStepStatusWaiting:
		return true
	default:
		return false
	}
}

func cleanAntigravityCommandOutput(output string) string {
	loc := agCommandOutputMarkerRe.FindStringIndex(output)
	if loc == nil {
		return output
	}
	prefix := output[:loc[0]]
	prefix = agCreatedAtLineRe.ReplaceAllString(prefix, "")
	prefix = agCompletedAtLineRe.ReplaceAllString(prefix, "")
	prefix = agExitCodeLineRe.ReplaceAllString(prefix, "")
	prefix = agWorkingDirLineRe.ReplaceAllString(prefix, "")
	return prefix + output[loc[1]:]
}

func antigravityFileURIToPath(raw string) string {
	if !strings.HasPrefix(raw, "file://") {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Path == "" {
		return raw
	}
	return parsed.Path
}
