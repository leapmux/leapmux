package usage

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
)

const (
	defaultSessionsPageLimit = 50
	maxSessionsPageLimit     = 200
)

var (
	// ErrInvalidFilter indicates a malformed UsageFilter (for example, bad RFC3339 or start > end).
	ErrInvalidFilter = errors.New("invalid usage filter")
	// ErrInvalidCursor indicates a malformed pagination cursor.
	ErrInvalidCursor = errors.New("invalid usage sessions cursor")
	// ErrInvalidConfig indicates an invalid retention or scan consent configuration update.
	ErrInvalidConfig = errors.New("invalid usage configuration")
)

// Store persists and queries durable usage events, UTC-hour rollups, accounts,
// quota snapshots, scan cursors, scan consent preferences, and price overrides
// in Worker SQLite.
type Store struct {
	sqlDB    *sql.DB
	queries  *db.Queries
	catalog  CatalogSource
	registry *agent.Registry
	clock    quartz.Clock
}

// CatalogSource supplies the current model catalog. *modelcatalog.Service implements it.
type CatalogSource interface {
	Catalog() *modelcatalog.Catalog
}

// StoreConfig configures a Store.
type StoreConfig struct {
	DB       *sql.DB
	Catalog  CatalogSource
	Registry *agent.Registry
	// Clock is the real clock when it is nil.
	Clock quartz.Clock
}

// NewStore constructs a Store.
func NewStore(cfg StoreConfig) (*Store, error) {
	if cfg.DB == nil || cfg.Catalog == nil {
		return nil, errors.New("the usage store requires a database and a model catalog")
	}
	if cfg.Clock == nil {
		cfg.Clock = quartz.NewReal()
	}
	if cfg.Registry == nil {
		cfg.Registry = &agent.Registry{}
	}
	return &Store{
		sqlDB:    cfg.DB,
		queries:  db.New(cfg.DB),
		catalog:  cfg.Catalog,
		registry: cfg.Registry,
		clock:    cfg.Clock,
	}, nil
}

// ContextWindow returns the context window that the model catalog lists for a
// model of an agent, or 0.
func (s *Store) ContextWindow(provider leapmuxv1.AgentProvider, model string) int64 {
	return s.catalog.Catalog().ContextWindow(s.registry.ModelCatalogProvider(provider), model)
}

// pricing returns the prices for one query.
func (s *Store) pricing(ctx context.Context) (*PricingResolver, error) {
	overrides, err := s.loadOverridesMap(ctx)
	if err != nil {
		return nil, err
	}
	return NewPricingResolver(s.catalog.Catalog(), s.registry, overrides), nil
}

// RecordUsageEvent saves a deduplicated event and updates the affected
// UTC-hour rollups in the same SQLite transaction.
func (s *Store) RecordUsageEvent(ctx context.Context, in RecordEventInput) (bool, error) {
	inserted, err := s.RecordUsageEventBatch(ctx, []RecordEventInput{in})
	return inserted > 0, err
}

