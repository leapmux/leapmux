package droid

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/google/uuid"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// Droid writes a child session to its own JSONL file while it runs. The
// stream JSON-RPC process only announces the child on the parent's stream.
// This reader follows that exact child's native file and writes its blocks to
// the child sink in file order.
const (
	droidArchivePollInterval = 250 * time.Millisecond
	droidArchiveReadLimit    = 1 << 20
	droidArchiveLineLimit    = 16 << 20
)

// droidArchivePosition holds a validated pre-send archive offset so a resumed
// tail skips earlier turns without replaying them.
type droidArchivePosition struct {
	offset     int64
	headerSeen bool
	fileInfo   os.FileInfo
}

type droidChildTail struct {
	agent     *Agent
	sessionID string
	dataRoot  string
	workDir   string
	clock     quartz.Clock
	ready     <-chan struct{}

	mu           sync.Mutex
	offset       int64
	partial      []byte
	skipping     bool
	headerSeen   bool
	fileInfo     os.FileInfo
	finished     bool
	invalid      bool
	pendingTurns int

	stopOnce sync.Once
	done     chan struct{}
	stopped  chan struct{}
}

func newDroidChildTail(a *Agent, sessionID, dataRoot string, initial *droidArchivePosition, ready <-chan struct{}) *droidChildTail {
	clock := a.clock
	if clock == nil {
		clock = quartz.NewReal()
	}
	tail := &droidChildTail{
		agent: a, sessionID: sessionID, dataRoot: dataRoot,
		workDir: a.workingDir, clock: clock, ready: ready,
		done: make(chan struct{}), stopped: make(chan struct{}),
	}
	if initial != nil && initial.headerSeen {
		tail.offset = initial.offset
		tail.headerSeen = true
		tail.fileInfo = initial.fileInfo
	}
	return tail
}

// withValidatedDroidArchive opens one child archive file confined to dataRoot
// after verifying that every path component is a regular directory or file and
// that the opened file descriptor matches the Lstat identity.
// When skipIfUnchanged returns true for the Lstat FileInfo, the file is not opened.
func withValidatedDroidArchive(dataRoot, workDir, sessionID string, skipIfUnchanged func(os.FileInfo) bool, fn func(file *os.File, opened os.FileInfo) error) (err error) {
	root, err := os.OpenRoot(dataRoot)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := root.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	project := filepath.Join(droidSessionsDirName, droidSanitizeCwd(workDir))
	for _, dir := range []string{droidSessionsDirName, project} {
		info, statErr := root.Lstat(dir)
		if statErr != nil {
			return statErr
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("droid child archive directory is not a regular directory: %s", dir)
		}
	}
	fileName := filepath.Join(project, sessionID+droidSessionSuffix)
	pathInfo, err := root.Lstat(fileName)
	if err != nil {
		return err
	}
	if !pathInfo.Mode().IsRegular() {
		return errors.New("droid child archive is not a regular file")
	}
	if skipIfUnchanged != nil && skipIfUnchanged(pathInfo) {
		return nil
	}
	file, err := root.Open(fileName)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil && closeErr != nil {
			err = closeErr
		}
	}()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(pathInfo, opened) {
		return errors.New("droid child archive file changed identity")
	}
	return fn(file, opened)
}

