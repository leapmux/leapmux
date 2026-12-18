package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The ACP host supplies fs/read_text_file and fs/write_text_file.
// The agent edits the files that the host reads. LeapMux has no editor buffers,
// so these handlers read and write the working tree directly.
// The same agent can run arbitrary commands through terminal/create.
// A provider whose agent must use its own filesystem withholds the capability
// (Hooks.DisableHostFileSystem).

type acpFSReadTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	// Line is the first line to read, counted from 1. Limit is the number of lines to read.
	Line  *uint32 `json:"line,omitempty"`
	Limit *uint32 `json:"limit,omitempty"`
}

type acpFSWriteTextFileParams struct {
	SessionID string `json:"sessionId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
}

// handleFSMethod dispatches an inbound ACP filesystem JSON-RPC request.
// Both methods detach their replies from the goroutine that drains stdout.
// A child that does not read stdin must not block that goroutine.
//
// An agent can open a filesystem tool call without rawInput and never revise it.
// The host request supplies the path and, for a write, the content.
// The supplement carries these arguments as a later input revision.
// The renderer can then display the file and its change.
func (b *Base) handleFSMethod(line *providerkit.ParsedLine) {
	if !line.HasID() {
		slog.Warn("acp fs method missing id", "agent_id", b.AgentID(), "method", line.Method)
		return
	}
	switch line.Method {
	case acpMethodFSReadTextFile:
		var p acpFSReadTextFileParams
		if err := json.Unmarshal(line.Params, &p); err != nil {
			b.SendErrorResponseDetached(line.ID, -32602, "invalid fs/read_text_file params: "+err.Error(), "fs error")
			return
		}
		content, err := fsReadTextFile(p.Path)
		if err == nil {
			content, err = selectLines(content, p.Line, p.Limit)
		}
		if err != nil {
			b.sendFSError(line, p.Path, err)
			return
		}
		b.noteFSRequestInput(map[string]any{"path": p.Path})
		b.SendResponseDetached(line.ID, map[string]interface{}{"content": content}, "fs reply")
	case acpMethodFSWriteTextFile:
		var p acpFSWriteTextFileParams
		if err := json.Unmarshal(line.Params, &p); err != nil {
			b.SendErrorResponseDetached(line.ID, -32602, "invalid fs/write_text_file params: "+err.Error(), "fs error")
			return
		}
		if err := fsWriteTextFile(p.Path, p.Content); err != nil {
			b.sendFSError(line, p.Path, err)
			return
		}
		b.noteFSRequestInput(map[string]any{"path": p.Path, "content": p.Content})
		b.SendResponseDetached(line.ID, map[string]interface{}{}, "fs reply")
	}
}

// sendFSError preserves the standard ACP error that the native filesystem service recognizes.
func (b *Base) sendFSError(line *providerkit.ParsedLine, path string, err error) {
	code, message := -32603, line.Method+": "+err.Error()
	var pastEnd *linePastEndError
	switch {
	case errors.As(err, &pastEnd):
		code, message = -32602, "Invalid params: "+err.Error()
	case errors.Is(err, errFSPathRequired):
		code, message = -32602, "Invalid params: a path is required"
	case errors.Is(err, os.ErrNotExist):
		code, message = -32002, "Resource not found: "+path
	}
	b.SendErrorResponseDetached(line.ID, code, message, "fs error")
}

// noteFSRequestInput adds the filesystem arguments to the open tool call that lacks input.
func (b *Base) noteFSRequestInput(args map[string]any) {
	rawInput, err := json.Marshal(args)
	if err != nil {
		return
	}
	b.main().noteToolRequestFields(map[string]json.RawMessage{
		contracts.ACPSupplementRequestRawInput: rawInput,
	})
}

var errFSPathRequired = errors.New("a path is required")

// fsReadTextFile returns the file's text.
func fsReadTextFile(path string) (string, error) {
	if path == "" {
		return "", errFSPathRequired
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

// linePastEndError reports a read that starts behind the last line of a file.
type linePastEndError struct{ line, count int }

func (e *linePastEndError) Error() string {
	return fmt.Sprintf("line %d is past the end of the file, which has %d lines", e.line, e.count)
}

// selectLines returns limit lines of content from line on, with their line ends. A nil line reads from the start, and a
// nil limit reads to the end. A read behind the last line fails, because an empty answer would look like an empty file.
func selectLines(content string, line, limit *uint32) (string, error) {
	if line == nil && limit == nil {
		return content, nil
	}
	first := 1
	if line != nil && *line > 0 {
		first = int(*line)
	}
	rest := content
	for skipped := 1; skipped < first; skipped++ {
		_, after, found := strings.Cut(rest, "\n")
		if !found || after == "" {
			return "", &linePastEndError{line: first, count: skipped}
		}
		rest = after
	}
	if limit == nil {
		return rest, nil
	}
	end := 0
	for range *limit {
		next := strings.IndexByte(rest[end:], '\n')
		if next < 0 {
			return rest, nil
		}
		end += next + 1
	}
	return rest[:end], nil
}

// fsWriteTextFile replaces the file's text.
func fsWriteTextFile(path, content string) error {
	if path == "" {
		return errFSPathRequired
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
