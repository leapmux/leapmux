package qoder

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ScanUsageHistory incrementally scans Qoder's native JSONL transcripts at
// `<config>/projects/*/*.jsonl`.
func (qoderProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	_ func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	configDir := qoderConfigDir(q.StoredSessionQuery())
	if configDir == "" {
		return agent.UsageScanResult{}, nil
	}
	projectsDir := filepath.Join(configDir, qoderProjectsDirName)
	projectEntries, err := os.ReadDir(projectsDir)
	if errors.Is(err, os.ErrNotExist) {
		return agent.UsageScanResult{}, nil
	}
	if err != nil {
		return agent.UsageScanResult{}, err
	}

	var result agent.UsageScanResult
	for _, projectEntry := range projectEntries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !projectEntry.IsDir() {
			continue
		}
		projectPath := filepath.Join(projectsDir, projectEntry.Name())
		files, err := os.ReadDir(projectPath)
		if err != nil {
			continue
		}
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if !isQoderTranscript(file) {
				continue
			}
			filePath := filepath.Join(projectPath, file.Name())
			cursor, changed, err := scanQoderTranscriptFile(ctx, filePath, q.Cursors[filePath], emit)
			if err != nil {
				if changed {
					result.UpdatedCursors = append(result.UpdatedCursors, cursor)
				}
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return result, err
				}
				var emitErr qoderScanEmitError
				if errors.As(err, &emitErr) {
					return result, emitErr.err
				}
				continue
			}
			if changed {
				result.UpdatedCursors = append(result.UpdatedCursors, cursor)
			}
		}
	}
	return result, nil
}

type qoderScanLine struct {
	Type            string          `json:"type"`
	SessionIDCamel  string          `json:"sessionId"`
	SessionIDSnake  string          `json:"session_id"`
	UUID            string          `json:"uuid"`
	RequestIDCamel  string          `json:"requestId"`
	RequestIDSnake  string          `json:"request_id"`
	Cwd             string          `json:"cwd"`
	Timestamp       json.RawMessage `json:"timestamp"`
	IsSidechain     bool            `json:"isSidechain"`
	ParentToolUseID string          `json:"parent_tool_use_id"`
	ParentToolCamel string          `json:"parentToolUseId"`
	ParentSessionID string          `json:"parentSessionId"`
	SubagentType    string          `json:"subagentType"`
	DurationMS      int64           `json:"duration_ms"`
	Message         *struct {
		ID    string           `json:"id"`
		Role  string           `json:"role"`
		Model string           `json:"model"`
		Usage *qoderTokenUsage `json:"usage"`
	} `json:"message"`
}

