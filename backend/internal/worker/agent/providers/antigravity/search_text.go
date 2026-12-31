package antigravity

import (
	"encoding/json"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// SearchText extracts searchable parts from Antigravity CLI step frames
// (planner responses, thinking, run_command, view_file, grep_search, etc.).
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
	switch stepType {
	case contracts.AntigravityStepTypePlannerResponse:
		var planner antigravityPlannerResponse
		if pr, ok := providerkit.RawObject(frame["plannerResponse"]); ok {
			_ = json.Unmarshal(pr["modifiedResponse"], &planner.ModifiedResponse)
			_ = json.Unmarshal(pr["response"], &planner.Response)
			var parts []agent.SearchPart
			if thinking := providerkit.ObjectString(pr, "thinking"); thinking != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldThinking, Text: thinking})
			}
			if text, _ := planner.visibleContent(); text != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldReply, Text: text})
			}
			return parts
		}
	case contracts.AntigravityStepTypeRunCommand:
		if rc, ok := providerkit.RawObject(frame["runCommand"]); ok {
			var parts []agent.SearchPart
			if cmd := providerkit.ObjectString(rc, "commandLine"); cmd != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldToolCall, Text: cmd, ToolKind: "execute"})
			}
			if out := providerkit.JoinSearchLines(
				providerkit.ObjectString(rc, "combinedOutput"),
				providerkit.ObjectString(rc, "output"),
			); out != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldToolOutput, Text: out, ToolKind: "execute"})
			}
			return parts
		}
	case contracts.AntigravityStepTypeViewFile:
		if vf, ok := providerkit.RawObject(frame["viewFile"]); ok {
			var parts []agent.SearchPart
			if p := providerkit.ObjectString(vf, "absolutePathUri"); p != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldToolCall, Text: p, ToolKind: "read"})
			}
			if content := providerkit.ObjectString(vf, "content"); content != "" {
				parts = append(parts, agent.SearchPart{Field: agent.SearchFieldToolOutput, Text: content, ToolKind: "read"})
			}
			return parts
		}
	}
	return nil
}
