package pi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const piSessionStatsMaxWait = 2 * time.Second

type piAssistantUsage struct {
	Input           int64 `json:"input"`
	Output          int64 `json:"output"`
	Reasoning       int64 `json:"reasoning"`
	ReasoningTokens int64 `json:"reasoningTokens"`
	CacheRead       int64 `json:"cacheRead"`
	CacheWrite      int64 `json:"cacheWrite"`
	TotalTokens     int64 `json:"totalTokens"`
	Cost            struct {
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cacheRead"`
		CacheWrite float64 `json:"cacheWrite"`
		Total      float64 `json:"total"`
	} `json:"cost"`
}

func (u piAssistantUsage) reasoningTokens() int64 {
	if u.Reasoning > 0 {
		return u.Reasoning
	}
	return max(0, u.ReasoningTokens)
}

func (u piAssistantUsage) hasUsage() bool {
	return u.Input > 0 || u.Output > 0 || u.CacheRead > 0 || u.CacheWrite > 0 || u.reasoningTokens() > 0 || u.Cost.Total > 0
}

func piUSDToMicros(usd float64) int64 {
	return providerkit.FloatToMicros(usd)
}

func piJoinModelID(provider, model string) string {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	if provider == "" || strings.Contains(model, "/") {
		return model
	}
	return provider + "/" + model
}

func piServingModelID(api, model string) string {
	api = strings.TrimSpace(api)
	model = strings.TrimSpace(model)
	if api == "" {
		return ""
	}
	if model == "" {
		return api
	}
	return api + "/" + model
}

func piAccountInfo(provider, api string) agent.UsageAccountInfo {
	prov := strings.ToLower(strings.TrimSpace(provider))
	apiName := strings.TrimSpace(api)
	identityKey := "pi:payg"
	displayLabel := "Pi PAYG"
	if prov != "" {
		identityKey = "pi:payg:" + prov
		displayLabel = "Pi (" + prov + ")"
	}
	return agent.UsageAccountInfo{
		IdentityKey:  identityKey,
		DisplayLabel: displayLabel,
		PlanTier:     "payg",
		AuthMode:     cmp.Or(apiName, "payg"),
	}
}

func piParseTimestamp(raw json.RawMessage) (time.Time, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return time.Time{}, false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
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
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			return piUnixToTime(n), true
		}
		return time.Time{}, false
	}
	var num float64
	if json.Unmarshal(raw, &num) == nil && num > 0 && !math.IsNaN(num) && !math.IsInf(num, 0) {
		return piUnixToTime(int64(num)), true
	}
	return time.Time{}, false
}

func piUnixToTime(n int64) time.Time {
	// Values >= 1e12 are Unix milliseconds (Pi emits Date.now() in ms); smaller
	// positive values are Unix seconds.
	if n >= 1_000_000_000_000 {
		return time.UnixMilli(n).UTC()
	}
	return time.Unix(n, 0).UTC()
}

func piDedupKey(entryID, sessionID, responseID string, msgTime time.Time, hasMsgTime bool, fallbackTime time.Time, fallbackSeq uint64) string {
	if id := strings.TrimSpace(entryID); id != "" {
		return id
	}
	sessionID = strings.TrimSpace(sessionID)
	responseID = strings.TrimSpace(responseID)
	if responseID != "" || hasMsgTime {
		tsPart := ""
		if hasMsgTime {
			tsPart = strconv.FormatInt(msgTime.UnixMilli(), 10)
		}
		return sessionID + ":" + responseID + ":" + tsPart
	}
	return fmt.Sprintf("%s::%d:%d", sessionID, fallbackTime.UnixMilli(), fallbackSeq)
}

type piUsageRecordParams struct {
	DedupKey        string
	SessionID       string
	ParentSessionID string
	SubagentRole    string
	AccountKey      string
	Provider        string
	API             string
	Model           string
	WorkingDir      string
	OccurredAt      time.Time
	DurationMs      int64
	Usage           piAssistantUsage
}

