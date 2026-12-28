package usage

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/drain"
	"golang.org/x/sync/errgroup"
)

// EngineConfig configures a Worker usage Engine.
type EngineConfig struct {
	SQLDB                *sql.DB
	Catalog              CatalogSource
	Registry             *agent.Registry
	Clock                quartz.Clock
	HomeDir              string
	Env                  map[string]string
	LiveLookup           LiveRefresherLookup
	RetryLister          RetryLister
	WorkspaceHintFunc    WorkspaceHintResolver
	OnPrivateStateChange PrivateStatePublisher
	// LockQuotaPublish optionally acquires an entity publish stripe around
	// quota reload + PublishState so concurrent quota updates cannot reorder.
	LockQuotaPublish func() func()
}

// Engine composes Store, QuotaCollector, HistoryScanner, and LiveTracker behind
// one Worker-owned lifecycle boundary.
type Engine struct {
	Store     *Store
	Collector *QuotaCollector
	Scanner   *HistoryScanner
	Live      *LiveTracker

	retryLister          RetryLister
	workspaceHintFunc    WorkspaceHintResolver
	onPrivateStateChange PrivateStatePublisher
	lockQuotaPublish     func() func()

	mu      sync.Mutex
	stopped bool
}

// NewEngine constructs a ready-to-use Engine.
func NewEngine(cfg EngineConfig) (*Engine, error) {
	clock := cfg.Clock
	if clock == nil {
		clock = quartz.NewReal()
	}
	store, err := NewStore(StoreConfig{DB: cfg.SQLDB, Catalog: cfg.Catalog, Clock: clock, Registry: cfg.Registry})
	if err != nil {
		return nil, err
	}

	e := &Engine{
		Store:                store,
		retryLister:          cfg.RetryLister,
		workspaceHintFunc:    cfg.WorkspaceHintFunc,
		onPrivateStateChange: cfg.OnPrivateStateChange,
		lockQuotaPublish:     cfg.LockQuotaPublish,
	}

	e.Live = NewLiveTracker(clock, store.ContextWindow, func(level *leapmuxv1.UsageLiveActivityLevel) {
		e.publishPrivateState(&leapmuxv1.WorkerStateUpdate{
			Update: &leapmuxv1.WorkerStateUpdate_UsageLiveActivity{
				UsageLiveActivity: level,
			},
		})
	})

	e.Collector = NewQuotaCollector(QuotaCollectorConfig{
		Store:      store,
		Registry:   cfg.Registry,
		LiveLookup: cfg.LiveLookup,
		Clock:      clock,
		HomeDir:    cfg.HomeDir,
		Env:        cfg.Env,
		OnQuotaChanged: func(ctx context.Context) {
			e.mu.Lock()
			lockFn := e.lockQuotaPublish
			e.mu.Unlock()
			if lockFn != nil {
				unlock := lockFn()
				defer unlock()
			}
			level, err := e.CurrentQuotaStateLevel(ctx)
			if err != nil {
				slog.Warn("load usage quota state for publish", "error", err)
				return
			}
			e.publishPrivateState(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_UsageQuota{
					UsageQuota: level,
				},
			})
		},
		OnQuotaLevelChanged: func(level *leapmuxv1.UsageQuotaStateLevel) {
			e.mu.Lock()
			lockFn := e.lockQuotaPublish
			e.mu.Unlock()
			if lockFn != nil {
				unlock := lockFn()
				defer unlock()
			}
			e.publishPrivateState(&leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_UsageQuota{
					UsageQuota: level,
				},
			})
		},
	})

	e.Scanner = NewHistoryScanner(HistoryScannerConfig{
		Store:             store,
		Registry:          cfg.Registry,
		Clock:             clock,
		HomeDir:           cfg.HomeDir,
		Env:               cfg.Env,
		WorkspaceHintFunc: cfg.WorkspaceHintFunc,
	})

	return e, nil
}

