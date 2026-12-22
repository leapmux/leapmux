package zcode

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"strconv"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// ZCode reports usage from two places, and they answer different questions.
//
//   - `session.updated` carries a PER-REQUEST usage object while the turn runs, and
//     `turn.completed` carries the turn's total. Both are token counts for the work
//     just done.
//   - `runtime.contextUsage` carries what the CONTEXT holds now, plus the accrued
//     cost. It is the authoritative readout, and it is the only one that states a
//     cost at all.
//
// So the context readout prefers contextUsage and falls back to the token counts,
// which is what makes the number correct after a compaction: the tokens of the last
// request say nothing about how full the context is once history was summarized.

// zcodeUsage is the token-count object session.updated and turn.completed share.
type zcodeUsage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	TotalTokens      int64 `json:"totalTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
}

func (u zcodeUsage) empty() bool {
	return u.InputTokens == 0 && u.OutputTokens == 0 && u.TotalTokens == 0 &&
		u.CacheReadTokens == 0 && u.CacheWriteTokens == 0
}

// zcodeRuntimeState is the `runtime` object of a state snapshot or patch.
type zcodeRuntimeState struct {
	activeTurnIDKnown  bool
	stateRevisionKnown bool
	eventSeqKnown      bool
	ActiveTurnID       string             `json:"activeTurnId"`
	ContextUsage       *zcodeContextUsage `json:"contextUsage"`
	StateRevision      int64              `json:"stateRevision"`
	// EventSeq is the sequence the snapshot was taken at. A value past the
	// dispatch cursor requires replay of the retained range before the snapshot
	// applies. Only delivered events or a completed unrestricted replay advance it.
	EventSeq int64 `json:"eventSeq"`
}

// predates reports whether the snapshot was taken before the event at lastSeq.
// LeapMux has dispatched every event up to lastSeq, so such a snapshot states
// an older state than the one that the events reported, and it must not replace
// that state. A snapshot that states no eventSeq gives no evidence of its age.
func (runtime *zcodeRuntimeState) predates(lastSeq int64) bool {
	return runtime.eventSeqKnown && runtime.EventSeq < lastSeq
}

func (runtime *zcodeRuntimeState) UnmarshalJSON(raw []byte) error {
	type state zcodeRuntimeState
	var decoded state
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	*runtime = zcodeRuntimeState(decoded)
	runtime.activeTurnIDKnown = providerkit.RawPresent(fields["activeTurnId"])
	runtime.stateRevisionKnown = providerkit.RawPresent(fields["stateRevision"])
	runtime.eventSeqKnown = providerkit.RawPresent(fields["eventSeq"])
	return nil
}

// zcodeContextUsage is the app-server's authoritative context readout.
type zcodeContextUsage struct {
	Used  int64      `json:"used"`
	Size  int64      `json:"size"`
	Cost  *zcodeCost `json:"cost"`
	Cache *struct {
		InputTokens      int64 `json:"inputTokens"`
		CacheReadTokens  int64 `json:"cacheReadTokens"`
		CacheWriteTokens int64 `json:"cacheWriteTokens"`
	} `json:"cache"`
}

// zcodeCost is the accrued session cost the app-server reports. Named rather than
// anonymous so the field and costOrNil's return type cannot drift: an anonymous struct
// must be re-declared verbatim, field order and tags included, at both.
type zcodeCost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// zcodeUsageCurrencyUSD is the only currency LeapMux's `total_cost_usd` field can
// carry. A cost in any other currency is DROPPED rather than reported as dollars,
// because a wrong number is worse than no number.
const zcodeUsageCurrencyUSD = "USD"

// zcodeContextUsageMap projects token counts into the broadcast-shaped context-usage
// map every provider emits. Returns nil for an empty usage object, so a caller does
// not overwrite a real reading with zeros.
func zcodeContextUsageMap(usage zcodeUsage, contextWindow int64) map[string]any {
	if usage.empty() {
		return nil
	}
	out := providerkit.ContextUsageMap(providerkit.ContextTokenCounts{
		Input:      providerkit.NormalizeCacheInclusiveInput(usage.InputTokens, usage.CacheReadTokens, usage.CacheWriteTokens),
		CacheWrite: usage.CacheWriteTokens,
		CacheRead:  usage.CacheReadTokens,
		Output:     usage.OutputTokens,
	})
	if contextWindow > 0 {
		out[contracts.ContextUsageFieldContextWindow] = contextWindow
	}
	return out
}

// zcodeContextUsageFromRuntime projects the authoritative context readout.
//
// `context_tokens` is what the context HOLDS, which the frontend prefers over the
// summed token counts for the fill gauge. The per-request counts still ride along
// (from `cache`, when present) so the popover's breakdown is not blank.
func zcodeContextUsageFromRuntime(usage *zcodeContextUsage) map[string]any {
	if usage == nil || usage.Used <= 0 {
		return nil
	}
	// The per-request counts default to zero, so the popover's breakdown is present even
	// when the readout carries no `cache` block. `output_tokens` has no source here.
	var counts providerkit.ContextTokenCounts
	if c := usage.Cache; c != nil {
		counts.Input = providerkit.NormalizeCacheInclusiveInput(c.InputTokens, c.CacheReadTokens, c.CacheWriteTokens)
		counts.CacheRead = c.CacheReadTokens
		counts.CacheWrite = c.CacheWriteTokens
	}
	out := map[string]any{contracts.ContextUsageFieldContextTokens: usage.Used}
	counts.Into(out)
	if usage.Size > 0 {
		out[contracts.ContextUsageFieldContextWindow] = usage.Size
	}
	return out
}

// applyZCodeRuntimeStateLocked records an incremental runtime observation.
// Caller holds Mu and captures the complete publication after releasing it.
func (a *Agent) applyZCodeRuntimeStateLocked(runtime *zcodeRuntimeState) {
	if runtime == nil {
		return
	}
	a.noteZCodeStateRevisionLocked(runtime.StateRevision)
	if usage := zcodeContextUsageFromRuntime(runtime.ContextUsage); len(usage) > 0 {
		a.latestContextUsage = usage
		if runtime.ContextUsage.Size > 0 {
			a.contextWindow = runtime.ContextUsage.Size
		}
	}
	// A cost in another currency is omitted, not converted. total_cost_usd
	// states its unit, so a non-dollar amount would be a wrong number.
	if c := runtime.ContextUsage.costOrNil(); c != nil && c.Currency == zcodeUsageCurrencyUSD {
		a.sessionCostUsd = c.Amount
		a.sessionCostKnown = true
	}
	// A snapshot sequence can cover buffered notifications that have not arrived.
	// Only adoption, subscription replay, and event dispatch advance lastSeq.
}

// costOrNil reads the cost off a possibly-absent context usage, so the caller needs
// no nil check of its own.
func (u *zcodeContextUsage) costOrNil() *zcodeCost {
	if u == nil {
		return nil
	}
	return u.Cost
}

// recordZCodeUsage folds a token-count usage object into the agent's readout and
// broadcasts it.
//
// It NEVER replaces a context reading that came from `runtime.contextUsage`: that
// one states what the context holds, and these counts state what one request cost.
// Overwriting the first with the second is what makes the fill gauge jump backwards
// after a compaction.
func (a *Agent) recordZCodeUsage(usage zcodeUsage) {
	a.dispatchMu.Lock()
	defer a.unlockZCodeDispatch()
	a.recordZCodeUsageLocked(usage)
}

// recordZCodeUsageLocked updates ephemeral chat context_usage only.
// Durable usage recording runs asynchronously from model_usage on turn end
// (scheduleZCodeLiveUsageCapture) and must NEVER be called here, because both
// session.updated and turn.completed invoke this helper.
func (a *Agent) recordZCodeUsageLocked(usage zcodeUsage) {
	contextUsage := zcodeContextUsageMap(usage, a.currentZCodeContextWindow())
	if len(contextUsage) == 0 {
		return
	}
	a.Mu.Lock()
	if _, authoritative := a.latestContextUsage[contracts.ContextUsageFieldContextTokens]; authoritative {
		// Keep the authoritative window and total; refresh only the per-request
		// counts, which are what this event actually knows.
		providerkit.TokenCountsFrom(contextUsage).Into(a.latestContextUsage)
	} else {
		a.latestContextUsage = contextUsage
	}
	a.observationSequence++
	a.Mu.Unlock()
	a.captureZCodeSessionObservationLocked()
}

// refreshZCodeUsageFromSession re-reads the session's own state after a turn ends,
// so the persisted readout is the app-server's and not the last event's.
//
// Best-effort and asynchronous by contract: the read loop must stay free to deliver
// the response, so this may not run on the read-loop goroutine.
// scheduleZCodeUsageRefresh combines requests while an earlier read runs.
func (a *Agent) scheduleZCodeUsageRefresh() {
	a.usageRefresh.Run("session", a.refreshZCodeUsageFromSession)
}

func (a *Agent) refreshZCodeUsageFromSession() {
	a.Mu.Lock()
	identity := a.captureZCodeObservationIdentityLocked()
	stopped := a.StoppedLocked() || a.sessionChanging
	a.Mu.Unlock()
	if identity.sessionID == "" || stopped || a.Context().Err() != nil {
		return
	}
	state, err := a.readZCodeSession(a.Context(), identity)
	if err != nil {
		slog.Debug("zcode session/read failed", "agent_id", a.AgentID(), "error", err)
		return
	}
	body := zcodeStatePatchBody{Runtime: state.Runtime, readIdentity: state.identity}
	if state.Settings != nil {
		body.zcodeSettingsSnapshot = *state.Settings
	}
	if a.applyZCodeSessionObservation(identity.sessionID, body, nil) {
		return
	}
	// A later settings patch can share this revision while omitting runtime usage.
	// Read under its observation rather than applying the superseded settings.
	a.Mu.Lock()
	retry := a.zcodeSessionLifetimeCurrentLocked(identity) && identity.observationSequence != a.observationSequence && state.Runtime != nil && state.Runtime.stateRevisionKnown && state.Runtime.StateRevision == a.stateRevision
	a.Mu.Unlock()
	if retry && a.Context().Err() == nil {
		a.scheduleZCodeUsageRefresh()
	}
}

// zcodeUsageSnapshot is the usage state one persisted envelope carries.
type zcodeUsageSnapshot struct {
	ContextUsage map[string]any
	CostUSD      float64
	HasCost      bool
}

// usageSnapshot copies the agent's current usage readout.
func (a *Agent) usageSnapshot() zcodeUsageSnapshot {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return zcodeUsageSnapshot{
		ContextUsage: maps.Clone(a.latestContextUsage),
		CostUSD:      a.sessionCostUsd,
		HasCost:      a.sessionCostKnown,
	}
}

// zcodeTurnContent keeps worker usage separate from the original provider event.
func zcodeTurnContent(raw []byte, snap zcodeUsageSnapshot) agent.MessageContent {
	content := agent.MessageContent{Original: raw}
	if len(snap.ContextUsage) == 0 && !snap.HasCost {
		return content
	}
	_, ok := parseZCodeEvent(raw)
	if !ok {
		return content
	}
	fields := map[string]any{}
	if len(snap.ContextUsage) > 0 {
		fields[contracts.SessionInfoKeyContextUsage] = snap.ContextUsage
	}
	if snap.HasCost {
		fields[contracts.SessionInfoKeyTotalCostUsd] = snap.CostUSD
	}
	supplement, err := json.Marshal(fields)
	if err != nil {
		slog.Warn("encode zcode usage supplement", "error", err)
		return content
	}
	content.Metadata = supplement
	return content
}

// noteZCodeStateRevision records the app-server's optimistic-concurrency
// counter, monotonically.
//
// MONOTONIC because a stale document that arrives out of order must not move it
// backwards: the next session/goal would then send an expectedRevision the
// app-server already passed, and the write would be refused for a conflict that
// does not exist. A zero means the document carried no revision, which is not
// an answer.
//
// One writer for three sources -- the session snapshot, a runtime state patch,
// and the reply to a session/goal -- so the rule is stated once.
func (a *Agent) noteZCodeStateRevision(revision int64) {
	a.Mu.Lock()
	a.noteZCodeStateRevisionLocked(revision)
	a.Mu.Unlock()
}

func (a *Agent) noteZCodeStateRevisionLocked(revision int64) {
	if revision > 0 && revision > a.stateRevision {
		a.stateRevision = revision
	}
}

// currentZCodeContextWindow returns the context window to label usage with,
// preferring what the app-server reported and falling back to the catalog.
func (a *Agent) currentZCodeContextWindow() int64 {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if a.contextWindow > 0 {
		return a.contextWindow
	}
	for _, m := range a.catalog.Models {
		if m.GetId() == a.model && m.GetContextWindow() > 0 {
			return m.GetContextWindow()
		}
	}
	return 0
}

const (
	zcodeLiveUsageWorkKey = "model_usage"
	zcodeLiveUsageTimeout = 5 * time.Second
)

func (a *Agent) usageReadContext() context.Context {
	if ctx := a.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// seedZCodeUsageWatermark records the current MAX(rowid) in model_usage for
// sessionID so resumed or newly opened sessions never replay historical rows
// as LEAPMUX_LIVE.
func (a *Agent) seedZCodeUsageWatermark(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	a.Mu.Lock()
	dbPath := a.usageDBPath
	epoch := a.sessionEpoch
	a.Mu.Unlock()
	if dbPath == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	readCtx, cancel := context.WithTimeout(ctx, zcodeLiveUsageTimeout)
	defer cancel()
	maxRowID, err := zcodeSessionMaxUsageRowID(readCtx, dbPath, sessionID)
	if err != nil {
		slog.Debug("zcode seed model_usage watermark failed", "agent_id", a.AgentID(), "session_id", sessionID, "error", err)
		return
	}
	a.Mu.Lock()
	if a.sessionID == sessionID && a.sessionEpoch == epoch && maxRowID > a.lastUsageRowID {
		a.lastUsageRowID = maxRowID
	}
	a.Mu.Unlock()
}

// reportZCodeUsageAccount extracts non-secret account identity metadata from
// ZCode's credential store without invoking an interactive OS Keychain prompt.
func (a *Agent) reportZCodeUsageAccount(ctx context.Context) {
	if a.credentials.path == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	creds, err := a.credentials.readContext(ctx)
	if err != nil {
		return
	}
	selection, _ := loadZCodeAccountSelection(a.homeDir)
	acct, _, ok := extractZCodeUsageAccount(creds, selection)
	if !ok {
		return
	}
	a.Mu.Lock()
	a.usageAccountIdentityKey = acct.IdentityKey
	a.Mu.Unlock()
	if a.sink != nil {
		a.sink.RecordUsageAccount(acct)
	}
}

// scheduleZCodeLiveUsageCapture triggers an asynchronous read-only model_usage
// pass strictly off the read loop, dispatchMu, and a.Mu. Only when usageDBPath
// is empty (synthetic unit tests without a backing SQLite store) does it fall
// back to recording turn.completed totals with a synthetic sessionID:turnSeq key.
func (a *Agent) scheduleZCodeLiveUsageCapture(sessionID string, fallbackUsage *zcodeUsage) {
	a.Mu.Lock()
	if sessionID == "" {
		sessionID = a.sessionID
	}
	dbPath := a.usageDBPath
	var (
		model        string
		workingDir   string
		accountKey   string
		turnSeq      uint64
		emitFallback bool
	)
	if dbPath != "" {
		if sessionID != "" {
			a.pendingUsageSessionID = sessionID
		}
	} else if fallbackUsage != nil && !fallbackUsage.empty() {
		a.fallbackUsageTurnSeq++
		turnSeq = a.fallbackUsageTurnSeq
		model = a.model
		workingDir = a.workingDir
		accountKey = a.usageAccountIdentityKey
		emitFallback = true
	}
	a.Mu.Unlock()

	if dbPath != "" {
		if sessionID != "" {
			a.usageRefresh.Run(zcodeLiveUsageWorkKey, a.syncZCodeLiveModelUsage)
		}
		return
	}
	if !emitFallback || a.sink == nil {
		return
	}
	dedupPrefix := sessionID
	if dedupPrefix == "" {
		dedupPrefix = "turn"
	}
	uncached := providerkit.NormalizeCacheInclusiveInput(
		fallbackUsage.InputTokens,
		fallbackUsage.CacheReadTokens,
		fallbackUsage.CacheWriteTokens,
	)
	a.sink.RecordUsage(agent.UsageRecord{
		DedupKey:                 dedupPrefix + ":" + strconv.FormatUint(turnSeq, 10),
		AgentSessionID:           sessionID,
		AccountIdentityKey:       accountKey,
		ModelID:                  model,
		WorkingDir:               workingDir,
		OccurredAt:               a.Clock().Now().UTC(),
		UncachedInputTokens:      uncached,
		CacheReadTokens:          max(0, fallbackUsage.CacheReadTokens),
		CacheWriteTokens:         max(0, fallbackUsage.CacheWriteTokens),
		NonReasoningOutputTokens: max(0, fallbackUsage.OutputTokens),
		CostSource:               leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
	})
}

func (a *Agent) syncZCodeLiveModelUsage() {
	a.Mu.Lock()
	dbPath := a.usageDBPath
	sessionID := a.pendingUsageSessionID
	a.pendingUsageSessionID = ""
	if sessionID == "" {
		sessionID = a.sessionID
	}
	currentSessionID := a.sessionID
	epoch := a.sessionEpoch
	var lastRowID int64
	if sessionID == currentSessionID {
		lastRowID = a.lastUsageRowID
	}
	workingDir := a.workingDir
	accountKey := a.usageAccountIdentityKey
	hook := a.beforeLiveUsageRead
	a.Mu.Unlock()

	if hook != nil {
		hook()
	}
	if dbPath == "" || sessionID == "" || a.sink == nil {
		return
	}
	readCtx, cancel := context.WithTimeout(a.usageReadContext(), zcodeLiveUsageTimeout)
	defer cancel()

	records, maxRowID, err := readZCodeLiveModelUsage(readCtx, dbPath, sessionID, lastRowID, workingDir, accountKey, a.Clock().Now().UTC())
	if err != nil {
		if readCtx.Err() == nil {
			slog.Debug("zcode live model_usage read failed", "agent_id", a.AgentID(), "session_id", sessionID, "error", err)
		}
		return
	}
	if maxRowID > lastRowID {
		a.Mu.Lock()
		if a.sessionID == sessionID && a.sessionEpoch == epoch && maxRowID > a.lastUsageRowID {
			a.lastUsageRowID = maxRowID
		}
		a.Mu.Unlock()
	}
	for _, rec := range records {
		a.sink.RecordUsage(rec)
	}
}