// probeChildArchiveEnd verifies the child archive header through a root
// confined to the Factory data directory and returns the current EOF offset.
// A missing directory or file returns (nil, nil) so a brand-new archive starts
// cleanly at offset 0.
func (a *Agent) probeChildArchiveEnd(sessionID string) (*droidArchivePosition, error) {
	if !filepath.IsAbs(a.workingDir) || !validDroidSessionID(sessionID) {
		return nil, errors.New("droid child archive path is not valid")
	}
	dataRoot := droidDataRoot(agent.StoredSessionQuery{HomeDir: a.homeDir})
	if dataRoot == "" {
		return nil, errors.New("droid data root is unavailable")
	}
	var pos *droidArchivePosition
	err := withValidatedDroidArchive(dataRoot, a.workingDir, sessionID, nil, func(file *os.File, opened os.FileInfo) error {
		if opened.Size() == 0 {
			return nil
		}
		reader := bufio.NewReaderSize(io.LimitReader(file, droidArchiveLineLimit+1), 4096)
		firstLine, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		if !bytes.HasSuffix(firstLine, []byte{'\n'}) {
			if len(firstLine) > droidArchiveLineLimit {
				return errors.New("droid child archive header exceeds limit")
			}
			return nil
		}
		var record droidArchiveRecord
		if err := json.Unmarshal(bytes.TrimSpace(firstLine), &record); err != nil {
			return fmt.Errorf("droid child archive header unreadable: %w", err)
		}
		if record.Type != droidSessionStartType || record.ID != sessionID || !sessionstore.SameDir(record.Cwd, a.workingDir) {
			return errors.New("droid child archive identity mismatch")
		}
		pos = &droidArchivePosition{
			offset:     opened.Size(),
			headerSeen: true,
			fileInfo:   opened,
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return pos, nil
}

// startChildTail starts one reader for a native child that the registry linked.
func (a *Agent) startChildTail(sessionID string) {
	a.ensureChildTail(sessionID, false, nil, nil)
}

// pollChildTail flushes any complete records already written to the initial
// background child archive before a bound child process starts a follow-up turn.
func (a *Agent) pollChildTail(sessionID string) {
	a.tailMu.Lock()
	tail := a.childTails[sessionID]
	a.tailMu.Unlock()
	if tail != nil {
		tail.poll()
	}
}

// stopChildTail flushes any pre-bind records from the initial archive tail and
// stops the tail so a bound child process owns every subsequent turn exclusively.
func (a *Agent) stopChildTail(sessionID string) {
	a.tailMu.Lock()
	tail := a.childTails[sessionID]
	a.tailMu.Unlock()
	if tail == nil {
		return
	}
	tail.poll()
	tail.mu.Lock()
	tail.finished = true
	tail.mu.Unlock()
	tail.stop()
}

// probeResumeSpawnArchive captures the child archive EOF outside dispatchMu
// when Task({resume}) arrives so Job 2 output flushed before
// child_session_available is not skipped.
func (a *Agent) probeResumeSpawnArchive(spawnKey, sessionID string) {
	a.tailMu.Lock()
	hasTail := a.childTails[sessionID] != nil
	a.tailMu.Unlock()
	if hasTail {
		return
	}
	pos, err := a.probeChildArchiveEnd(sessionID)
	if err != nil {
		return
	}
	a.dispatchMu.Lock()
	if spawn, exists := a.childSpawns[spawnKey]; exists && spawn.resume == sessionID && !spawn.archiveProbed {
		spawn.archivePos = pos
		spawn.archiveProbed = true
		a.childSpawns[spawnKey] = spawn
	}
	a.dispatchMu.Unlock()
}

// resumeChildTailFromEOF resumes tailing a child session after a Task({resume})
// announcement, starting at the pre-probed or current EOF if no previous tail
// exists in memory. It revives the registry row and arms the child turn only
// when a tail is active.
func (a *Agent) resumeChildTailFromEOF(sessionID string, preProbed *droidArchivePosition, probed bool) bool {
	a.tailMu.Lock()
	hasTail := a.childTails[sessionID] != nil
	a.tailMu.Unlock()
	var initial *droidArchivePosition
	if !hasTail {
		if probed {
			initial = preProbed
		} else {
			pos, err := a.probeChildArchiveEnd(sessionID)
			if err == nil {
				initial = pos
			} else {
				slog.Warn("droid: probe resumed child archive end failed; tailing from start", "session_id", sessionID, "error", err)
			}
		}
	}
	ready := make(chan struct{})
	if !a.ensureChildTail(sessionID, true, initial, ready) {
		return false
	}
	if err := a.sink.ReviveBackgroundTask(sessionID); err != nil {
		providerkit.LogRegistryRefusal("droid", "revive resumed child", err)
		close(ready)
		return false
	}
	a.dispatchMu.Lock()
	if state := a.outputStates[sessionID]; state != nil {
		state.ended = false
	}
	a.dispatchMu.Unlock()
	a.armChildTurn(sessionID)
	close(ready)
	return true
}

func (a *Agent) ensureChildTail(sessionID string, continuation bool, initial *droidArchivePosition, ready <-chan struct{}) bool {
	if a.beforeChildTailStart != nil {
		a.beforeChildTailStart()
	}
	if !filepath.IsAbs(a.workingDir) || !validDroidSessionID(sessionID) {
		return false
	}
	dataRoot := droidDataRoot(agent.StoredSessionQuery{HomeDir: a.homeDir})
	if dataRoot == "" {
		return false
	}
	a.tailMu.Lock()
	if a.tailClosing {
		a.tailMu.Unlock()
		return false
	}
	if a.childTails == nil {
		a.childTails = make(map[string]*droidChildTail)
	}
	old := a.childTails[sessionID]
	if old != nil {
		if a.beforeChildTailStateRead != nil {
			a.beforeChildTailStateRead()
		}
		old.mu.Lock()
		if old.invalid {
			old.mu.Unlock()
			a.tailMu.Unlock()
			return false
		}
		if !old.finished {
			if continuation {
				old.pendingTurns++
			}
			old.mu.Unlock()
			a.tailMu.Unlock()
			return true
		}
	}
	tail := newDroidChildTail(a, sessionID, dataRoot, initial, ready)
	if old != nil {
		tail.offset = old.offset
		tail.headerSeen = old.headerSeen
		tail.fileInfo = old.fileInfo
		old.mu.Unlock()
	}
	a.childTails[sessionID] = tail
	if a.beforeChildTailRun != nil {
		a.beforeChildTailRun()
	}
	tail.start()
	a.tailMu.Unlock()
	return true
}

// markChildTailsClosing prevents a deferred notification from starting a tail
// after Stop starts.
func (a *Agent) markChildTailsClosing() {
	a.tailMu.Lock()
	a.tailClosing = true
	a.tailMu.Unlock()
}

func (a *Agent) stopChildTails() {
	a.tailMu.Lock()
	a.tailClosing = true
	tails := make([]*droidChildTail, 0, len(a.childTails))
	for _, tail := range a.childTails {
		tails = append(tails, tail)
	}
	a.tailMu.Unlock()
	for _, tail := range tails {
		tail.stop()
	}
}

func (t *droidChildTail) start() {
	ticker := t.clock.NewTicker(droidArchivePollInterval, "droid", "child-transcript")
	go func() {
		defer close(t.stopped)
		defer ticker.Stop()
		if t.ready != nil {
			select {
			case <-t.ready:
			case <-t.done:
				return
			case <-t.agent.Context().Done():
				return
			}
		}
		t.poll()
		for !t.isDone() {
			select {
			case <-t.done:
				return
			case <-t.agent.Context().Done():
				return
			case <-ticker.C:
				t.poll()
			}
		}
		if t.isInvalid() {
			t.closeInvalidChild()
		}
	}()
}

func (t *droidChildTail) stop() {
	t.stopOnce.Do(func() { close(t.done) })
	<-t.stopped
}

// finish marks the tail finished when no continuation turn is pending and stops
// its poll loop so settled children do not leak a 250ms ticker.
func (t *droidChildTail) finish() {
	t.mu.Lock()
	if t.pendingTurns > 0 {
		t.mu.Unlock()
		return
	}
	t.finished = true
	t.mu.Unlock()
	t.stop()
}

func (t *droidChildTail) isDone() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.finished || t.invalid
}

func (t *droidChildTail) isInvalid() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.invalid
}

// closeInvalidChild closes any still-open registry row when the archive reader
// aborts on an invalid file. Runs outside t.mu to preserve lock order.
func (t *droidChildTail) closeInvalidChild() {
	t.agent.dispatchMu.Lock()
	defer t.agent.dispatchMu.Unlock()
	_, status, exists, err := t.agent.sink.LookupBackgroundTask(t.sessionID)
	if err != nil || !exists || status.IsFinished() {
		return
	}
	t.agent.closeChildSession(t.sessionID, bgtask.StatusEndedWithUnknownOutcome)
}

// poll reads complete lines through a path confined to the Factory data root.
func (t *droidChildTail) poll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished || t.invalid {
		return
	}
	for {
		chunk, err := t.read()
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("droid: child archive read failed", "session_id", t.sessionID, "error", err)
				t.invalid = true
			}
			return
		}
		if len(chunk) == 0 {
			return
		}
		consumed := t.consume(chunk)
		t.offset += int64(consumed)
		if t.finished || t.invalid || len(chunk) < droidArchiveReadLimit {
			return
		}
	}
}