// SetPrivateStatePublisher replaces the private-state publish callback (used
// during Worker bootstrap once PrivateEventsBus is constructed).
func (e *Engine) SetPrivateStatePublisher(fn PrivateStatePublisher) {
	e.mu.Lock()
	e.onPrivateStateChange = fn
	e.mu.Unlock()
}

// SetLockQuotaPublish replaces the entity-publish lock wrapper used around
// quota reload + publish.
func (e *Engine) SetLockQuotaPublish(fn func() func()) {
	e.mu.Lock()
	e.lockQuotaPublish = fn
	e.mu.Unlock()
}

// SetRetryLister replaces the scheduled-retry lister callback.
func (e *Engine) SetRetryLister(fn RetryLister) {
	e.mu.Lock()
	e.retryLister = fn
	e.mu.Unlock()
}

func (e *Engine) publishPrivateState(update *leapmuxv1.WorkerStateUpdate) {
	e.mu.Lock()
	stopped := e.stopped
	pub := e.onPrivateStateChange
	e.mu.Unlock()
	if stopped || pub == nil || update == nil {
		return
	}
	pub(update)
}

// RecordLiveUsage records a live usage event into Worker SQLite and updates the
// in-memory LiveTracker burn rate.
func (e *Engine) RecordLiveUsage(ctx context.Context, provider leapmuxv1.AgentProvider, meta LiveAgentMeta, rec agent.UsageRecord) {
	if e.isStopped() {
		return
	}
	hint := meta.WorkspaceHint
	if hint == "" && e.workspaceHintFunc != nil && rec.WorkingDir != "" {
		hint = e.workspaceHintFunc(rec.WorkingDir)
		meta.WorkspaceHint = hint
	}
	inserted, err := e.Store.RecordUsageEvent(ctx, RecordEventInput{
		Provider:      provider,
		SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		AgentID:       meta.AgentID,
		WorkspaceHint: hint,
		Record:        rec,
	})
	if err != nil {
		slog.Warn("record live usage event", "provider", provider, "agent_id", meta.AgentID, "error", err)
		return
	}
	if inserted && meta.AgentID != "" {
		// Keep the exact variant in storage for pricing. Live activity shows the family.
		rec.ModelID, _ = e.Store.registry.Plugin(provider).SplitUsageModel(rec.ModelID)
		e.Live.OnUsageRecorded(meta.AgentID, rec, meta)
	}
}

// RecordLiveAccount persists account metadata observed on a live stream.
func (e *Engine) RecordLiveAccount(ctx context.Context, provider leapmuxv1.AgentProvider, info agent.UsageAccountInfo) {
	if e.isStopped() || info.IdentityKey == "" {
		return
	}
	if _, err := e.Store.UpsertAccount(ctx, provider, info); err != nil {
		slog.Warn("record live usage account", "provider", provider, "error", err)
	}
}

// RecordLiveQuota persists passive quota observations and publishes an updated
// UsageQuotaStateLevel to private-event subscribers.
func (e *Engine) RecordLiveQuota(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	accountIdentityKey string,
	observations []agent.UsageQuotaObservation,
) {
	if e.isStopped() || len(observations) == 0 {
		return
	}
	if err := e.Collector.RecordPassive(ctx, provider, accountIdentityKey, nil, observations); err != nil {
		slog.Warn("record live usage quota", "provider", provider, "error", err)
	}
}

// OnTurnStateChanged updates LiveTracker turn activity for agentID.
func (e *Engine) OnTurnStateChanged(agentID string, active bool, meta *LiveAgentMeta) {
	e.Live.OnTurnStateChanged(agentID, active, meta)
}

// OnContextUsage updates LiveTracker context fill measurements for agentID.
func (e *Engine) OnContextUsage(agentID string, reading ContextUsageReading, meta *LiveAgentMeta) {
	e.Live.OnContextUsage(agentID, reading, meta)
}

// OnAgentClosed clears agentID from LiveTracker burning_tabs immediately.
func (e *Engine) OnAgentClosed(agentID string) {
	e.Live.OnAgentClosed(agentID)
}

