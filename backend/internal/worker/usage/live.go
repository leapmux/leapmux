package usage

import (
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"google.golang.org/protobuf/proto"
)

const liveDecayTimerTag = "usage-live-decay"

type tokenSample struct {
	at            time.Time
	totalTokens   int64
	cacheRead     int64
	uncachedInput int64
	cacheWrite    int64
}

type liveAgentEntry struct {
	meta                LiveAgentMeta
	activeTurn          bool
	contextPercent      *float64
	contextTokens       int64
	contextWindow       int64
	sessionWindowTokens int64
	samples             []tokenSample
}

// LiveTracker tracks rolling 5-minute token burn rates, active turns, context
// utilization, and scheduled usage-limit retries across live agents.
type LiveTracker struct {
	clock    quartz.Clock
	onChange func(*leapmuxv1.UsageLiveActivityLevel)
	// contextWindow returns the window of a model for an agent that states none, or 0.
	contextWindow func(provider leapmuxv1.AgentProvider, model string) int64

	// publishMu serializes snapshot build + onChange publication (lock order:
	// publishMu -> mu) so concurrent OnTurnStateChanged and OnAgentClosed calls
	// cannot publish stale burning state after a close.
	publishMu sync.Mutex

	mu         sync.Mutex
	stopped    bool
	entries    map[string]*liveAgentEntry
	retries    []*leapmuxv1.UsageScheduledRetry
	decayTimer *quartz.Timer
}

// NewLiveTracker creates a LiveTracker using clock (quartz.NewReal() if nil).
// contextWindow returns the window of a model for an agent that states none, or
// 0. It can be nil.
func NewLiveTracker(
	clock quartz.Clock,
	contextWindow func(provider leapmuxv1.AgentProvider, model string) int64,
	onChange func(*leapmuxv1.UsageLiveActivityLevel),
) *LiveTracker {
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &LiveTracker{
		clock:         clock,
		contextWindow: contextWindow,
		onChange:      onChange,
		entries:       make(map[string]*liveAgentEntry),
	}
}

// OnTurnStateChanged updates whether agentID has an active turn.
func (t *LiveTracker) OnTurnStateChanged(agentID string, active bool, meta *LiveAgentMeta) {
	if agentID == "" {
		return
	}
	t.publishMu.Lock()
	defer t.publishMu.Unlock()

	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	now := t.clock.Now().UTC()
	entry := t.entries[agentID]
	if entry == nil {
		if !active {
			t.mu.Unlock()
			return
		}
		entry = &liveAgentEntry{meta: LiveAgentMeta{AgentID: agentID}}
		t.entries[agentID] = entry
	}
	if meta != nil {
		mergeLiveAgentMeta(&entry.meta, *meta)
	}
	entry.activeTurn = active
	t.pruneExpiredLocked(now)
	t.rescheduleDecayTimerLocked(now)
	snap := t.buildSnapshotLocked(now)
	onChange := t.onChange
	t.mu.Unlock()

	if onChange != nil {
		onChange(snap)
	}
}

// OnContextUsage updates the latest prompt context fill measurements for agentID.
func (t *LiveTracker) OnContextUsage(agentID string, reading ContextUsageReading, meta *LiveAgentMeta) {
	if agentID == "" {
		return
	}
	var pctPtr *float64
	if reading.ContextPercent != nil {
		pct := *reading.ContextPercent
		if math.IsNaN(pct) || math.IsInf(pct, 0) {
			return
		}
		if pct < 0 {
			pct = 0
		}
		pctPtr = &pct
	}
	tokens := max(0, reading.ContextTokens)
	window := max(0, reading.ContextWindow)
	if pctPtr == nil && tokens == 0 && window == 0 {
		return
	}
	t.publishMu.Lock()
	defer t.publishMu.Unlock()

	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	now := t.clock.Now().UTC()
	entry := t.entries[agentID]
	if entry == nil {
		if meta == nil {
			t.mu.Unlock()
			return
		}
		entry = &liveAgentEntry{meta: LiveAgentMeta{AgentID: agentID}}
		t.entries[agentID] = entry
	}
	if meta != nil {
		mergeLiveAgentMeta(&entry.meta, *meta)
	}
	entry.contextPercent = pctPtr
	entry.contextTokens = tokens
	entry.contextWindow = window
	t.pruneExpiredLocked(now)
	t.rescheduleDecayTimerLocked(now)
	snap := t.buildSnapshotLocked(now)
	onChange := t.onChange
	t.mu.Unlock()

	if onChange != nil {
		onChange(snap)
	}
}

