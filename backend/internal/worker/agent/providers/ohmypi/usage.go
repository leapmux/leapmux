package ohmypi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// sessionStatsMaxWait limits the get_session_stats read that follows a turn.
const sessionStatsMaxWait = 2 * time.Second

// usageState is the session's cost and context usage. Guarded by Process.Mu.
type usageState struct {
	costUsd   float64
	costKnown bool
	context   map[string]any
	// generation counts the assistant messages that updated the usage, so a
	// session-stats read that a newer message overtook does not replace it.
	generation uint64
	// usageSeq mints fallback sequence numbers for durable usage records whose
	// native frames carry no entry id, response id, or timestamp.
	usageSeq uint64
	// advisorCostUsd tracks cumulative advisor cost reported on the root
	// conversation so totalCost updates emit monotonic deltas.
	advisorCostUsd float64
	// statsRunning is true while a get_session_stats read runs; one at a time.
	statsRunning bool
}

// reset drops the usage of a session the agent replaced.
func (u *usageState) reset() {
	u.costUsd = 0
	u.costKnown = false
	u.context = nil
	u.advisorCostUsd = 0
	u.generation++
}

// usageSnapshot is the usage one row or one broadcast carries. The context map
// is a copy, so a consumer cannot change the agent's state.
type usageSnapshot struct {
	TotalCostUsd float64
	HasTotalCost bool
	ContextUsage map[string]any
}

// snapshotLocked copies the usage. The caller holds a.Mu.
func (a *Agent) snapshotLocked() usageSnapshot {
	snap := usageSnapshot{ContextUsage: maps.Clone(a.usage.context)}
	if a.usage.costKnown && a.usage.costUsd > 0 {
		snap.TotalCostUsd = a.usage.costUsd
		snap.HasTotalCost = true
	}
	return snap
}

func (a *Agent) currentUsageSnapshot() usageSnapshot {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.snapshotLocked()
}

// sessionInfo is the session-info broadcast of a snapshot.
func (s usageSnapshot) sessionInfo() map[string]any {
	info := map[string]any{}
	if s.HasTotalCost {
		info[contracts.SessionInfoKeyTotalCostUsd] = s.TotalCostUsd
	}
	if len(s.ContextUsage) > 0 {
		info[contracts.SessionInfoKeyContextUsage] = s.ContextUsage
	}
	return info
}

// usageMetadata encodes the fields LeapMux calculates for a row: the usage, and
// the turn's duration.
func usageMetadata(snap usageSnapshot, durationMs *int64) []byte {
	fields := snap.sessionInfo()
	if durationMs != nil {
		fields[contracts.MessageMetadataFieldDurationMs] = *durationMs
	}
	if len(fields) == 0 {
		return nil
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		slog.Warn("omp encode usage metadata", "error", err)
		return nil
	}
	return encoded
}

// agentEndContent is an agent_end row with the usage and the duration LeapMux
// measured beside omp's own frame.
func agentEndContent(raw []byte, snap usageSnapshot, durationMs *int64) agent.MessageContent {
	return agent.MessageContent{Original: raw, Metadata: usageMetadata(snap, durationMs)}
}

// assistantUsage is the `usage` of one assistant message.
type assistantUsage struct {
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

func (u assistantUsage) reasoningTokens() int64 {
	if u.Reasoning > 0 {
		return u.Reasoning
	}
	return max(0, u.ReasoningTokens)
}

func (u assistantUsage) hasUsage() bool {
	return u.Input > 0 || u.Output > 0 || u.CacheRead > 0 || u.CacheWrite > 0 || u.reasoningTokens() > 0 || u.Cost.Total > 0
}

type ompMessageEndUsageEnvelope struct {
	ID         string          `json:"id"`
	EntryID    string          `json:"entryId"`
	SessionID  string          `json:"sessionId"`
	Timestamp  json.RawMessage `json:"timestamp"`
	DurationMs int64           `json:"durationMs"`
	Entry      *struct {
		ID string `json:"id"`
	} `json:"entry"`
	Message *struct {
		ID         string          `json:"id"`
		EntryID    string          `json:"entryId"`
		Provider   string          `json:"provider"`
		API        string          `json:"api"`
		Model      string          `json:"model"`
		ResponseID string          `json:"responseId"`
		Timestamp  json.RawMessage `json:"timestamp"`
		DurationMs int64           `json:"durationMs"`
		LatencyMs  int64           `json:"latencyMs"`
		Usage      *assistantUsage `json:"usage"`
	} `json:"message"`
}

func ompUSDToMicros(usd float64) int64 {
	return providerkit.FloatToMicros(usd)
}

func ompJoinModelID(provider, model string) string {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	if provider == "" || strings.Contains(model, "/") {
		return model
	}
	return joinModelID(provider, model)
}

func ompServingModelID(api, model string) string {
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

func ompParseTimestamp(raw json.RawMessage) (time.Time, bool) {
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
			return ompUnixToTime(n), true
		}
		return time.Time{}, false
	}
	var num float64
	if json.Unmarshal(raw, &num) == nil && num > 0 && !math.IsNaN(num) && !math.IsInf(num, 0) {
		return ompUnixToTime(int64(num)), true
	}
	return time.Time{}, false
}

