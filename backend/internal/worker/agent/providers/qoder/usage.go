package qoder

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const qoderCreditsUnit = "qoder_credits"

type qoderTokenUsage struct {
	ContextUsageRatio *float64 `json:"context_usage_ratio"`
	ContextWindow     int64    `json:"context_window"`
	InputTokens       int64    `json:"input_tokens"`
	OutputTokens      int64    `json:"output_tokens"`
	CacheWriteTokens  int64    `json:"cache_creation_input_tokens"`
	CacheReadTokens   int64    `json:"cache_read_input_tokens"`
	ReasoningTokens   int64    `json:"reasoning_tokens"`
	ThinkingTokens    int64    `json:"thinking_tokens"`
}

type qoderModelUsageEntry struct {
	InputTokensCamel   int64    `json:"inputTokens"`
	InputTokensSnake   int64    `json:"input_tokens"`
	OutputTokensCamel  int64    `json:"outputTokens"`
	OutputTokensSnake  int64    `json:"output_tokens"`
	CacheReadCamel     int64    `json:"cacheReadInputTokens"`
	CacheReadSnake     int64    `json:"cache_read_input_tokens"`
	CacheWriteCamel    int64    `json:"cacheCreationInputTokens"`
	CacheWriteSnake    int64    `json:"cache_creation_input_tokens"`
	ReasoningCamel     int64    `json:"reasoningTokens"`
	ReasoningSnake     int64    `json:"reasoning_tokens"`
	ThinkingCamel      int64    `json:"thinkingTokens"`
	ThinkingSnake      int64    `json:"thinking_tokens"`
	ContextWindowCamel int64    `json:"contextWindow"`
	ContextWindowSnake int64    `json:"context_window"`
	Credits            *float64 `json:"credits"`
	TotalCreditsCamel  *float64 `json:"totalCredits"`
	TotalCreditsSnake  *float64 `json:"total_credits"`
}

func (e qoderModelUsageEntry) tokens() qoderTokenUsage {
	return qoderTokenUsage{
		ContextWindow:    firstPositive(e.ContextWindowCamel, e.ContextWindowSnake),
		InputTokens:      firstPositive(e.InputTokensCamel, e.InputTokensSnake),
		OutputTokens:     firstPositive(e.OutputTokensCamel, e.OutputTokensSnake),
		CacheReadTokens:  firstPositive(e.CacheReadCamel, e.CacheReadSnake),
		CacheWriteTokens: firstPositive(e.CacheWriteCamel, e.CacheWriteSnake),
		ReasoningTokens:  firstPositive(e.ReasoningCamel, e.ReasoningSnake),
		ThinkingTokens:   firstPositive(e.ThinkingCamel, e.ThinkingSnake),
	}
}

func (e qoderModelUsageEntry) creditsValue() float64 {
	for _, ptr := range []*float64{e.TotalCreditsCamel, e.TotalCreditsSnake, e.Credits} {
		if ptr != nil && isValidNonNegativeFloat(*ptr) && *ptr > 0 {
			return *ptr
		}
	}
	return 0
}

type qoderResultUsageFrame struct {
	SessionIDSnake  string                          `json:"session_id"`
	SessionIDCamel  string                          `json:"sessionId"`
	UUID            string                          `json:"uuid"`
	RequestIDSnake  string                          `json:"request_id"`
	RequestIDCamel  string                          `json:"requestId"`
	Model           string                          `json:"model"`
	Cwd             string                          `json:"cwd"`
	Timestamp       json.RawMessage                 `json:"timestamp"`
	DurationMS      int64                           `json:"duration_ms"`
	DurationAPIMS   int64                           `json:"duration_api_ms"`
	TotalCredits    *float64                        `json:"total_credits"`
	TotalCreditsCml *float64                        `json:"totalCredits"`
	Usage           *qoderTokenUsage                `json:"usage"`
	ModelUsageCamel map[string]qoderModelUsageEntry `json:"modelUsage"`
	ModelUsageSnake map[string]qoderModelUsageEntry `json:"model_usage"`
}

func (f qoderResultUsageFrame) modelUsage() map[string]qoderModelUsageEntry {
	if len(f.ModelUsageCamel) > 0 {
		return f.ModelUsageCamel
	}
	return f.ModelUsageSnake
}

func (f qoderResultUsageFrame) totalCredits() float64 {
	for _, ptr := range []*float64{f.TotalCredits, f.TotalCreditsCml} {
		if ptr != nil && isValidNonNegativeFloat(*ptr) && *ptr > 0 {
			return *ptr
		}
	}
	return 0
}