func piBuildUsageRecord(p piUsageRecordParams) agent.UsageRecord {
	reasoning := p.Usage.reasoningTokens()
	nonReasoningOut := providerkit.NormalizeReasoningInclusiveOutput(p.Usage.Output, reasoning)
	costMicros := piUSDToMicros(p.Usage.Cost.Total)
	costSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
	if costMicros > 0 {
		costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED
	}
	return agent.UsageRecord{
		DedupKey:                 p.DedupKey,
		AgentSessionID:           strings.TrimSpace(p.SessionID),
		ParentSessionID:          strings.TrimSpace(p.ParentSessionID),
		SubagentRole:             strings.TrimSpace(p.SubagentRole),
		AccountIdentityKey:       strings.TrimSpace(p.AccountKey),
		ModelID:                  piJoinModelID(p.Provider, p.Model),
		ServingModelID:           piServingModelID(p.API, p.Model),
		WorkingDir:               strings.TrimSpace(p.WorkingDir),
		OccurredAt:               p.OccurredAt.UTC(),
		UncachedInputTokens:      max(0, p.Usage.Input),
		CacheReadTokens:          max(0, p.Usage.CacheRead),
		CacheWriteTokens:         max(0, p.Usage.CacheWrite),
		NonReasoningOutputTokens: nonReasoningOut,
		ReasoningTokens:          reasoning,
		CostUSDMicros:            costMicros,
		CostSource:               costSource,
		LatencyMS:                max(0, p.DurationMs),
	}
}

type piSessionStats struct {
	SessionFile string `json:"sessionFile"`
	SessionID   string `json:"sessionId"`
	Tokens      struct {
		Input      int64 `json:"input"`
		Output     int64 `json:"output"`
		CacheRead  int64 `json:"cacheRead"`
		CacheWrite int64 `json:"cacheWrite"`
		Total      int64 `json:"total"`
	} `json:"tokens"`
	Cost         float64 `json:"cost"`
	ContextUsage *struct {
		Tokens        *int64   `json:"tokens"`
		ContextWindow int64    `json:"contextWindow"`
		Percent       *float64 `json:"percent"`
	} `json:"contextUsage"`
}

// piUsageSnapshot holds cumulative cost and context usage.
// Constructors copy the context map so publication cannot change agent state.
// Serialize metadata before sending its context map to a consumer.
type piUsageSnapshot struct {
	TotalCostUsd float64
	HasTotalCost bool
	ContextUsage map[string]any
}

func piSessionStatsTimeout(base time.Duration) time.Duration {
	if base <= 0 || base > piSessionStatsMaxWait {
		return piSessionStatsMaxWait
	}
	return base
}

func (s piUsageSnapshot) sessionInfo() map[string]interface{} {
	info := map[string]interface{}{}
	if s.HasTotalCost {
		info[contracts.SessionInfoKeyTotalCostUsd] = s.TotalCostUsd
	}
	if len(s.ContextUsage) > 0 {
		// Single-use snapshot: hand the ContextUsage map directly to
		// the broadcast payload. The snapshot was built from a cloned
		// map, so the agent's latestContextUsage stays isolated.
		info[contracts.SessionInfoKeyContextUsage] = s.ContextUsage
	}
	return info
}

func piContextUsageFromAssistantUsage(usage piAssistantUsage, contextWindow int64) map[string]any {
	if usage.Input == 0 && usage.Output == 0 && usage.CacheRead == 0 && usage.CacheWrite == 0 {
		return nil
	}
	ctx := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{
		Input:      usage.Input,
		CacheWrite: usage.CacheWrite,
		CacheRead:  usage.CacheRead,
		Output:     usage.Output,
	})
	if contextWindow > 0 {
		ctx[contracts.ContextUsageFieldContextWindow] = contextWindow
	}
	return ctx
}

func piSnapshotFromStats(stats piSessionStats) piUsageSnapshot {
	snap := piUsageSnapshot{}
	if stats.Cost > 0 {
		snap.TotalCostUsd = stats.Cost
		snap.HasTotalCost = true
	}
	if stats.ContextUsage != nil && stats.ContextUsage.Tokens != nil && *stats.ContextUsage.Tokens > 0 {
		// The session stats give the total the context holds and no per-request
		// breakdown, so the four counts stay zero and the popover shows a row
		// rather than a blank.
		ctx := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{})
		ctx[contracts.ContextUsageFieldContextTokens] = *stats.ContextUsage.Tokens
		if stats.ContextUsage.ContextWindow > 0 {
			ctx[contracts.ContextUsageFieldContextWindow] = stats.ContextUsage.ContextWindow
		}
		snap.ContextUsage = ctx
	}
	return snap
}

// piAgentEndContent stores measured usage separately from the native turn envelope.
func piAgentEndContent(raw []byte, snap piUsageSnapshot, durationMs *int64) agent.MessageContent {
	content := agent.MessageContent{Original: raw}
	var header struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &header) != nil || header.Type != contracts.PiEventAgentEnd {
		return content
	}
	content.Metadata = piUsageMetadata(snap, durationMs)
	return content
}

// piUsageMetadata encodes only fields that LeapMux calculates.
func piUsageMetadata(snap piUsageSnapshot, durationMs *int64) []byte {
	fields := snap.sessionInfo()
	if durationMs != nil {
		fields[contracts.MessageMetadataFieldDurationMs] = *durationMs
	}
	if len(fields) == 0 {
		return nil
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		slog.Warn("encode pi usage supplement", "error", err)
		return nil
	}
	return encoded
}