// OnUsageRecorded records a new live turn's tokens into agentID's rolling
// 5-minute burn window.
func (t *LiveTracker) OnUsageRecorded(agentID string, rec agent.UsageRecord, meta LiveAgentMeta) {
	if agentID == "" {
		return
	}
	total := rec.TotalTokens()
	t.publishMu.Lock()
	defer t.publishMu.Unlock()

	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	now := t.clock.Now().UTC()
	entry := t.entries[agentID]
	if entry == nil {
		entry = &liveAgentEntry{meta: LiveAgentMeta{AgentID: agentID}}
		t.entries[agentID] = entry
	}
	mergeLiveAgentMeta(&entry.meta, meta)
	if rec.ModelID != "" {
		entry.meta.ModelID = rec.ModelID
	}
	if rec.AccountIdentityKey != "" {
		entry.meta.AccountIdentityKey = rec.AccountIdentityKey
	}
	if rec.WorkingDir != "" {
		entry.meta.WorkingDir = rec.WorkingDir
	}
	if total > 0 {
		entry.samples = append(entry.samples, tokenSample{
			at:            now,
			totalTokens:   total,
			cacheRead:     max(0, rec.CacheReadTokens),
			uncachedInput: max(0, rec.UncachedInputTokens),
			cacheWrite:    max(0, rec.CacheWriteTokens),
		})
		entry.sessionWindowTokens = agent.SaturatingAddInt64(entry.sessionWindowTokens, total)
	}
	t.pruneExpiredLocked(now)
	t.rescheduleDecayTimerLocked(now)
	snap := t.buildSnapshotLocked(now)
	onChange := t.onChange
	t.mu.Unlock()

	if onChange != nil {
		onChange(snap)
	}
}

// OnAgentClosed immediately removes agentID from burning_tabs (for tab close,
// retirement, or workspace archival).
func (t *LiveTracker) OnAgentClosed(agentID string) {
	if agentID == "" {
		return
	}
	t.publishMu.Lock()
	defer t.publishMu.Unlock()

	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	if _, ok := t.entries[agentID]; !ok {
		t.mu.Unlock()
		return
	}
	delete(t.entries, agentID)
	now := t.clock.Now().UTC()
	t.rescheduleDecayTimerLocked(now)
	snap := t.buildSnapshotLocked(now)
	onChange := t.onChange
	t.mu.Unlock()

	if onChange != nil {
		onChange(snap)
	}
}

// OnRetryQueueChanged replaces the tracked scheduled usage-limit retries and
// notifies subscribers.
func (t *LiveTracker) OnRetryQueueChanged(retries []*leapmuxv1.UsageScheduledRetry) {
	t.publishMu.Lock()
	defer t.publishMu.Unlock()

	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.retries = cloneScheduledRetries(retries)
	now := t.clock.Now().UTC()
	t.pruneExpiredLocked(now)
	snap := t.buildSnapshotLocked(now)
	onChange := t.onChange
	t.mu.Unlock()

	if onChange != nil {
		onChange(snap)
	}
}

// Snapshot returns the current UsageLiveActivityLevel snapshot.
func (t *LiveTracker) Snapshot() *leapmuxv1.UsageLiveActivityLevel {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock.Now().UTC()
	t.pruneExpiredLocked(now)
	return t.buildSnapshotLocked(now)
}

// Stop latches the tracker stopped and stops any armed decay timer so late
// callbacks cannot re-arm timers after shutdown.
func (t *LiveTracker) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = true
	if t.decayTimer != nil {
		t.decayTimer.Stop()
		t.decayTimer = nil
	}
}

func (t *LiveTracker) onDecayTick() {
	t.publishMu.Lock()
	defer t.publishMu.Unlock()

	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	now := t.clock.Now().UTC()
	t.pruneExpiredLocked(now)
	t.rescheduleDecayTimerLocked(now)
	snap := t.buildSnapshotLocked(now)
	onChange := t.onChange
	t.mu.Unlock()

	if onChange != nil {
		onChange(snap)
	}
}

func (t *LiveTracker) pruneExpiredLocked(now time.Time) {
	cutoff := now.Add(-LiveBurnWindow)
	for agentID, entry := range t.entries {
		kept := entry.samples[:0]
		for _, sample := range entry.samples {
			if sample.at.After(cutoff) {
				kept = append(kept, sample)
			}
		}
		entry.samples = kept
		if !entry.activeTurn && len(entry.samples) == 0 {
			delete(t.entries, agentID)
		}
	}
}