func validDroidSessionID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.String() == value
}

// read rejects symlink escapes and file replacement before it reads new bytes.
func (t *droidChildTail) read() ([]byte, error) {
	var data []byte
	skipUnchanged := func(pathInfo os.FileInfo) bool {
		return t.fileInfo != nil && os.SameFile(t.fileInfo, pathInfo) && pathInfo.Size() == t.offset
	}
	err := withValidatedDroidArchive(t.dataRoot, t.workDir, t.sessionID, skipUnchanged, func(file *os.File, opened os.FileInfo) error {
		if t.fileInfo != nil && !os.SameFile(t.fileInfo, opened) {
			return errors.New("droid child archive file changed identity")
		}
		if opened.Size() < t.offset {
			return errors.New("droid child archive was truncated")
		}
		if t.fileInfo == nil {
			t.fileInfo = opened
		}
		if _, err := file.Seek(t.offset, io.SeekStart); err != nil {
			return err
		}
		var readErr error
		data, readErr = io.ReadAll(io.LimitReader(file, droidArchiveReadLimit))
		return readErr
	})
	return data, err
}

func (t *droidChildTail) consume(chunk []byte) int {
	readBytes := len(chunk)
	for len(chunk) > 0 && !t.invalid && !t.finished {
		newline := bytes.IndexByte(chunk, '\n')
		if newline < 0 {
			if !t.skipping {
				t.partial = append(t.partial, chunk...)
				if len(t.partial) > droidArchiveLineLimit {
					t.partial = nil
					t.skipping = true
				}
			}
			return readBytes
		}
		line := chunk[:newline]
		chunk = chunk[newline+1:]
		if t.skipping {
			t.skipping = false
			continue
		}
		if len(t.partial)+len(line) > droidArchiveLineLimit {
			t.partial = nil
			slog.Warn("droid: child archive line exceeds limit", "session_id", t.sessionID)
			continue
		}
		if len(t.partial) > 0 {
			line = append(t.partial, line...)
			t.partial = nil
		}
		t.feed(bytes.TrimSpace(line))
	}
	return readBytes - len(chunk)
}