func scanQoderTranscriptFile(
	ctx context.Context,
	path string,
	prev agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (agent.UsageScanCursor, bool, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return agent.UsageScanCursor{}, false, err
	}
	size := info.Size()
	mtimeNS := info.ModTime().UnixNano()
	if prev.SourcePath == path && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash != "" {
		return prev, false, nil
	}
	guardHash, err := providerkit.FileGuardHash(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	if prev.SourcePath == path && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash == guardHash {
		return prev, false, nil
	}

	startOffset := int64(0)
	if prev.SourcePath == path && prev.GuardHash != "" && prev.ByteOffset > 0 && prev.ByteOffset <= size {
		if providerkit.FileGuardMatches(path, prev.ByteOffset, prev.GuardHash, guardHash) {
			startOffset = prev.ByteOffset
		}
	}

	f, _, err := regularfile.Open(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	defer func() { _ = f.Close() }()

	fallbackSessionID := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	fallbackCwd := ""
	if startOffset > 0 {
		fallbackCwd = peekQoderCwd(f)
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return agent.UsageScanCursor{}, false, err
		}
	}

	cursorHashForOffset := func(off int64) string {
		if off < size {
			if h, hErr := providerkit.FileGuardHashPrefix(path, off); hErr == nil {
				return h
			}
		}
		return guardHash
	}

	reader := bufio.NewReader(f)
	offset := startOffset
	modTime := info.ModTime().UTC()

	for {
		if err := ctx.Err(); err != nil {
			return agent.UsageScanCursor{
				SourcePath:  path,
				ByteOffset:  offset,
				FileMtimeNS: mtimeNS,
				GuardHash:   cursorHashForOffset(offset),
			}, offset != startOffset, err
		}
		lineStart := offset
		rawLine, readErr := reader.ReadBytes('\n')
		if len(rawLine) == 0 && readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return agent.UsageScanCursor{}, false, readErr
		}
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 {
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		var rec qoderScanLine
		if err := json.Unmarshal(trimmed, &rec); err != nil {
			// If at EOF without trailing newline, stop before this partial line so the next scan retries it.
			if errors.Is(readErr, io.EOF) && !bytes.HasSuffix(rawLine, []byte("\n")) {
				break
			}
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		if rec.Cwd != "" && fallbackCwd == "" {
			fallbackCwd = rec.Cwd
		}
		sessionID := cmp.Or(strings.TrimSpace(rec.SessionIDCamel), strings.TrimSpace(rec.SessionIDSnake), fallbackSessionID)
		workingDir := cmp.Or(strings.TrimSpace(rec.Cwd), fallbackCwd)

		if err := emitQoderScannedLine(trimmed, rec, sessionID, workingDir, lineStart, modTime, emit); err != nil {
			return agent.UsageScanCursor{
				SourcePath:  path,
				ByteOffset:  offset,
				FileMtimeNS: mtimeNS,
				GuardHash:   cursorHashForOffset(offset),
			}, offset != startOffset, qoderScanEmitError{err: err}
		}

		offset += int64(len(rawLine))
		if errors.Is(readErr, io.EOF) {
			break
		}
	}

	return agent.UsageScanCursor{
		SourcePath:  path,
		ByteOffset:  offset,
		FileMtimeNS: mtimeNS,
		GuardHash:   cursorHashForOffset(offset),
	}, true, nil
}

type qoderScanEmitError struct {
	err error
}

func (e qoderScanEmitError) Error() string { return e.err.Error() }
func (e qoderScanEmitError) Unwrap() error { return e.err }

func emitQoderScannedLine(
	trimmed []byte,
	rec qoderScanLine,
	sessionID string,
	workingDir string,
	lineOffset int64,
	fallbackTime time.Time,
	emit func(agent.UsageRecord) error,
) error {
	// Record only `result` lines to match live capture in qoder/usage.go
	// (emitting both `assistant` and `result` lines double-counts every turn
	// and diverges from LEAPMUX_LIVE dedup keys).
	if rec.Type != "result" {
		return nil
	}
	var frame qoderResultUsageFrame
	if json.Unmarshal(trimmed, &frame) != nil {
		return nil
	}
	if frame.UUID == "" && frame.RequestIDSnake == "" && frame.RequestIDCamel == "" {
		frame.UUID = fmt.Sprintf("offset:%d", lineOffset)
	}
	parentSessionID := cmp.Or(strings.TrimSpace(rec.ParentSessionID), strings.TrimSpace(rec.ParentToolUseID), strings.TrimSpace(rec.ParentToolCamel))
	if parentSessionID == sessionID {
		parentSessionID = ""
	}
	subagentRole := strings.TrimSpace(rec.SubagentType)
	for _, usageRec := range qoderUsageRecordsFromResult(trimmed, frame, sessionID, parentSessionID, subagentRole, workingDir, fallbackTime) {
		if err := emit(usageRec); err != nil {
			return err
		}
	}
	return nil
}

func peekQoderCwd(f *os.File) string {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	reader := bufio.NewReader(f)
	for range 16 {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var header struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal(bytes.TrimSpace(line), &header) == nil && strings.TrimSpace(header.Cwd) != "" {
				return strings.TrimSpace(header.Cwd)
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}
