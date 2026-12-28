package usage

import (
	"context"
	"log/slog"
	"sync"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/drain"
	"golang.org/x/sync/errgroup"
)

const (
	maxConcurrentProviderScans = 2
	historyScanBatchSize       = 128
)

// HistoryScanner coordinates opt-in, resumable incremental local history scans
// across agent providers with limited concurrency and clean shutdown draining.
type HistoryScanner struct {
	store             *Store
	registry          *agent.Registry
	clock             quartz.Clock
	homeDir           string
	env               map[string]string
	workspaceHintFunc WorkspaceHintResolver

	baseCtx context.Context
	cancel  context.CancelFunc

	mu         sync.Mutex
	stopped    bool
	inProgress map[leapmuxv1.AgentProvider]chan struct{}
	counter    drain.Counter
}

// HistoryScannerConfig configures a HistoryScanner.
type HistoryScannerConfig struct {
	Store             *Store
	Registry          *agent.Registry
	Clock             quartz.Clock
	HomeDir           string
	Env               map[string]string
	WorkspaceHintFunc WorkspaceHintResolver
}

// NewHistoryScanner creates a HistoryScanner.
func NewHistoryScanner(cfg HistoryScannerConfig) *HistoryScanner {
	clock := cfg.Clock
	if clock == nil {
		clock = quartz.NewReal()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &HistoryScanner{
		store:             cfg.Store,
		registry:          cfg.Registry,
		clock:             clock,
		homeDir:           cfg.HomeDir,
		env:               cfg.Env,
		workspaceHintFunc: cfg.WorkspaceHintFunc,
		baseCtx:           ctx,
		cancel:            cancel,
		inProgress:        make(map[leapmuxv1.AgentProvider]chan struct{}),
	}
}

// IsScanning reports whether provider currently has an active scan pass.
func (s *HistoryScanner) IsScanning(provider leapmuxv1.AgentProvider) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inProgress[provider] != nil
}

// TriggerAsync schedules an asynchronous scan of opted-in providers (filtered
// to providers when non-empty). Returns false if the scanner has been stopped.
func (s *HistoryScanner) TriggerAsync(providers []leapmuxv1.AgentProvider) bool {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return false
	}
	s.counter.Add()
	s.mu.Unlock()

	go func() {
		defer s.counter.Done()
		if err := s.scanOptedInInternal(s.baseCtx, providers); err != nil && s.baseCtx.Err() == nil {
			slog.Warn("usage history scan finished with error", "error", err)
		}
	}()
	return true
}

// ScanOptedIn synchronously scans all opted-in providers (optionally restricted
// to providers). Providers whose consent is not OPTED_IN are skipped without
// touching disk.
func (s *HistoryScanner) ScanOptedIn(ctx context.Context, providers []leapmuxv1.AgentProvider) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.counter.Add()
	s.mu.Unlock()
	defer s.counter.Done()

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopCancel := context.AfterFunc(s.baseCtx, cancel)
	defer stopCancel()

	return s.scanOptedInInternal(scanCtx, providers)
}

func (s *HistoryScanner) scanOptedInInternal(ctx context.Context, filter []leapmuxv1.AgentProvider) error {
	optedIn, err := s.store.ListOptedInProviders(ctx)
	if err != nil {
		return err
	}
	if len(optedIn) == 0 {
		return nil
	}
	var allowed map[leapmuxv1.AgentProvider]struct{}
	if len(filter) > 0 {
		allowed = make(map[leapmuxv1.AgentProvider]struct{}, len(filter))
		for _, p := range filter {
			allowed[p] = struct{}{}
		}
	}

	var targets []leapmuxv1.AgentProvider
	for _, p := range optedIn {
		if allowed != nil {
			if _, ok := allowed[p]; !ok {
				continue
			}
		}
		targets = append(targets, p)
	}
	if len(targets) == 0 {
		return nil
	}

	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(maxConcurrentProviderScans)

	for _, provider := range targets {
		p := provider
		g.Go(func() error {
			s.scanOneProvider(gCtx, p)
			return nil
		})
	}
	return g.Wait()
}

func (s *HistoryScanner) scanOneProvider(ctx context.Context, provider leapmuxv1.AgentProvider) {
	if s.registry == nil {
		return
	}
	plugin := s.registry.Plugin(provider)
	if plugin == nil {
		return
	}

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	if done := s.inProgress[provider]; done != nil {
		s.mu.Unlock()
		// A refresh during an import must wait for the imported rows.
		select {
		case <-done:
		case <-ctx.Done():
		}
		return
	}
	done := make(chan struct{})
	s.inProgress[provider] = done
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.inProgress, provider)
		close(done)
		s.mu.Unlock()
	}()

	cursors, err := s.store.LoadScanCursors(ctx, provider)
	if err != nil {
		_ = s.store.UpdateProviderScanResult(ctx, provider, err)
		return
	}

	query := agent.UsageScanQuery{
		HomeDir: s.homeDir,
		Env:     s.env,
		Cursors: cursors,
		Clock:   s.clock,
	}

	pending := make([]RecordEventInput, 0, historyScanBatchSize)
	flushBatch := func() error {
		if len(pending) == 0 {
			return nil
		}
		_, bErr := s.store.RecordUsageEventBatch(ctx, pending)
		pending = pending[:0]
		return bErr
	}

	emit := func(rec agent.UsageRecord) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var hint string
		if s.workspaceHintFunc != nil && rec.WorkingDir != "" {
			hint = s.workspaceHintFunc(rec.WorkingDir)
		}
		pending = append(pending, RecordEventInput{
			Provider:      provider,
			SourceOrigin:  leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
			WorkspaceHint: hint,
			Record:        rec,
		})
		if len(pending) >= historyScanBatchSize {
			return flushBatch()
		}
		return nil
	}

	seenAccounts := make(map[agent.UsageAccountInfo]struct{})
	emitAccount := func(info agent.UsageAccountInfo) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if info.IdentityKey == "" {
			return nil
		}
		if _, dup := seenAccounts[info]; dup {
			return nil
		}
		if _, acctErr := s.store.UpsertAccount(ctx, provider, info); acctErr != nil {
			return acctErr
		}
		seenAccounts[info] = struct{}{}
		return nil
	}

	result, scanErr := plugin.ScanUsageHistory(ctx, query, emit, emitAccount)
	if ctx.Err() == nil {
		if flushErr := flushBatch(); flushErr != nil && scanErr == nil {
			scanErr = flushErr
		}
	}
	// An unsaved batch can contain the last events of several files.
	// Replaying committed batches is safe because the store deduplicates them.
	if scanErr == nil && len(result.UpdatedCursors) > 0 && ctx.Err() == nil {
		scanErr = s.store.SaveScanCursors(ctx, provider, result.UpdatedCursors)
	}
	if ctx.Err() == nil {
		_ = s.store.UpdateProviderScanResult(ctx, provider, scanErr)
	}
}

// Stop latches the scanner closed, cancels active scans, and waits for in-flight
// scan goroutines to drain within deadline.
func (s *HistoryScanner) Stop(deadline *drain.Deadline) {
	s.mu.Lock()
	s.stopped = true
	done := s.counter.DoneChan()
	s.mu.Unlock()

	s.cancel()
	if deadline != nil {
		deadline.Wait(done, "usage history scanner did not drain before shutdown deadline")
		return
	}
	<-done
}
