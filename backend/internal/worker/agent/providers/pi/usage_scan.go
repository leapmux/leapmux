package pi

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

type piScanFile struct {
	path            string
	isSubagent      bool
	parentStem      string
	parentDir       string
	subagentDefault string
}

// ScanUsageHistory incrementally scans Pi's native JSONL transcripts under
// piSessionsRoot (`--<cwd>--/*.jsonl` and `*/tasks/*.jsonl`), deduplicating
// forked session branches by JSONL entry.id and tracking byte-offset +
// FileGuardHash cursors per file.
func (piProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	var result agent.UsageScanResult
	root := piSessionsRoot(q.StoredSessionQuery())
	if root == "" {
		return result, nil
	}
	files, err := collectPiScanFiles(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result, nil
		}
		return result, err
	}

	stemToSessionID := make(map[string]string)
	seenDedup := make(map[string]struct{})
	emittedAccounts := make(map[string]struct{})

	for _, f := range files {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		cursor, updated, sessionID, scanErr := scanPiTranscriptFile(
			ctx, f, q, stemToSessionID, seenDedup, emittedAccounts, emit, emitAccount,
		)
		if !f.isSubagent && sessionID != "" {
			stem := strings.TrimSuffix(filepath.Base(f.path), ".jsonl")
			stemToSessionID[filepath.Join(f.parentDir, stem)] = sessionID
		}
		if updated {
			result.UpdatedCursors = append(result.UpdatedCursors, cursor)
		}
		if scanErr != nil {
			return result, scanErr
		}
	}
	return result, nil
}

// collectPiScanFiles enumerates root transcripts first, then subagent task
// transcripts, both in deterministic path order so parent headers populate
// stemToSessionID before child tasks and earlier sessions precede forks.
func collectPiScanFiles(root string) ([]piScanFile, error) {
	topEntries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var rootFiles []piScanFile
	var taskFiles []piScanFile
	seenPaths := make(map[string]struct{})
	addRoot := func(f piScanFile) {
		if _, ok := seenPaths[f.path]; ok {
			return
		}
		seenPaths[f.path] = struct{}{}
		rootFiles = append(rootFiles, f)
	}
	addTask := func(f piScanFile) {
		if _, ok := seenPaths[f.path]; ok {
			return
		}
		seenPaths[f.path] = struct{}{}
		taskFiles = append(taskFiles, f)
	}

	collectDir := func(dir string) {
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return
		}
		for _, entry := range entries {
			if isPiTranscript(entry) {
				addRoot(piScanFile{
					path:      filepath.Join(dir, entry.Name()),
					parentDir: dir,
				})
				continue
			}
			if !entry.IsDir() {
				continue
			}
			tasksDir := filepath.Join(dir, entry.Name(), "tasks")
			tEntries, tErr := os.ReadDir(tasksDir)
			if tErr != nil {
				continue
			}
			for _, te := range tEntries {
				if !isPiTranscript(te) {
					continue
				}
				addTask(piScanFile{
					path:            filepath.Join(tasksDir, te.Name()),
					isSubagent:      true,
					parentStem:      entry.Name(),
					parentDir:       dir,
					subagentDefault: "task",
				})
			}
		}
	}

	for _, entry := range topEntries {
		if isPiTranscript(entry) {
			addRoot(piScanFile{
				path:      filepath.Join(root, entry.Name()),
				parentDir: root,
			})
			continue
		}
		if !entry.IsDir() {
			continue
		}
		subDir := filepath.Join(root, entry.Name())
		// Support both `<root>/--<cwd>--/*.jsonl` (+ `<stem>/tasks/*.jsonl`) and
		// flat `<root>/<stem>/tasks/*.jsonl`.
		tasksDir := filepath.Join(subDir, "tasks")
		if tEntries, tErr := os.ReadDir(tasksDir); tErr == nil {
			for _, te := range tEntries {
				if !isPiTranscript(te) {
					continue
				}
				addTask(piScanFile{
					path:            filepath.Join(tasksDir, te.Name()),
					isSubagent:      true,
					parentStem:      entry.Name(),
					parentDir:       root,
					subagentDefault: "task",
				})
			}
		}
		collectDir(subDir)
	}

	sort.Slice(rootFiles, func(i, j int) bool { return rootFiles[i].path < rootFiles[j].path })
	sort.Slice(taskFiles, func(i, j int) bool { return taskFiles[i].path < taskFiles[j].path })
	return append(rootFiles, taskFiles...), nil
}

type piTranscriptHeader struct {
	Type            string `json:"type"`
	ID              string `json:"id"`
	Cwd             string `json:"cwd"`
	ParentSessionID string `json:"parentSessionId"`
	Role            string `json:"role"`
	Agent           string `json:"agent"`
	Name            string `json:"name"`
}

