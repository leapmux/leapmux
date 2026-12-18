package devin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// The closing update of a tool call omits these parts of its result:
//
//   - The exit of a command, which an earlier update of the same call states.
//   - The text that the model reads, such as the lines of a file. The update states "3 lines".
//   - An image that the tool loaded. The update states "64x64".
//   - The file that holds a long command output.
//
// The session store holds the last three in the message that gives the model the result.

// devinTerminalExit is how one command ended. The tags are pinned to the contract.
type devinTerminalExit struct {
	ExitCode *int    `json:"exit_code"`
	Signal   *string `json:"signal"`
}

// terminalExits keeps the exit of each command until its row closes. Its lock is its own, because the output queue can
// store a row on another goroutine than the reader.
type terminalExits struct {
	mu     sync.Mutex
	byCall map[string]devinTerminalExit
}

func (e *terminalExits) record(toolCallID string, raw json.RawMessage) {
	var exit devinTerminalExit
	if json.Unmarshal(raw, &exit) != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.byCall == nil {
		e.byCall = make(map[string]devinTerminalExit)
	}
	e.byCall[toolCallID] = exit
}

func (e *terminalExits) read(toolCallID string) (devinTerminalExit, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	exit, found := e.byCall[toolCallID]
	return exit, found
}

func (e *terminalExits) forget(toolCallID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.byCall, toolCallID)
}

func (e *terminalExits) reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.byCall = nil
}

// devinStoredResult is the part of a stored result that a row keeps. The tags are pinned to the contract.
type devinStoredResult struct {
	Content string             `json:"content,omitempty"`
	Images  []devinStoredImage `json:"images,omitempty"`
}

type devinStoredImage struct {
	Data     string `json:"base64_data"`
	MimeType string `json:"mime_type"`
}

// devinOutputFilePath is the pointer to the file that holds the complete output of a command.
type devinOutputFilePath struct {
	SessionID  string `json:"sessionId"`
	ToolCallID string `json:"toolCallId"`
	Path       string `json:"path"`
}

// devinStoredBodyTools lists the tools whose update states a summary in place of the text that the model reads.
var devinStoredBodyTools = map[string]bool{
	"read":              true,
	"view_image":        true,
	"notebook_read":     true,
	"grep":              true,
	"find_file_by_name": true,
	"get_output":        true,
	"web_search":        true,
	"webfetch":          true,
	"skill":             true,
}

// devinExecTool runs a shell command.
const devinExecTool = "exec"

// devinOmittedOutputMarker is in the output of a command that LeapMux shows only in part, because Devin left lines out.
const devinOmittedOutputMarker = " lines omitted ..."

// devinOutputFilePattern reads the path of the complete output from the text that the model reads.
var devinOutputFilePattern = regexp.MustCompile(`^Output from command in shell [0-9a-zA-Z]+\. The full terminal output is being written live to (.+?); read or grep it `)

// devinStoreRecentMessages is how many of the newest messages of a session one read examines. Devin stores a result a few
// milliseconds after the update that closes the call, so the result is among the newest messages. The messages of a long
// session hold megabytes, and a read of all of them for each call would delay the row.
const devinStoreRecentMessages = 256

// Interim polls examine recent messages. The final pass uses LIMIT -1
// because a delayed tool result may have left that window.
const devinStoredResultsSQL = `
SELECT json_extract(chat_message, '$.tool_call_id'),
       COALESCE(json_extract(chat_message, '$.content'), ''),
       COALESCE(json_extract(chat_message, '$.images'), '[]')
FROM (SELECT row_id, chat_message FROM message_nodes WHERE session_id = ? ORDER BY row_id DESC LIMIT ?)
WHERE json_valid(chat_message) AND json_extract(chat_message, '$.role') = 'tool'
  AND json_extract(chat_message, '$.tool_call_id') IN (SELECT value FROM json_each(?))
ORDER BY row_id DESC`

// storeReader reads the session store for one agent.
type storeReader struct {
	// path is the path of the database, or "" when it is unknown.
	path func() string
	// sessionID returns the session of the main agent. The store keeps the messages of a subagent in that session.
	sessionID func() string
	exits     *terminalExits
}