type droidArchiveRecord struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Cwd     string `json:"cwd"`
	Reason  string `json:"reason"`
	Message struct {
		Role    string            `json:"role"`
		Content []json.RawMessage `json:"content"`
	} `json:"message"`
}

func (t *droidChildTail) feed(line []byte) {
	if len(line) == 0 {
		return
	}
	var record droidArchiveRecord
	if err := json.Unmarshal(line, &record); err != nil {
		if !t.headerSeen {
			t.invalid = true
		}
		slog.Warn("droid: child archive record unreadable", "session_id", t.sessionID, "error", err)
		return
	}
	if !t.headerSeen {
		if record.Type != droidSessionStartType || record.ID != t.sessionID || !sessionstore.SameDir(record.Cwd, t.workDir) {
			t.invalid = true
			slog.Warn("droid: child archive identity mismatch", "session_id", t.sessionID)
			return
		}
		t.headerSeen = true
		return
	}
	switch record.Type {
	case "message":
		t.projectMessage(record)
	case "agent_turn_outcome":
		pendingContinuation := t.pendingTurns > 0
		if pendingContinuation {
			t.pendingTurns--
		}
		// A bound child process owns every follow-up turn directly over its
		// stream, so the archive reader ends unless a resumed Task turn is pending.
		t.projectTurnEnd(record.Reason, pendingContinuation || t.agent.childHasActiveBoundConnection(t.sessionID))
		t.finished = !pendingContinuation
	}
}