func (a *Agent) canRequestPiSessionStats() bool {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.HasStdin() && !a.StoppedLocked()
}

// snapshotLocked builds a usage snapshot from the agent's current
// state. Caller must hold a.Mu.
func (a *Agent) snapshotLocked() piUsageSnapshot {
	snap := piUsageSnapshot{ContextUsage: maps.Clone(a.latestContextUsage)}
	if a.sessionCostKnown && a.sessionCostUsd > 0 {
		snap.TotalCostUsd = a.sessionCostUsd
		snap.HasTotalCost = true
	}
	return snap
}

func (a *Agent) currentPiUsageSnapshot() piUsageSnapshot {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.snapshotLocked()
}

func (a *Agent) currentPiContextWindow() int64 {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if cw, _ := a.latestContextUsage[contracts.ContextUsageFieldContextWindow].(int64); cw > 0 {
		return cw
	}
	for _, model := range a.availableModels {
		if model.GetId() == a.model && model.GetContextWindow() > 0 {
			return model.GetContextWindow()
		}
	}
	return 0
}

func (a *Agent) recordPiAssistantUsage(usage piAssistantUsage, contextUsage map[string]any) piUsageSnapshot {
	a.Mu.Lock()
	defer a.Mu.Unlock()

	if usage.Cost.Total > 0 {
		a.sessionCostUsd += usage.Cost.Total
		a.sessionCostKnown = true
	}
	if len(contextUsage) > 0 {
		a.latestContextUsage = maps.Clone(contextUsage)
	}
	a.usageGeneration++

	return a.snapshotLocked()
}

func (a *Agent) applyPiSessionStats(stats piSessionStats, generation uint64, expectedSessionID string) (piUsageSnapshot, bool) {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	a.goal.publishMu.Lock()
	defer a.goal.publishMu.Unlock()
	a.Mu.Lock()
	if a.goal.stopping || a.StoppedLocked() || a.IsDiscardingOutput() || (a.sessionID != expectedSessionID && stats.SessionID != a.sessionID) {
		a.Mu.Unlock()
		return piUsageSnapshot{}, false
	}
	newSession := stats.SessionID != "" && stats.SessionID != a.sessionID
	if !newSession && a.usageGeneration != generation {
		// A newer assistant message was observed while the RPC was in flight.
		// Avoid overwriting local live usage with a potentially stale stats
		// response from the previous turn.
		a.Mu.Unlock()
		return piUsageSnapshot{}, false
	}
	update := a.applyPiSessionIdentityLocked(stats.SessionID, stats.SessionFile)
	snap := piSnapshotFromStats(stats)
	if newSession {
		// The replacement session's snapshot supersedes counters from the old session.
		a.latestContextUsage = nil
		a.usageGeneration++
	}
	a.sessionCostUsd = snap.TotalCostUsd
	a.sessionCostKnown = true
	if len(snap.ContextUsage) > 0 {
		a.latestContextUsage = maps.Clone(snap.ContextUsage)
	}
	a.Mu.Unlock()
	if update.changed() {
		update.publish(a.sink)
		// An extension can replace the session without a worker new_session request,
		// and the replacement can load a different extension set.
		go a.refreshPiGoalControl()
	}
	return snap, true
}

func (a *Agent) fetchPiSessionStats(timeout time.Duration) (piSessionStats, bool) {
	var stats piSessionStats
	raw, err := a.sendPiCommand(CommandGetSessionStats, nil, timeout)
	if err != nil {
		slog.Warn("pi get_session_stats failed", "agent_id", a.AgentID(), "error", err)
		return stats, false
	}
	if !providerkit.RawPresent(raw) {
		return stats, false
	}
	if err := json.Unmarshal(raw, &stats); err != nil {
		slog.Warn("pi get_session_stats unmarshal failed", "agent_id", a.AgentID(), "error", err)
		return stats, false
	}
	return stats, true
}

func (a *Agent) refreshPiSessionStats(timeout time.Duration) (piUsageSnapshot, bool) {
	// Serialize native snapshots so a late reply cannot restore an older session.
	a.sessionStatsMu.Lock()
	defer a.sessionStatsMu.Unlock()
	a.Mu.Lock()
	generation, sessionID := a.usageGeneration, a.sessionID
	a.Mu.Unlock()
	stats, ok := a.fetchPiSessionStats(timeout)
	if !ok {
		return piUsageSnapshot{}, false
	}
	snap, applied := a.applyPiSessionStats(stats, generation, sessionID)
	if !applied {
		return piUsageSnapshot{}, false
	}
	if info := snap.sessionInfo(); len(info) > 0 {
		a.sink.BroadcastSessionInfo(info)
	}
	return snap, true
}