// RefreshRetryQueue reloads scheduled usage-limit retries from RetryLister and
// updates LiveTracker.
func (e *Engine) RefreshRetryQueue(ctx context.Context) {
	e.mu.Lock()
	stopped := e.stopped
	lister := e.retryLister
	e.mu.Unlock()
	if stopped || lister == nil {
		return
	}
	retries, err := lister(ctx)
	if err != nil {
		slog.Warn("list scheduled usage-limit retries", "error", err)
		return
	}
	e.Live.OnRetryQueueChanged(retries)
}

// CurrentQuotaStateLevel loads the latest UsageQuotaStateLevel from SQLite.
func (e *Engine) CurrentQuotaStateLevel(ctx context.Context) (*leapmuxv1.UsageQuotaStateLevel, error) {
	snapshots, accounts, err := e.Store.ListQuotas(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.UsageQuotaStateLevel{
		Snapshots: snapshots,
		Accounts:  accounts,
	}, nil
}

// CurrentLiveActivityLevel returns the current LiveTracker snapshot.
func (e *Engine) CurrentLiveActivityLevel() *leapmuxv1.UsageLiveActivityLevel {
	return e.Live.Snapshot()
}

// ListQuotas returns persisted quotas, accounts, burning tabs, and scheduled retries.
func (e *Engine) ListQuotas(ctx context.Context, req *leapmuxv1.ListUsageQuotasRequest) (*leapmuxv1.ListUsageQuotasResponse, error) {
	var providers []leapmuxv1.AgentProvider
	if req != nil {
		providers = req.Providers
	}
	snapshots, accounts, err := e.Store.ListQuotas(ctx, providers)
	if err != nil {
		return nil, err
	}
	burningTabs, retries := e.liveActivityForProviders(ctx, providers)
	return &leapmuxv1.ListUsageQuotasResponse{
		Snapshots:        snapshots,
		Accounts:         accounts,
		BurningTabs:      burningTabs,
		ScheduledRetries: retries,
	}, nil
}

// RefreshQuotas returns the selected providers' limits and live activity.
// A dashboard refresh also waits for the histories that the user enabled.
func (e *Engine) RefreshQuotas(ctx context.Context, req *leapmuxv1.RefreshUsageQuotasRequest) (*leapmuxv1.RefreshUsageQuotasResponse, error) {
	providers := req.GetProviders()
	var resp *leapmuxv1.RefreshUsageQuotasResponse
	group, refreshCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		var err error
		resp, err = e.Collector.Refresh(refreshCtx, providers, req.GetForce())
		return err
	})
	if req.GetScanHistory() {
		group.Go(func() error {
			return e.Scanner.ScanOptedIn(refreshCtx, providers)
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	burningTabs, retries := e.liveActivityForProviders(ctx, providers)
	resp.BurningTabs = burningTabs
	resp.ScheduledRetries = retries
	return resp, nil
}

func (e *Engine) liveActivityForProviders(
	ctx context.Context,
	providers []leapmuxv1.AgentProvider,
) ([]*leapmuxv1.UsageBurningTab, []*leapmuxv1.UsageScheduledRetry) {
	live := e.Live.Snapshot()
	retries := live.ScheduledRetries
	e.mu.Lock()
	lister := e.retryLister
	e.mu.Unlock()
	if lister != nil {
		if fresh, listErr := lister(ctx); listErr == nil {
			retries = fresh
		}
	}
	if len(providers) == 0 {
		return live.BurningTabs, retries
	}
	allowed := make(map[leapmuxv1.AgentProvider]struct{}, len(providers))
	for _, p := range providers {
		allowed[p] = struct{}{}
	}
	var filteredTabs []*leapmuxv1.UsageBurningTab
	for _, tab := range live.BurningTabs {
		if _, ok := allowed[tab.AgentProvider]; ok {
			filteredTabs = append(filteredTabs, tab)
		}
	}
	var filteredRetries []*leapmuxv1.UsageScheduledRetry
	for _, r := range retries {
		if _, ok := allowed[r.AgentProvider]; ok {
			filteredRetries = append(filteredRetries, r)
		}
	}
	return filteredTabs, filteredRetries
}

// QueryOverview delegates to Store.QueryOverview.
func (e *Engine) QueryOverview(ctx context.Context, req *leapmuxv1.QueryUsageOverviewRequest) (*leapmuxv1.QueryUsageOverviewResponse, error) {
	return e.Store.QueryOverview(ctx, req)
}

// QuerySessions delegates to Store.QuerySessions.
func (e *Engine) QuerySessions(ctx context.Context, req *leapmuxv1.QueryUsageSessionsRequest) (*leapmuxv1.QueryUsageSessionsResponse, error) {
	return e.Store.QuerySessions(ctx, req)
}

// QuerySessionTurns delegates to Store.QuerySessionTurns.
func (e *Engine) QuerySessionTurns(ctx context.Context, req *leapmuxv1.QueryUsageSessionTurnsRequest) (*leapmuxv1.QueryUsageSessionTurnsResponse, error) {
	return e.Store.QuerySessionTurns(ctx, req)
}

// ListPriceOverrides delegates to Store.ListPriceOverrides.
func (e *Engine) ListPriceOverrides(ctx context.Context) (*leapmuxv1.ListUsagePriceOverridesResponse, error) {
	return e.Store.ListPriceOverrides(ctx)
}

// SetPriceOverride delegates to Store.SetPriceOverride.
func (e *Engine) SetPriceOverride(ctx context.Context, req *leapmuxv1.SetUsagePriceOverrideRequest) (*leapmuxv1.SetUsagePriceOverrideResponse, error) {
	return e.Store.SetPriceOverride(ctx, req)
}

// GetConfig returns the Worker's usage configuration and live scan progress.
func (e *Engine) GetConfig(ctx context.Context) (*leapmuxv1.GetUsageConfigResponse, error) {
	return e.Store.GetConfig(ctx, e.Scanner.IsScanning)
}

// UpdateConfig persists configuration updates and triggers an asynchronous scan
// when trigger_scan_now is set or any provider transitions to OPTED_IN.
func (e *Engine) UpdateConfig(ctx context.Context, req *leapmuxv1.UpdateUsageConfigRequest) (*leapmuxv1.UpdateUsageConfigResponse, error) {
	resp, err := e.Store.UpdateConfig(ctx, req, e.Scanner.IsScanning)
	if err != nil {
		return nil, err
	}
	var triggerProviders []leapmuxv1.AgentProvider
	for _, u := range req.ScanConsents {
		if u.Consent == leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN {
			triggerProviders = append(triggerProviders, u.AgentProvider)
		}
	}
	if req.TriggerScanNow {
		e.Scanner.TriggerAsync(nil)
	} else if len(triggerProviders) > 0 {
		e.Scanner.TriggerAsync(triggerProviders)
	}
	// Re-read statuses so scan_in_progress reflects newly started scans.
	cfg, cfgErr := e.Store.GetConfig(ctx, e.Scanner.IsScanning)
	if cfgErr == nil {
		resp.ProviderScans = cfg.ProviderScans
	}
	return resp, nil
}

// PruneExpired deletes expired usage rows and rollups.
func (e *Engine) PruneExpired(ctx context.Context) (int64, int64, error) {
	if e.isStopped() {
		return 0, 0, nil
	}
	return e.Store.PruneExpired(ctx)
}

// Stop stops LiveTracker timers and cancels/drains active HistoryScanner
// goroutines before Worker SQLite closes.
func (e *Engine) Stop(deadline *drain.Deadline) {
	e.mu.Lock()
	e.stopped = true
	e.mu.Unlock()

	e.Live.Stop()
	e.Collector.Stop()
	e.Scanner.Stop(deadline)
}

func (e *Engine) isStopped() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopped
}