// RecordUsageEventBatch persists a batch of usage events and their UTC-hour
// rollup deltas inside a single SQLite transaction, reading retention_days and
// caching account IDs once per batch.
func (s *Store) RecordUsageEventBatch(ctx context.Context, inputs []RecordEventInput) (int, error) {
	if len(inputs) == 0 {
		return 0, nil
	}
	for _, in := range inputs {
		if !IsValidAgentProvider(in.Provider) {
			return 0, fmt.Errorf("invalid agent provider: %d", in.Provider)
		}
		if strings.TrimSpace(in.Record.DedupKey) == "" {
			return 0, errors.New("usage record requires a non-empty dedup key")
		}
	}

	now := s.clock.Now().UTC()
	tx, err := s.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.queries.WithTx(tx)

	var (
		retentionLoaded bool
		retentionDays   int32
	)
	type acctCacheKey struct {
		provider    leapmuxv1.AgentProvider
		identityKey string
	}
	acctCache := make(map[acctCacheKey]string)

	type scanHour struct {
		provider leapmuxv1.AgentProvider
		start    time.Time
	}
	rebuild := make(map[scanHour]struct{})
	changedCount := 0
	for _, in := range inputs {
		dedupKey := strings.TrimSpace(in.Record.DedupKey)
		sourceOrigin := in.SourceOrigin
		if sourceOrigin == leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_UNSPECIFIED {
			sourceOrigin = leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE
		}
		occurredAt := in.Record.OccurredAt.UTC()
		if occurredAt.IsZero() {
			occurredAt = now
		}

		if sourceOrigin == leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN {
			if !retentionLoaded {
				days, rErr := getRetentionDaysTx(ctx, qtx)
				if rErr != nil {
					return 0, rErr
				}
				retentionDays = days
				retentionLoaded = true
			}
			if retentionDays > 0 {
				cutoff := now.AddDate(0, 0, -int(retentionDays))
				if occurredAt.Before(cutoff) {
					continue
				}
			}
		}

		uncachedInput := max(0, in.Record.UncachedInputTokens)
		cacheRead := max(0, in.Record.CacheReadTokens)
		cacheWrite := max(0, in.Record.CacheWriteTokens)
		nonReasoningOutput := max(0, in.Record.NonReasoningOutputTokens)
		reasoning := max(0, in.Record.ReasoningTokens)
		creditsMicros := max(0, in.Record.CreditsAmountMicros)
		latencyMS := max(0, in.Record.LatencyMS)
		ttftMS := max(0, in.Record.TTFTMS)

		costSource := in.Record.CostSource
		costMicros := max(0, in.Record.CostUSDMicros)
		if !IsAuthoritativeCostSource(costSource) {
			costSource = leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED
			costMicros = 0
		}

		var accountIDNull sql.NullString
		identityKey := strings.TrimSpace(in.Record.AccountIdentityKey)
		if identityKey != "" {
			ck := acctCacheKey{provider: in.Provider, identityKey: identityKey}
			if cachedID, ok := acctCache[ck]; ok {
				accountIDNull = sql.NullString{String: cachedID, Valid: true}
			} else {
				acct, aErr := s.ensureAccountTx(ctx, qtx, in.Provider, agent.UsageAccountInfo{
					IdentityKey: identityKey,
				}, now)
				if aErr != nil {
					return 0, aErr
				}
				acctCache[ck] = acct.ID
				accountIDNull = sql.NullString{String: acct.ID, Valid: true}
			}
		}

		event := db.UsageEvent{
			ID:                       id.Generate(),
			AgentProvider:            in.Provider,
			DedupKey:                 dedupKey,
			SourceOrigin:             sourceOrigin,
			AgentID:                  in.AgentID,
			AgentSessionID:           in.Record.AgentSessionID,
			ParentSessionID:          in.Record.ParentSessionID,
			SubagentRole:             in.Record.SubagentRole,
			AccountID:                accountIDNull,
			ModelID:                  in.Record.ModelID,
			ServingModelID:           in.Record.ServingModelID,
			WorkingDir:               in.Record.WorkingDir,
			WorkspaceHint:            in.WorkspaceHint,
			OccurredAt:               sqltime.NewSQLiteTime(occurredAt),
			UncachedInputTokens:      uncachedInput,
			CacheReadTokens:          cacheRead,
			CacheWriteTokens:         cacheWrite,
			NonReasoningOutputTokens: nonReasoningOutput,
			ReasoningTokens:          reasoning,
			CostUsdMicros:            costMicros,
			CostSource:               costSource,
			CreditsAmountMicros:      creditsMicros,
			CreditsUnit:              in.Record.CreditsUnit,
			LatencyMs:                latencyMS,
			TtftMs:                   ttftMS,
			IsOverage:                in.Record.IsOverage,
		}
		rowsAffected, iErr := qtx.InsertUsageEvent(ctx, db.InsertUsageEventParams(event))
		if iErr != nil {
			return 0, iErr
		}

		if rowsAffected == 1 {
			if err := addUsageToHour(ctx, qtx, event); err != nil {
				return 0, err
			}
			changedCount++
			continue
		}

		if in.Record.ResolveServingToken && sourceOrigin == leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN {
			when, err := qtx.ResolveUsageEventModel(ctx, db.ResolveUsageEventModelParams{
				AgentProvider: in.Provider, DedupKey: dedupKey, SourceOrigin: sourceOrigin,
				ServingModelID: event.ServingModelID, ModelID: event.ModelID,
			})
			if err == nil {
				rebuild[scanHour{in.Provider, when.UTC().Truncate(time.Hour)}] = struct{}{}
				changedCount++
			} else if !errors.Is(err, sql.ErrNoRows) {
				return 0, err
			}
			continue
		}

		if in.Record.UpdateIfHigher {
			existing, gErr := qtx.GetUsageEventByDedupKey(ctx, db.GetUsageEventByDedupKeyParams{
				AgentProvider: in.Provider,
				DedupKey:      dedupKey,
			})
			if gErr != nil {
				return 0, gErr
			}
			nextUncached := max(existing.UncachedInputTokens, uncachedInput)
			nextCacheRead := max(existing.CacheReadTokens, cacheRead)
			nextCacheWrite := max(existing.CacheWriteTokens, cacheWrite)
			nextOutput := max(existing.NonReasoningOutputTokens, nonReasoningOutput)
			nextReasoning := max(existing.ReasoningTokens, reasoning)
			nextCost := max(existing.CostUsdMicros, costMicros)
			nextCredits := max(existing.CreditsAmountMicros, creditsMicros)
			nextOverage := existing.IsOverage || in.Record.IsOverage

			dUncached := nextUncached - existing.UncachedInputTokens
			dCacheRead := nextCacheRead - existing.CacheReadTokens
			dCacheWrite := nextCacheWrite - existing.CacheWriteTokens
			dOutput := nextOutput - existing.NonReasoningOutputTokens
			dReasoning := nextReasoning - existing.ReasoningTokens
			dCost := nextCost - existing.CostUsdMicros
			dCredits := nextCredits - existing.CreditsAmountMicros
			overagePromoted := !existing.IsOverage && nextOverage
			if dUncached == 0 && dCacheRead == 0 && dCacheWrite == 0 && dOutput == 0 && dReasoning == 0 && dCost == 0 && dCredits == 0 && !overagePromoted {
				continue
			}

			nextCreditsUnit := existing.CreditsUnit
			if in.Record.CreditsUnit != "" {
				nextCreditsUnit = in.Record.CreditsUnit
			}
			if uErr := qtx.UpdateUsageEventMetrics(ctx, db.UpdateUsageEventMetricsParams{
				UncachedInputTokens:      nextUncached,
				CacheReadTokens:          nextCacheRead,
				CacheWriteTokens:         nextCacheWrite,
				NonReasoningOutputTokens: nextOutput,
				ReasoningTokens:          nextReasoning,
				CostUsdMicros:            nextCost,
				CreditsAmountMicros:      nextCredits,
				CreditsUnit:              nextCreditsUnit,
				IsOverage:                nextOverage,
				AgentProvider:            in.Provider,
				DedupKey:                 dedupKey,
			}); uErr != nil {
				return 0, uErr
			}

			deltaTotal := agent.SaturatingAddInt64(dUncached, dCacheRead, dCacheWrite, dOutput, dReasoning)
			var deltaSubagent int64
			if existing.ParentSessionID != "" {
				deltaSubagent = deltaTotal
			}
			var deltaOverage int64
			switch {
			case overagePromoted:
				deltaOverage = agent.SaturatingAddInt64(nextUncached, nextCacheRead, nextCacheWrite, nextOutput, nextReasoning)
			case existing.IsOverage:
				deltaOverage = deltaTotal
			}
			utcHourBucket := existing.OccurredAt.UTC().Truncate(time.Hour).Format(time.RFC3339)
			if uErr := qtx.UpsertUsageHourlyRollup(ctx, db.UpsertUsageHourlyRollupParams{
				UtcHourBucket:            utcHourBucket,
				AgentProvider:            existing.AgentProvider,
				AccountID:                existing.AccountID.String,
				ModelID:                  existing.ModelID,
				ServingModelID:           existing.ServingModelID,
				WorkingDir:               existing.WorkingDir,
				WorkspaceHint:            existing.WorkspaceHint,
				SourceOrigin:             existing.SourceOrigin,
				CostSource:               existing.CostSource,
				UncachedInputTokens:      dUncached,
				CacheReadTokens:          dCacheRead,
				CacheWriteTokens:         dCacheWrite,
				NonReasoningOutputTokens: dOutput,
				ReasoningTokens:          dReasoning,
				CostUsdMicros:            dCost,
				TurnCount:                0,
				SubagentTokens:           deltaSubagent,
				ZeroCacheTurns:           0,
				CreditsAmountMicros:      dCredits,
				CreditsUnit:              in.Record.CreditsUnit,
				OverageTokens:            deltaOverage,
			}); uErr != nil {
				return 0, uErr
			}
			changedCount++
		}
	}

	// A model change moves a turn between rollups. Recompute only the
	// affected scan hours from stored events, preserving the original counts.
	for hour := range rebuild {
		const origin = leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN
		if err := qtx.DeleteUsageRollupsForHour(ctx, db.DeleteUsageRollupsForHourParams{
			AgentProvider: hour.provider, SourceOrigin: origin, UtcHourBucket: hour.start.Format(time.RFC3339),
		}); err != nil {
			return 0, err
		}
		events, err := qtx.ListUsageEventsForHour(ctx, db.ListUsageEventsForHourParams{
			AgentProvider: hour.provider, SourceOrigin: origin,
			StartAt: sqltime.NewSQLiteTime(hour.start), EndAt: sqltime.NewSQLiteTime(hour.start.Add(time.Hour)),
		})
		if err != nil {
			return 0, err
		}
		for _, event := range events {
			if err := addUsageToHour(ctx, qtx, event); err != nil {
				return 0, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return changedCount, nil
}

func addUsageToHour(ctx context.Context, q *db.Queries, event db.UsageEvent) error {
	total := eventTokens(event).Total()
	row := db.UpsertUsageHourlyRollupParams{
		UtcHourBucket:            event.OccurredAt.UTC().Truncate(time.Hour).Format(time.RFC3339),
		AgentProvider:            event.AgentProvider,
		AccountID:                event.AccountID.String,
		ModelID:                  event.ModelID,
		ServingModelID:           event.ServingModelID,
		WorkingDir:               event.WorkingDir,
		WorkspaceHint:            event.WorkspaceHint,
		SourceOrigin:             event.SourceOrigin,
		CostSource:               event.CostSource,
		UncachedInputTokens:      event.UncachedInputTokens,
		CacheReadTokens:          event.CacheReadTokens,
		CacheWriteTokens:         event.CacheWriteTokens,
		NonReasoningOutputTokens: event.NonReasoningOutputTokens,
		ReasoningTokens:          event.ReasoningTokens,
		CostUsdMicros:            event.CostUsdMicros,
		TurnCount:                1,
		CreditsAmountMicros:      event.CreditsAmountMicros,
		CreditsUnit:              event.CreditsUnit,
	}
	if event.ParentSessionID != "" {
		row.SubagentTokens = total
	}
	if event.IsOverage {
		row.OverageTokens = total
	}
	if event.CacheReadTokens == 0 && (event.UncachedInputTokens > 0 || event.CacheWriteTokens > 0) {
		row.ZeroCacheTurns = 1
	}
	return q.UpsertUsageHourlyRollup(ctx, row)
}

// UpsertAccount persists canonical non-secret account metadata.
func (s *Store) UpsertAccount(ctx context.Context, provider leapmuxv1.AgentProvider, info agent.UsageAccountInfo) (*leapmuxv1.UsageAccount, error) {
	if !IsValidAgentProvider(provider) {
		return nil, fmt.Errorf("invalid agent provider: %d", provider)
	}
	if strings.TrimSpace(info.IdentityKey) == "" {
		return nil, errors.New("usage account requires a non-empty identity key")
	}
	row, err := s.ensureAccountTx(ctx, s.queries, provider, info, s.clock.Now().UTC())
	if err != nil {
		return nil, err
	}
	return accountRowToProto(row), nil
}

func (s *Store) ensureAccountTx(
	ctx context.Context,
	q *db.Queries,
	provider leapmuxv1.AgentProvider,
	info agent.UsageAccountInfo,
	now time.Time,
) (db.UsageAccount, error) {
	identityKey := strings.TrimSpace(info.IdentityKey)
	return q.UpsertUsageAccount(ctx, db.UpsertUsageAccountParams{
		ID:            id.Generate(),
		AgentProvider: provider,
		IdentityKey:   identityKey,
		DisplayLabel:  strings.TrimSpace(info.DisplayLabel),
		EmailRedacted: strings.TrimSpace(info.EmailRedacted),
		PlanTier:      strings.TrimSpace(info.PlanTier),
		AuthMode:      strings.TrimSpace(info.AuthMode),
		OrgName:       strings.TrimSpace(info.OrgName),
		UpdatedAt:     sqltime.NewSQLiteTime(now),
	})
}

// UpsertQuotaSnapshots atomically persists quota snapshots for provider and,
// when a resolved account ID is present, deletes stale placeholder rows keyed
// with account_id = ” for the same (agent_provider, bucket_key).
func (s *Store) UpsertQuotaSnapshots(
	ctx context.Context,
	provider leapmuxv1.AgentProvider,
	accountIdentityKey string,
	accountInfo *agent.UsageAccountInfo,
	observations []agent.UsageQuotaObservation,
) error {
	if !IsValidAgentProvider(provider) {
		return fmt.Errorf("invalid agent provider: %d", provider)
	}
	if accountInfo == nil && len(observations) == 0 {
		return nil
	}

	now := s.clock.Now().UTC()
	tx, err := s.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.queries.WithTx(tx)

	var accountID string
	if accountInfo != nil && strings.TrimSpace(accountInfo.IdentityKey) != "" {
		acct, err := s.ensureAccountTx(ctx, qtx, provider, *accountInfo, now)
		if err != nil {
			return err
		}
		accountID = acct.ID
	} else if trimmed := strings.TrimSpace(accountIdentityKey); trimmed != "" {
		acct, err := s.ensureAccountTx(ctx, qtx, provider, agent.UsageAccountInfo{
			IdentityKey: trimmed,
		}, now)
		if err != nil {
			return err
		}
		accountID = acct.ID
	}

	for _, obs := range observations {
		bucketKey := strings.TrimSpace(obs.BucketKey)
		if bucketKey == "" {
			continue
		}
		primitive := obs.PrimitiveKind
		if primitive == leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_UNSPECIFIED {
			primitive = leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW
		}
		status := obs.Status
		if status == leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNSPECIFIED {
			status = leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_UNKNOWN
		}
		provenance := obs.SourceProvenance
		if provenance == leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_UNSPECIFIED {
			provenance = leapmuxv1.UsageQuotaProvenance_USAGE_QUOTA_PROVENANCE_PASSIVE_STREAM
		}
		observedAt := obs.ObservedAt.UTC()
		if observedAt.IsZero() {
			observedAt = now
		}

		var utilNull sql.NullFloat64
		if obs.Utilization != nil {
			utilNull = sql.NullFloat64{Float64: *obs.Utilization, Valid: true}
		}
		var remainingNull sql.NullInt64
		if obs.AmountRemainingMicros != nil {
			remainingNull = sql.NullInt64{Int64: max(0, *obs.AmountRemainingMicros), Valid: true}
		}

		if err := qtx.UpsertUsageQuotaSnapshot(ctx, db.UpsertUsageQuotaSnapshotParams{
			AgentProvider:         provider,
			AccountID:             accountID,
			BucketKey:             bucketKey,
			PrimitiveKind:         primitive,
			Label:                 obs.Label,
			RateLimitType:         obs.RateLimitType,
			Utilization:           utilNull,
			AmountUsedMicros:      max(0, obs.AmountUsedMicros),
			AmountLimitMicros:     max(0, obs.AmountLimitMicros),
			AmountRemainingMicros: remainingNull,
			AmountCurrency:        obs.AmountCurrency,
			Status:                status,
			ResetsAt:              sqltime.NewSQLiteNullTime(obs.ResetsAt),
			ResetsOn:              obs.ResetsOn,
			IsUsingOverage:        obs.IsUsingOverage,
			IsUnlimited:           obs.IsUnlimited,
			SourceProvenance:      provenance,
			WindowDurationSecs:    max(0, obs.WindowDurationSecs),
			BankedResets:          max(0, int64(obs.BankedResets)),
			ObservedAt:            sqltime.NewSQLiteTime(observedAt),
		}); err != nil {
			return err
		}

		if accountID != "" {
			if err := qtx.DeletePlaceholderUsageQuotaSnapshot(ctx, db.DeletePlaceholderUsageQuotaSnapshotParams{
				AgentProvider: provider,
				BucketKey:     bucketKey,
			}); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

// ListQuotas returns persisted quota snapshots (optionally filtered by
// providers) alongside all known accounts.
func (s *Store) ListQuotas(
	ctx context.Context,
	providers []leapmuxv1.AgentProvider,
) ([]*leapmuxv1.UsageQuotaSnapshot, []*leapmuxv1.UsageAccount, error) {
	filterProviders, providersJSON, err := encodeProviderFilter(providers)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.queries.ListUsageQuotaSnapshots(ctx, db.ListUsageQuotaSnapshotsParams{
		FilterProviders: filterProviders,
		ProvidersJson:   providersJSON,
	})
	if err != nil {
		return nil, nil, err
	}
	acctRows, err := s.queries.ListUsageAccounts(ctx)
	if err != nil {
		return nil, nil, err
	}

	snapshots := make([]*leapmuxv1.UsageQuotaSnapshot, 0, len(rows))
	for _, row := range rows {
		snapshots = append(snapshots, quotaRowToProto(row))
	}
	accounts := make([]*leapmuxv1.UsageAccount, 0, len(acctRows))
	for _, row := range acctRows {
		accounts = append(accounts, accountRowToProto(row))
	}
	return snapshots, accounts, nil
}

// ListQuotaRefreshStates returns persisted per-provider quota refresh cache and
// rate-limit backoff timestamps.
func (s *Store) ListQuotaRefreshStates(ctx context.Context) ([]QuotaRefreshState, error) {
	rows, err := s.queries.ListUsageQuotaRefreshStates(ctx)
	if err != nil {
		return nil, err
	}
	states := make([]QuotaRefreshState, 0, len(rows))
	for _, row := range rows {
		st := QuotaRefreshState{
			Provider:            row.AgentProvider,
			ConsecutiveFailures: max(0, int(row.ConsecutiveFailures)),
			LastError:           row.LastError,
		}
		if row.LastFetchedAt.Valid {
			st.LastFetchedAt = row.LastFetchedAt.Time.UTC()
		}
		if row.RetryAfter.Valid {
			st.RetryAfter = row.RetryAfter.Time.UTC()
		}
		states = append(states, st)
	}
	return states, nil
}

// UpsertQuotaRefreshState persists per-provider quota refresh cache and
// rate-limit backoff timestamps so active cooldowns survive Worker restarts.
func (s *Store) UpsertQuotaRefreshState(ctx context.Context, state QuotaRefreshState) error {
	if !IsValidAgentProvider(state.Provider) {
		return fmt.Errorf("%w: invalid agent provider %d", ErrInvalidFilter, state.Provider)
	}
	var lastFetchedPtr *time.Time
	if !state.LastFetchedAt.IsZero() {
		t := state.LastFetchedAt.UTC()
		lastFetchedPtr = &t
	}
	var retryAfterPtr *time.Time
	if !state.RetryAfter.IsZero() {
		t := state.RetryAfter.UTC()
		retryAfterPtr = &t
	}
	return s.queries.UpsertUsageQuotaRefreshState(ctx, db.UpsertUsageQuotaRefreshStateParams{
		AgentProvider:       state.Provider,
		LastFetchedAt:       sqltime.NewSQLiteNullTime(lastFetchedPtr),
		RetryAfter:          sqltime.NewSQLiteNullTime(retryAfterPtr),
		ConsecutiveFailures: max(0, int64(state.ConsecutiveFailures)),
		LastError:           state.LastError,
		UpdatedAt:           sqltime.NewSQLiteTime(s.clock.Now().UTC()),
	})
}

// QueryOverview aggregates UTC-hour rollups over the requested filter window,
// resolving catalog and override pricing dynamically at query time.
func (s *Store) QueryOverview(
	ctx context.Context,
	req *leapmuxv1.QueryUsageOverviewRequest,
) (*leapmuxv1.QueryUsageOverviewResponse, error) {
	if req == nil {
		req = &leapmuxv1.QueryUsageOverviewRequest{}
	}
	now := s.clock.Now().UTC()
	pf, err := s.parseFilter(ctx, req.Filter, now)
	if err != nil {
		return nil, err
	}

	pricing, err := s.pricing(ctx)
	if err != nil {
		return nil, err
	}

	var priorStart, priorEnd time.Time
	if req.IncludePriorPeriod {
		windowLen := pf.end.Sub(pf.start)
		if windowLen <= 0 {
			windowLen = 24 * time.Hour
		}
		priorEnd = pf.start.Add(-time.Millisecond)
		priorStart = priorEnd.Add(-windowLen)
	}

	resp := &leapmuxv1.QueryUsageOverviewResponse{
		GeneratedAt: now.Format(time.RFC3339),
	}

	if !req.IncludeDedupDigests || !req.DigestsOnly {
		acctRows, err := s.queries.ListUsageAccounts(ctx)
		if err != nil {
			return nil, err
		}
		retentionDays, err := s.GetRetentionDays(ctx)
		if err != nil {
			return nil, err
		}

		currentStartHour := pf.start.UTC().Truncate(time.Hour)
		currentEndHour := pf.end.UTC().Truncate(time.Hour)
		rollupRows, err := s.queries.ListUsageHourlyRollups(ctx, db.ListUsageHourlyRollupsParams{
			StartHour:                  currentStartHour.Format(time.RFC3339),
			EndHour:                    currentEndHour.Format(time.RFC3339),
			FilterProviders:            pf.filterProviders,
			ProvidersJson:              pf.providersJSON,
			FilterModels:               pf.filterModels,
			ModelsJson:                 pf.modelsJSON,
			FilterAccounts:             pf.filterAccounts,
			AccountsJson:               pf.accountsJSON,
			FilterWorkspaces:           pf.filterWorkspaces,
			IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
			WorkspacesJson:             pf.workspacesJSON,
			FilterSourceOrigin:         pf.filterSourceOrigin,
			SourceOrigin:               pf.sourceOrigin,
		})
		if err != nil {
			return nil, err
		}

		buckets := make([]*leapmuxv1.UsageHourlyBucket, 0, len(rollupRows))
		for _, row := range rollupRows {
			buckets = append(buckets, resolveRollupRow(row, pricing))
		}

		distinctRow, err := s.queries.CountDistinctUsageSessions(ctx, db.CountDistinctUsageSessionsParams{
			StartAt:                    sqltime.NewSQLiteTime(pf.start),
			EndAt:                      sqltime.NewSQLiteTime(pf.end),
			FilterProviders:            pf.filterProviders,
			ProvidersJson:              pf.providersJSON,
			FilterModels:               pf.filterModels,
			ModelsJson:                 pf.modelsJSON,
			FilterAccounts:             pf.filterAccounts,
			AccountsJson:               pf.accountsJSON,
			FilterWorkspaces:           pf.filterWorkspaces,
			IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
			WorkspacesJson:             pf.workspacesJSON,
			FilterSourceOrigin:         pf.filterSourceOrigin,
			SourceOrigin:               pf.sourceOrigin,
		})
		if err != nil {
			return nil, err
		}

		resp.Buckets = buckets
		resp.Accounts = make([]*leapmuxv1.UsageAccount, 0, len(acctRows))
		for _, row := range acctRows {
			resp.Accounts = append(resp.Accounts, accountRowToProto(row))
		}
		resp.DistinctSessions = distinctRow.DistinctSessions
		resp.DistinctSubagentRuns = distinctRow.DistinctSubagentRuns
		resp.RetentionDays = int32(retentionDays)

		if req.IncludePriorPeriod {
			// Keep the prior hourly rollup window strictly disjoint from currentStartHour
			// so non-hour-aligned start timestamps never double-count the boundary UTC hour.
			priorEndHour := currentStartHour.Add(-time.Hour)
			priorStartHour := priorStart.UTC().Truncate(time.Hour)
			if priorStartHour.After(priorEndHour) {
				priorStartHour = priorEndHour
			}

			priorRows, err := s.queries.ListUsageHourlyRollups(ctx, db.ListUsageHourlyRollupsParams{
				StartHour:                  priorStartHour.Format(time.RFC3339),
				EndHour:                    priorEndHour.Format(time.RFC3339),
				FilterProviders:            pf.filterProviders,
				ProvidersJson:              pf.providersJSON,
				FilterModels:               pf.filterModels,
				ModelsJson:                 pf.modelsJSON,
				FilterAccounts:             pf.filterAccounts,
				AccountsJson:               pf.accountsJSON,
				FilterWorkspaces:           pf.filterWorkspaces,
				IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
				WorkspacesJson:             pf.workspacesJSON,
				FilterSourceOrigin:         pf.filterSourceOrigin,
				SourceOrigin:               pf.sourceOrigin,
			})
			if err != nil {
				return nil, err
			}
			for _, row := range priorRows {
				resolved := resolveRollupRow(row, pricing)
				resp.PriorPeriodTotalTokens += resolved.TotalTokens
				resp.PriorPeriodCostUsdMicros += resolved.CostUsdMicros
			}
		}

		// Populate session_keys across both LEAPMUX_LIVE and NATIVE_SCAN whenever
		// scope != LEAPMUX_ONLY so multi-Worker clients detect shared-FS overlap
		// across current and prior periods.
		if pf.scope != leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY {
			keyStart := pf.start
			if req.IncludePriorPeriod && !priorStart.IsZero() && priorStart.Before(keyStart) {
				keyStart = priorStart
			}
			keyRows, err := s.queries.ListDistinctUsageSessionKeys(ctx, db.ListDistinctUsageSessionKeysParams{
				StartAt:                    sqltime.NewSQLiteTime(keyStart),
				EndAt:                      sqltime.NewSQLiteTime(pf.end),
				FilterProviders:            pf.filterProviders,
				ProvidersJson:              pf.providersJSON,
				FilterModels:               pf.filterModels,
				ModelsJson:                 pf.modelsJSON,
				FilterAccounts:             pf.filterAccounts,
				AccountsJson:               pf.accountsJSON,
				FilterWorkspaces:           pf.filterWorkspaces,
				IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
				WorkspacesJson:             pf.workspacesJSON,
			})
			if err != nil {
				return nil, err
			}
			resp.SessionKeys = make([]string, 0, len(keyRows))
			for _, kr := range keyRows {
				resp.SessionKeys = append(resp.SessionKeys, strconv.Itoa(int(kr.AgentProvider))+":"+kr.AgentSessionID)
			}
		}
	}

	if req.IncludeDedupDigests {
		events, err := s.queries.ListUsageEventsForWindow(ctx, listUsageEventsForWindowParams(pf, pf.start, pf.end))
		if err != nil {
			return nil, err
		}
		resp.DedupDigests = make([]*leapmuxv1.UsageEventDedupDigest, 0, len(events))
		for _, ev := range events {
			resp.DedupDigests = append(resp.DedupDigests, windowEventToDedupDigest(ev, pricing))
		}

		if req.IncludePriorPeriod {
			priorEvents, err := s.queries.ListUsageEventsForWindow(ctx, listUsageEventsForWindowParams(pf, priorStart, priorEnd))
			if err != nil {
				return nil, err
			}
			resp.PriorPeriodDedupDigests = make([]*leapmuxv1.UsagePriorDedupDigest, 0, len(priorEvents))
			for _, ev := range priorEvents {
				tokens := windowEventTokens(ev)
				costMicros, _, _, _ := pricing.settle(PricedUsage{
					Provider: ev.AgentProvider, ModelID: ev.ModelID, ServingModelID: ev.ServingModelID,
					Day: modelcatalog.DayOf(ev.OccurredAt.Time), Tokens: tokens,
				}, ev.CostSource, ev.CostUsdMicros)
				resp.PriorPeriodDedupDigests = append(resp.PriorPeriodDedupDigests, &leapmuxv1.UsagePriorDedupDigest{
					AgentProvider: ev.AgentProvider,
					DedupKey:      ev.DedupKey,
					TotalTokens:   tokens.Total(),
					CostUsdMicros: costMicros,
					SourceOrigin:  ev.SourceOrigin,
				})
			}
		}
	}

	return resp, nil
}

// QuerySessions returns cursor-paginated session summaries with live-tab join
// metadata and query-time pricing.
func (s *Store) QuerySessions(
	ctx context.Context,
	req *leapmuxv1.QueryUsageSessionsRequest,
) (*leapmuxv1.QueryUsageSessionsResponse, error) {
	if req == nil {
		req = &leapmuxv1.QueryUsageSessionsRequest{}
	}
	now := s.clock.Now().UTC()
	pf, err := s.parseFilter(ctx, req.Filter, now)
	if err != nil {
		return nil, err
	}
	if req.Limit < 0 {
		return nil, fmt.Errorf("%w: limit must be non-negative", ErrInvalidFilter)
	}
	limit := int(req.Limit)
	if limit == 0 {
		limit = defaultSessionsPageLimit
	}
	if limit > maxSessionsPageLimit {
		limit = maxSessionsPageLimit
	}

	var hasCursor int64
	var cursorTime sqltime.SQLiteTime
	var cursorProvider leapmuxv1.AgentProvider
	var cursorSessionID string
	if strings.TrimSpace(req.Cursor) != "" {
		cur, err := decodeSessionCursor(req.Cursor)
		if err != nil {
			return nil, err
		}
		hasCursor = 1
		cursorTime = sqltime.NewSQLiteTime(cur.LastOccurredAt)
		cursorProvider = cur.Provider
		cursorSessionID = cur.SessionID
	}

	pricing, err := s.pricing(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := s.queries.ListUsageSessionsPage(ctx, db.ListUsageSessionsPageParams{
		StartAt:                    sqltime.NewSQLiteTime(pf.start),
		EndAt:                      sqltime.NewSQLiteTime(pf.end),
		FilterProviders:            pf.filterProviders,
		ProvidersJson:              pf.providersJSON,
		FilterModels:               pf.filterModels,
		ModelsJson:                 pf.modelsJSON,
		FilterAccounts:             pf.filterAccounts,
		AccountsJson:               pf.accountsJSON,
		FilterWorkspaces:           pf.filterWorkspaces,
		IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
		WorkspacesJson:             pf.workspacesJSON,
		FilterSourceOrigin:         pf.filterSourceOrigin,
		SourceOrigin:               pf.sourceOrigin,
		QueryLower:                 strings.ToLower(strings.TrimSpace(req.SearchQuery)),
		HasCursor:                  hasCursor,
		CursorLastOccurredAt:       cursorTime,
		CursorProvider:             cursorProvider,
		CursorSessionID:            cursorSessionID,
		PageSize:                   int64(limit + 1),
	})
	if err != nil {
		return nil, err
	}

	var nextCursor string
	if len(rows) > limit {
		last := rows[limit-1]
		lastTime, parseErr := time.Parse(time.RFC3339Nano, last.LastOccurredAt)
		if parseErr != nil {
			lastTime = now
		}
		nextCursor = encodeSessionCursor(sessionCursor{
			LastOccurredAt: lastTime,
			Provider:       last.AgentProvider,
			SessionID:      last.AgentSessionID,
		})
		rows = rows[:limit]
	}

	if len(rows) == 0 {
		return &leapmuxv1.QueryUsageSessionsResponse{
			Sessions:   nil,
			NextCursor: nextCursor,
		}, nil
	}

	sessionKeyList := make([]string, 0, len(rows))
	for _, row := range rows {
		sessionKeyList = append(sessionKeyList, strconv.Itoa(int(row.AgentProvider))+":"+row.AgentSessionID)
	}
	sessionKeysJSONBytes, err := json.Marshal(sessionKeyList)
	if err != nil {
		return nil, err
	}
	sessionKeysJSON := string(sessionKeysJSONBytes)

	subagentRows, err := s.queries.ListUsageSessionSubagentCounts(ctx, db.ListUsageSessionSubagentCountsParams{
		SessionKeysJson:            sessionKeysJSON,
		StartAt:                    sqltime.NewSQLiteTime(pf.start),
		EndAt:                      sqltime.NewSQLiteTime(pf.end),
		FilterModels:               pf.filterModels,
		ModelsJson:                 pf.modelsJSON,
		FilterAccounts:             pf.filterAccounts,
		AccountsJson:               pf.accountsJSON,
		FilterWorkspaces:           pf.filterWorkspaces,
		IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
		WorkspacesJson:             pf.workspacesJSON,
		FilterSourceOrigin:         pf.filterSourceOrigin,
		SourceOrigin:               pf.sourceOrigin,
	})
	if err != nil {
		return nil, err
	}
	type sessKey struct {
		provider  leapmuxv1.AgentProvider
		sessionID string
	}
	subagentCounts := make(map[sessKey]int64, len(subagentRows))
	for _, sr := range subagentRows {
		subagentCounts[sessKey{provider: sr.AgentProvider, sessionID: sr.ParentSessionID}] = sr.SubagentCount
	}

	allBuckets, err := s.queries.ListUsageSessionsModelBuckets(ctx, db.ListUsageSessionsModelBucketsParams{
		SessionKeysJson:            sessionKeysJSON,
		StartAt:                    sqltime.NewSQLiteTime(pf.start),
		EndAt:                      sqltime.NewSQLiteTime(pf.end),
		FilterModels:               pf.filterModels,
		ModelsJson:                 pf.modelsJSON,
		FilterAccounts:             pf.filterAccounts,
		AccountsJson:               pf.accountsJSON,
		FilterWorkspaces:           pf.filterWorkspaces,
		IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
		WorkspacesJson:             pf.workspacesJSON,
		FilterSourceOrigin:         pf.filterSourceOrigin,
		SourceOrigin:               pf.sourceOrigin,
	})
	if err != nil {
		return nil, err
	}
	bucketsBySession := make(map[sessKey][]db.ListUsageSessionsModelBucketsRow, len(rows))
	for _, mb := range allBuckets {
		sk := sessKey{provider: mb.AgentProvider, sessionID: mb.AgentSessionID}
		bucketsBySession[sk] = append(bucketsBySession[sk], mb)
	}

	sessions := make([]*leapmuxv1.UsageSessionSummary, 0, len(rows))
	for _, row := range rows {
		sk := sessKey{provider: row.AgentProvider, sessionID: row.AgentSessionID}
		modelBuckets := bucketsBySession[sk]

		var aggTokens TokenBuckets
		var totalCost int64
		var totalCredits int64
		var overageTokens int64
		var creditsUnit string
		var primaryModel string
		var primaryModelTokens int64
		// Sum across days and effort levels before choosing the primary model.
		plugin := s.registry.Plugin(row.AgentProvider)
		efforts := make(map[string][]string)
		modelTokens := make(map[string]int64, 1)
		effectiveSource := leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED

		for _, mb := range modelBuckets {
			tb := TokenBuckets{
				UncachedInput:      mb.UncachedInputTokens,
				CacheRead:          mb.CacheReadTokens,
				CacheWrite:         mb.CacheWriteTokens,
				NonReasoningOutput: mb.NonReasoningOutputTokens,
				Reasoning:          mb.ReasoningTokens,
			}
			aggTokens.UncachedInput = agent.SaturatingAddInt64(aggTokens.UncachedInput, tb.UncachedInput)
			aggTokens.CacheRead = agent.SaturatingAddInt64(aggTokens.CacheRead, tb.CacheRead)
			aggTokens.CacheWrite = agent.SaturatingAddInt64(aggTokens.CacheWrite, tb.CacheWrite)
			aggTokens.NonReasoningOutput = agent.SaturatingAddInt64(aggTokens.NonReasoningOutput, tb.NonReasoningOutput)
			aggTokens.Reasoning = agent.SaturatingAddInt64(aggTokens.Reasoning, tb.Reasoning)

			family, effort := plugin.SplitUsageModel(mb.ModelID)
			if effort != "" && !slices.Contains(efforts[family], effort) {
				efforts[family] = append(efforts[family], effort)
			}
			modelTokens[family] = agent.SaturatingAddInt64(modelTokens[family], tb.Total())
			if tot := modelTokens[family]; tot >= primaryModelTokens && family != "" {
				primaryModelTokens = tot
				primaryModel = family
			}

			bucketCost, bucketSource, _, _ := pricing.settle(PricedUsage{
				Provider: mb.AgentProvider, ModelID: mb.ModelID, ServingModelID: mb.ServingModelID,
				Day: modelcatalog.Day(mb.UtcDay), Tokens: tb,
			}, mb.CostSource, mb.CostUsdMicros)
			totalCost = agent.SaturatingAddInt64(totalCost, bucketCost)
			totalCredits = agent.SaturatingAddInt64(totalCredits, mb.CreditsAmountMicros)
			overageTokens = agent.SaturatingAddInt64(overageTokens, mb.OverageTokens)
			if creditsUnit == "" && mb.CreditsUnit != "" {
				creditsUnit = mb.CreditsUnit
			}
			effectiveSource = mergeCostSource(effectiveSource, bucketSource)
		}

		slices.Sort(efforts[primaryModel])
		sessions = append(sessions, &leapmuxv1.UsageSessionSummary{
			AgentSessionId:      row.AgentSessionID,
			AgentId:             row.AgentID,
			AgentProvider:       row.AgentProvider,
			SourceOrigin:        leapmuxv1.UsageSourceOrigin(row.SourceOrigin),
			Title:               row.LiveTitle,
			PrimaryModelId:      primaryModel,
			PrimaryModelEfforts: efforts[primaryModel],
			AccountId:           row.AccountID,
			WorkingDir:          row.WorkingDir,
			WorkspaceHint:       row.WorkspaceHint,
			IsLiveTab:           row.IsLiveTab != 0,
			TurnCount:           row.TurnCount,
			SubagentCount:       subagentCounts[sk],
			Tokens:              tokensToProto(aggTokens),
			CostUsdMicros:       totalCost,
			CostSource:          effectiveSource,
			CreditsAmountMicros: totalCredits,
			CreditsUnit:         creditsUnit,
			FirstOccurredAt:     row.FirstOccurredAt,
			LastOccurredAt:      row.LastOccurredAt,
			OverageTokens:       overageTokens,
		})
	}

	return &leapmuxv1.QueryUsageSessionsResponse{
		Sessions:   sessions,
		NextCursor: nextCursor,
	}, nil
}

// QuerySessionTurns returns all root turns and child subagent turns for a
// session in chronological order with query-time pricing applied.
func (s *Store) QuerySessionTurns(
	ctx context.Context,
	req *leapmuxv1.QueryUsageSessionTurnsRequest,
) (*leapmuxv1.QueryUsageSessionTurnsResponse, error) {
	if req == nil || !IsValidAgentProvider(req.AgentProvider) || strings.TrimSpace(req.AgentSessionId) == "" {
		return nil, fmt.Errorf("%w: agent_provider and agent_session_id are required", ErrInvalidFilter)
	}
	pricing, err := s.pricing(ctx)
	if err != nil {
		return nil, err
	}
	rootTurns, err := s.queries.ListUsageSessionTurns(ctx, db.ListUsageSessionTurnsParams{
		AgentProvider:  req.AgentProvider,
		AgentSessionID: req.AgentSessionId,
	})
	if err != nil {
		return nil, err
	}
	childTurns, err := s.queries.ListUsageSessionChildTurns(ctx, db.ListUsageSessionChildTurnsParams{
		AgentProvider:   req.AgentProvider,
		ParentSessionID: req.AgentSessionId,
	})
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{}, len(rootTurns)+len(childTurns))
	combined := make([]db.UsageEvent, 0, len(rootTurns)+len(childTurns))
	for _, ev := range rootTurns {
		seen[ev.ID] = struct{}{}
		combined = append(combined, ev)
	}
	for _, ev := range childTurns {
		if _, dup := seen[ev.ID]; dup {
			continue
		}
		combined = append(combined, ev)
	}
	slices.SortFunc(combined, func(a, b db.UsageEvent) int {
		if a.OccurredAt.Before(b.OccurredAt.Time) {
			return -1
		}
		if a.OccurredAt.After(b.OccurredAt.Time) {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	turns := make([]*leapmuxv1.UsageTurnEvent, 0, len(combined))
	for _, ev := range combined {
		tokens := eventTokens(ev)
		costMicros, costSource, _, _ := pricing.settle(PricedUsage{
			Provider: ev.AgentProvider, ModelID: ev.ModelID, ServingModelID: ev.ServingModelID,
			Day: modelcatalog.DayOf(ev.OccurredAt.Time), Tokens: tokens,
		}, ev.CostSource, ev.CostUsdMicros)
		family, effort := s.registry.Plugin(ev.AgentProvider).SplitUsageModel(ev.ModelID)
		var nativeID string
		if family != ev.ModelID {
			nativeID = ev.ModelID
		}
		turns = append(turns, &leapmuxv1.UsageTurnEvent{
			Id:                  ev.ID,
			AgentProvider:       ev.AgentProvider,
			DedupKey:            ev.DedupKey,
			SourceOrigin:        ev.SourceOrigin,
			AgentId:             ev.AgentID,
			AgentSessionId:      ev.AgentSessionID,
			ParentSessionId:     ev.ParentSessionID,
			SubagentRole:        ev.SubagentRole,
			AccountId:           ev.AccountID.String,
			ModelId:             family,
			Effort:              effort,
			NativeModelId:       nativeID,
			ServingModelId:      ev.ServingModelID,
			OccurredAt:          ev.OccurredAt.String(),
			Tokens:              tokensToProto(tokens),
			CostUsdMicros:       costMicros,
			CostSource:          costSource,
			CreditsAmountMicros: ev.CreditsAmountMicros,
			CreditsUnit:         ev.CreditsUnit,
			LatencyMs:           ev.LatencyMs,
			TtftMs:              ev.TtftMs,
			IsOverage:           ev.IsOverage,
		})
	}
	return &leapmuxv1.QueryUsageSessionTurnsResponse{Turns: turns}, nil
}

// GetRetentionDays returns the persisted usage retention window in days,
// defaulting to DefaultRetentionDays when unset.
func (s *Store) GetRetentionDays(ctx context.Context) (int32, error) {
	return getRetentionDaysTx(ctx, s.queries)
}

func getRetentionDaysTx(ctx context.Context, q *db.Queries) (int32, error) {
	days, err := q.GetUsageRetentionDays(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultRetentionDays, nil
	}
	if err != nil {
		return 0, err
	}
	return int32(days), nil
}

// GetConfig returns the Worker's retention setting and per-provider scan status.
func (s *Store) GetConfig(
	ctx context.Context,
	isScanning func(leapmuxv1.AgentProvider) bool,
) (*leapmuxv1.GetUsageConfigResponse, error) {
	retentionDays, err := s.GetRetentionDays(ctx)
	if err != nil {
		return nil, err
	}
	prefs, err := s.queries.ListUsageProviderScanPrefs(ctx)
	if err != nil {
		return nil, err
	}
	byProvider := make(map[leapmuxv1.AgentProvider]db.UsageProviderScanPref, len(prefs))
	for _, p := range prefs {
		byProvider[p.AgentProvider] = p
	}
	statuses := make([]*leapmuxv1.UsageProviderScanStatus, 0, len(AllProviders()))
	for _, provider := range AllProviders() {
		status := &leapmuxv1.UsageProviderScanStatus{
			AgentProvider: provider,
			Consent:       leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_NOT_ASKED,
		}
		if pref, ok := byProvider[provider]; ok {
			status.Consent = pref.Consent
			if pref.LastScannedAt.Valid {
				status.LastScannedAt = pref.LastScannedAt.Time.UTC().Format(time.RFC3339)
			}
			status.LastError = pref.LastError
		}
		if isScanning != nil {
			status.ScanInProgress = isScanning(provider)
		}
		statuses = append(statuses, status)
	}
	return &leapmuxv1.GetUsageConfigResponse{
		RetentionDays: retentionDays,
		ProviderScans: statuses,
	}, nil
}

// UpdateConfig validates and applies retention and scan-consent updates. When
// retention_days is set to a positive value lower than the previous value (or
// explicitly lowered), PruneExpired runs immediately.
func (s *Store) UpdateConfig(
	ctx context.Context,
	req *leapmuxv1.UpdateUsageConfigRequest,
	isScanning func(leapmuxv1.AgentProvider) bool,
) (*leapmuxv1.UpdateUsageConfigResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil request", ErrInvalidConfig)
	}
	if req.RetentionDays != nil && *req.RetentionDays < 0 {
		return nil, fmt.Errorf("%w: retention_days must be >= 0", ErrInvalidConfig)
	}
	for _, u := range req.ScanConsents {
		if !IsValidAgentProvider(u.AgentProvider) {
			return nil, fmt.Errorf("%w: invalid agent_provider %d", ErrInvalidConfig, u.AgentProvider)
		}
		if u.Consent < leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_NOT_ASKED ||
			u.Consent > leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_DECLINED {
			return nil, fmt.Errorf("%w: invalid scan consent %d", ErrInvalidConfig, u.Consent)
		}
	}

	now := s.clock.Now().UTC()
	tx, err := s.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.queries.WithTx(tx)

	var shouldPrune bool
	if req.RetentionDays != nil && *req.RetentionDays > 0 {
		prev, err := getRetentionDaysTx(ctx, qtx)
		if err != nil {
			return nil, err
		}
		if prev == 0 || *req.RetentionDays < prev {
			shouldPrune = true
		}
	}

	if req.RetentionDays != nil {
		if err := qtx.SetUsageRetentionDays(ctx, db.SetUsageRetentionDaysParams{
			RetentionDays: int64(*req.RetentionDays),
			UpdatedAt:     sqltime.NewSQLiteTime(now),
		}); err != nil {
			return nil, err
		}
	}
	for _, u := range req.ScanConsents {
		if err := qtx.UpsertUsageProviderScanConsent(ctx, db.UpsertUsageProviderScanConsentParams{
			AgentProvider: u.AgentProvider,
			Consent:       u.Consent,
			UpdatedAt:     sqltime.NewSQLiteTime(now),
		}); err != nil {
			return nil, err
		}
	}
	if shouldPrune {
		if _, _, err := pruneExpiredTx(ctx, qtx, now, *req.RetentionDays); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	cfg, err := s.GetConfig(ctx, isScanning)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.UpdateUsageConfigResponse{
		RetentionDays: cfg.RetentionDays,
		ProviderScans: cfg.ProviderScans,
	}, nil
}

// ListPriceOverrides returns all user-configured model pricing overrides.
func (s *Store) ListPriceOverrides(ctx context.Context) (*leapmuxv1.ListUsagePriceOverridesResponse, error) {
	rows, err := s.queries.ListUsagePriceOverrides(ctx)
	if err != nil {
		return nil, err
	}
	overrides := make([]*leapmuxv1.UsagePriceOverride, 0, len(rows))
	for _, row := range rows {
		overrides = append(overrides, priceOverrideRowToProto(row))
	}
	return &leapmuxv1.ListUsagePriceOverridesResponse{Overrides: overrides}, nil
}

// SetPriceOverride synchronously upserts or deletes a single model pricing
// override in one SQLite transaction. Query-time pricing resolves overrides on
// read, so no background rollup rewrite is needed.
func (s *Store) SetPriceOverride(
	ctx context.Context,
	req *leapmuxv1.SetUsagePriceOverrideRequest,
) (*leapmuxv1.SetUsagePriceOverrideResponse, error) {
	if req == nil || req.Override == nil {
		return nil, fmt.Errorf("%w: override is required", ErrInvalidPriceOverride)
	}
	pattern := modelcatalog.NormalizeKey(req.Override.ModelPattern)
	if pattern == "" {
		return nil, fmt.Errorf("%w: model_pattern must not be empty", ErrInvalidPriceOverride)
	}

	if req.Delete {
		if _, err := s.queries.DeleteUsagePriceOverride(ctx, pattern); err != nil {
			return nil, err
		}
		list, err := s.ListPriceOverrides(ctx)
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.SetUsagePriceOverrideResponse{Overrides: list.Overrides}, nil
	}

	ov := req.Override
	if ov.InputUsdPerMtokMicros < 0 ||
		ov.CacheReadUsdPerMtokMicros < 0 ||
		ov.CacheWriteUsdPerMtokMicros < 0 ||
		ov.OutputUsdPerMtokMicros < 0 ||
		ov.ReasoningUsdPerMtokMicros < 0 {
		return nil, fmt.Errorf("%w: price micros must be >= 0", ErrInvalidPriceOverride)
	}
	aliasTarget := modelcatalog.NormalizeKey(ov.AliasTarget)

	tx, err := s.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.queries.WithTx(tx)

	if aliasTarget != "" {
		rows, err := qtx.ListUsagePriceOverrides(ctx)
		if err != nil {
			return nil, err
		}
		existing := make(map[string]PriceOverride, len(rows))
		for _, row := range rows {
			existing[modelcatalog.NormalizeKey(row.ModelPattern)] = PriceOverride{
				ModelPattern: row.ModelPattern,
				AliasTarget:  row.AliasTarget,
			}
		}
		if err := ValidateAliasCycle(pattern, aliasTarget, existing); err != nil {
			return nil, err
		}
	}

	if err := qtx.UpsertUsagePriceOverride(ctx, db.UpsertUsagePriceOverrideParams{
		ModelPattern:               pattern,
		AliasTarget:                aliasTarget,
		InputUsdPerMtokMicros:      ov.InputUsdPerMtokMicros,
		CacheReadUsdPerMtokMicros:  ov.CacheReadUsdPerMtokMicros,
		CacheWriteUsdPerMtokMicros: ov.CacheWriteUsdPerMtokMicros,
		OutputUsdPerMtokMicros:     ov.OutputUsdPerMtokMicros,
		ReasoningUsdPerMtokMicros:  ov.ReasoningUsdPerMtokMicros,
		UpdatedAt:                  sqltime.NewSQLiteTime(s.clock.Now().UTC()),
	}); err != nil {
		return nil, err
	}

	rows, err := qtx.ListUsagePriceOverrides(ctx)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	overrides := make([]*leapmuxv1.UsagePriceOverride, 0, len(rows))
	for _, row := range rows {
		overrides = append(overrides, priceOverrideRowToProto(row))
	}
	return &leapmuxv1.SetUsagePriceOverrideResponse{Overrides: overrides}, nil
}

// PruneExpired deletes usage_events and usage_hourly_rollups older than the
// configured retention_days when retention_days > 0.
func (s *Store) PruneExpired(ctx context.Context) (deletedEvents, deletedRollups int64, err error) {
	tx, err := s.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.queries.WithTx(tx)

	retentionDays, err := getRetentionDaysTx(ctx, qtx)
	if err != nil {
		return 0, 0, err
	}
	if retentionDays <= 0 {
		return 0, 0, nil
	}
	deletedEvents, deletedRollups, err = pruneExpiredTx(ctx, qtx, s.clock.Now().UTC(), retentionDays)
	if err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return deletedEvents, deletedRollups, nil
}

func pruneExpiredTx(ctx context.Context, qtx *db.Queries, now time.Time, retentionDays int32) (int64, int64, error) {
	if retentionDays <= 0 {
		return 0, 0, nil
	}
	cutoff := now.AddDate(0, 0, -int(retentionDays))
	cutoffHour := cutoff.UTC().Truncate(time.Hour).Format(time.RFC3339)
	deletedEvents, err := qtx.DeleteExpiredUsageEvents(ctx, sqltime.NewSQLiteTime(cutoff))
	if err != nil {
		return 0, 0, err
	}
	deletedRollups, err := qtx.DeleteExpiredUsageRollups(ctx, cutoffHour)
	if err != nil {
		return 0, 0, err
	}
	return deletedEvents, deletedRollups, nil
}

// ListOptedInProviders returns all providers whose scan consent is OPTED_IN.
func (s *Store) ListOptedInProviders(ctx context.Context) ([]leapmuxv1.AgentProvider, error) {
	prefs, err := s.queries.ListUsageProviderScanPrefs(ctx)
	if err != nil {
		return nil, err
	}
	var out []leapmuxv1.AgentProvider
	for _, pref := range prefs {
		if pref.Consent == leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN {
			out = append(out, pref.AgentProvider)
		}
	}
	return out, nil
}

// LoadScanCursors loads persisted resumable scan cursors for provider.
func (s *Store) LoadScanCursors(ctx context.Context, provider leapmuxv1.AgentProvider) (map[string]agent.UsageScanCursor, error) {
	rows, err := s.queries.ListUsageScanCursorsByProvider(ctx, provider)
	if err != nil {
		return nil, err
	}
	cursors := make(map[string]agent.UsageScanCursor, len(rows))
	for _, row := range rows {
		cursors[row.SourcePath] = agent.UsageScanCursor{
			SourcePath:  row.SourcePath,
			ByteOffset:  row.ByteOffset,
			FileMtimeNS: row.FileMtimeNs,
			GuardHash:   row.GuardHash,
			LastRowID:   row.LastRowid,
		}
	}
	return cursors, nil
}

// SaveScanCursors atomically persists updated scan cursors for provider.
func (s *Store) SaveScanCursors(ctx context.Context, provider leapmuxv1.AgentProvider, cursors []agent.UsageScanCursor) error {
	if len(cursors) == 0 {
		return nil
	}
	now := sqltime.NewSQLiteTime(s.clock.Now().UTC())
	tx, err := s.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.queries.WithTx(tx)

	for _, c := range cursors {
		if strings.TrimSpace(c.SourcePath) == "" {
			continue
		}
		if err := qtx.UpsertUsageScanCursor(ctx, db.UpsertUsageScanCursorParams{
			AgentProvider: provider,
			SourcePath:    c.SourcePath,
			ByteOffset:    max(0, c.ByteOffset),
			FileMtimeNs:   max(0, c.FileMtimeNS),
			GuardHash:     c.GuardHash,
			LastRowid:     max(0, c.LastRowID),
			UpdatedAt:     now,
		}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateProviderScanResult stamps last_scanned_at and last_error for provider.
func (s *Store) UpdateProviderScanResult(ctx context.Context, provider leapmuxv1.AgentProvider, scanErr error) error {
	now := s.clock.Now().UTC()
	var errText string
	if scanErr != nil {
		errText = scanErr.Error()
	}
	return s.queries.UpdateUsageProviderScanResult(ctx, db.UpdateUsageProviderScanResultParams{
		LastScannedAt: sqltime.SQLiteNullTimeOf(now),
		LastError:     errText,
		UpdatedAt:     sqltime.NewSQLiteTime(now),
		AgentProvider: provider,
	})
}

func (s *Store) loadOverridesMap(ctx context.Context) (map[string]PriceOverride, error) {
	rows, err := s.queries.ListUsagePriceOverrides(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make(map[string]PriceOverride, len(rows))
	for _, row := range rows {
		key := modelcatalog.NormalizeKey(row.ModelPattern)
		if key == "" {
			continue
		}
		out[key] = PriceOverride{
			ModelPattern: key,
			AliasTarget:  modelcatalog.NormalizeKey(row.AliasTarget),
			Rates: modelcatalog.Rates{
				InputUSDPerMtokMicros:      row.InputUsdPerMtokMicros,
				CacheReadUSDPerMtokMicros:  row.CacheReadUsdPerMtokMicros,
				CacheWriteUSDPerMtokMicros: row.CacheWriteUsdPerMtokMicros,
				OutputUSDPerMtokMicros:     row.OutputUsdPerMtokMicros,
				ReasoningUSDPerMtokMicros:  row.ReasoningUsdPerMtokMicros,
			},
		}
	}
	return out, nil
}

func resolveRollupRow(row db.UsageHourlyRollup, pricing *PricingResolver) *leapmuxv1.UsageHourlyBucket {
	tokens := TokenBuckets{
		UncachedInput:      row.UncachedInputTokens,
		CacheRead:          row.CacheReadTokens,
		CacheWrite:         row.CacheWriteTokens,
		NonReasoningOutput: row.NonReasoningOutputTokens,
		Reasoning:          row.ReasoningTokens,
	}
	totalTokens := tokens.Total()
	// The bucket is an RFC 3339 time in UTC, so it starts with the day.
	day, _, _ := strings.Cut(row.UtcHourBucket, "T")
	costMicros, costSource, cacheSavings, pricedTokens := pricing.settle(PricedUsage{
		Provider: row.AgentProvider, ModelID: row.ModelID, ServingModelID: row.ServingModelID,
		Day: modelcatalog.Day(day), Tokens: tokens,
	}, row.CostSource, row.CostUsdMicros)

	return &leapmuxv1.UsageHourlyBucket{
		UtcHourBucket:         row.UtcHourBucket,
		AgentProvider:         row.AgentProvider,
		AccountId:             row.AccountID,
		ModelId:               pricing.modelFamily(row.AgentProvider, row.ModelID),
		WorkingDir:            row.WorkingDir,
		WorkspaceHint:         row.WorkspaceHint,
		SourceOrigin:          row.SourceOrigin,
		Tokens:                tokensToProto(tokens),
		CostUsdMicros:         costMicros,
		CostSource:            costSource,
		PricedTokens:          pricedTokens,
		TotalTokens:           totalTokens,
		TurnCount:             row.TurnCount,
		SubagentTokens:        row.SubagentTokens,
		ZeroCacheTurns:        row.ZeroCacheTurns,
		CacheSavingsUsdMicros: cacheSavings,
		CreditsAmountMicros:   row.CreditsAmountMicros,
		CreditsUnit:           row.CreditsUnit,
		OverageTokens:         row.OverageTokens,
	}
}

func listUsageEventsForWindowParams(pf parsedFilter, start, end time.Time) db.ListUsageEventsForWindowParams {
	return db.ListUsageEventsForWindowParams{
		StartAt:                    sqltime.NewSQLiteTime(start),
		EndAt:                      sqltime.NewSQLiteTime(end),
		FilterProviders:            pf.filterProviders,
		ProvidersJson:              pf.providersJSON,
		FilterModels:               pf.filterModels,
		ModelsJson:                 pf.modelsJSON,
		FilterAccounts:             pf.filterAccounts,
		AccountsJson:               pf.accountsJSON,
		FilterWorkspaces:           pf.filterWorkspaces,
		IncludeUnassignedWorkspace: pf.includeUnassignedWorkspace,
		WorkspacesJson:             pf.workspacesJSON,
		FilterSourceOrigin:         pf.filterSourceOrigin,
		SourceOrigin:               pf.sourceOrigin,
	}
}

func windowEventTokens(ev db.ListUsageEventsForWindowRow) TokenBuckets {
	return TokenBuckets{
		UncachedInput:      ev.UncachedInputTokens,
		CacheRead:          ev.CacheReadTokens,
		CacheWrite:         ev.CacheWriteTokens,
		NonReasoningOutput: ev.NonReasoningOutputTokens,
		Reasoning:          ev.ReasoningTokens,
	}
}

func windowEventToDedupDigest(ev db.ListUsageEventsForWindowRow, pricing *PricingResolver) *leapmuxv1.UsageEventDedupDigest {
	tokens := windowEventTokens(ev)
	costMicros, costSource, cacheSavings, pricedTokens := pricing.settle(PricedUsage{
		Provider: ev.AgentProvider, ModelID: ev.ModelID, ServingModelID: ev.ServingModelID,
		Day: modelcatalog.DayOf(ev.OccurredAt.Time), Tokens: tokens,
	}, ev.CostSource, ev.CostUsdMicros)
	return &leapmuxv1.UsageEventDedupDigest{
		AgentProvider:         ev.AgentProvider,
		DedupKey:              ev.DedupKey,
		UtcHourBucket:         ev.OccurredAt.UTC().Truncate(time.Hour).Format(time.RFC3339),
		AccountId:             ev.AccountID.String,
		ModelId:               pricing.modelFamily(ev.AgentProvider, ev.ModelID),
		WorkspaceHint:         ev.WorkspaceHint,
		WorkingDir:            ev.WorkingDir,
		SourceOrigin:          ev.SourceOrigin,
		AgentSessionId:        ev.AgentSessionID,
		ParentSessionId:       ev.ParentSessionID,
		IsSubagent:            ev.ParentSessionID != "",
		ZeroCacheTurn:         ev.CacheReadTokens == 0 && (ev.UncachedInputTokens > 0 || ev.CacheWriteTokens > 0),
		Tokens:                tokensToProto(tokens),
		CostUsdMicros:         costMicros,
		CostSource:            costSource,
		PricedTokens:          pricedTokens,
		CacheSavingsUsdMicros: cacheSavings,
		CreditsAmountMicros:   ev.CreditsAmountMicros,
		CreditsUnit:           ev.CreditsUnit,
		IsOverage:             ev.IsOverage,
	}
}

type parsedFilter struct {
	start                      time.Time
	end                        time.Time
	scope                      leapmuxv1.UsageScopeFilter
	filterProviders            int64
	providersJSON              string
	filterModels               int64
	modelsJSON                 string
	filterAccounts             int64
	accountsJSON               string
	filterWorkspaces           int64
	includeUnassignedWorkspace int64
	workspacesJSON             string
	filterSourceOrigin         int64
	sourceOrigin               leapmuxv1.UsageSourceOrigin
}

func (s *Store) parseFilter(ctx context.Context, f *leapmuxv1.UsageFilter, now time.Time) (parsedFilter, error) {
	out := parsedFilter{
		start:          now.AddDate(0, 0, -30),
		end:            now,
		scope:          leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_ALL_ACTIVITY,
		providersJSON:  "[]",
		modelsJSON:     "[]",
		accountsJSON:   "[]",
		workspacesJSON: "[]",
		sourceOrigin:   leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
	}
	if f == nil {
		return out, nil
	}
	if strings.TrimSpace(f.StartRfc3339) != "" {
		t, err := time.Parse(time.RFC3339Nano, f.StartRfc3339)
		if err != nil {
			return out, fmt.Errorf("%w: invalid start_rfc3339: %v", ErrInvalidFilter, err)
		}
		out.start = t.UTC()
	}
	if strings.TrimSpace(f.EndRfc3339) != "" {
		t, err := time.Parse(time.RFC3339Nano, f.EndRfc3339)
		if err != nil {
			return out, fmt.Errorf("%w: invalid end_rfc3339: %v", ErrInvalidFilter, err)
		}
		out.end = t.UTC()
	}
	if out.start.After(out.end) {
		return out, fmt.Errorf("%w: start_rfc3339 must be <= end_rfc3339", ErrInvalidFilter)
	}
	switch f.Scope {
	case leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_UNSPECIFIED:
	case leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_ALL_ACTIVITY,
		leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY:
		out.scope = f.Scope
	default:
		return out, fmt.Errorf("%w: invalid scope %d", ErrInvalidFilter, f.Scope)
	}
	if out.scope == leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY {
		out.filterSourceOrigin = 1
		out.sourceOrigin = leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE
	}

	var err error
	out.filterProviders, out.providersJSON, err = encodeProviderFilter(f.Providers)
	if err != nil {
		return out, err
	}
	out.filterModels, out.modelsJSON, err = s.encodeModelFilter(f.ModelIds)
	if err != nil {
		return out, err
	}
	out.filterAccounts, out.accountsJSON, err = s.resolveAccountFilters(ctx, f.Accounts)
	if err != nil {
		return out, err
	}
	namedWorkspaces := make([]string, 0, len(f.WorkspaceHints))
	for _, ws := range f.WorkspaceHints {
		if trimmed := strings.TrimSpace(ws); trimmed != "" {
			namedWorkspaces = append(namedWorkspaces, trimmed)
		}
	}
	out.filterWorkspaces, out.workspacesJSON, err = encodeStringFilter(namedWorkspaces)
	if err != nil {
		return out, err
	}
	if f.IncludeUnassignedWorkspace {
		out.includeUnassignedWorkspace = 1
	}
	return out, nil
}

func (s *Store) resolveAccountFilters(
	ctx context.Context,
	accounts []*leapmuxv1.UsageAccountFilter,
) (int64, string, error) {
	if len(accounts) == 0 {
		return 0, "[]", nil
	}
	ids := make([]string, 0, len(accounts))
	seen := make(map[string]struct{}, len(accounts))
	for _, af := range accounts {
		if af == nil || !IsValidAgentProvider(af.AgentProvider) || strings.TrimSpace(af.IdentityKey) == "" {
			return 0, "", fmt.Errorf("%w: account filter requires valid agent_provider and non-empty identity_key", ErrInvalidFilter)
		}
		row, err := s.queries.GetUsageAccountByIdentity(ctx, db.GetUsageAccountByIdentityParams{
			AgentProvider: af.AgentProvider,
			IdentityKey:   strings.TrimSpace(af.IdentityKey),
		})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, "", err
		}
		if _, dup := seen[row.ID]; dup {
			continue
		}
		seen[row.ID] = struct{}{}
		ids = append(ids, row.ID)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return 0, "", err
	}
	return 1, string(raw), nil
}

func encodeProviderFilter(providers []leapmuxv1.AgentProvider) (int64, string, error) {
	if len(providers) == 0 {
		return 0, "[]", nil
	}
	ints := make([]int32, 0, len(providers))
	for _, p := range providers {
		if !IsValidAgentProvider(p) {
			return 0, "", fmt.Errorf("%w: invalid agent provider %d", ErrInvalidFilter, p)
		}
		ints = append(ints, int32(p))
	}
	raw, err := json.Marshal(ints)
	if err != nil {
		return 0, "", err
	}
	return 1, string(raw), nil
}

// Scope native variants to the agent that interprets them. A suffix
// that selects effort for one agent may identify a different model for another.
func (s *Store) encodeModelFilter(ids []string) (int64, string, error) {
	if len(ids) == 0 {
		return 0, "[]", nil
	}
	var keys []string
	for _, provider := range AllProviders() {
		prefix := strconv.Itoa(int(provider)) + ":"
		plugin := s.registry.Plugin(provider)
		for _, id := range ids {
			keys = append(keys, prefix+id)
			for _, variant := range plugin.UsageModelVariants(id) {
				keys = append(keys, prefix+variant)
			}
		}
	}
	return encodeStringFilter(keys)
}

func encodeStringFilter(values []string) (int64, string, error) {
	if len(values) == 0 {
		return 0, "[]", nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return 0, "", err
	}
	return 1, string(raw), nil
}

type sessionCursor struct {
	LastOccurredAt time.Time               `json:"t"`
	Provider       leapmuxv1.AgentProvider `json:"p"`
	SessionID      string                  `json:"s"`
}

func encodeSessionCursor(c sessionCursor) string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSessionCursor(encoded string) (sessionCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return sessionCursor{}, fmt.Errorf("%w: %v", ErrInvalidCursor, err)
	}
	var c sessionCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return sessionCursor{}, fmt.Errorf("%w: %v", ErrInvalidCursor, err)
	}
	if c.LastOccurredAt.IsZero() || !IsValidAgentProvider(c.Provider) || c.SessionID == "" {
		return sessionCursor{}, fmt.Errorf("%w: incomplete cursor", ErrInvalidCursor)
	}
	return c, nil
}

func eventTokens(ev db.UsageEvent) TokenBuckets {
	return TokenBuckets{
		UncachedInput:      ev.UncachedInputTokens,
		CacheRead:          ev.CacheReadTokens,
		CacheWrite:         ev.CacheWriteTokens,
		NonReasoningOutput: ev.NonReasoningOutputTokens,
		Reasoning:          ev.ReasoningTokens,
	}
}

func tokensToProto(b TokenBuckets) *leapmuxv1.UsageTokenBuckets {
	return &leapmuxv1.UsageTokenBuckets{
		UncachedInputTokens:      b.UncachedInput,
		CacheReadTokens:          b.CacheRead,
		CacheWriteTokens:         b.CacheWrite,
		NonReasoningOutputTokens: b.NonReasoningOutput,
		ReasoningTokens:          b.Reasoning,
	}
}

func accountRowToProto(row db.UsageAccount) *leapmuxv1.UsageAccount {
	return &leapmuxv1.UsageAccount{
		Id:            row.ID,
		AgentProvider: row.AgentProvider,
		IdentityKey:   row.IdentityKey,
		DisplayLabel:  row.DisplayLabel,
		EmailRedacted: row.EmailRedacted,
		PlanTier:      row.PlanTier,
		AuthMode:      row.AuthMode,
		OrgName:       row.OrgName,
		UpdatedAt:     row.UpdatedAt.String(),
	}
}

func quotaRowToProto(row db.UsageQuotaSnapshot) *leapmuxv1.UsageQuotaSnapshot {
	snap := &leapmuxv1.UsageQuotaSnapshot{
		AgentProvider:      row.AgentProvider,
		AccountId:          row.AccountID,
		BucketKey:          row.BucketKey,
		PrimitiveKind:      row.PrimitiveKind,
		Label:              row.Label,
		RateLimitType:      row.RateLimitType,
		AmountUsedMicros:   row.AmountUsedMicros,
		AmountLimitMicros:  row.AmountLimitMicros,
		AmountCurrency:     row.AmountCurrency,
		Status:             row.Status,
		ResetsOn:           row.ResetsOn,
		IsUsingOverage:     row.IsUsingOverage,
		IsUnlimited:        row.IsUnlimited,
		SourceProvenance:   row.SourceProvenance,
		WindowDurationSecs: row.WindowDurationSecs,
		ObservedAt:         row.ObservedAt.String(),
		BankedResets:       int32(row.BankedResets),
	}
	if row.Utilization.Valid {
		v := row.Utilization.Float64
		snap.Utilization = &v
	}
	if row.AmountRemainingMicros.Valid {
		rem := row.AmountRemainingMicros.Int64
		snap.AmountRemainingMicros = &rem
	}
	if row.ResetsAt.Valid {
		snap.ResetsAt = row.ResetsAt.Time.UTC().Format(time.RFC3339)
	}
	return snap
}

func priceOverrideRowToProto(row db.UsagePriceOverride) *leapmuxv1.UsagePriceOverride {
	return &leapmuxv1.UsagePriceOverride{
		ModelPattern:               row.ModelPattern,
		AliasTarget:                row.AliasTarget,
		InputUsdPerMtokMicros:      row.InputUsdPerMtokMicros,
		CacheReadUsdPerMtokMicros:  row.CacheReadUsdPerMtokMicros,
		CacheWriteUsdPerMtokMicros: row.CacheWriteUsdPerMtokMicros,
		OutputUsdPerMtokMicros:     row.OutputUsdPerMtokMicros,
		ReasoningUsdPerMtokMicros:  row.ReasoningUsdPerMtokMicros,
		UpdatedAt:                  row.UpdatedAt.String(),
	}
}

func costSourceRank(src leapmuxv1.UsageCostSource) int {
	switch src {
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE:
		return 6
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE:
		return 5
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE:
		return 4
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED:
		return 3
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY:
		return 2
	case leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED:
		return 1
	default:
		return 0
	}
}

// mergeCostSource combines two cost sources commutatively, preferring
// user-override and estimated USD sources over authoritative reported USD,
// and any USD source over credits-only or unpriced.
func mergeCostSource(current, next leapmuxv1.UsageCostSource) leapmuxv1.UsageCostSource {
	if costSourceRank(next) > costSourceRank(current) {
		return next
	}
	return current
}
