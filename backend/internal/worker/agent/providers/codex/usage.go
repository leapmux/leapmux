package codex

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	codexMethodAccountRateLimitsRead = "account/rateLimits/read"
	codexMethodAccountUsageRead      = "account/usage/read"
)

// Compile-time check that *Agent implements live quota refresh.
var _ agent.LiveQuotaRefresher = (*Agent)(nil)

// currentAccountIdentityKey returns the canonical usage account identity key
// recorded on this agent process.
func (a *Agent) currentAccountIdentityKey() string {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.accountIdentityKey
}

// recordAccountInfo stores the canonical account identity key under Mu and
// emits it to the usage sink outside Mu.
func (a *Agent) recordAccountInfo(info agent.UsageAccountInfo) {
	if strings.TrimSpace(info.IdentityKey) == "" {
		return
	}
	a.Mu.Lock()
	a.accountIdentityKey = info.IdentityKey
	a.Mu.Unlock()
	if a.sink != nil {
		a.sink.RecordUsageAccount(info)
	}
}

// parseCodexAccountInfo extracts non-secret canonical account metadata from a
// Codex account object (from account/read) or an account/updated notification
// envelope.
func parseCodexAccountInfo(raw json.RawMessage) (agent.UsageAccountInfo, bool) {
	if providerkit.RawKindOf(raw) != providerkit.RawValue {
		return agent.UsageAccountInfo{}, false
	}
	var env struct {
		Account       json.RawMessage `json:"account"`
		Type          string          `json:"type"`
		AuthMode      string          `json:"authMode"`
		AuthModeSnake string          `json:"auth_mode"`
		ID            string          `json:"id"`
		AccountID     string          `json:"accountId"`
		AccountIDSnk  string          `json:"account_id"`
		UserID        string          `json:"userId"`
		UserIDSnk     string          `json:"user_id"`
		Email         string          `json:"email"`
		PlanType      string          `json:"planType"`
		PlanTypeSnk   string          `json:"plan_type"`
		WorkspaceName string          `json:"workspaceName"`
		WorkspaceSnk  string          `json:"workspace_name"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return agent.UsageAccountInfo{}, false
	}

	// Merge nested `account` object when wrapped in an account/updated or
	// account/read envelope, allowing top-level fields as fallbacks.
	if providerkit.RawKindOf(env.Account) == providerkit.RawValue {
		inner, ok := parseCodexAccountInfo(env.Account)
		if ok {
			if inner.AuthMode == "" {
				inner.AuthMode = cmp.Or(strings.TrimSpace(env.AuthMode), strings.TrimSpace(env.AuthModeSnake), strings.TrimSpace(env.Type))
			}
			if inner.PlanTier == "" {
				inner.PlanTier = cmp.Or(strings.TrimSpace(env.PlanType), strings.TrimSpace(env.PlanTypeSnk))
			}
			if inner.OrgName == "" {
				inner.OrgName = cmp.Or(strings.TrimSpace(env.WorkspaceName), strings.TrimSpace(env.WorkspaceSnk))
			}
			if inner.DisplayLabel == "" {
				inner.DisplayLabel = codexAccountDisplayLabel(inner.OrgName, inner.EmailRedacted, inner.PlanTier, inner.AuthMode)
			}
			return inner, true
		}
	}

	acctID := cmp.Or(
		strings.TrimSpace(env.ID),
		strings.TrimSpace(env.AccountID),
		strings.TrimSpace(env.AccountIDSnk),
		strings.TrimSpace(env.UserID),
		strings.TrimSpace(env.UserIDSnk),
	)
	email := strings.TrimSpace(env.Email)
	authMode := cmp.Or(strings.TrimSpace(env.Type), strings.TrimSpace(env.AuthMode), strings.TrimSpace(env.AuthModeSnake))
	planTier := cmp.Or(strings.TrimSpace(env.PlanType), strings.TrimSpace(env.PlanTypeSnk))
	workspaceName := cmp.Or(strings.TrimSpace(env.WorkspaceName), strings.TrimSpace(env.WorkspaceSnk))

	var identityKey string
	switch {
	case acctID != "":
		identityKey = "codex:acct:" + acctID
	case email != "":
		identityKey = "codex:email:" + providerkit.HashEmailForIdentity(email)
	case authMode != "":
		identityKey = "codex:auth:" + strings.ToLower(authMode)
	default:
		return agent.UsageAccountInfo{}, false
	}

	emailRedacted := providerkit.RedactEmail(email)
	return agent.UsageAccountInfo{
		IdentityKey:   identityKey,
		DisplayLabel:  codexAccountDisplayLabel(workspaceName, emailRedacted, planTier, authMode),
		EmailRedacted: emailRedacted,
		PlanTier:      planTier,
		AuthMode:      authMode,
		OrgName:       workspaceName,
	}, true
}

func codexAccountDisplayLabel(workspaceName, emailRedacted, planTier, authMode string) string {
	return cmp.Or(workspaceName, emailRedacted, planTier, authMode)
}

// handleAccountUpdated processes Codex `account/updated` notifications without
// persisting a transcript row.
func (a *Agent) handleAccountUpdated(params json.RawMessage) {
	if info, ok := parseCodexAccountInfo(params); ok {
		a.recordAccountInfo(info)
	}
}

// codexRawTokenUsage decodes both OpenAI Responses API snake_case and Codex
// app-server camelCase token usage payloads.
type codexRawTokenUsage struct {
	InputTokens              int64                    `json:"input_tokens"`
	InputTokensCamel         int64                    `json:"inputTokens"`
	CachedInputTokens        int64                    `json:"cached_input_tokens"`
	CachedInputTokensCamel   int64                    `json:"cachedInputTokens"`
	CacheWriteInputTokens    int64                    `json:"cache_write_input_tokens"`
	CacheWriteInputCamel     int64                    `json:"cacheWriteInputTokens"`
	CacheCreationInputTokens int64                    `json:"cache_creation_input_tokens"`
	OutputTokens             int64                    `json:"output_tokens"`
	OutputTokensCamel        int64                    `json:"outputTokens"`
	ReasoningOutputTokens    int64                    `json:"reasoning_output_tokens"`
	ReasoningOutputCamel     int64                    `json:"reasoningOutputTokens"`
	ReasoningTokens          int64                    `json:"reasoning_tokens"`
	InputTokensDetails       *codexInputTokenDetails  `json:"input_tokens_details"`
	InputTokensDetailsCamel  *codexInputTokenDetails  `json:"inputTokensDetails"`
	OutputTokensDetails      *codexOutputTokenDetails `json:"output_tokens_details"`
	OutputTokensDetailsCamel *codexOutputTokenDetails `json:"outputTokensDetails"`
}

type codexInputTokenDetails struct {
	CachedTokens          int64 `json:"cached_tokens"`
	CachedTokensCamel     int64 `json:"cachedTokens"`
	CacheWriteTokens      int64 `json:"cache_write_tokens"`
	CacheWriteTokensCamel int64 `json:"cacheWriteTokens"`
}

type codexOutputTokenDetails struct {
	ReasoningTokens      int64 `json:"reasoning_tokens"`
	ReasoningTokensCamel int64 `json:"reasoningTokens"`
}

type codexFiveBucketTokens struct {
	uncachedInput      int64
	cacheRead          int64
	cacheWrite         int64
	nonReasoningOutput int64
	reasoning          int64
}

func (b codexFiveBucketTokens) isZero() bool {
	return b.uncachedInput == 0 && b.cacheRead == 0 && b.cacheWrite == 0 && b.nonReasoningOutput == 0 && b.reasoning == 0
}

func (u *codexRawTokenUsage) normalize() codexFiveBucketTokens {
	if u == nil {
		return codexFiveBucketTokens{}
	}
	input := max(u.InputTokens, u.InputTokensCamel)
	cached := max(u.CachedInputTokens, u.CachedInputTokensCamel)
	cacheWrite := max(u.CacheWriteInputTokens, u.CacheWriteInputCamel, u.CacheCreationInputTokens)
	if d := u.InputTokensDetails; d != nil {
		cached = max(cached, d.CachedTokens, d.CachedTokensCamel)
		cacheWrite = max(cacheWrite, d.CacheWriteTokens, d.CacheWriteTokensCamel)
	}
	if d := u.InputTokensDetailsCamel; d != nil {
		cached = max(cached, d.CachedTokens, d.CachedTokensCamel)
		cacheWrite = max(cacheWrite, d.CacheWriteTokens, d.CacheWriteTokensCamel)
	}

	output := max(u.OutputTokens, u.OutputTokensCamel)
	reasoning := max(u.ReasoningOutputTokens, u.ReasoningOutputCamel, u.ReasoningTokens)
	if d := u.OutputTokensDetails; d != nil {
		reasoning = max(reasoning, d.ReasoningTokens, d.ReasoningTokensCamel)
	}
	if d := u.OutputTokensDetailsCamel; d != nil {
		reasoning = max(reasoning, d.ReasoningTokens, d.ReasoningTokensCamel)
	}

	cached = max(0, cached)
	cacheWrite = max(0, cacheWrite)
	reasoning = max(0, reasoning)

	return codexFiveBucketTokens{
		uncachedInput:      max(input-cached, 0),
		cacheRead:          cached,
		cacheWrite:         cacheWrite,
		nonReasoningOutput: providerkit.NormalizeReasoningInclusiveOutput(output, reasoning),
		reasoning:          reasoning,
	}
}

// handleRawResponseCompleted processes Codex `rawResponse/completed`
// notifications for both root and collab child threads, recording 5 disjoint
// token buckets keyed by response_id without broadcasting SessionInfo or
// persisting a transcript row.
func (a *Agent) handleRawResponseCompleted(params json.RawMessage) {
	var notif struct {
		ThreadID        string              `json:"threadId"`
		ThreadIDSnake   string              `json:"thread_id"`
		TurnID          string              `json:"turnId"`
		TurnIDSnake     string              `json:"turn_id"`
		ResponseID      string              `json:"responseId"`
		ResponseIDSnake string              `json:"response_id"`
		Model           string              `json:"model"`
		CreatedAt       json.RawMessage     `json:"createdAt"`
		CreatedAtSnake  json.RawMessage     `json:"created_at"`
		Timestamp       json.RawMessage     `json:"timestamp"`
		Usage           *codexRawTokenUsage `json:"usage"`
		TokenUsage      *codexRawTokenUsage `json:"tokenUsage"`
		TokenUsageSnake *codexRawTokenUsage `json:"token_usage"`
		Response        *struct {
			ID             string              `json:"id"`
			Model          string              `json:"model"`
			CreatedAt      json.RawMessage     `json:"created_at"`
			CreatedAtCamel json.RawMessage     `json:"createdAt"`
			Usage          *codexRawTokenUsage `json:"usage"`
		} `json:"response"`
	}
	if err := json.Unmarshal(params, &notif); err != nil {
		slog.Warn("codex rawResponse/completed unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return
	}

	rawUsage := notif.Usage
	if rawUsage == nil && notif.Response != nil {
		rawUsage = notif.Response.Usage
	}
	if rawUsage == nil {
		rawUsage = notif.TokenUsage
	}
	if rawUsage == nil {
		rawUsage = notif.TokenUsageSnake
	}
	buckets := rawUsage.normalize()
	if buckets.isZero() {
		return
	}

	threadID := cmp.Or(strings.TrimSpace(notif.ThreadID), strings.TrimSpace(notif.ThreadIDSnake))
	turnID := cmp.Or(strings.TrimSpace(notif.TurnID), strings.TrimSpace(notif.TurnIDSnake))
	responseID := cmp.Or(strings.TrimSpace(notif.ResponseID), strings.TrimSpace(notif.ResponseIDSnake))
	if responseID == "" && notif.Response != nil {
		responseID = strings.TrimSpace(notif.Response.ID)
	}
	modelID := strings.TrimSpace(notif.Model)
	if modelID == "" && notif.Response != nil {
		modelID = strings.TrimSpace(notif.Response.Model)
	}

	var occurredAt time.Time
	for _, tsRaw := range []json.RawMessage{notif.Timestamp, notif.CreatedAt, notif.CreatedAtSnake} {
		if t, ok := parseCodexTimestamp(tsRaw); ok {
			occurredAt = t
			break
		}
	}
	if occurredAt.IsZero() && notif.Response != nil {
		for _, tsRaw := range []json.RawMessage{notif.Response.CreatedAt, notif.Response.CreatedAtCamel} {
			if t, ok := parseCodexTimestamp(tsRaw); ok {
				occurredAt = t
				break
			}
		}
	}
	if occurredAt.IsZero() {
		occurredAt = a.Clock().Now().UTC()
	}

	a.Mu.Lock()
	rootThreadID := a.threadID
	if modelID == "" {
		modelID = cmp.Or(a.mainTurn.model, a.model)
	}
	workingDir := a.workingDir
	accountKey := a.accountIdentityKey
	isOverage := a.isUsingOverageLocked()

	sessionID := threadID
	var parentSessionID, subagentRole string
	if sessionID == "" || sessionID == rootThreadID {
		if sessionID == "" {
			sessionID = rootThreadID
		}
	} else {
		parentSessionID = rootThreadID
		if child := a.collabChildren[sessionID]; child != nil {
			if child.parentThreadID != "" {
				parentSessionID = child.parentThreadID
			}
			subagentRole = child.displayTitle()
		}
	}
	a.Mu.Unlock()

	dedupKey := responseID
	if dedupKey == "" && sessionID != "" && turnID != "" {
		dedupKey = sessionID + ":" + turnID
	}
	if dedupKey == "" || a.sink == nil {
		return
	}

	a.sink.RecordUsage(agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           sessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		AccountIdentityKey:       accountKey,
		ModelID:                  modelID,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      buckets.uncachedInput,
		CacheReadTokens:          buckets.cacheRead,
		CacheWriteTokens:         buckets.cacheWrite,
		NonReasoningOutputTokens: buckets.nonReasoningOutput,
		ReasoningTokens:          buckets.reasoning,
		CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
		IsOverage:                isOverage,
	})
}

func parseCodexTimestamp(raw json.RawMessage) (time.Time, bool) {
	if providerkit.RawKindOf(raw) != providerkit.RawValue {
		return time.Time{}, false
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		if t, ok := parseCodexTimestampString(str); ok {
			return t, true
		}
	}
	var num float64
	if json.Unmarshal(raw, &num) == nil && num > 0 {
		return providerkit.UnixFloatToTime(num)
	}
	return time.Time{}, false
}

func parseCodexTimestampString(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

// RefreshUsageQuota implements agent.LiveQuotaRefresher by calling
// `account/rateLimits/read` (and `account/usage/read` when supported) on the
// running Codex app-server process.
func (a *Agent) RefreshUsageQuota(ctx context.Context) (agent.UsageQuotaPollResult, error) {
	if err := ctx.Err(); err != nil {
		return agent.UsageQuotaPollResult{}, err
	}
	if a.IsStopped() {
		return agent.UsageQuotaPollResult{}, errors.New("codex agent is stopped")
	}

	timeout := a.APITimeout()
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}

	var result agent.UsageQuotaPollResult
	now := a.Clock().Now().UTC()
	var mergedSnaps []codexRateLimitSnapshot

	var (
		rateResp  json.RawMessage
		rateErr   error
		usageResp json.RawMessage
		usageErr  error
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		rateResp, rateErr = a.SendRequestContext(ctx, codexMethodAccountRateLimitsRead, json.RawMessage(`{}`), timeout)
	}()
	go func() {
		defer wg.Done()
		// Probe account/usage/read concurrently when supported; older app-server
		// builds return JSON-RPC -32601 (method not found), which is ignored.
		usageResp, usageErr = a.SendRequestContext(ctx, codexMethodAccountUsageRead, json.RawMessage(`{}`), timeout)
	}()
	wg.Wait()

	if rateErr != nil && !providerkit.HasJSONRPCErrorCode(rateErr, -32601) {
		return agent.UsageQuotaPollResult{}, fmt.Errorf("codex %s: %w", codexMethodAccountRateLimitsRead, rateErr)
	}
	if rateErr == nil {
		snaps, env, err := decodeCodexRateLimitsEnvelope(rateResp)
		if err != nil {
			return agent.UsageQuotaPollResult{}, fmt.Errorf("codex %s: decode response: %w", codexMethodAccountRateLimitsRead, err)
		}
		mergedSnaps = append(mergedSnaps, snaps...)
		if info, ok := parseCodexAccountInfo(env.Account); ok {
			a.recordAccountInfo(info)
			result.Account = &info
		}
	}

	if usageErr == nil {
		extraSnaps, extraEnv, decodeErr := decodeCodexRateLimitsEnvelope(usageResp)
		if decodeErr == nil {
			mergedSnaps = append(mergedSnaps, extraSnaps...)
			if info, ok := parseCodexAccountInfo(extraEnv.Account); ok {
				a.recordAccountInfo(info)
				result.Account = &info
			}
		}
	} else if rateErr != nil {
		return agent.UsageQuotaPollResult{}, fmt.Errorf("codex %s: %w", codexMethodAccountRateLimitsRead, rateErr)
	} else if !providerkit.HasJSONRPCErrorCode(usageErr, -32601) && ctx.Err() != nil {
		return agent.UsageQuotaPollResult{}, ctx.Err()
	}

	if len(mergedSnaps) > 0 {
		merged, observations, _ := a.mergeAndSummarizeCodexRateLimits(
			mergedSnaps,
			leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_ACTIVE_RPC,
			now,
		)
		result.Snapshots = deduplicateQuotaObservations(observations)
		if a.sink != nil {
			providerkit.ReplaceRateLimits(a.sink, merged)
		}
	}

	if result.Account == nil {
		if identityKey := a.currentAccountIdentityKey(); identityKey != "" {
			result.Account = &agent.UsageAccountInfo{IdentityKey: identityKey}
		}
	}
	return result, nil
}

// deduplicateQuotaObservations keeps the latest observation per BucketKey while
// preserving deterministic order when both rateLimits/read and usage/read report
// overlapping buckets.
func deduplicateQuotaObservations(in []agent.UsageQuotaObservation) []agent.UsageQuotaObservation {
	if len(in) <= 1 {
		return in
	}
	indexByKey := make(map[string]int, len(in))
	out := make([]agent.UsageQuotaObservation, 0, len(in))
	for _, obs := range in {
		if idx, exists := indexByKey[obs.BucketKey]; exists {
			// Merge banked_resets if the earlier entry had them and the later omitted them.
			if obs.BankedResets == 0 && out[idx].BankedResets > 0 {
				obs.BankedResets = out[idx].BankedResets
			}
			out[idx] = obs
			continue
		}
		indexByKey[obs.BucketKey] = len(out)
		out = append(out, obs)
	}
	return out
}

// --- Incremental disk history scanner ($CODEX_HOME/sessions + state_5.sqlite) ---

type codexScannedThreadMeta struct {
	id             string
	rolloutPath    string
	cwd            string
	model          string
	parentThreadID string
}

type codexThreadMetadataIndex struct {
	byID   map[string]codexScannedThreadMeta
	byPath map[string]codexScannedThreadMeta
}

func loadCodexThreadMetadataIndex(ctx context.Context, dbPath string) codexThreadMetadataIndex {
	idx := codexThreadMetadataIndex{
		byID:   make(map[string]codexScannedThreadMeta),
		byPath: make(map[string]codexScannedThreadMeta),
	}
	if dbPath == "" {
		return idx
	}
	if _, err := os.Stat(dbPath); err != nil {
		return idx
	}
	db, err := sqlitedb.OpenReadOnly(ctx, dbPath)
	if err != nil {
		slog.Debug("codex usage scan: skip unreadable state_5.sqlite", "path", dbPath, "error", err)
		return idx
	}
	defer func() { _ = db.Close() }()

	cols := make(map[string]bool)
	pragmaRows, err := db.QueryContext(ctx, `PRAGMA table_info(threads)`)
	if err != nil {
		return idx
	}
	for pragmaRows.Next() {
		var (
			cid        int
			name, kind string
			notNull    int
			dflt       any
			pk         int
		)
		if pragmaRows.Scan(&cid, &name, &kind, &notNull, &dflt, &pk) == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	_ = pragmaRows.Close()
	if !cols["id"] {
		return idx
	}

	selectCol := func(col string) string {
		if cols[col] {
			return "COALESCE(" + col + ", '')"
		}
		return "''"
	}
	query := fmt.Sprintf(
		"SELECT id, %s, %s, %s, %s FROM threads",
		selectCol("rollout_path"),
		selectCol("cwd"),
		selectCol("model"),
		selectCol("parent_thread_id"),
	)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		slog.Debug("codex usage scan: query threads failed", "path", dbPath, "error", err)
		return idx
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var m codexScannedThreadMeta
		if err := rows.Scan(&m.id, &m.rolloutPath, &m.cwd, &m.model, &m.parentThreadID); err != nil {
			continue
		}
		if m.id != "" {
			idx.byID[m.id] = m
		}
		if m.rolloutPath != "" {
			idx.byPath[filepath.Clean(m.rolloutPath)] = m
		}
	}
	return idx
}

func (idx codexThreadMetadataIndex) lookup(sessionID, filePath string) (codexScannedThreadMeta, bool) {
	if sessionID != "" {
		if m, ok := idx.byID[sessionID]; ok {
			return m, true
		}
	}
	if filePath != "" {
		if m, ok := idx.byPath[filepath.Clean(filePath)]; ok {
			return m, true
		}
	}
	return codexScannedThreadMeta{}, false
}

func isCodexRolloutFile(name string) bool {
	if strings.HasSuffix(name, ".jsonl.zst") {
		return true
	}
	return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl")
}

// scanCodexUsageHistory scans `$CODEX_HOME/sessions/**/rollout-*.jsonl` and
// `*.jsonl.zst` files alongside read-only `state_5.sqlite` thread metadata.
func scanCodexUsageHistory(
	ctx context.Context,
	q agent.UsageScanQuery,
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanResult, error) {
	sq := q.StoredSessionQuery()
	home := codexHome(sq)
	if home == "" {
		return agent.UsageScanResult{}, nil
	}
	sessionsRoot := filepath.Join(home, "sessions")
	if _, err := os.Stat(sessionsRoot); errors.Is(err, os.ErrNotExist) {
		return agent.UsageScanResult{}, nil
	} else if err != nil {
		return agent.UsageScanResult{}, err
	}

	metaIndex := loadCodexThreadMetadataIndex(ctx, codexStateDBPath(sq))

	var files []string
	walkErr := filepath.WalkDir(sessionsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		if isCodexRolloutFile(d.Name()) {
			files = append(files, path)
		}
		return nil
	})
	if walkErr != nil {
		return agent.UsageScanResult{}, walkErr
	}
	sort.Strings(files)

	seenDedupKeys := make(map[string]struct{})
	var updatedCursors []agent.UsageScanCursor

	wrappedEmit := func(rec agent.UsageRecord) error {
		if emit == nil {
			return nil
		}
		if err := emit(rec); err != nil {
			return codexScanEmitError{err: err}
		}
		return nil
	}
	wrappedEmitAccount := func(info agent.UsageAccountInfo) error {
		if emitAccount == nil {
			return nil
		}
		if err := emitAccount(info); err != nil {
			return codexScanEmitError{err: err}
		}
		return nil
	}

	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return agent.UsageScanResult{UpdatedCursors: updatedCursors}, err
		}
		cursor, changed, err := scanCodexRolloutFile(ctx, path, q.Cursors[path], metaIndex, seenDedupKeys, wrappedEmit, wrappedEmitAccount)
		if err != nil {
			if changed {
				updatedCursors = append(updatedCursors, cursor)
			}
			if ctx.Err() != nil {
				return agent.UsageScanResult{UpdatedCursors: updatedCursors}, ctx.Err()
			}
			var emitErr codexScanEmitError
			if errors.As(err, &emitErr) {
				return agent.UsageScanResult{UpdatedCursors: updatedCursors}, emitErr.err
			}
			slog.Warn("codex usage scan: skip rollout file", "path", path, "error", err)
			continue
		}
		if changed {
			updatedCursors = append(updatedCursors, cursor)
		}
	}

	return agent.UsageScanResult{UpdatedCursors: updatedCursors}, nil
}

type codexScanEmitError struct {
	err error
}

func (e codexScanEmitError) Error() string { return e.err.Error() }
func (e codexScanEmitError) Unwrap() error { return e.err }

type codexRolloutScanState struct {
	sessionID       string
	parentSessionID string
	subagentRole    string
	workingDir      string
	modelID         string
	accountKey      string
	lastRawSig      codexFiveBucketTokens
	hasLastRaw      bool
	lastTotalSig    codexFiveBucketTokens
	hasLastTotal    bool
}

func (st *codexRolloutScanState) applyMeta(meta codexScannedThreadMeta) {
	if st.sessionID == "" {
		st.sessionID = meta.id
	}
	if st.workingDir == "" {
		st.workingDir = meta.cwd
	}
	if st.modelID == "" {
		st.modelID = meta.model
	}
	if st.parentSessionID == "" {
		st.parentSessionID = meta.parentThreadID
	}
}

func scanCodexRolloutFile(
	ctx context.Context,
	path string,
	prev agent.UsageScanCursor,
	metaIndex codexThreadMetadataIndex,
	seenDedupKeys map[string]struct{},
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (agent.UsageScanCursor, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	if !info.Mode().IsRegular() {
		return agent.UsageScanCursor{}, false, nil
	}
	size := info.Size()
	mtimeNS := info.ModTime().UnixNano()
	compressed := strings.HasSuffix(path, ".jsonl.zst")
	hasPrev := prev.SourcePath == path

	// Unchanged files (including .jsonl.zst) skip cleanly before hashing,
	// decompression, or parsing.
	if hasPrev && prev.FileMtimeNS == mtimeNS && prev.GuardHash != "" {
		if compressed || prev.ByteOffset == size {
			return agent.UsageScanCursor{}, false, nil
		}
	}

	guardHash, err := providerkit.FileGuardHash(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}

	if hasPrev && prev.FileMtimeNS == mtimeNS && prev.GuardHash == guardHash {
		if compressed || prev.ByteOffset == size {
			return agent.UsageScanCursor{}, false, nil
		}
	}

	f, _, err := regularfile.Open(path)
	if err != nil {
		return agent.UsageScanCursor{}, false, err
	}
	defer func() { _ = f.Close() }()

	state := &codexRolloutScanState{}
	if meta, ok := metaIndex.lookup("", path); ok {
		state.applyMeta(meta)
	}

	if compressed {
		dec, err := zstd.NewReader(f)
		if err != nil {
			return agent.UsageScanCursor{}, false, fmt.Errorf("zstd reader: %w", err)
		}
		defer dec.Close()

		var skipLines int64
		if hasPrev && prev.GuardHash == guardHash && prev.LastRowID > 0 {
			skipLines = prev.LastRowID
		}
		lineCount, err := scanCodexJSONLStream(ctx, dec, path, metaIndex, state, 0, skipLines, seenDedupKeys, emit, emitAccount)
		if err != nil {
			return agent.UsageScanCursor{}, false, err
		}
		return agent.UsageScanCursor{
			SourcePath:  path,
			ByteOffset:  size,
			FileMtimeNS: mtimeNS,
			GuardHash:   guardHash,
			LastRowID:   lineCount,
		}, true, nil
	}

	// Plain .jsonl: resume by byte offset when the previously scanned prefix
	// (up to 4 KiB) is unchanged and the file grew.
	var resumeOffset int64
	var startLine int64
	if hasPrev && prev.ByteOffset > 0 && prev.ByteOffset <= size && prev.GuardHash != "" {
		if providerkit.FileGuardMatches(path, prev.ByteOffset, prev.GuardHash, guardHash) {
			resumeOffset = prev.ByteOffset
			startLine = prev.LastRowID
			// Peek session_meta from the beginning of the file so incremental
			// appends retain session/parent/cwd/model context even without state_5.sqlite.
			peekCodexRolloutHeader(f, metaIndex, state)
		}
		if _, err := f.Seek(resumeOffset, io.SeekStart); err != nil {
			return agent.UsageScanCursor{}, false, err
		}
	}

	lineCount, bytesRead, err := scanCodexJSONLBytes(ctx, f, path, metaIndex, state, startLine, seenDedupKeys, emit, emitAccount)
	finalOffset := resumeOffset + bytesRead
	finalHash := guardHash
	if finalOffset < size {
		if h, hErr := providerkit.FileGuardHashPrefix(path, finalOffset); hErr == nil {
			finalHash = h
		}
	}
	if err != nil {
		return agent.UsageScanCursor{
			SourcePath:  path,
			ByteOffset:  finalOffset,
			FileMtimeNS: mtimeNS,
			GuardHash:   finalHash,
			LastRowID:   lineCount,
		}, bytesRead > 0, err
	}
	return agent.UsageScanCursor{
		SourcePath:  path,
		ByteOffset:  finalOffset,
		FileMtimeNS: mtimeNS,
		GuardHash:   finalHash,
		LastRowID:   lineCount,
	}, true, nil
}

// peekCodexRolloutHeader reads the leading metadata lines (session_meta /
// turn_context) from an open plain .jsonl file before seeking to an incremental
// byte offset.
func peekCodexRolloutHeader(f *os.File, metaIndex codexThreadMetadataIndex, state *codexRolloutScanState) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return
	}
	reader := bufio.NewReader(f)
	for i := 0; i < 8; i++ {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			processCodexRolloutMetadataLine(line, metaIndex, state, nil)
		}
		if err != nil {
			break
		}
	}
}

func scanCodexJSONLStream(
	ctx context.Context,
	r io.Reader,
	path string,
	metaIndex codexThreadMetadataIndex,
	state *codexRolloutScanState,
	startLine int64,
	skipEmitThroughLine int64,
	seenDedupKeys map[string]struct{},
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (int64, error) {
	reader := bufio.NewReader(r)
	lineNum := startLine
	for {
		if err := ctx.Err(); err != nil {
			return lineNum, err
		}
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			lineNum++
			emitAllowed := lineNum > skipEmitThroughLine
			if err := processCodexRolloutLine(line, lineNum, path, metaIndex, state, emitAllowed, seenDedupKeys, emit, emitAccount); err != nil {
				return lineNum, err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return lineNum, readErr
		}
	}
	return lineNum, nil
}

func scanCodexJSONLBytes(
	ctx context.Context,
	r io.Reader,
	path string,
	metaIndex codexThreadMetadataIndex,
	state *codexRolloutScanState,
	startLine int64,
	seenDedupKeys map[string]struct{},
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) (int64, int64, error) {
	reader := bufio.NewReader(r)
	lineNum := startLine
	var consumed int64
	for {
		if err := ctx.Err(); err != nil {
			return lineNum, consumed, err
		}
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			hasNewline := line[len(line)-1] == '\n'
			// Only advance over an unterminated trailing line if it is valid JSON.
			if !hasNewline && !json.Valid(line) {
				break
			}
			lineNum++
			consumed += int64(len(line))
			if err := processCodexRolloutLine(line, lineNum, path, metaIndex, state, true, seenDedupKeys, emit, emitAccount); err != nil {
				return lineNum, consumed, err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return lineNum, consumed, readErr
		}
	}
	return lineNum, consumed, nil
}

type codexRolloutEnvelope struct {
	Timestamp       json.RawMessage     `json:"timestamp"`
	Type            string              `json:"type"`
	Payload         json.RawMessage     `json:"payload"`
	ResponseID      string              `json:"response_id"`
	ResponseIDCamel string              `json:"responseId"`
	ID              string              `json:"id"`
	Model           string              `json:"model"`
	Cwd             string              `json:"cwd"`
	Usage           *codexRawTokenUsage `json:"usage"`
	Response        *struct {
		ID        string              `json:"id"`
		Model     string              `json:"model"`
		CreatedAt json.RawMessage     `json:"created_at"`
		Usage     *codexRawTokenUsage `json:"usage"`
	} `json:"response"`
}

func processCodexRolloutMetadataLine(
	rawLine []byte,
	metaIndex codexThreadMetadataIndex,
	state *codexRolloutScanState,
	emitAccount func(agent.UsageAccountInfo) error,
) {
	var env codexRolloutEnvelope
	if json.Unmarshal(rawLine, &env) != nil {
		return
	}
	applyCodexRolloutMetadata(&env, metaIndex, state, emitAccount)
}

func applyCodexRolloutMetadata(
	env *codexRolloutEnvelope,
	metaIndex codexThreadMetadataIndex,
	state *codexRolloutScanState,
	emitAccount func(agent.UsageAccountInfo) error,
) bool {
	switch env.Type {
	case "session_meta":
		var meta struct {
			ID              string          `json:"id"`
			Cwd             string          `json:"cwd"`
			Model           string          `json:"model"`
			ParentThreadID  string          `json:"parent_thread_id"`
			ParentThreadCml string          `json:"parentThreadId"`
			SubagentRole    string          `json:"subagent_role"`
			AgentRole       string          `json:"agent_role"`
			AgentNickname   string          `json:"agent_nickname"`
			Account         json.RawMessage `json:"account"`
			Source          json.RawMessage `json:"source"`
		}
		if len(env.Payload) > 0 {
			_ = json.Unmarshal(env.Payload, &meta)
		}
		if id := cmp.Or(strings.TrimSpace(meta.ID), strings.TrimSpace(env.ID)); id != "" {
			state.sessionID = id
			if dbMeta, ok := metaIndex.lookup(id, ""); ok {
				state.applyMeta(dbMeta)
			}
		}
		if cwd := cmp.Or(strings.TrimSpace(meta.Cwd), strings.TrimSpace(env.Cwd)); cwd != "" {
			state.workingDir = cwd
		}
		if model := cmp.Or(strings.TrimSpace(meta.Model), strings.TrimSpace(env.Model)); model != "" {
			state.modelID = model
		}
		if parent := cmp.Or(strings.TrimSpace(meta.ParentThreadID), strings.TrimSpace(meta.ParentThreadCml)); parent != "" {
			state.parentSessionID = parent
		}
		if role := cmp.Or(strings.TrimSpace(meta.SubagentRole), strings.TrimSpace(meta.AgentRole), strings.TrimSpace(meta.AgentNickname)); role != "" {
			state.subagentRole = role
		}
		if providerkit.RawKindOf(meta.Source) == providerkit.RawValue {
			var src struct {
				Subagent *struct {
					ThreadSpawn *struct {
						ParentThreadID string `json:"parent_thread_id"`
						AgentRole      string `json:"agent_role"`
						AgentNickname  string `json:"agent_nickname"`
						AgentPath      string `json:"agent_path"`
					} `json:"thread_spawn"`
				} `json:"subagent"`
			}
			if json.Unmarshal(meta.Source, &src) == nil && src.Subagent != nil && src.Subagent.ThreadSpawn != nil {
				spawn := src.Subagent.ThreadSpawn
				if spawn.ParentThreadID != "" {
					state.parentSessionID = spawn.ParentThreadID
				}
				if role := cmp.Or(spawn.AgentRole, spawn.AgentNickname, codexAgentPathTitle(spawn.AgentPath)); role != "" {
					state.subagentRole = role
				}
			}
		}
		if info, ok := parseCodexAccountInfo(meta.Account); ok {
			state.accountKey = info.IdentityKey
			if emitAccount != nil {
				_ = emitAccount(info)
			}
		}
		return true

	case "turn_context":
		var tc struct {
			Cwd   string `json:"cwd"`
			Model string `json:"model"`
		}
		if len(env.Payload) > 0 && json.Unmarshal(env.Payload, &tc) == nil {
			if strings.TrimSpace(tc.Cwd) != "" {
				state.workingDir = strings.TrimSpace(tc.Cwd)
			}
			if strings.TrimSpace(tc.Model) != "" {
				state.modelID = strings.TrimSpace(tc.Model)
			}
		}
		return true

	case "account", "account_updated", "account/updated":
		raw := env.Payload
		if len(raw) == 0 {
			return true
		}
		if info, ok := parseCodexAccountInfo(raw); ok {
			state.accountKey = info.IdentityKey
			if emitAccount != nil {
				_ = emitAccount(info)
			}
		}
		return true
	}
	return false
}

func processCodexRolloutLine(
	rawLine []byte,
	lineNum int64,
	path string,
	metaIndex codexThreadMetadataIndex,
	state *codexRolloutScanState,
	emitAllowed bool,
	seenDedupKeys map[string]struct{},
	emit func(agent.UsageRecord) error,
	emitAccount func(agent.UsageAccountInfo) error,
) error {
	trimmed := strings.TrimSpace(string(rawLine))
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var env codexRolloutEnvelope
	if json.Unmarshal(rawLine, &env) != nil {
		return nil
	}
	if applyCodexRolloutMetadata(&env, metaIndex, state, emitAccount) {
		return nil
	}
	if !emitAllowed || emit == nil {
		return nil
	}

	var (
		buckets    codexFiveBucketTokens
		dedupKey   string
		modelID    string
		occurredAt time.Time
		isRaw      bool
	)

	if t, ok := parseCodexTimestamp(env.Timestamp); ok {
		occurredAt = t
	}

	switch env.Type {
	case "raw_response", "response.completed", codexMethodRawResponseCompleted:
		isRaw = true
		var payload struct {
			ResponseID      string              `json:"response_id"`
			ResponseIDCamel string              `json:"responseId"`
			ID              string              `json:"id"`
			Model           string              `json:"model"`
			CreatedAt       json.RawMessage     `json:"created_at"`
			Usage           *codexRawTokenUsage `json:"usage"`
			Response        *struct {
				ID        string              `json:"id"`
				Model     string              `json:"model"`
				CreatedAt json.RawMessage     `json:"created_at"`
				Usage     *codexRawTokenUsage `json:"usage"`
			} `json:"response"`
		}
		if len(env.Payload) > 0 {
			_ = json.Unmarshal(env.Payload, &payload)
		}
		rawUsage := payload.Usage
		if rawUsage == nil && payload.Response != nil {
			rawUsage = payload.Response.Usage
		}
		if rawUsage == nil {
			rawUsage = env.Usage
		}
		if rawUsage == nil && env.Response != nil {
			rawUsage = env.Response.Usage
		}
		buckets = rawUsage.normalize()
		dedupKey = cmp.Or(
			strings.TrimSpace(payload.ResponseID),
			strings.TrimSpace(payload.ResponseIDCamel),
			strings.TrimSpace(env.ResponseID),
			strings.TrimSpace(env.ResponseIDCamel),
		)
		if dedupKey == "" && payload.Response != nil {
			dedupKey = strings.TrimSpace(payload.Response.ID)
		}
		if dedupKey == "" && env.Response != nil {
			dedupKey = strings.TrimSpace(env.Response.ID)
		}
		if dedupKey == "" {
			dedupKey = cmp.Or(strings.TrimSpace(payload.ID), strings.TrimSpace(env.ID))
		}
		modelID = cmp.Or(strings.TrimSpace(payload.Model), strings.TrimSpace(env.Model))
		if modelID == "" && payload.Response != nil {
			modelID = strings.TrimSpace(payload.Response.Model)
		}
		if modelID == "" && env.Response != nil {
			modelID = strings.TrimSpace(env.Response.Model)
		}
		if occurredAt.IsZero() {
			if t, ok := parseCodexTimestamp(payload.CreatedAt); ok {
				occurredAt = t
			} else if payload.Response != nil {
				if t, ok := parseCodexTimestamp(payload.Response.CreatedAt); ok {
					occurredAt = t
				}
			} else if env.Response != nil {
				if t, ok := parseCodexTimestamp(env.Response.CreatedAt); ok {
					occurredAt = t
				}
			}
		}

	case "event_msg":
		var payload struct {
			Type            string              `json:"type"`
			ResponseID      string              `json:"response_id"`
			ResponseIDCamel string              `json:"responseId"`
			Model           string              `json:"model"`
			Usage           *codexRawTokenUsage `json:"usage"`
			Response        *struct {
				ID    string              `json:"id"`
				Model string              `json:"model"`
				Usage *codexRawTokenUsage `json:"usage"`
			} `json:"response"`
			Info *struct {
				LastTokenUsage  *codexRawTokenUsage `json:"last_token_usage"`
				TotalTokenUsage *codexRawTokenUsage `json:"total_token_usage"`
			} `json:"info"`
		}
		if len(env.Payload) == 0 || json.Unmarshal(env.Payload, &payload) != nil {
			return nil
		}
		switch payload.Type {
		case "raw_response", "response.completed", codexMethodRawResponseCompleted:
			isRaw = true
			rawUsage := payload.Usage
			if rawUsage == nil && payload.Response != nil {
				rawUsage = payload.Response.Usage
			}
			buckets = rawUsage.normalize()
			dedupKey = cmp.Or(strings.TrimSpace(payload.ResponseID), strings.TrimSpace(payload.ResponseIDCamel))
			if dedupKey == "" && payload.Response != nil {
				dedupKey = strings.TrimSpace(payload.Response.ID)
			}
			modelID = strings.TrimSpace(payload.Model)
			if modelID == "" && payload.Response != nil {
				modelID = strings.TrimSpace(payload.Response.Model)
			}

		case "token_count":
			if payload.Info == nil || payload.Info.LastTokenUsage == nil {
				return nil
			}
			buckets = payload.Info.LastTokenUsage.normalize()
			if buckets.isZero() {
				return nil
			}
			dedupKey = cmp.Or(strings.TrimSpace(payload.ResponseID), strings.TrimSpace(payload.ResponseIDCamel))
			modelID = strings.TrimSpace(payload.Model)

			if payload.Info.TotalTokenUsage != nil {
				totalSig := payload.Info.TotalTokenUsage.normalize()
				if !totalSig.isZero() {
					if state.hasLastTotal && state.lastTotalSig == totalSig {
						return nil
					}
					state.lastTotalSig = totalSig
					state.hasLastTotal = true
					if dedupKey == "" {
						sessionID := codexEffectiveRolloutSessionID(state.sessionID, path)
						dedupKey = fmt.Sprintf("%s:tc:%d:%d:%d:%d:%d",
							sessionID,
							totalSig.uncachedInput,
							totalSig.cacheRead,
							totalSig.cacheWrite,
							totalSig.nonReasoningOutput,
							totalSig.reasoning,
						)
					}
				}
			}
			// Suppress companion token_count (without response_id) when an
			// immediately preceding raw_response in the same rollout already
			// emitted the exact same 5-bucket usage.
			if payload.ResponseID == "" && payload.ResponseIDCamel == "" && state.hasLastRaw && state.lastRawSig == buckets {
				state.hasLastRaw = false
				return nil
			}

		default:
			return nil
		}

	default:
		return nil
	}

	if buckets.isZero() {
		return nil
	}
	if isRaw {
		state.lastRawSig = buckets
		state.hasLastRaw = true
	}

	sessionID := codexEffectiveRolloutSessionID(state.sessionID, path)
	if dedupKey == "" {
		dedupKey = sessionID + ":line:" + strconv.FormatInt(lineNum, 10)
	}
	if _, dup := seenDedupKeys[dedupKey]; dup {
		return nil
	}
	seenDedupKeys[dedupKey] = struct{}{}

	if modelID == "" {
		modelID = state.modelID
	}

	return emit(agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           sessionID,
		ParentSessionID:          state.parentSessionID,
		SubagentRole:             state.subagentRole,
		AccountIdentityKey:       state.accountKey,
		ModelID:                  modelID,
		WorkingDir:               state.workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      buckets.uncachedInput,
		CacheReadTokens:          buckets.cacheRead,
		CacheWriteTokens:         buckets.cacheWrite,
		NonReasoningOutputTokens: buckets.nonReasoningOutput,
		ReasoningTokens:          buckets.reasoning,
		CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
	})
}

func codexEffectiveRolloutSessionID(sessionID, path string) string {
	if sessionID != "" {
		return sessionID
	}
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, ".zst")
	base = strings.TrimSuffix(base, ".jsonl")
	return base
}