type piTranscriptLine struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	EntryID    string          `json:"entryId"`
	Timestamp  json.RawMessage `json:"timestamp"`
	DurationMs int64           `json:"durationMs"`
	// model_change fields
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
	// message fields
	Message *struct {
		ID         string            `json:"id"`
		EntryID    string            `json:"entryId"`
		Role       string            `json:"role"`
		Provider   string            `json:"provider"`
		API        string            `json:"api"`
		Model      string            `json:"model"`
		ResponseID string            `json:"responseId"`
		Timestamp  json.RawMessage   `json:"timestamp"`
		DurationMs int64             `json:"durationMs"`
		LatencyMs  int64             `json:"latencyMs"`
		Usage      *piAssistantUsage `json:"usage"`
	} `json:"message"`
}

func readPiTranscriptMeta(path string) (sessionID, cwd, parentSessionID, subagentRole, modelProvider, modelID string) {
	lines, _, err := sessionstore.JSONLHead(path, sessionstore.JSONLProbeBytes)
	if err != nil {
		return piSessionIDFromFileName(filepath.Base(path)), "", "", "", "", ""
	}
	for _, line := range lines {
		var hdr piTranscriptHeader
		if json.Unmarshal(line, &hdr) != nil {
			continue
		}
		switch hdr.Type {
		case "session":
			if sessionID == "" {
				sessionID = strings.TrimSpace(hdr.ID)
			}
			if cwd == "" {
				cwd = strings.TrimSpace(hdr.Cwd)
			}
			if parentSessionID == "" {
				parentSessionID = strings.TrimSpace(hdr.ParentSessionID)
			}
			if subagentRole == "" {
				subagentRole = cmp.Or(strings.TrimSpace(hdr.Role), strings.TrimSpace(hdr.Agent), strings.TrimSpace(hdr.Name))
			}
		case "model_change":
			var mc struct {
				Provider string `json:"provider"`
				ModelID  string `json:"modelId"`
			}
			if json.Unmarshal(line, &mc) == nil {
				if mc.Provider != "" {
					modelProvider = strings.TrimSpace(mc.Provider)
				}
				if mc.ModelID != "" {
					modelID = strings.TrimSpace(mc.ModelID)
				}
			}
		}
	}
	if sessionID == "" {
		sessionID = piSessionIDFromFileName(filepath.Base(path))
	}
	return sessionID, cwd, parentSessionID, subagentRole, modelProvider, modelID
}