// piMessageEndContent observes assistant usage without decoding or replacing the message body.
func (a *Agent) piMessageEndContent(raw []byte) agent.MessageContent {
	content := agent.MessageContent{Original: raw}
	var envelope struct {
		Type       string          `json:"type"`
		ID         string          `json:"id"`
		EntryID    string          `json:"entryId"`
		SessionID  string          `json:"sessionId"`
		Timestamp  json.RawMessage `json:"timestamp"`
		DurationMs int64           `json:"durationMs"`
		Entry      *struct {
			ID string `json:"id"`
		} `json:"entry"`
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
	if json.Unmarshal(raw, &envelope) != nil || envelope.Type != contracts.PiEventMessageEnd ||
		envelope.Message == nil || envelope.Message.Role != contracts.PiRoleAssistant || envelope.Message.Usage == nil {
		return content
	}
	usage := *envelope.Message.Usage
	contextUsage := piContextUsageFromAssistantUsage(usage, a.currentPiContextWindow())
	snap := a.recordPiAssistantUsage(usage, contextUsage)
	content.Metadata = piUsageMetadata(snap, nil)
	if info := snap.sessionInfo(); len(info) > 0 {
		a.sink.BroadcastSessionInfo(info)
	}
	if usage.hasUsage() && a.sink != nil {
		now := a.Clock().Now().UTC()
		a.Mu.Lock()
		sessionID := cmp.Or(strings.TrimSpace(envelope.SessionID), a.sessionIdentityLocked())
		provider := cmp.Or(strings.TrimSpace(envelope.Message.Provider), a.provider)
		model := cmp.Or(strings.TrimSpace(envelope.Message.Model), a.model)
		workingDir := a.workingDir
		gen := a.usageGeneration
		a.Mu.Unlock()

		var entryID string
		if envelope.Entry != nil {
			entryID = envelope.Entry.ID
		}
		entryID = cmp.Or(
			strings.TrimSpace(envelope.EntryID),
			strings.TrimSpace(entryID),
			strings.TrimSpace(envelope.ID),
			strings.TrimSpace(envelope.Message.EntryID),
			strings.TrimSpace(envelope.Message.ID),
		)

		msgTime, hasMsgTime := piParseTimestamp(envelope.Message.Timestamp)
		if !hasMsgTime {
			msgTime, hasMsgTime = piParseTimestamp(envelope.Timestamp)
		}
		occurredAt := now
		if hasMsgTime {
			occurredAt = msgTime
		}

		durationMs := envelope.Message.DurationMs
		if durationMs <= 0 {
			durationMs = envelope.Message.LatencyMs
		}
		if durationMs <= 0 {
			durationMs = envelope.DurationMs
		}

		acct := piAccountInfo(provider, envelope.Message.API)
		dedupKey := piDedupKey(entryID, sessionID, envelope.Message.ResponseID, msgTime, hasMsgTime, now, gen)
		rec := piBuildUsageRecord(piUsageRecordParams{
			DedupKey:   dedupKey,
			SessionID:  sessionID,
			AccountKey: acct.IdentityKey,
			Provider:   provider,
			API:        envelope.Message.API,
			Model:      model,
			WorkingDir: workingDir,
			OccurredAt: occurredAt,
			DurationMs: durationMs,
			Usage:      usage,
		})
		a.sink.RecordUsageAccount(acct)
		a.sink.RecordUsage(rec)
		paygBucketKey := "payg_spend"
		if sessionID != "" {
			paygBucketKey = "payg_spend:" + sessionID
		} else if a.AgentID() != "" {
			paygBucketKey = "payg_spend:" + a.AgentID()
		}
		a.sink.RecordUsageQuota(acct.IdentityKey, []agent.UsageQuotaObservation{{
			BucketKey:        paygBucketKey,
			PrimitiveKind:    leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_PAYG_SPEND,
			Label:            "Pay-As-You-Go Spend",
			AmountUsedMicros: max(piUSDToMicros(snap.TotalCostUsd), rec.CostUSDMicros),
			AmountCurrency:   "USD",
			Status:           leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
			SourceProvenance: leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM,
			ObservedAt:       occurredAt,
			CompleteSnapshot: true,
		}})
	}
	return content
}

// persistPiAgentEnd writes the final native divider after the session settles.
func (a *Agent) persistPiAgentEnd(content agent.MessageContent) {
	if err := a.orderedSink().PersistTurnEnd(content, agent.SpanInfo{}); agent.OutputFailed(err) {
		slog.Error("pi failed to persist agent_end", "agent_id", a.AgentID(), "error", err)
	}
}
