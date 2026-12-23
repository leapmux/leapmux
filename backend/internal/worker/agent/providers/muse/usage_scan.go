package muse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	museUsageCLITimeout   = 15 * time.Second
	museUsageCLIMaxOutput = 1 << 20
	museScanMaxLineBytes  = 4 << 20
)

// RefreshUsageQuota implements agent.LiveQuotaRefresher by calling account/read
// and usage/refresh (falling back to usage/read) on the live MSP connection.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	if a.connection == nil || a.IsStopped() {
		return agent.UsageQuotaPollResult{}, fmt.Errorf("the Muse agent is stopped")
	}
	timeout := a.APITimeout()
	if timeout <= 0 {
		timeout = museUsageCLITimeout
	}
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return agent.UsageQuotaPollResult{}, ctx.Err()
		}
		if remaining < timeout {
			timeout = remaining
		}
	}

	var result agent.UsageQuotaPollResult

	if rawAcct, err := a.request(methodAccountRead, map[string]any{}, timeout, nil); err == nil {
		if info := parseMuseAccountInfo(rawAcct); info != nil {
			result.Account = info
			a.stateMu.Lock()
			a.accountIdentityKey = info.IdentityKey
			a.stateMu.Unlock()
		}
	}

	rawUsage, err := a.request(methodUsageRefresh, map[string]any{}, timeout, nil)
	if err != nil {
		rawUsage, err = a.request(methodUsageRead, map[string]any{}, timeout, nil)
		if err != nil {
			if result.Account != nil {
				return result, nil
			}
			return agent.UsageQuotaPollResult{}, err
		}
	}

	acct, obs := decodeMuseUsageResponse(rawUsage, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, a.Clock().Now())
	if result.Account == nil {
		result.Account = acct
	} else if acct != nil && result.Account.PlanTier == "" && acct.PlanTier != "" {
		result.Account.PlanTier = acct.PlanTier
	}
	result.Snapshots = obs
	return result, nil
}

// PollUsageQuota queries Muse quota and account status via `muse usage --json`
// when no live session is active.
func (p museProvider) PollUsageQuota(ctx context.Context, q agent.StoredSessionQuery) (agent.UsageQuotaPollResult, error) {
	locator := Registration().Locator
	if p.locator != nil {
		locator = *p.locator
	}
	if q.RuntimeLocator != nil {
		locator = *q.RuntimeLocator
	}

	run := providerkit.CLIRun{
		Locator:    locator,
		Label:      "Muse Code",
		Shell:      q.Shell,
		LoginShell: q.LoginShell,
		Args:       []string{"usage", "--json"},
		WorkingDir: q.WorkingDir,
		SetEnv:     []string{"MUSE_NO_AUTO_UPDATE=1"},
		Timeout:    museUsageCLITimeout,
		MaxOutput:  museUsageCLIMaxOutput,
	}
	if q.EnvEntries != nil {
		envCopy := slices.Clone(q.Environ())
		run.Env = func([]string) []string { return envCopy }
	}

	raw, err := providerkit.RunCLI(ctx, run)
	if err != nil {
		if absentMuseHost(err) {
			return agent.UsageQuotaPollResult{}, nil
		}
		return agent.UsageQuotaPollResult{}, err
	}

	acct, obs := decodeMuseUsageResponse(raw, leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC, time.Now().UTC())
	return agent.UsageQuotaPollResult{
		Account:   acct,
		Snapshots: obs,
	}, nil
}

func decodeMuseUsageResponse(raw []byte, provenance leapmuxv1.UsageQuotaProvenance, now time.Time) (*agent.UsageAccountInfo, []agent.UsageQuotaObservation) {
	var envelope struct {
		Usage   json.RawMessage `json:"usage"`
		Account json.RawMessage `json:"account"`
		Tier    string          `json:"tier"`
	}
	_ = json.Unmarshal(raw, &envelope)

	usageRaw := raw
	if len(envelope.Usage) > 0 && string(envelope.Usage) != "null" {
		usageRaw = envelope.Usage
	}

	var payload nativeUsagePayload
	var obs []agent.UsageQuotaObservation
	if json.Unmarshal(usageRaw, &payload) == nil && payload.validWindows(false) {
		obs = payload.toQuotaObservations(provenance, now)
	}

	var acct *agent.UsageAccountInfo
	if len(envelope.Account) > 0 && string(envelope.Account) != "null" {
		acct = parseMuseAccountInfo(envelope.Account)
	}
	if acct == nil {
		acct = parseMuseAccountInfo(raw)
	}
	if acct != nil && acct.PlanTier == "" {
		acct.PlanTier = providerkit.FirstNonEmpty(payload.Tier, envelope.Tier)
	}
	return acct, obs
}