func scanPiTranscriptFile(
	ctx context.Context,
	sf piScanFile,
	q agent.UsageScanQuery,
	stemToSessionID map[string]string,
	seenDedup map[string]struct{},
	emittedAccounts map[string]struct{},
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanCursor, bool, string, error) {
	info, err := os.Stat(sf.path)
	if err != nil || !info.Mode().IsRegular() {
		return agent.UsageScanCursor{}, false, "", nil
	}
	size := info.Size()
	mtimeNS := info.ModTime().UnixNano()

	prev, hasPrev := q.Cursors[sf.path]
	if hasPrev && prev.ByteOffset == size && prev.FileMtimeNS == mtimeNS && prev.GuardHash != "" {
		return prev, false, piSessionIDFromFileName(filepath.Base(sf.path)), nil
	}

	sessionID, cwd, headerParentID, headerRole, activeProvider, activeModel := readPiTranscriptMeta(sf.path)

	startOffset := int64(0)
	if hasPrev && prev.ByteOffset > 0 && prev.ByteOffset <= size && prev.GuardHash != "" {
		prefixHash, hashErr := providerkit.FileGuardHashPrefix(sf.path, prev.ByteOffset)
		if hashErr == nil && prefixHash == prev.GuardHash {
			if prev.ByteOffset == size {
				return agent.UsageScanCursor{
					SourcePath:  sf.path,
					ByteOffset:  size,
					FileMtimeNS: mtimeNS,
					GuardHash:   prefixHash,
				}, true, sessionID, nil
			}
			startOffset = prev.ByteOffset
		}
	}

	var parentSessionID, subagentRole string
	if sf.isSubagent {
		parentSessionID = cmp.Or(
			stemToSessionID[filepath.Join(sf.parentDir, sf.parentStem)],
			headerParentID,
			piSessionIDFromFileName(sf.parentStem),
		)
		subagentRole = cmp.Or(headerRole, sf.subagentDefault)
	}

	f, _, err := regularfile.Open(sf.path)
	if err != nil {
		return agent.UsageScanCursor{}, false, sessionID, nil
	}
	defer func() { _ = f.Close() }()

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return agent.UsageScanCursor{}, false, sessionID, nil
		}
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	offset := startOffset
	var lineSeq uint64
	for {
		if ctx.Err() != nil {
			return agent.UsageScanCursor{}, false, sessionID, ctx.Err()
		}
		rawLine, readErr := reader.ReadBytes('\n')
		if len(rawLine) == 0 && errors.Is(readErr, io.EOF) {
			break
		}
		hasNewline := len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\n'
		trimmed := bytes.TrimSpace(rawLine)

		if len(trimmed) == 0 {
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			if readErr != nil {
				return agent.UsageScanCursor{}, false, sessionID, readErr
			}
			continue
		}

		var entry piTranscriptLine
		if unmarshalErr := json.Unmarshal(trimmed, &entry); unmarshalErr != nil {
			if !hasNewline && errors.Is(readErr, io.EOF) {
				// Partial trailing line still being written by a live Pi process:
				// keep offset before this line so the next scan retries it.
				break
			}
			offset += int64(len(rawLine))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}

		lineSeq++
		switch entry.Type {
		case "session":
			var hdr piTranscriptHeader
			if json.Unmarshal(trimmed, &hdr) == nil {
				if id := strings.TrimSpace(hdr.ID); id != "" {
					sessionID = id
				}
				if c := strings.TrimSpace(hdr.Cwd); c != "" {
					cwd = c
				}
				if sf.isSubagent && parentSessionID == "" && strings.TrimSpace(hdr.ParentSessionID) != "" {
					parentSessionID = strings.TrimSpace(hdr.ParentSessionID)
				}
			}
		case "model_change":
			if p := strings.TrimSpace(entry.Provider); p != "" {
				activeProvider = p
			}
			if m := strings.TrimSpace(entry.ModelID); m != "" {
				activeModel = m
			}
		case "message":
			if entry.Message != nil && entry.Message.Role == "assistant" && entry.Message.Usage != nil && entry.Message.Usage.hasUsage() {
				usage := *entry.Message.Usage
				provider := cmp.Or(strings.TrimSpace(entry.Message.Provider), activeProvider)
				model := cmp.Or(strings.TrimSpace(entry.Message.Model), activeModel)

				entryID := cmp.Or(
					strings.TrimSpace(entry.ID),
					strings.TrimSpace(entry.EntryID),
					strings.TrimSpace(entry.Message.EntryID),
					strings.TrimSpace(entry.Message.ID),
				)
				msgTime, hasMsgTime := piParseTimestamp(entry.Message.Timestamp)
				if !hasMsgTime {
					msgTime, hasMsgTime = piParseTimestamp(entry.Timestamp)
				}
				occurredAt := info.ModTime().UTC()
				if hasMsgTime {
					occurredAt = msgTime
				} else if occurredAt.IsZero() {
					occurredAt = q.Now()
				}

				durationMs := entry.Message.DurationMs
				if durationMs <= 0 {
					durationMs = entry.Message.LatencyMs
				}
				if durationMs <= 0 {
					durationMs = entry.DurationMs
				}

				dedupKey := piDedupKey(entryID, sessionID, entry.Message.ResponseID, msgTime, hasMsgTime, occurredAt, uint64(offset)+lineSeq)
				if _, dup := seenDedup[dedupKey]; !dup {
					seenDedup[dedupKey] = struct{}{}
					acct := piAccountInfo(provider, entry.Message.API)
					if emitAccount != nil {
						if _, sent := emittedAccounts[acct.IdentityKey]; !sent {
							emittedAccounts[acct.IdentityKey] = struct{}{}
							if err := emitAccount(acct); err != nil {
								return agent.UsageScanCursor{}, false, sessionID, err
							}
						}
					}
					if emit != nil {
						rec := piBuildUsageRecord(piUsageRecordParams{
							DedupKey:        dedupKey,
							SessionID:       sessionID,
							ParentSessionID: parentSessionID,
							SubagentRole:    subagentRole,
							AccountKey:      acct.IdentityKey,
							Provider:        provider,
							API:             entry.Message.API,
							Model:           model,
							WorkingDir:      cwd,
							OccurredAt:      occurredAt,
							DurationMs:      durationMs,
							Usage:           usage,
						})
						if err := emit(rec); err != nil {
							return agent.UsageScanCursor{}, false, sessionID, err
						}
					}
				}
			}
		}

		offset += int64(len(rawLine))
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return agent.UsageScanCursor{}, false, sessionID, readErr
		}
	}

	guardHash, err := providerkit.FileGuardHashPrefix(sf.path, offset)
	if err != nil {
		return agent.UsageScanCursor{}, false, sessionID, nil
	}
	return agent.UsageScanCursor{
		SourcePath:  sf.path,
		ByteOffset:  offset,
		FileMtimeNS: mtimeNS,
		GuardHash:   guardHash,
	}, true, sessionID, nil
}