func (t *LiveTracker) rescheduleDecayTimerLocked(now time.Time) {
	if t.decayTimer != nil {
		t.decayTimer.Stop()
		t.decayTimer = nil
	}
	if t.stopped {
		return
	}
	var earliestExpiry time.Time
	for _, entry := range t.entries {
		if len(entry.samples) == 0 {
			continue
		}
		expiry := entry.samples[0].at.Add(LiveBurnWindow)
		if earliestExpiry.IsZero() || expiry.Before(earliestExpiry) {
			earliestExpiry = expiry
		}
	}
	if earliestExpiry.IsZero() {
		return
	}
	delay := earliestExpiry.Sub(now)
	if delay < time.Millisecond {
		delay = time.Millisecond
	}
	t.decayTimer = t.clock.AfterFunc(delay, t.onDecayTick, liveDecayTimerTag)
}

func (t *LiveTracker) buildSnapshotLocked(now time.Time) *leapmuxv1.UsageLiveActivityLevel {
	tabs := make([]*leapmuxv1.UsageBurningTab, 0, len(t.entries))
	cutoff := now.Add(-LiveBurnWindow)
	windowMinutes := LiveBurnWindow.Minutes()

	for _, entry := range t.entries {
		var recentTotal, cacheRead, inputTotal int64
		for _, sample := range entry.samples {
			if !sample.at.After(cutoff) {
				continue
			}
			recentTotal = agent.SaturatingAddInt64(recentTotal, sample.totalTokens)
			cacheRead = agent.SaturatingAddInt64(cacheRead, sample.cacheRead)
			inputTotal = agent.SaturatingAddInt64(inputTotal, sample.uncachedInput, sample.cacheRead, sample.cacheWrite)
		}
		if !entry.activeTurn && recentTotal == 0 {
			continue
		}
		var cacheHitPct float64
		if inputTotal > 0 {
			cacheHitPct = (float64(cacheRead) / float64(inputTotal)) * 100
		}
		tokensPerMin := int64(math.Round(float64(recentTotal) / windowMinutes))
		var ctxPct *float64
		if entry.contextPercent != nil {
			v := *entry.contextPercent
			ctxPct = &v
		}
		// A percentage of the agent can contradict the window of the catalog, so only one of them applies.
		window := entry.contextWindow
		if window == 0 && ctxPct == nil && entry.contextTokens > 0 && t.contextWindow != nil {
			window = t.contextWindow(entry.meta.Provider, entry.meta.ModelID)
			if window > 0 {
				v := (float64(entry.contextTokens) / float64(window)) * 100
				ctxPct = &v
			}
		}
		tabs = append(tabs, &leapmuxv1.UsageBurningTab{
			AgentId:             entry.meta.AgentID,
			Title:               entry.meta.Title,
			AgentProvider:       entry.meta.Provider,
			AccountIdentityKey:  entry.meta.AccountIdentityKey,
			ModelId:             entry.meta.ModelID,
			WorkingDir:          entry.meta.WorkingDir,
			WorkspaceHint:       entry.meta.WorkspaceHint,
			TokensPerMin:        tokensPerMin,
			ContextPercent:      ctxPct,
			ContextTokens:       entry.contextTokens,
			ContextWindow:       window,
			CacheHitPercent:     cacheHitPct,
			SessionWindowTokens: entry.sessionWindowTokens,
			ActiveTurn:          entry.activeTurn,
		})
	}

	slices.SortFunc(tabs, func(a, b *leapmuxv1.UsageBurningTab) int {
		if a.ActiveTurn != b.ActiveTurn {
			if a.ActiveTurn {
				return -1
			}
			return 1
		}
		if a.TokensPerMin != b.TokensPerMin {
			if a.TokensPerMin > b.TokensPerMin {
				return -1
			}
			return 1
		}
		return strings.Compare(a.AgentId, b.AgentId)
	})

	return &leapmuxv1.UsageLiveActivityLevel{
		BurningTabs:      tabs,
		ScheduledRetries: cloneScheduledRetries(t.retries),
	}
}

func mergeLiveAgentMeta(dst *LiveAgentMeta, src LiveAgentMeta) {
	if src.AgentID != "" {
		dst.AgentID = src.AgentID
	}
	if src.Title != "" {
		dst.Title = src.Title
	}
	if src.Provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		dst.Provider = src.Provider
	}
	if src.AccountIdentityKey != "" {
		dst.AccountIdentityKey = src.AccountIdentityKey
	}
	if src.ModelID != "" {
		dst.ModelID = src.ModelID
	}
	if src.WorkingDir != "" {
		dst.WorkingDir = src.WorkingDir
	}
	if src.WorkspaceHint != "" {
		dst.WorkspaceHint = src.WorkspaceHint
	}
}

func cloneScheduledRetries(in []*leapmuxv1.UsageScheduledRetry) []*leapmuxv1.UsageScheduledRetry {
	if len(in) == 0 {
		return nil
	}
	out := make([]*leapmuxv1.UsageScheduledRetry, len(in))
	for i, item := range in {
		if item == nil {
			continue
		}
		out[i] = proto.CloneOf(item)
	}
	return out
}