// ScanUsageHistory incrementally scans ~/.local/share/muse/sessions/YYYY/MM/DD/<id>/session.jsonl
// files, deduping by sessionId + ":" + turnId (matching live handleTokenUsage) or
// sourceRange.last.{id,sequence} when turnId is absent.
func (museProvider) ScanUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	_ func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	root := museSessionsRoot(q)
	if root == "" {
		return agent.UsageScanResult{}, nil
	}
	if _, err := os.Stat(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agent.UsageScanResult{}, nil
		}
		return agent.UsageScanResult{}, err
	}

	var files []string
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !d.IsDir() && d.Name() == "session.jsonl" {
			files = append(files, path)
		}
		return nil
	})
	if walkErr != nil {
		return agent.UsageScanResult{}, walkErr
	}
	slices.Sort(files)

	var updated []agent.UsageScanCursor
	for _, path := range files {
		if ctx.Err() != nil {
			return agent.UsageScanResult{UpdatedCursors: updated}, ctx.Err()
		}
		cursor, changed, err := scanMuseSessionFile(ctx, path, q.Cursors[path], emit)
		if err != nil {
			return agent.UsageScanResult{UpdatedCursors: updated}, err
		}
		if changed {
			updated = append(updated, cursor)
		}
	}
	return agent.UsageScanResult{UpdatedCursors: updated}, nil
}

func museSessionsRoot(q agent.UsageScanQuery) string {
	if museHome := strings.TrimSpace(q.Getenv("MUSE_HOME")); museHome != "" {
		return filepath.Join(museHome, "sessions")
	}
	if xdgData := strings.TrimSpace(q.Getenv("XDG_DATA_HOME")); xdgData != "" {
		return filepath.Join(xdgData, "muse", "sessions")
	}
	if strings.TrimSpace(q.HomeDir) == "" {
		return ""
	}
	return filepath.Join(q.HomeDir, ".local", "share", "muse", "sessions")
}

type museFileSessionMeta struct {
	sessionID       string
	parentSessionID string
	subagentRole    string
	workingDir      string
	modelID         string
}