func ompUnixToTime(n int64) time.Time {
	if n >= 1_000_000_000_000 {
		return time.UnixMilli(n).UTC()
	}
	return time.Unix(n, 0).UTC()
}

func ompDedupKey(entryID, sessionID, responseID string, msgTime time.Time, hasMsgTime bool, fallbackTime time.Time, fallbackSeq uint64) string {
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

func ompSessionIDFromFileName(name string) string {
	stem := strings.TrimSuffix(strings.TrimSpace(name), ".jsonl")
	if stem == "" {
		return ""
	}
	if i := strings.LastIndex(stem, "_"); i >= 0 && i+1 < len(stem) {
		return stem[i+1:]
	}
	return stem
}

type ompUsageRecordParams struct {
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
	CostUSDOverride float64
	Usage           assistantUsage
}

func ompBuildUsageRecord(p ompUsageRecordParams) agent.UsageRecord {
	reasoning := p.Usage.reasoningTokens()
	nonReasoningOut := providerkit.NormalizeReasoningInclusiveOutput(p.Usage.Output, reasoning)
	costUSD := p.Usage.Cost.Total
	if p.CostUSDOverride > 0 {
		costUSD = p.CostUSDOverride
	}
	costMicros := ompUSDToMicros(costUSD)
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
		ModelID:                  ompJoinModelID(p.Provider, p.Model),
		ServingModelID:           ompServingModelID(p.API, p.Model),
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

func (a *Agent) subagentRoleLocked(c *conversation) string {
	if c == nil || c.isRoot() {
		return ""
	}
	for _, st := range a.subagents {
		if st.conv == c || (c.childID != "" && st.childID == c.childID) {
			return cmp.Or(strings.TrimSpace(st.id), strings.TrimSpace(st.title), c.childID)
		}
	}
	return c.childID
}

// assistantMessageContent records one assistant message's usage and returns its
// row, with the session's usage beside omp's own frame.
func (a *Agent) assistantMessageContent(raw []byte) agent.MessageContent {
	content := agent.MessageContent{Original: raw}
	var envelope ompMessageEndUsageEnvelope
	if json.Unmarshal(raw, &envelope) != nil || envelope.Message == nil || envelope.Message.Usage == nil {
		return content
	}
	usage := *envelope.Message.Usage
	contextWindow := a.currentContextWindow()
	now := a.Clock().Now().UTC()
	a.Mu.Lock()
	if usage.Cost.Total > 0 {
		a.usage.costUsd += usage.Cost.Total
		a.usage.costKnown = true
	}
	if context := contextUsageFrom(usage, contextWindow); len(context) > 0 {
		a.usage.context = context
	}
	a.usage.generation++
	a.usage.usageSeq++
	seq := a.usage.usageSeq
	sessionID := cmp.Or(strings.TrimSpace(envelope.SessionID), a.sessionIdentityLocked())
	fallbackModel := cmp.Or(a.effectiveModel, a.model)
	workingDir := a.workingDir
	snap := a.snapshotLocked()
	a.Mu.Unlock()
	content.Metadata = usageMetadata(snap, nil)
	if info := snap.sessionInfo(); len(info) > 0 {
		a.sink.BroadcastSessionInfo(info)
	}
	if usage.hasUsage() && a.sink != nil {
		a.emitAssistantUsageRecord(a.sink, envelope, usage, sessionID, "", "", fallbackModel, workingDir, now, seq)
	}
	return content
}

// recordChildAssistantUsage records durable 5-bucket usage for a child subagent
// assistant message_end without mutating root session cost/context or
// broadcasting root SessionInfo.
func (a *Agent) recordChildAssistantUsage(c *conversation, raw []byte) {
	if c == nil || c.sink == nil {
		return
	}
	var envelope ompMessageEndUsageEnvelope
	if json.Unmarshal(raw, &envelope) != nil || envelope.Message == nil || envelope.Message.Usage == nil {
		return
	}
	usage := *envelope.Message.Usage
	if !usage.hasUsage() {
		return
	}
	now := a.Clock().Now().UTC()
	a.Mu.Lock()
	a.usage.usageSeq++
	seq := a.usage.usageSeq
	rootSessionID := a.sessionIdentityLocked()
	fallbackModel := cmp.Or(a.effectiveModel, a.model)
	workingDir := a.workingDir
	childSessionFile := c.sessionFile
	subagentRole := a.subagentRoleLocked(c)
	a.Mu.Unlock()

	childSessionID := cmp.Or(
		strings.TrimSpace(envelope.SessionID),
		ompSessionIDFromFileName(filepath.Base(childSessionFile)),
		c.childID,
	)
	a.emitAssistantUsageRecord(c.sink, envelope, usage, childSessionID, rootSessionID, subagentRole, fallbackModel, workingDir, now, seq)
}

func (a *Agent) emitAssistantUsageRecord(
	sink agent.ProviderServices,
	envelope ompMessageEndUsageEnvelope,
	usage assistantUsage,
	sessionID, parentSessionID, subagentRole, fallbackModel, workingDir string,
	now time.Time,
	seq uint64,
) {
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
	msgTime, hasMsgTime := ompParseTimestamp(envelope.Message.Timestamp)
	if !hasMsgTime {
		msgTime, hasMsgTime = ompParseTimestamp(envelope.Timestamp)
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

	provider := strings.TrimSpace(envelope.Message.Provider)
	model := strings.TrimSpace(envelope.Message.Model)
	if model == "" {
		model = fallbackModel
	}
	if provider == "" && strings.Contains(model, "/") {
		provider, _ = splitModelID(model)
	}

	var accountKey string
	if provider != "" {
		accountKey = ompCanonicalIdentityKey(provider, "", "", "", 0)
	}

	dedupKey := ompDedupKey(entryID, sessionID, envelope.Message.ResponseID, msgTime, hasMsgTime, now, seq)
	rec := ompBuildUsageRecord(ompUsageRecordParams{
		DedupKey:        dedupKey,
		SessionID:       sessionID,
		ParentSessionID: parentSessionID,
		SubagentRole:    subagentRole,
		AccountKey:      accountKey,
		Provider:        provider,
		API:             envelope.Message.API,
		Model:           model,
		WorkingDir:      workingDir,
		OccurredAt:      occurredAt,
		DurationMs:      durationMs,
		Usage:           usage,
	})
	sink.RecordUsage(rec)
}

// handleAdvisorCostChanged attributes advisor model cost and optional token
// usage from OhMyPiEventAdvisorCostChanged without emitting transcript rows or
// leaking child state into root SessionInfo.
func (a *Agent) handleAdvisorCostChanged(c *conversation, raw []byte) {
	if c == nil || c.sink == nil {
		return
	}
	var env struct {
		ID          string          `json:"id"`
		EntryID     string          `json:"entryId"`
		SessionID   string          `json:"sessionId"`
		Provider    string          `json:"provider"`
		API         string          `json:"api"`
		Model       string          `json:"model"`
		Role        string          `json:"role"`
		ResponseID  string          `json:"responseId"`
		Timestamp   json.RawMessage `json:"timestamp"`
		DurationMs  int64           `json:"durationMs"`
		DeltaCost   *float64        `json:"deltaCost"`
		Cost        json.RawMessage `json:"cost"`
		CostUSD     *float64        `json:"costUsd"`
		TotalCost   *float64        `json:"totalCost"`
		AdvisorCost *float64        `json:"advisorCost"`
		Usage       *assistantUsage `json:"usage"`
		Entry       *struct {
			ID string `json:"id"`
		} `json:"entry"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}

	var usage assistantUsage
	if env.Usage != nil {
		usage = *env.Usage
	}

	var costUSD float64
	cumulativeTotal := 0.0
	isCumulative := false
	switch {
	case env.DeltaCost != nil && *env.DeltaCost > 0:
		costUSD = *env.DeltaCost
	case env.Usage != nil && env.Usage.Cost.Total > 0:
		costUSD = env.Usage.Cost.Total
	case ompParseCostField(env.Cost) > 0:
		costUSD = ompParseCostField(env.Cost)
	case env.CostUSD != nil && *env.CostUSD > 0:
		costUSD = *env.CostUSD
	case env.TotalCost != nil && *env.TotalCost > 0:
		cumulativeTotal = *env.TotalCost
		isCumulative = true
	case env.AdvisorCost != nil && *env.AdvisorCost > 0:
		cumulativeTotal = *env.AdvisorCost
		isCumulative = true
	}

	now := a.Clock().Now().UTC()
	a.Mu.Lock()
	if isCumulative {
		var prev float64
		if c.isRoot() {
			prev = a.usage.advisorCostUsd
		} else {
			prev = c.advisorCostUsd
		}
		if cumulativeTotal < prev {
			costUSD = cumulativeTotal
		} else {
			costUSD = cumulativeTotal - prev
		}
		if c.isRoot() {
			a.usage.advisorCostUsd = cumulativeTotal
		} else {
			c.advisorCostUsd = cumulativeTotal
		}
	}
	if !usage.hasUsage() && ompUSDToMicros(costUSD) <= 0 {
		a.Mu.Unlock()
		return
	}
	a.usage.usageSeq++
	seq := a.usage.usageSeq
	rootSessionID := a.sessionIdentityLocked()
	workingDir := a.workingDir
	childSessionFile := c.sessionFile
	a.Mu.Unlock()

	sessionID := rootSessionID
	parentSessionID := ""
	if !c.isRoot() {
		sessionID = cmp.Or(
			strings.TrimSpace(env.SessionID),
			ompSessionIDFromFileName(filepath.Base(childSessionFile)),
			c.childID,
		)
		parentSessionID = rootSessionID
	} else if s := strings.TrimSpace(env.SessionID); s != "" {
		sessionID = s
	}

	var entryID string
	if env.Entry != nil {
		entryID = env.Entry.ID
	}
	entryID = cmp.Or(strings.TrimSpace(env.EntryID), strings.TrimSpace(entryID), strings.TrimSpace(env.ID))
	msgTime, hasMsgTime := ompParseTimestamp(env.Timestamp)
	occurredAt := now
	if hasMsgTime {
		occurredAt = msgTime
	}

	dedupKey := entryID
	if dedupKey == "" {
		dedupKey = fmt.Sprintf("%s:advisor:%s:%d:%d", sessionID, strings.TrimSpace(env.ResponseID), occurredAt.UnixMilli(), seq)
	}

	provider := strings.TrimSpace(env.Provider)
	model := strings.TrimSpace(env.Model)
	if provider == "" && strings.Contains(model, "/") {
		provider, _ = splitModelID(model)
	}
	var accountKey string
	if provider != "" {
		accountKey = ompCanonicalIdentityKey(provider, "", "", "", 0)
	}

	rec := ompBuildUsageRecord(ompUsageRecordParams{
		DedupKey:        dedupKey,
		SessionID:       sessionID,
		ParentSessionID: parentSessionID,
		SubagentRole:    cmp.Or(strings.TrimSpace(env.Role), "advisor"),
		AccountKey:      accountKey,
		Provider:        provider,
		API:             env.API,
		Model:           model,
		WorkingDir:      workingDir,
		OccurredAt:      occurredAt,
		DurationMs:      env.DurationMs,
		CostUSDOverride: costUSD,
		Usage:           usage,
	})
	c.sink.RecordUsage(rec)
}

func ompParseCostField(raw json.RawMessage) float64 {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0
	}
	var scalar float64
	if json.Unmarshal(raw, &scalar) == nil && scalar > 0 && !math.IsNaN(scalar) && !math.IsInf(scalar, 0) {
		return scalar
	}
	var obj struct {
		Total float64 `json:"total"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Total > 0 && !math.IsNaN(obj.Total) && !math.IsInf(obj.Total, 0) {
		return obj.Total
	}
	return 0
}

// contextUsageFrom builds the context usage one request's token counts state, or
// nil for a message that states no tokens (an aborted or failed request).
func contextUsageFrom(usage assistantUsage, contextWindow int64) map[string]any {
	if usage.Input == 0 && usage.Output == 0 && usage.CacheRead == 0 && usage.CacheWrite == 0 {
		return nil
	}
	context := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{
		Input:      usage.Input,
		CacheWrite: usage.CacheWrite,
		CacheRead:  usage.CacheRead,
		Output:     usage.Output,
	})
	if contextWindow > 0 {
		context[contracts.ContextUsageFieldContextWindow] = contextWindow
	}
	return context
}

// currentContextWindow is the context window of the running model, from the
// catalog.
func (a *Agent) currentContextWindow() int64 {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return agent.FindAvailableModel(a.availableModels, a.model).GetContextWindow()
}

// sessionStats takes the fields of a get_session_stats response.
type sessionStats struct {
	SessionFile  string  `json:"sessionFile"`
	SessionID    string  `json:"sessionId"`
	Cost         float64 `json:"cost"`
	ContextUsage *struct {
		Tokens        *int64 `json:"tokens"`
		ContextWindow int64  `json:"contextWindow"`
	} `json:"contextUsage"`
}

// refreshSessionStatsAsync reads omp's session stats on a goroutine, so the read
// loop stays free to deliver the response. One read runs at a time; a request
// while one runs is dropped, because the running read answers it.
func (a *Agent) refreshSessionStatsAsync() {
	a.Mu.Lock()
	if a.usage.statsRunning || a.StoppedLocked() || !a.HasStdin() {
		a.Mu.Unlock()
		return
	}
	a.usage.statsRunning = true
	generation, sessionID := a.usage.generation, a.sessionID
	a.Mu.Unlock()
	go func() {
		defer func() {
			a.Mu.Lock()
			a.usage.statsRunning = false
			a.Mu.Unlock()
		}()
		timeout := a.APITimeout()
		if timeout <= 0 || timeout > sessionStatsMaxWait {
			timeout = sessionStatsMaxWait
		}
		raw, err := a.sendCommand(CommandGetSessionStats, nil, timeout)
		if err != nil {
			if !a.IsStopped() {
				slog.Debug("omp get_session_stats failed", "agent_id", a.AgentID(), "error", err)
			}
			return
		}
		var stats sessionStats
		if len(raw) == 0 || json.Unmarshal(raw, &stats) != nil {
			return
		}
		a.applySessionStats(stats, generation, sessionID)
	}()
}

// applySessionStats folds one session-stats response into the usage and the
// session identity, and broadcasts the usage.
//
// A response that a newer assistant message overtook keeps the cost but not the
// context usage, which the message already updated. A response for a session the
// agent left is dropped whole.
func (a *Agent) applySessionStats(stats sessionStats, generation uint64, sessionID string) {
	a.sessionMu.Lock()
	a.Mu.Lock()
	if a.StoppedLocked() || a.IsDiscardingOutput() || (a.sessionID != sessionID && (stats.SessionID == "" || stats.SessionID != a.sessionID)) {
		a.Mu.Unlock()
		a.sessionMu.Unlock()
		return
	}
	// A new session id is a new session: an extension replaced it, and its usage
	// starts over. A new file for the same id is the same session, and keeps its
	// usage; only the resume handle moves.
	sessionReplaced := stats.SessionID != "" && stats.SessionID != a.sessionID
	update := a.applySessionIdentityLocked(stats.SessionID, stats.SessionFile)
	if sessionReplaced {
		a.usage.reset()
	}
	if stats.Cost > 0 {
		a.usage.costUsd = stats.Cost
		a.usage.costKnown = true
	}
	if a.usage.generation == generation || sessionReplaced {
		if stats.ContextUsage != nil && stats.ContextUsage.Tokens != nil && *stats.ContextUsage.Tokens > 0 {
			// The stats state the total the context holds and no per-request
			// breakdown, so the four counts stay zero.
			context := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{})
			context[contracts.ContextUsageFieldContextTokens] = *stats.ContextUsage.Tokens
			if stats.ContextUsage.ContextWindow > 0 {
				context[contracts.ContextUsageFieldContextWindow] = stats.ContextUsage.ContextWindow
			}
			a.usage.context = context
		}
	}
	snap := a.snapshotLocked()
	a.Mu.Unlock()
	update.publish(a.sink)
	a.sessionMu.Unlock()
	if info := snap.sessionInfo(); len(info) > 0 {
		a.sink.BroadcastSessionInfo(info)
	}
}
