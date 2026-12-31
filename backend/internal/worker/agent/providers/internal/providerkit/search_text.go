package providerkit

import (
	"encoding/json"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

// AnthropicToolUse captures a tool_use block inside an Anthropic content array.
type AnthropicToolUse struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// AnthropicToolResult captures a tool_result block inside an Anthropic content array.
type AnthropicToolResult struct {
	ToolUseID string
	IsError   bool
	Text      string
}

// AnthropicSearchBlocks holds every searchable block extracted from an
// Anthropic-shaped content array.
type AnthropicSearchBlocks struct {
	Texts       []string
	Thinkings   []string
	ToolUses    []AnthropicToolUse
	ToolResults []AnthropicToolResult
}

// ReadAnthropicSearchBlocks reads text, thinking, tool_use, and tool_result
// blocks from an Anthropic-shaped content array without dumping unknown keys.
func ReadAnthropicSearchBlocks(blocks []json.RawMessage) AnthropicSearchBlocks {
	var out AnthropicSearchBlocks
	for _, raw := range blocks {
		fields, ok := RawObject(raw)
		if !ok {
			continue
		}
		switch ObjectString(fields, "type") {
		case "text":
			if t := ObjectString(fields, "text"); t != "" {
				out.Texts = append(out.Texts, t)
			}
		case "thinking":
			if t := ObjectString(fields, "thinking"); t != "" {
				out.Thinkings = append(out.Thinkings, t)
			} else if t := ObjectString(fields, "text"); t != "" {
				out.Thinkings = append(out.Thinkings, t)
			}
		case "tool_use":
			out.ToolUses = append(out.ToolUses, AnthropicToolUse{
				ID:    ObjectString(fields, "id"),
				Name:  ObjectString(fields, "name"),
				Input: fields["input"],
			})
		case "tool_result":
			out.ToolResults = append(out.ToolResults, AnthropicToolResult{
				ToolUseID: ObjectString(fields, "tool_use_id"),
				IsError:   RawBool(fields["is_error"]),
				Text:      ExtractContentText(fields["content"]),
			})
		}
	}
	return out
}

// ExtractContentText extracts readable text from either a JSON string or an
// array of `{type:"text", text:"..."}` / `{type:"content", content:{text:"..."}}`
// content blocks. Unknown shapes return "".
func ExtractContentText(raw json.RawMessage) string {
	if s, ok := RawString(raw); ok {
		return s
	}
	if arr, ok := RawArray(raw); ok {
		var parts []string
		for _, item := range arr {
			if s, ok := RawString(item); ok {
				if t := agent.TrimJavaScriptSpace(s); t != "" {
					parts = append(parts, t)
				}
				continue
			}
			obj, ok := RawObject(item)
			if !ok {
				continue
			}
			switch ObjectString(obj, "type") {
			case "text", "output_text", "input_text", "":
				if t := ObjectString(obj, "text"); t != "" {
					parts = append(parts, t)
				} else if t := ObjectString(obj, "content"); t != "" {
					parts = append(parts, t)
				}
			case "content":
				if nested, ok := RawObject(obj["content"]); ok {
					if t := ObjectString(nested, "text"); t != "" {
						parts = append(parts, t)
					}
				}
			case "diff":
				diff := JoinSearchLines(
					ObjectString(obj, "path"),
					ObjectString(obj, "oldText"),
					ObjectString(obj, "newText"),
				)
				if diff != "" {
					parts = append(parts, diff)
				}
			}
		}
		return JoinParagraphs(parts)
	}
	if obj, ok := RawObject(raw); ok {
		if t := ObjectString(obj, "text"); t != "" {
			return t
		}
		if t := ObjectString(obj, "output"); t != "" {
			return t
		}
		if t := ObjectString(obj, "stdout"); t != "" {
			return JoinSearchLines(t, ObjectString(obj, "stderr"))
		}
		if t := ObjectString(obj, "stderr"); t != "" {
			return t
		}
		if t := ObjectString(obj, "error"); t != "" {
			return t
		}
		if t := ObjectString(obj, "content"); t != "" {
			return t
		}
		if nested, ok := obj["content"]; ok {
			return ExtractContentText(nested)
		}
	}
	return ""
}

// ToolCallSummary builds a compact, deterministic searchable summary from a
// tool's name/title and well-known structured input fields (command, path,
// query, pattern, url, prompt, description, diff content).
func ToolCallSummary(name string, input json.RawMessage) string {
	var fragments []string
	if t := agent.TrimJavaScriptSpace(name); t != "" {
		fragments = append(fragments, t)
	}
	if s, ok := RawString(input); ok {
		if t := agent.TrimJavaScriptSpace(s); t != "" {
			fragments = append(fragments, t)
		}
		return strings.Join(fragments, "\n")
	}
	obj, ok := RawObject(input)
	if !ok {
		return strings.Join(fragments, "\n")
	}
	keys := []string{
		"command", "cmd",
		"pattern", "query", "glob",
		"file_path", "filePath", "path", "target_file", "old_path", "new_path",
		"url", "uri",
		"description", "title", "prompt", "message", "plan",
		"old_string", "new_string", "oldText", "newText", "content",
	}
	for _, k := range keys {
		if v := ObjectString(obj, k); v != "" {
			fragments = append(fragments, v)
		}
	}
	return JoinSearchLines(fragments...)
}

// JoinSearchLines trims and joins non-empty fragments with newlines.
func JoinSearchLines(values ...string) string {
	var out []string
	for _, v := range values {
		if t := agent.TrimJavaScriptSpace(v); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}