func (t *droidChildTail) projectMessage(record droidArchiveRecord) {
	if strings.HasPrefix(record.ID, "context-") {
		return
	}
	for index, raw := range record.Message.Content {
		var block struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(raw, &block); err != nil {
			slog.Warn("droid: child archive block unreadable", "session_id", t.sessionID, "error", err)
			continue
		}
		t.agent.dispatchMu.Lock()
		target, ok := t.agent.outputTargetFor(t.sessionID)
		if ok {
			switch {
			case record.Message.Role == "assistant" && block.Type == "text" && block.Text != "":
				t.persistAssembled(target, record.ID, index, agent.AssembledMessageKindText, block.Text)
			case record.Message.Role == "assistant" && block.Type == "thinking" && block.Thinking != "":
				t.persistAssembled(target, record.ID, index, agent.AssembledMessageKindReasoning, block.Thinking)
			case record.Message.Role == "assistant" && block.Type == "tool_use" && block.ID != "":
				t.projectToolCall(target, block.ID, block.Name, block.Input)
			case record.Message.Role == "user" && block.Type == "tool_result" && block.ToolUseID != "":
				t.projectToolResult(target, block.ToolUseID, block.Content, block.IsError)
			}
		}
		t.agent.dispatchMu.Unlock()
	}
}

func (t *droidChildTail) persistAssembled(target droidOutputTarget, messageID string, index int, kind agent.AssembledMessageKind, text string) {
	content, err := agent.MarshalAssembledMessage(kind, text, agent.MessageCompletionComplete)
	if err != nil {
		slog.Warn("droid: child archive text unreadable", "session_id", t.sessionID, "error", err)
		return
	}
	spanID := fmt.Sprintf("droid-msg-%s-%d", messageID, index)
	var key string
	if messageID != "" {
		key = droidMessageWriteKey(messageID, index)
	}
	t.agent.enqueueOutput(target, agent.MessageContent{Original: content, IdempotencyKey: key}, agent.SpanInfo{SpanID: spanID}, droidOutputMessage)
}

func (t *droidChildTail) projectToolCall(target droidOutputTarget, id, name string, input json.RawMessage) {
	payload, err := json.Marshal(struct {
		Type    string       `json:"type"`
		ToolUse droidToolUse `json:"toolUse"`
	}{Type: "tool_call", ToolUse: droidToolUse{ID: id, Name: name, Input: input}})
	if err == nil {
		_, _ = t.agent.onToolCall(payload, target)
		// An archive block is committed. Store it before the next block in this message.
		t.agent.flushPendingToolCall(target, id)
	}
}

func (t *droidChildTail) projectToolResult(target droidOutputTarget, toolUseID string, content json.RawMessage, isError bool) {
	payload, err := json.Marshal(struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"toolUseId"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"isError"`
	}{Type: "tool_result", ToolUseID: toolUseID, Content: content, IsError: isError})
	if err == nil {
		t.agent.onToolResult(payload, target)
	}
}

func (t *droidChildTail) projectTurnEnd(reason string, continuation bool) {
	payload, err := json.Marshal(struct {
		Type   string `json:"type"`
		Reason string `json:"reason"`
	}{Type: "agent_turn_completed", Reason: reason})
	if err != nil {
		return
	}
	t.agent.dispatchMu.Lock()
	defer t.agent.dispatchMu.Unlock()
	target, ok := t.agent.outputTargetFor(t.sessionID)
	if !ok {
		return
	}
	_, status, exists, err := t.agent.sink.LookupBackgroundTask(t.sessionID)
	if err != nil || (exists && status.IsFinished()) {
		return
	}
	if continuation {
		completion, _ := droidTurnCompletion(reason)
		t.agent.persistTurnEnd(payload, target, completion)
	} else {
		t.agent.onAgentTurnCompleted(payload, target)
	}
}
