package usage

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testFileGuardHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.CopyN(h, f, 4096); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func TestHistoryScannerOptInResumeTruncationRetentionAndStop(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	clock.Set(now)
	st, _ := openTestUsageStore(t, clock)

	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "events.jsonl")

	type lineItem struct {
		ID         string `json:"id"`
		Tokens     int64  `json:"tokens"`
		OccurredAt string `json:"occurred_at"`
	}
	writeLines := func(mode int, items ...lineItem) {
		f, err := os.OpenFile(logPath, mode, 0o600)
		require.NoError(t, err)
		for _, item := range items {
			raw, err := json.Marshal(item)
			require.NoError(t, err)
			_, err = f.Write(append(raw, '\n'))
			require.NoError(t, err)
		}
		require.NoError(t, f.Close())
	}

	// Write one recent record and one expired record (120 days old > default 92d retention).
	writeLines(os.O_CREATE|os.O_TRUNC|os.O_WRONLY,
		lineItem{ID: "e1", Tokens: 1000, OccurredAt: now.Add(-time.Hour).Format(time.RFC3339)},
		lineItem{ID: "expired", Tokens: 9000, OccurredAt: now.AddDate(0, 0, -120).Format(time.RFC3339)},
	)

	var claudeReads atomic.Int32
	var piScans atomic.Int32

	claudePlugin := &stubUsageProvider{
		scanFn: func(ctx context.Context, q agent.UsageScanQuery, emit func(agent.UsageRecord) error, _ func(agent.UsageAccountInfo) error) (agent.UsageScanResult, error) {
			claudeReads.Add(1)
			guard, err := testFileGuardHash(logPath)
			if err != nil {
				return agent.UsageScanResult{}, err
			}
			cur := q.Cursors[logPath]
			offset := cur.ByteOffset
			if cur.GuardHash != "" && cur.GuardHash != guard {
				offset = 0 // Truncation/rotation detected: reset to 0.
			}
			f, err := os.Open(logPath)
			if err != nil {
				return agent.UsageScanResult{}, err
			}
			defer func() { _ = f.Close() }()
			if offset > 0 {
				if _, err := f.Seek(offset, io.SeekStart); err != nil {
					return agent.UsageScanResult{}, err
				}
			}
			reader := bufio.NewReader(f)
			pos := offset
			for {
				line, readErr := reader.ReadBytes('\n')
				if len(line) > 0 {
					pos += int64(len(line))
					var item lineItem
					if json.Unmarshal(line, &item) == nil {
						occ, _ := time.Parse(time.RFC3339, item.OccurredAt)
						if err := emit(agent.UsageRecord{
							DedupKey:            item.ID,
							AgentSessionID:      "scan-sess",
							ModelID:             "claude-sonnet-4-6",
							OccurredAt:          occ,
							UncachedInputTokens: item.Tokens,
						}); err != nil {
							return agent.UsageScanResult{}, err
						}
					}
				}
				if errors.Is(readErr, io.EOF) {
					break
				}
				if readErr != nil {
					return agent.UsageScanResult{}, readErr
				}
			}
			return agent.UsageScanResult{
				UpdatedCursors: []agent.UsageScanCursor{{
					SourcePath: logPath,
					ByteOffset: pos,
					GuardHash:  guard,
				}},
			}, nil
		},
	}

	codexPlugin := &stubUsageProvider{
		scanFn: func(context.Context, agent.UsageScanQuery, func(agent.UsageRecord) error, func(agent.UsageAccountInfo) error) (agent.UsageScanResult, error) {
			return agent.UsageScanResult{}, errors.New("corrupt codex store")
		},
	}

	piPlugin := &stubUsageProvider{
		scanFn: func(context.Context, agent.UsageScanQuery, func(agent.UsageRecord) error, func(agent.UsageAccountInfo) error) (agent.UsageScanResult, error) {
			piScans.Add(1)
			return agent.UsageScanResult{}, nil
		},
	}

	reg, err := agent.NewRegistry(
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, claudePlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, codexPlugin),
		testStubRegistration(leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, piPlugin),
	)
	require.NoError(t, err)

	scanner := NewHistoryScanner(HistoryScannerConfig{
		Store:    st,
		Registry: reg,
		Clock:    clock,
		HomeDir:  tmpDir,
	})

	// 1. Before opt-in: zero disk reads.
	require.NoError(t, scanner.ScanOptedIn(t.Context(), nil))
	assert.Zero(t, claudeReads.Load())
	assert.Zero(t, piScans.Load())

	// 2. Opt in Claude + Codex, explicitly decline Pi.
	_, err = st.UpdateConfig(t.Context(), &leapmuxv1.UpdateUsageConfigRequest{
		ScanConsents: []*leapmuxv1.UsageProviderScanConsentUpdate{
			{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN},
			{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN},
			{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_DECLINED},
		},
	}, nil)
	require.NoError(t, err)

	// Run 1: Claude ingests e1 (skips expired), Codex records error without aborting Claude, Pi untouched.
	require.NoError(t, scanner.ScanOptedIn(t.Context(), nil))
	assert.Equal(t, int32(1), claudeReads.Load())
	assert.Zero(t, piScans.Load())

	cfg, err := st.GetConfig(t.Context(), scanner.IsScanning)
	require.NoError(t, err)
	for _, ps := range cfg.ProviderScans {
		if ps.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX {
			assert.Contains(t, ps.LastError, "corrupt codex store")
		}
		if ps.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE {
			assert.Empty(t, ps.LastError)
			assert.NotEmpty(t, ps.LastScannedAt)
		}
	}

	// Run 2: Append e2 -> byte-offset resume reads only new bytes.
	writeLines(os.O_APPEND|os.O_WRONLY,
		lineItem{ID: "e2", Tokens: 2000, OccurredAt: now.Add(-30 * time.Minute).Format(time.RFC3339)},
	)
	require.NoError(t, scanner.ScanOptedIn(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))

	// Run 3: Truncate/rewrite file with new header -> guard hash mismatch resets offset to 0 and ingests e3.
	writeLines(os.O_CREATE|os.O_TRUNC|os.O_WRONLY,
		lineItem{ID: "e3", Tokens: 3000, OccurredAt: now.Add(-10 * time.Minute).Format(time.RFC3339)},
	)
	require.NoError(t, scanner.ScanOptedIn(t.Context(), []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))

	ov, err := st.QueryOverview(t.Context(), &leapmuxv1.QueryUsageOverviewRequest{
		Filter: &leapmuxv1.UsageFilter{
			StartRfc3339: now.AddDate(0, 0, -200).Format(time.RFC3339),
			EndRfc3339:   now.Add(time.Hour).Format(time.RFC3339),
		},
	})
	require.NoError(t, err)
	require.Len(t, ov.Buckets, 1)
	assert.Equal(t, int64(3), ov.Buckets[0].TurnCount, "e1, e2, e3 ingested; expired skipped")
	assert.Equal(t, int64(6000), ov.Buckets[0].TotalTokens)

	// 3. Stop drains cleanly and rejects new TriggerAsync calls.
	started := make(chan struct{})
	blockingPlugin := &stubUsageProvider{
		scanFn: func(ctx context.Context, _ agent.UsageScanQuery, _ func(agent.UsageRecord) error, _ func(agent.UsageAccountInfo) error) (agent.UsageScanResult, error) {
			close(started)
			<-ctx.Done()
			return agent.UsageScanResult{}, ctx.Err()
		},
	}
	blockReg, err := agent.NewRegistry(testStubRegistration(
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		blockingPlugin,
	))
	require.NoError(t, err)
	blockScanner := NewHistoryScanner(HistoryScannerConfig{
		Store:    st,
		Registry: blockReg,
		Clock:    clock,
	})
	require.True(t, blockScanner.TriggerAsync([]leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))
	<-started
	dl := drain.NewDeadline(clock, 5*time.Second)
	dl.Start()
	blockScanner.Stop(dl)
	assert.False(t, blockScanner.TriggerAsync(nil))
}