func (u qoderTokenUsage) hasExposedTokens() bool {
	return u.InputTokens > 0 || u.OutputTokens > 0 || u.CacheReadTokens > 0 ||
		u.CacheWriteTokens > 0 || u.ReasoningTokens > 0 || u.ThinkingTokens > 0
}

func (u qoderTokenUsage) normalizedBuckets() (uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning int64) {
	uncachedInput = max(0, u.InputTokens)
	cacheRead = max(0, u.CacheReadTokens)
	cacheWrite = max(0, u.CacheWriteTokens)
	reasoning = max(0, firstPositive(u.ReasoningTokens, u.ThinkingTokens))
	if reasoning > 0 {
		nonReasoningOutput = providerkit.NormalizeReasoningInclusiveOutput(u.OutputTokens, reasoning)
	} else {
		nonReasoningOutput = max(0, u.OutputTokens)
	}
	return uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning
}

// broadcastContextUsage projects Qoder's context ratio and exposed token counts
// onto session info, and records durable turn usage (tokens + qoder_credits).
func (a *Agent) broadcastContextUsage(raw []byte) {
	var frame qoderResultUsageFrame
	if json.Unmarshal(raw, &frame) != nil {
		return
	}

	a.mu.Lock()
	sessionID := cmp.Or(frame.SessionIDSnake, frame.SessionIDCamel, a.sessionID)
	currentModel := a.model
	accountIdentityKey := a.accountIdentityKey
	workingDir := a.opts.WorkingDir
	a.mu.Unlock()

	modelUsage := frame.modelUsage()
	contextTokens, contextWindow := resolveQoderContextMetrics(frame.Usage, modelUsage)

	payload := map[string]any{}
	if frame.Usage != nil && frame.Usage.ContextUsageRatio != nil {
		ratio := *frame.Usage.ContextUsageRatio
		if isValidNonNegativeFloat(ratio) {
			payload[contracts.ContextUsageFieldUsagePercent] = math.Min(ratio, 1) * 100
		}
	}
	if contextTokens.hasExposedTokens() {
		providerkit.ContextTokenCounts{
			Input:      max(0, contextTokens.InputTokens),
			CacheWrite: max(0, contextTokens.CacheWriteTokens),
			CacheRead:  max(0, contextTokens.CacheReadTokens),
			Output:     max(0, contextTokens.OutputTokens),
		}.Into(payload)
	}
	if contextWindow > 0 {
		payload[contracts.ContextUsageFieldContextWindow] = contextWindow
	}
	if len(payload) > 0 {
		a.sink.BroadcastSessionInfo(map[string]any{
			contracts.SessionInfoKeyContextUsage: payload,
		})
	}

	records := qoderUsageRecordsFromResult(raw, frame, sessionID, currentModel, accountIdentityKey, cmp.Or(frame.Cwd, workingDir), a.Clock().Now().UTC())
	for _, rec := range records {
		a.sink.RecordUsage(rec)
	}
}

func resolveQoderContextMetrics(top *qoderTokenUsage, modelUsage map[string]qoderModelUsageEntry) (qoderTokenUsage, int64) {
	var tokens qoderTokenUsage
	var window int64
	if top != nil {
		tokens = *top
		window = top.ContextWindow
	}
	if len(modelUsage) == 0 {
		return tokens, window
	}
	names := make([]string, 0, len(modelUsage))
	for name := range modelUsage {
		names = append(names, name)
	}
	slices.Sort(names)

	var summed qoderTokenUsage
	for _, name := range names {
		t := modelUsage[name].tokens()
		summed.InputTokens += max(0, t.InputTokens)
		summed.OutputTokens += max(0, t.OutputTokens)
		summed.CacheReadTokens += max(0, t.CacheReadTokens)
		summed.CacheWriteTokens += max(0, t.CacheWriteTokens)
		summed.ReasoningTokens += max(0, t.ReasoningTokens)
		summed.ThinkingTokens += max(0, t.ThinkingTokens)
		if window <= 0 && t.ContextWindow > 0 {
			window = t.ContextWindow
		}
	}
	if !tokens.hasExposedTokens() && summed.hasExposedTokens() {
		tokens = summed
	}
	return tokens, window
}

