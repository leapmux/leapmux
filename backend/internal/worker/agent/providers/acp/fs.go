package acp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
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
		content, err := fsReadTextFile(p.Path, p.Line, p.Limit)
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
func fsReadTextFile(path string, line, limit *uint32) (string, error) {
	if path == "" {
		return "", errFSPathRequired
	}
	file, _, err := regularfile.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	return selectLines(file, line, limit)
}

// linePastEndError reports a read that starts behind the last line of a file.
type linePastEndError struct{ line, count uint32 }

func (e *linePastEndError) Error() string {
	return fmt.Sprintf("line %d is past the end of the file, which has %d lines", e.line, e.count)
}

// selectLines preserves line endings. Discard skipped lines in chunks, so
// even one very long line before the requested range needs no extra storage.
func selectLines(source io.Reader, line, limit *uint32) (string, error) {
	reader := bufio.NewReader(source)
	first := uint32(1)
	if line != nil {
		first = max(first, *line)
	}
	for n := uint32(1); n < first; n++ {
		for {
			_, err := reader.ReadSlice('\n')
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err == nil {
				_, err = reader.Peek(1)
			}
			if errors.Is(err, io.EOF) {
				return "", &linePastEndError{line: first, count: n}
			}
			if err != nil {
				return "", err
			}
			break
		}
	}
	// The agent can write the text back, so a longer text is an error and never a shortened text.
	maximum := agent.LiveMaxMessageSize()
	reader = bufio.NewReader(io.LimitReader(reader, int64(maximum)+1))
	var content strings.Builder
	for n := uint32(0); limit == nil || n < *limit; n++ {
		text, err := reader.ReadString('\n')
		content.WriteString(text)
		if content.Len() > maximum {
			return "", fmt.Errorf("the requested text is longer than %d bytes; read it in parts with line and limit", maximum)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return content.String(), nil
}

// fsWriteTextFile replaces the file's text.
func fsWriteTextFile(path, content string) error {
	if path == "" {
		return errFSPathRequired
	}
	return regularfile.Write(path, []byte(content), 0o644)
}