// readResults returns the stored result of each wanted call. A call whose result is not stored yet is absent.
func (r storeReader) readResults(ctx context.Context, sessionID string, wanted map[string]bool, final bool) (results map[string]devinStoredResult, err error) {
	if len(wanted) == 0 || sessionID == "" {
		return nil, nil
	}
	db, err := sessionstore.OpenDB(ctx, r.path())
	if errors.Is(err, sessionstore.ErrAbsent) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	ids, err := json.Marshal(slices.Collect(maps.Keys(wanted)))
	if err != nil {
		return nil, err
	}
	limit := devinStoreRecentMessages
	if final {
		limit = -1
	}
	rows, err := db.QueryContext(ctx, devinStoredResultsSQL, sessionID, limit, string(ids))
	if err != nil {
		return nil, fmt.Errorf("query the stored results of Devin: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	results = make(map[string]devinStoredResult, len(wanted))
	for rows.Next() && len(results) < len(wanted) {
		var toolCallID *string
		var content, images string
		if err := rows.Scan(&toolCallID, &content, &images); err != nil || toolCallID == nil || !wanted[*toolCallID] {
			continue
		}
		if _, newer := results[*toolCallID]; newer {
			continue
		}
		result := devinStoredResult{Content: content}
		if json.Unmarshal([]byte(images), &result.Images) != nil {
			result.Images = nil
		}
		results[*toolCallID] = result
	}
	return results, rows.Err()
}

// devinOutputFile returns the file of the complete output that a stored result states, or "".
func devinOutputFile(content string) string {
	match := devinOutputFilePattern.FindStringSubmatch(content)
	if match == nil || !filepath.IsAbs(match[1]) || filepath.Clean(match[1]) != match[1] || strings.ContainsRune(match[1], 0) {
		return ""
	}
	return match[1]
}

// devinClosingCall is the part of a closing update that decides what its row lacks.
type devinClosingCall struct {
	SessionUpdate string `json:"sessionUpdate"`
	ToolCallID    string `json:"toolCallId"`
	Status        string `json:"status"`
	Meta          struct {
		Tool string `json:"cognition.ai/inferenceToolName"`
	} `json:"_meta"`
}

func readDevinClosingCall(original []byte) (devinClosingCall, bool) {
	var call devinClosingCall
	if json.Unmarshal(original, &call) != nil || call.SessionUpdate != contracts.ACPUpdateToolCallUpdate || call.ToolCallID == "" {
		return devinClosingCall{}, false
	}
	return call, acp.StatusIsFinal(call.Status)
}

// supplementFor starts the supplement of one row with the identity of its update.
func supplementFor(original []byte) (acp.ToolSupplement, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(original, &fields); err != nil {
		return nil, err
	}
	return acp.NewToolSupplement(fields), nil
}

// encodeResult builds the supplement of one row from its stored result. It returns nil when the result adds nothing to the
// row, or when the row would exceed the size of one message.
func encodeResult(call devinClosingCall, original []byte, sessionID string, result devinStoredResult) ([]byte, error) {
	supplement, err := supplementFor(original)
	if err != nil {
		return nil, err
	}
	if call.Meta.Tool == devinExecTool {
		path := devinOutputFile(result.Content)
		if path == "" {
			return nil, nil
		}
		encoded, err := json.Marshal(devinOutputFilePath{SessionID: sessionID, ToolCallID: call.ToolCallID, Path: path})
		if err != nil {
			return nil, err
		}
		supplement[contracts.DevinSupplementOutputFilePath] = encoded
	} else {
		if result.Content == "" && len(result.Images) == 0 {
			return nil, nil
		}
		if err := supplement.SetRawOutput(result); err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(supplement)
	if err != nil {
		return nil, err
	}
	// The envelope of a row needs some bytes of its own beside the two contents.
	if len(encoded)+len(original)+1024 > agent.LiveMaxMessageSize() {
		return nil, nil
	}
	return encoded, nil
}