func scanMuseSessionFile(
	ctx context.Context,
	path string,
	prev agent.UsageScanCursor,
	emit func(agent.UsageRecord) error,
) (agent.UsageScanCursor, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agent.UsageScanCursor{}, false, nil
		}
		return agent.UsageScanCursor{}, false, err
	}
	mtimeNS := info.ModTime().UnixNano()
	size := info.Size()
	if prev.SourcePath == path && prev.FileMtimeNS == mtimeNS && prev.ByteOffset == size && prev.GuardHash != "" {
		return prev, false, nil
	}
	guardHash, err := providerkit.FileGuardHash(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}

	offset := prev.ByteOffset
	if offset < 0 || size < offset {
		offset = 0
	} else if offset > 0 && prev.GuardHash != "" {
		if !providerkit.FileGuardMatches(path, offset, prev.GuardHash, guardHash) {
			offset = 0
		}
	}
	if offset == size && prev.GuardHash == guardHash {
		return prev, false, nil
	}

	f, _, err := regularfile.Open(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	defer func() { _ = f.Close() }()

	meta := museFileSessionMeta{
		sessionID: filepath.Base(filepath.Dir(path)),
	}
	var (
		prevCumCostUSD float64
		hasPrevCumCost bool
	)
	// When resuming mid-file, replay the prefix [0, offset) without emitting
	// records to recover latest session metadata and cumulative cost state.
	if offset > 0 {
		if err := readMusePrefixState(ctx, f, offset, &meta, &prevCumCostUSD, &hasPrevCumCost); err != nil {
			return agent.UsageScanCursor{}, false, err
		}
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return agent.UsageScanCursor{}, false, err
		}
	}

	reader := bufio.NewReaderSize(f, 64<<10)
	curOffset := offset

	for {
		if ctx.Err() != nil {
			return agent.UsageScanCursor{}, false, ctx.Err()
		}
		lineBytes, readErr := reader.ReadBytes('\n')
		if len(lineBytes) > museScanMaxLineBytes {
			return agent.UsageScanCursor{}, false, fmt.Errorf("muse session.jsonl line exceeds %d bytes", museScanMaxLineBytes)
		}
		completeLine := readErr == nil
		if readErr == io.EOF && len(lineBytes) > 0 {
			// Only process a trailing line without newline if it is valid JSON.
			if json.Valid(lineBytes) {
				completeLine = true
			}
		}
		if completeLine && len(lineBytes) > 0 {
			curOffset += int64(len(lineBytes))
			trimmed := strings.TrimSpace(string(lineBytes))
			if trimmed != "" {
				if rec, ok := parseMuseJSONLLine([]byte(trimmed), curOffset, &meta, &prevCumCostUSD, &hasPrevCumCost); ok {
					if err := emit(rec); err != nil {
						return agent.UsageScanCursor{}, false, err
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return agent.UsageScanCursor{}, false, readErr
		}
	}

	nextGuardHash := guardHash
	if curOffset < size {
		if h, hErr := providerkit.FileGuardHashPrefix(path, curOffset); hErr == nil {
			nextGuardHash = h
		}
	}
	next := agent.UsageScanCursor{
		SourcePath:  path,
		ByteOffset:  curOffset,
		FileMtimeNS: mtimeNS,
		GuardHash:   nextGuardHash,
	}
	return next, curOffset != prev.ByteOffset || nextGuardHash != prev.GuardHash, nil
}

func readMusePrefixState(
	ctx context.Context,
	f *os.File,
	offset int64,
	meta *museFileSessionMeta,
	prevCumCostUSD *float64,
	hasPrevCumCost *bool,
) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, offset), 64<<10)
	var prefixOffset int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		lineBytes, readErr := reader.ReadBytes('\n')
		if len(lineBytes) > museScanMaxLineBytes {
			return fmt.Errorf("muse session.jsonl prefix line exceeds %d bytes", museScanMaxLineBytes)
		}
		if len(lineBytes) > 0 {
			prefixOffset += int64(len(lineBytes))
			trimmed := bytes.TrimSpace(lineBytes)
			if len(trimmed) > 0 && museLineMayCarryMetaOrCost(trimmed) {
				_, _ = parseMuseJSONLLine(trimmed, prefixOffset, meta, prevCumCostUSD, hasPrevCumCost)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

// museLineMayCarryMetaOrCost cheaply filters out unrelated delta/tool frames
// during prefix replay so JSON decoding runs only on metadata or cost lines.
func museLineMayCarryMetaOrCost(line []byte) bool {
	return bytes.Contains(line, []byte("cumulative")) ||
		bytes.Contains(line, []byte("sessionId")) ||
		bytes.Contains(line, []byte("parentSessionId")) ||
		bytes.Contains(line, []byte("workspaceRoot")) ||
		bytes.Contains(line, []byte(`"cwd"`)) ||
		bytes.Contains(line, []byte("modelId")) ||
		bytes.Contains(line, []byte(`"session"`))
}

type museJSONLEnvelope struct {
	Method      string             `json:"method"`
	Type        string             `json:"type"`
	Kind        string             `json:"kind"`
	EmittedAtMs *int64             `json:"emittedAtMs"`
	Timestamp   string             `json:"timestamp"`
	RecordedAt  string             `json:"recordedAt"`
	CreatedAt   string             `json:"createdAt"`
	Params      json.RawMessage    `json:"params"`
	Payload     json.RawMessage    `json:"payload"`
	Data        json.RawMessage    `json:"data"`
	Session     *nativeSession     `json:"session"`
	SessionID   string             `json:"sessionId"`
	ParentID    string             `json:"parentSessionId"`
	Workspace   string             `json:"workspaceRoot"`
	CWD         string             `json:"cwd"`
	ModelID     string             `json:"modelId"`
	SourceRange *nativeSourceRange `json:"sourceRange"`
}

func applyMuseMetaFields(meta *museFileSessionMeta, id, parent, workspace, model, kind string) {
	if s := strings.TrimSpace(id); s != "" {
		meta.sessionID = s
	}
	if s := strings.TrimSpace(parent); s != "" {
		meta.parentSessionID = s
	}
	if s := strings.TrimSpace(workspace); s != "" {
		meta.workingDir = s
	}
	if s := strings.TrimSpace(model); s != "" {
		meta.modelID = s
	}
	if kind == "subagent" && meta.subagentRole == "" {
		meta.subagentRole = "subagent"
	}
}

func applyMuseNativeSession(meta *museFileSessionMeta, sess *nativeSession) {
	if sess == nil {
		return
	}
	var ws, model string
	if sess.WorkspaceRoot != nil {
		ws = *sess.WorkspaceRoot
	}
	if sess.ModelID != nil {
		model = *sess.ModelID
	}
	applyMuseMetaFields(meta, sess.ID, sess.ParentSessionID, ws, model, sess.Kind)
}

func parseMuseJSONLLine(
	raw []byte,
	lineEndOffset int64,
	meta *museFileSessionMeta,
	prevCumCostUSD *float64,
	hasPrevCumCost *bool,
) (agent.UsageRecord, bool) {
	var env museJSONLEnvelope
	if json.Unmarshal(raw, &env) != nil {
		return agent.UsageRecord{}, false
	}

	applyMuseMetaFields(meta, env.SessionID, env.ParentID, providerkit.FirstNonEmpty(env.Workspace, env.CWD), env.ModelID, "")
	applyMuseNativeSession(meta, env.Session)

	// Pick the inner payload holding session metadata and token usage fields.
	body := raw
	isTokenUsageEvent := false
	kind := providerkit.FirstNonEmpty(env.Method, env.Type, env.Kind)
	switch kind {
	case contracts.MuseMethodTokenUsage, "tokenUsage", "token_usage", "turn.usage", "turn_usage":
		isTokenUsageEvent = true
	}
	for _, candidate := range []json.RawMessage{env.Params, env.Payload, env.Data} {
		if len(candidate) > 0 && string(candidate) != "null" {
			body = candidate
			break
		}
	}

	var event struct {
		nativeTokenUsage
		Session         *nativeSession     `json:"session"`
		ParentSessionID string             `json:"parentSessionId"`
		WorkspaceRoot   string             `json:"workspaceRoot"`
		CWD             string             `json:"cwd"`
		SourceRange     *nativeSourceRange `json:"sourceRange"`
		EmittedAtMs     *int64             `json:"emittedAtMs"`
		Timestamp       string             `json:"timestamp"`
		RecordedAt      string             `json:"recordedAt"`
		RecordID        string             `json:"id"`
		Sequence        *int64             `json:"sequence"`
	}
	if json.Unmarshal(body, &event) != nil {
		return agent.UsageRecord{}, false
	}
	applyMuseMetaFields(meta, event.SessionID, event.ParentSessionID, providerkit.FirstNonEmpty(event.WorkspaceRoot, event.CWD), event.ModelID, "")
	applyMuseNativeSession(meta, event.Session)

	if event.Cost.malformed() || event.Cumulative.Cost.malformed() || !event.hasAnyMetric() {
		return agent.UsageRecord{}, false
	}
	// Require either an explicit token-usage event marker or usage/turnId fields so
	// unrelated frames that happen to contain unrelated numbers are never misread.
	if !isTokenUsageEvent && !event.Usage.hasAnyField() && !event.Cumulative.Cost.valid() && !event.Cost.valid() {
		return agent.UsageRecord{}, false
	}

	sessionID := providerkit.FirstNonEmpty(event.SessionID, meta.sessionID)
	if sessionID == "" {
		return agent.UsageRecord{}, false
	}
	sourceRange := event.SourceRange
	if sourceRange == nil {
		sourceRange = env.SourceRange
	}

	dedupKey := ""
	switch {
	case event.TurnID != "":
		dedupKey = sessionID + ":" + event.TurnID
	case sourceRange != nil && sourceRange.Last.ID != "":
		dedupKey = fmt.Sprintf("%s:%s:%d", sessionID, sourceRange.Last.ID, sourceRange.Last.Sequence)
	case event.RecordID != "":
		seq := int64(0)
		if event.Sequence != nil {
			seq = *event.Sequence
		}
		dedupKey = fmt.Sprintf("%s:%s:%d", sessionID, event.RecordID, seq)
	default:
		dedupKey = sessionID + ":offset:" + strconv.FormatInt(lineEndOffset, 10)
	}

	uncachedInput, cacheRead, cacheWrite, nonReasoningOut, reasoning := event.tokenBuckets()

	var (
		costMicros int64
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	)
	switch {
	case event.Cost.valid() && *event.Cost.USD > 0:
		costMicros = providerkit.FloatToMicros(*event.Cost.USD)
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	case event.Cumulative.Cost.valid():
		curr := *event.Cumulative.Cost.USD
		var delta float64
		if *hasPrevCumCost && curr >= *prevCumCostUSD {
			delta = curr - *prevCumCostUSD
		} else {
			delta = curr
		}
		*prevCumCostUSD = curr
		*hasPrevCumCost = true
		if delta > 0 {
			costMicros = providerkit.FloatToMicros(delta)
			costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
		}
	}

	occurredAt := parseMuseEventTime(event.EmittedAtMs, env.EmittedAtMs, event.RecordedAt, event.Timestamp, env.RecordedAt, env.Timestamp, env.CreatedAt)
	modelID := providerkit.FirstNonEmpty(event.ModelID, meta.modelID)

	rec := agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           sessionID,
		ParentSessionID:          meta.parentSessionID,
		SubagentRole:             meta.subagentRole,
		ModelID:                  modelID,
		WorkingDir:               meta.workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          cacheRead,
		CacheWriteTokens:         cacheWrite,
		NonReasoningOutputTokens: nonReasoningOut,
		ReasoningTokens:          reasoning,
		CostUSDMicros:            costMicros,
		CostSource:               costSource,
	}
	if rec.TotalTokens() == 0 && rec.CostUSDMicros == 0 {
		return agent.UsageRecord{}, false
	}
	return rec, true
}

func parseMuseEventTime(msA, msB *int64, rfcStrings ...string) time.Time {
	for _, ms := range []*int64{msA, msB} {
		if ms != nil && *ms > 0 {
			return time.UnixMilli(*ms).UTC()
		}
	}
	for _, s := range rfcStrings {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