func TestHistoryScannerKeepsCursorWhenBatchFails(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	st, _ := openTestUsageStore(t, clock)
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI
	plugin := &stubUsageProvider{
		scanFn: func(_ context.Context, _ agent.UsageScanQuery, emit func(agent.UsageRecord) error, _ func(agent.UsageAccountInfo) error) (agent.UsageScanResult, error) {
			// The store rejects an empty deduplication key when the last batch flushes.
			err := emit(agent.UsageRecord{})
			return agent.UsageScanResult{UpdatedCursors: []agent.UsageScanCursor{{SourcePath: "conversation", LastRowID: 5}}}, err
		},
	}
	reg, err := agent.NewRegistry(testStubRegistration(provider, plugin))
	require.NoError(t, err)
	scanner := NewHistoryScanner(HistoryScannerConfig{Store: st, Registry: reg, Clock: clock})
	scanner.scanOneProvider(t.Context(), provider)
	cursors, err := st.LoadScanCursors(t.Context(), provider)
	require.NoError(t, err)
	assert.Empty(t, cursors)
}

func TestRefreshQuotasWaitsForSelectedOptedInHistory(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	store, database := openTestUsageStore(t, clock)
	const selected = leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI
	const unselected = leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	const declined = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	var reads atomic.Int32
	plugin := &stubUsageProvider{
		scanFn: func(_ context.Context, _ agent.UsageScanQuery, emit func(agent.UsageRecord) error, _ func(agent.UsageAccountInfo) error) (agent.UsageScanResult, error) {
			reads.Add(1)
			return agent.UsageScanResult{}, emit(agent.UsageRecord{
				DedupKey: "new-response", AgentSessionID: "session", UncachedInputTokens: 125,
			})
		},
	}
	reg, err := agent.NewRegistry(testStubRegistration(selected, plugin), testStubRegistration(unselected, plugin), testStubRegistration(declined, plugin))
	require.NoError(t, err)
	engine, err := NewEngine(EngineConfig{SQLDB: database, Catalog: testCatalogSource(t), Registry: reg, Clock: clock})
	require.NoError(t, err)
	defer engine.Stop(nil)
	_, err = store.UpdateConfig(t.Context(), &leapmuxv1.UpdateUsageConfigRequest{
		ScanConsents: []*leapmuxv1.UsageProviderScanConsentUpdate{
			{AgentProvider: selected, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN},
			{AgentProvider: unselected, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_OPTED_IN},
			{AgentProvider: declined, Consent: leapmuxv1.UsageScanConsent_USAGE_SCAN_CONSENT_DECLINED},
		},
	}, nil)
	require.NoError(t, err)
	req := &leapmuxv1.RefreshUsageQuotasRequest{Providers: []leapmuxv1.AgentProvider{selected, declined}, Force: true}
	_, err = engine.RefreshQuotas(t.Context(), req)
	require.NoError(t, err)
	require.Zero(t, reads.Load())

	req.ScanHistory = true
	_, err = engine.RefreshQuotas(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, int32(1), reads.Load())
	turns, err := engine.QuerySessionTurns(t.Context(), &leapmuxv1.QueryUsageSessionTurnsRequest{
		AgentProvider: selected, AgentSessionId: "session",
	})
	require.NoError(t, err)
	require.Len(t, turns.Turns, 1)
	assert.Equal(t, int64(125), turns.Turns[0].Tokens.UncachedInputTokens)
}