func qoderUsageRecordsFromResult(
	raw []byte,
	frame qoderResultUsageFrame,
	sessionID string,
	fallbackModel string,
	accountIdentityKey string,
	workingDir string,
	fallbackTime time.Time,
) []agent.UsageRecord {
	recordID := cmp.Or(strings.TrimSpace(frame.UUID), strings.TrimSpace(frame.RequestIDSnake), strings.TrimSpace(frame.RequestIDCamel))
	if recordID == "" {
		sum := sha256.Sum256(raw)
		recordID = "result:" + hex.EncodeToString(sum[:8])
	}
	baseDedupKey := qoderDedupKey(sessionID, recordID)
	occurredAt := parseQoderTimestamp(frame.Timestamp, fallbackTime)
	latencyMS := firstPositive(frame.DurationMS, frame.DurationAPIMS)
	totalCredits := frame.totalCredits()
	modelUsage := frame.modelUsage()

	if len(modelUsage) > 0 {
		names := make([]string, 0, len(modelUsage))
		anyEntryCredits := false
		for name, entry := range modelUsage {
			names = append(names, name)
			if entry.creditsValue() > 0 {
				anyEntryCredits = true
			}
		}
		slices.Sort(names)

		records := make([]agent.UsageRecord, 0, len(names))
		creditsAssigned := false
		for _, name := range names {
			entry := modelUsage[name]
			toks := entry.tokens()
			if len(names) == 1 && !toks.hasExposedTokens() && frame.Usage != nil {
				toks = *frame.Usage
			}
			credits := entry.creditsValue()
			if !anyEntryCredits && !creditsAssigned && totalCredits > 0 {
				credits = totalCredits
				creditsAssigned = true
			}
			if !toks.hasExposedTokens() && credits <= 0 {
				continue
			}
			dedupKey := baseDedupKey
			if len(names) > 1 {
				dedupKey = baseDedupKey + ":" + name
			}
			records = append(records, buildQoderUsageRecord(
				dedupKey, sessionID, "", "", accountIdentityKey, name, workingDir, occurredAt, toks, credits, latencyMS,
			))
		}
		return records
	}

	var toks qoderTokenUsage
	if frame.Usage != nil {
		toks = *frame.Usage
	}
	if !toks.hasExposedTokens() && totalCredits <= 0 {
		return nil
	}
	modelID := cmp.Or(strings.TrimSpace(frame.Model), strings.TrimSpace(fallbackModel))
	return []agent.UsageRecord{
		buildQoderUsageRecord(
			baseDedupKey, sessionID, "", "", accountIdentityKey, modelID, workingDir, occurredAt, toks, totalCredits, latencyMS,
		),
	}
}

func buildQoderUsageRecord(
	dedupKey string,
	sessionID string,
	parentSessionID string,
	subagentRole string,
	accountIdentityKey string,
	modelID string,
	workingDir string,
	occurredAt time.Time,
	toks qoderTokenUsage,
	credits float64,
	latencyMS int64,
) agent.UsageRecord {
	uncachedInput, cacheRead, cacheWrite, nonReasoningOutput, reasoning := toks.normalizedBuckets()
	rec := agent.UsageRecord{
		DedupKey:                 dedupKey,
		AgentSessionID:           sessionID,
		ParentSessionID:          parentSessionID,
		SubagentRole:             subagentRole,
		AccountIdentityKey:       accountIdentityKey,
		ModelID:                  modelID,
		WorkingDir:               workingDir,
		OccurredAt:               occurredAt,
		UncachedInputTokens:      uncachedInput,
		CacheReadTokens:          cacheRead,
		CacheWriteTokens:         cacheWrite,
		NonReasoningOutputTokens: nonReasoningOutput,
		ReasoningTokens:          reasoning,
		CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
		LatencyMS:                max(0, latencyMS),
	}
	if credits > 0 {
		rec.CreditsAmountMicros = floatToMicros(credits)
		rec.CreditsUnit = qoderCreditsUnit
		rec.CostSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY
	}
	return rec
}

func qoderDedupKey(sessionID, recordID string) string {
	sessionID = strings.TrimSpace(sessionID)
	recordID = strings.TrimSpace(recordID)
	if sessionID != "" {
		return sessionID + ":" + recordID
	}
	return recordID
}

func parseQoderTimestamp(raw json.RawMessage, fallback time.Time) time.Time {
	return providerkit.ParseFlexibleTimestamp(raw, fallback)
}

func firstPositive(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

func isValidNonNegativeFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func floatToMicros(v float64) int64 {
	return providerkit.FloatToMicros(v)
}
