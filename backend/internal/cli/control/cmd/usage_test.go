package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	// TestParseUsageRange needs a zone with daylight saving time, which
	// time.FixedZone cannot express. The embedded database lets LoadLocation
	// find one on hosts without a zone database, such as the Windows runners.
	_ "time/tzdata"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	"github.com/leapmux/leapmux/internal/cli/control"
)

type usageFakeIPC struct {
	leapmuxv1connect.UnimplementedControlIPCServiceHandler

	workers []*leapmuxv1.Worker

	mu         sync.Mutex
	onOverview func(workerID string, req *leapmuxv1.QueryUsageOverviewRequest) (*leapmuxv1.QueryUsageOverviewResponse, error)
	onLimits   func(workerID string, req *leapmuxv1.ListUsageQuotasRequest) (*leapmuxv1.ListUsageQuotasResponse, error)
	onRefresh  func(workerID string, req *leapmuxv1.RefreshUsageQuotasRequest) (*leapmuxv1.RefreshUsageQuotasResponse, error)
	onSessions func(workerID string, req *leapmuxv1.QueryUsageSessionsRequest) (*leapmuxv1.QueryUsageSessionsResponse, error)
	// onCatalog and onCatalogRefresh return a reply of their own, so that a test can also refuse the call.
	onCatalog        func(workerID string, req *leapmuxv1.GetModelCatalogRequest) *leapmuxv1.InnerRpcResponse
	onCatalogRefresh func(workerID string) *leapmuxv1.InnerRpcResponse
	workerCalls      map[string][]string
}

func (f *usageFakeIPC) recordCall(workerID, method string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.workerCalls == nil {
		f.workerCalls = map[string][]string{}
	}
	f.workerCalls[workerID] = append(f.workerCalls[workerID], method)
}

func (f *usageFakeIPC) CallInner(_ context.Context, req *leapmuxv1.CallInnerRequest) (*leapmuxv1.InnerRpcResponse, error) {
	method := req.GetMethod()
	if method == "hub."+leapmuxv1connect.WorkerManagementServiceListWorkersProcedure {
		return marshalUsageReply(&leapmuxv1.ListWorkersResponse{Workers: f.workers}), nil
	}
	workerID := req.GetTargetWorkerId()
	f.recordCall(workerID, method)

	switch method {
	case "worker." + leapmuxv1connect.WorkerPrivateServiceQueryUsageOverviewProcedure:
		var in leapmuxv1.QueryUsageOverviewRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			return usageRPCError(codes.InvalidArgument, err.Error()), nil
		}
		if f.onOverview == nil {
			return marshalUsageReply(&leapmuxv1.QueryUsageOverviewResponse{}), nil
		}
		resp, err := f.onOverview(workerID, &in)
		if err != nil {
			return usageRPCError(codes.Unavailable, err.Error()), nil
		}
		return marshalUsageReply(resp), nil

	case "worker." + leapmuxv1connect.WorkerPrivateServiceListUsageQuotasProcedure:
		var in leapmuxv1.ListUsageQuotasRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			return usageRPCError(codes.InvalidArgument, err.Error()), nil
		}
		if f.onLimits == nil {
			return marshalUsageReply(&leapmuxv1.ListUsageQuotasResponse{}), nil
		}
		resp, err := f.onLimits(workerID, &in)
		if err != nil {
			return usageRPCError(codes.Unavailable, err.Error()), nil
		}
		return marshalUsageReply(resp), nil

	case "worker." + leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure:
		var in leapmuxv1.RefreshUsageQuotasRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			return usageRPCError(codes.InvalidArgument, err.Error()), nil
		}
		if f.onRefresh == nil {
			return marshalUsageReply(&leapmuxv1.RefreshUsageQuotasResponse{}), nil
		}
		resp, err := f.onRefresh(workerID, &in)
		if err != nil {
			return usageRPCError(codes.Unavailable, err.Error()), nil
		}
		return marshalUsageReply(resp), nil

	case "worker." + leapmuxv1connect.WorkerPrivateServiceQueryUsageSessionsProcedure:
		var in leapmuxv1.QueryUsageSessionsRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			return usageRPCError(codes.InvalidArgument, err.Error()), nil
		}
		if f.onSessions == nil {
			return marshalUsageReply(&leapmuxv1.QueryUsageSessionsResponse{}), nil
		}
		resp, err := f.onSessions(workerID, &in)
		if err != nil {
			return usageRPCError(codes.Unavailable, err.Error()), nil
		}
		return marshalUsageReply(resp), nil

	case "worker." + leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure:
		var in leapmuxv1.GetModelCatalogRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			return usageRPCError(codes.InvalidArgument, err.Error()), nil
		}
		return f.onCatalog(workerID, &in), nil

	case "worker." + leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure:
		return f.onCatalogRefresh(workerID), nil

	default:
		return usageRPCError(codes.Unimplemented, "unexpected method: "+method), nil
	}
}

func marshalUsageReply(msg proto.Message) *leapmuxv1.InnerRpcResponse {
	payload, err := proto.Marshal(msg)
	if err != nil {
		return usageRPCError(codes.Internal, err.Error())
	}
	return channelwire.NewPayloadResponse(payload)
}

func usageRPCError(code codes.Code, msg string) *leapmuxv1.InnerRpcResponse {
	return channelwire.NewErrorResponse(int32(code), msg)
}

func startUsageFakePeer(t *testing.T, ipc *usageFakeIPC) control.Peer {
	t.Helper()
	server := connect.NewServer()
	leapmuxv1connect.RegisterControlIPCServiceHandler(server, ipc)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	socketURL := hubtransporttest.NewSocketServer(t, "usage-ipc", mux)
	c, err := control.NewLocalClient(socketURL, "usage-test-token")
	require.NoError(t, err)
	return c
}

func runUsageCLI(t *testing.T, peer control.Peer, now time.Time, args ...string) cliOutcome {
	t.Helper()
	var stdout, stderr bytes.Buffer
	ctx := t.Context()
	if peer != nil {
		ctx = withUsageTestPeer(ctx, peer)
	}
	if !now.IsZero() {
		fixed := now
		ctx = withUsageTestNow(ctx, func() time.Time { return fixed })
	}
	code := cli.Execute(ctx, leapmuxRoot(NewCommand()), args, strings.NewReader(""), &stdout, &stderr)
	return cliOutcome{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}
}

func TestParseUsageRange(t *testing.T) {
	t.Parallel()
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	now := time.Date(2026, 4, 15, 14, 30, 0, 0, ny) // 18:30:00Z (EDT = UTC-4)

	t.Run("default empty is 7d", func(t *testing.T) {
		t.Parallel()
		got, err := parseUsageRange("", now)
		require.NoError(t, err)
		assert.Equal(t, "7d", got.Label)
		assert.Equal(t, "2026-04-09T04:00:00Z", got.StartRFC3339)
		assert.Equal(t, "2026-04-15T18:30:00Z", got.EndRFC3339)
	})

	t.Run("presets today 7d 30d 90d", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			input     string
			wantLabel string
			wantStart string
		}{
			{"today", "today", "2026-04-15T04:00:00Z"},
			{"TODAY", "today", "2026-04-15T04:00:00Z"},
			{"7d", "7d", "2026-04-09T04:00:00Z"},
			{"30d", "30d", "2026-03-17T04:00:00Z"},
			{"90d", "90d", "2026-01-16T05:00:00Z"}, // EST = UTC-5 before DST
		}
		for _, tc := range cases {
			got, err := parseUsageRange(tc.input, now)
			require.NoError(t, err, "input %q", tc.input)
			assert.Equal(t, tc.wantLabel, got.Label)
			assert.Equal(t, tc.wantStart, got.StartRFC3339)
			assert.Equal(t, "2026-04-15T18:30:00Z", got.EndRFC3339)
		}
	})

	t.Run("custom YYYY-MM-DD..YYYY-MM-DD", func(t *testing.T) {
		t.Parallel()
		got, err := parseUsageRange("2026-04-01..2026-04-10", now)
		require.NoError(t, err)
		assert.Equal(t, "2026-04-01..2026-04-10", got.Label)
		assert.Equal(t, "2026-04-01T04:00:00Z", got.StartRFC3339)
		assert.Equal(t, "2026-04-11T03:59:59.999999999Z", got.EndRFC3339)
	})

	t.Run("single day custom range", func(t *testing.T) {
		t.Parallel()
		got, err := parseUsageRange("2026-04-10..2026-04-10", now)
		require.NoError(t, err)
		assert.Equal(t, "2026-04-10..2026-04-10", got.Label)
		assert.Equal(t, "2026-04-10T04:00:00Z", got.StartRFC3339)
		assert.Equal(t, "2026-04-11T03:59:59.999999999Z", got.EndRFC3339)
	})

	t.Run("invalid ranges fail with usage error", func(t *testing.T) {
		t.Parallel()
		bad := []string{
			"14d",
			"2026-04-15..2026-04-01",
			"bad..2026-04-10",
			"2026-04-01..bad",
			"2026-04-01",
		}
		for _, raw := range bad {
			_, err := parseUsageRange(raw, now)
			require.Error(t, err, "expected error for %q", raw)
			assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
		}
	})
}

func TestParseUsageScopeAndProviders(t *testing.T) {
	t.Parallel()

	s, label, err := parseUsageScope("")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_ALL_ACTIVITY, s)
	assert.Equal(t, "all", label)

	s, label, err = parseUsageScope("leapmux")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY, s)
	assert.Equal(t, "leapmux", label)

	_, _, err = parseUsageScope("bogus")
	require.Error(t, err)
	assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)

	providers, err := parseUsageProviders("claude, codex, claude")
	require.NoError(t, err)
	assert.Equal(t, []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}, providers)

	_, err = parseUsageProviders("claude,")
	require.Error(t, err)
	assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)

	_, err = parseUsageProviders("not-a-provider")
	require.Error(t, err)
	assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
}

func TestUsageOverview_DefaultAndSubcommandMultiWorkerWithOfflineWorker(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	var capturedFilter *leapmuxv1.UsageFilter

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{
			{Id: fullTestID("wrk-one-"), Online: true},
			{Id: fullTestID("wrk-two-"), Online: true},
			{Id: fullTestID("wrk-off-"), Online: false},
		},
		onOverview: func(workerID string, req *leapmuxv1.QueryUsageOverviewRequest) (*leapmuxv1.QueryUsageOverviewResponse, error) {
			mu.Lock()
			capturedFilter = req.GetFilter()
			mu.Unlock()
			switch workerID {
			case fullTestID("wrk-one-"):
				return &leapmuxv1.QueryUsageOverviewResponse{
					DistinctSessions:         3,
					DistinctSubagentRuns:     1,
					PriorPeriodTotalTokens:   5000,
					PriorPeriodCostUsdMicros: 1_000_000,
					Buckets: []*leapmuxv1.UsageHourlyBucket{
						{
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							ModelId:       "claude-opus-4-6",
							Tokens: &leapmuxv1.UsageTokenBuckets{
								UncachedInputTokens:      1000,
								CacheReadTokens:          8000,
								CacheWriteTokens:         1000,
								NonReasoningOutputTokens: 2000,
								ReasoningTokens:          500,
							},
							TotalTokens:           12500,
							PricedTokens:          12500,
							TurnCount:             4,
							CostUsdMicros:         2_500_000,
							CostSource:            leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
							CacheSavingsUsdMicros: 750_000,
						},
					},
				}, nil
			case fullTestID("wrk-two-"):
				return &leapmuxv1.QueryUsageOverviewResponse{
					DistinctSessions:         2,
					PriorPeriodTotalTokens:   3000,
					PriorPeriodCostUsdMicros: 500_000,
					Buckets: []*leapmuxv1.UsageHourlyBucket{
						{
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
							ModelId:       "gpt-5.4",
							Tokens: &leapmuxv1.UsageTokenBuckets{
								UncachedInputTokens:      2000,
								CacheReadTokens:          2000,
								NonReasoningOutputTokens: 1000,
							},
							TotalTokens:   5000,
							PricedTokens:  5000,
							TurnCount:     2,
							CostUsdMicros: 1_250_000,
							CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
						},
					},
				}, nil
			default:
				t.Fatalf("offline worker %q must not be dialed", workerID)
				return nil, nil
			}
		},
	}
	peer := startUsageFakePeer(t, ipc)

	// Default `leapmux usage --json` runs overview across both online Workers.
	out := runUsageCLI(t, peer, now, "usage", "--json")
	data := out.Data(t)
	assert.Equal(t, "7d", data["range"])
	assert.Equal(t, "all", data["scope"])
	assert.Equal(t, float64(2), data["workers_queried"])
	assert.Equal(t, float64(17500), data["total_tokens"])
	assert.Equal(t, float64(3_750_000), data["estimated_cost_usd_micros"])
	assert.Equal(t, float64(3.75), data["estimated_cost_usd"])
	assert.Equal(t, float64(5), data["sessions"])
	assert.Equal(t, float64(6), data["turns"])
	assert.Equal(t, float64(100), data["priced_percent"])
	// Cache hit = (8000+2000) / (1000+8000+1000+2000+2000) = 10000 / 14000 = 71.4%
	assert.Equal(t, float64(71.4), data["cache_hit_percent"])

	warnings, ok := data["worker_warnings"].([]any)
	require.True(t, ok)
	require.Len(t, warnings, 1)
	assert.Equal(t, fullTestID("wrk-off-"), warnings[0].(map[string]any)["worker_id"])
	assert.Equal(t, "offline", warnings[0].(map[string]any)["reason"])

	// Explicit subcommand with filters forwards them to Worker RPC.
	filtered := runUsageCLI(t, peer, now,
		"usage", "overview",
		"--range", "2026-04-01..2026-04-15",
		"--provider", "claude",
		"--scope", "leapmux",
		"--model", "claude-opus-4-6",
		"--workspace", "leapmux",
		"--json",
	)
	require.Equal(t, cli.ExitOK, filtered.Code, filtered.Stderr)
	mu.Lock()
	gotFilter := capturedFilter
	mu.Unlock()
	require.NotNil(t, gotFilter)
	assert.Equal(t, []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, gotFilter.GetProviders())
	assert.Equal(t, leapmuxv1.UsageScopeFilter_USAGE_SCOPE_FILTER_LEAPMUX_ONLY, gotFilter.GetScope())
	assert.Equal(t, []string{"claude-opus-4-6"}, gotFilter.GetModelIds())
	assert.Equal(t, []string{"leapmux"}, gotFilter.GetWorkspaceHints())

	// Human-readable text output renders provider table and offline notice on stderr.
	textOut := runUsageCLI(t, peer, now, "usage", "overview", "--wide")
	require.Equal(t, cli.ExitOK, textOut.Code, textOut.Stderr)
	assert.Contains(t, textOut.Stdout, "Claude")
	assert.Contains(t, textOut.Stdout, "Codex")
	assert.Contains(t, textOut.Stdout, "$2.50")
	assert.Contains(t, textOut.Stderr, "skipped: offline")

	// Quiet mode prints provider names one per line.
	quietOut := runUsageCLI(t, peer, now, "usage", "-q")
	require.Equal(t, cli.ExitOK, quietOut.Code, quietOut.Stderr)
	assert.Equal(t, "Claude Code\nCodex\n", quietOut.Stdout)
}

func TestUsageOverview_SharedFSOverlapDeduplicatesEvents(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	var dedupCalls int
	var mu sync.Mutex

	sharedDigest := &leapmuxv1.UsageEventDedupDigest{
		AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		DedupKey:       "msg-1:req-1",
		ModelId:        "claude-sonnet-4-6",
		AgentSessionId: "sess-shared",
		SourceOrigin:   leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
		Tokens: &leapmuxv1.UsageTokenBuckets{
			UncachedInputTokens:      1000,
			NonReasoningOutputTokens: 500,
		},
		CostUsdMicros: 500_000,
		CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
		PricedTokens:  1500,
	}
	sharedPrior := &leapmuxv1.UsagePriorDedupDigest{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		DedupKey:      "prior-1",
		TotalTokens:   2000,
		CostUsdMicros: 400_000,
	}

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{
			{Id: fullTestID("wrk-a---"), Online: true},
			{Id: fullTestID("wrk-b---"), Online: true},
		},
		onOverview: func(workerID string, req *leapmuxv1.QueryUsageOverviewRequest) (*leapmuxv1.QueryUsageOverviewResponse, error) {
			if req.GetIncludeDedupDigests() {
				mu.Lock()
				dedupCalls++
				mu.Unlock()
				digests := []*leapmuxv1.UsageEventDedupDigest{sharedDigest}
				if workerID == fullTestID("wrk-b---") {
					digests = append(digests, &leapmuxv1.UsageEventDedupDigest{
						AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						DedupKey:       "msg-2:req-2",
						ModelId:        "claude-sonnet-4-6",
						AgentSessionId: "sess-only-b",
						SourceOrigin:   leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
						Tokens: &leapmuxv1.UsageTokenBuckets{
							UncachedInputTokens:      400,
							NonReasoningOutputTokens: 100,
						},
						CostUsdMicros: 100_000,
						CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
						PricedTokens:  500,
					})
				}
				return &leapmuxv1.QueryUsageOverviewResponse{
					SessionKeys:             []string{"1:sess-shared"},
					DedupDigests:            digests,
					PriorPeriodDedupDigests: []*leapmuxv1.UsagePriorDedupDigest{sharedPrior},
				}, nil
			}
			// Initial fast-path response reports overlapping session_keys.
			return &leapmuxv1.QueryUsageOverviewResponse{
				SessionKeys:              []string{"1:sess-shared"},
				DistinctSessions:         1,
				PriorPeriodTotalTokens:   2000,
				PriorPeriodCostUsdMicros: 400_000,
				Buckets: []*leapmuxv1.UsageHourlyBucket{
					{
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						ModelId:       "claude-sonnet-4-6",
						TotalTokens:   1500,
						TurnCount:     1,
						CostUsdMicros: 500_000,
					},
				},
			}, nil
		},
	}
	peer := startUsageFakePeer(t, ipc)

	data := runUsageCLI(t, peer, now, "usage", "overview", "--json").Data(t)
	assert.Equal(t, 2, dedupCalls, "both overlapping Workers must be re-queried with IncludeDedupDigests")
	// 1500 (shared, counted once!) + 500 (unique on B) = 2000 tokens
	assert.Equal(t, float64(2000), data["total_tokens"])
	assert.Equal(t, float64(600_000), data["estimated_cost_usd_micros"])
	assert.Equal(t, float64(2), data["sessions"])
	assert.Equal(t, float64(2), data["turns"])
	// Prior period counted once, not doubled to 4000!
	assert.Equal(t, float64(2000), data["prior_period_tokens"])
	assert.Equal(t, float64(400_000), data["prior_period_cost_usd_micros"])
}

func TestUsageOverview_DegradesGracefullyWhenOneOnlineWorkerErrors(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{
			{Id: fullTestID("wrk-ok--"), Online: true},
			{Id: fullTestID("wrk-bad-"), Online: true},
		},
		onOverview: func(workerID string, _ *leapmuxv1.QueryUsageOverviewRequest) (*leapmuxv1.QueryUsageOverviewResponse, error) {
			if workerID == fullTestID("wrk-bad-") {
				return nil, connect.NewError(connect.CodeUnavailable, "worker unreachable")
			}
			return &leapmuxv1.QueryUsageOverviewResponse{
				DistinctSessions: 1,
				Buckets: []*leapmuxv1.UsageHourlyBucket{
					{
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						ModelId:       "claude-opus-4-6",
						Tokens:        &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 900, NonReasoningOutputTokens: 100},
						TotalTokens:   1000,
						PricedTokens:  1000,
						TurnCount:     1,
						CostUsdMicros: 200_000,
						CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
					},
				},
			}, nil
		},
	}
	peer := startUsageFakePeer(t, ipc)

	// Fan-out degrades gracefully and returns healthy Worker's data + warning.
	data := runUsageCLI(t, peer, now, "usage", "overview", "--json").Data(t)
	assert.Equal(t, float64(1), data["workers_queried"])
	assert.Equal(t, float64(1000), data["total_tokens"])
	warnings := data["worker_warnings"].([]any)
	require.Len(t, warnings, 1)
	assert.Equal(t, fullTestID("wrk-bad-"), warnings[0].(map[string]any)["worker_id"])

	// Explicit --worker targeting the failing Worker fails with an error envelope.
	failOut := runUsageCLI(t, peer, now, "usage", "overview", "--worker", fullTestID("wrk-bad-"), "--json")
	assert.NotEqual(t, cli.ExitOK, failOut.Code)
	failure := failOut.Failure(t)
	assert.NotEmpty(t, failure.Code)
}

func TestUsageLimits_DeduplicatesAcrossWorkersAndSortsByRisk(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	w1 := fullTestID("wrk-imac")
	w2 := fullTestID("wrk-dev-")
	wOff := fullTestID("wrk-off-")

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{
			{Id: w1, Online: true},
			{Id: w2, Online: true},
			{Id: wOff, Online: false},
		},
		onLimits: func(workerID string, _ *leapmuxv1.ListUsageQuotasRequest) (*leapmuxv1.ListUsageQuotasResponse, error) {
			switch workerID {
			case w1:
				return &leapmuxv1.ListUsageQuotasResponse{
					Accounts: []*leapmuxv1.UsageAccount{
						{
							Id:            "local-acct-w1",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							IdentityKey:   "claude:sha256:work",
							DisplayLabel:  "Claude Work",
							PlanTier:      "max_20x",
						},
						{
							Id:            "copilot-w1",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
							IdentityKey:   "copilot:gh:alice",
							DisplayLabel:  "alice",
						},
					},
					Snapshots: []*leapmuxv1.UsageQuotaSnapshot{
						{
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							AccountId:     "local-acct-w1",
							BucketKey:     "five_hour",
							PrimitiveKind: leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
							Label:         "5-hour window",
							Utilization:   new(0.62),
							Status:        leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
							ResetsAt:      "2026-04-15T15:00:00Z",
							ObservedAt:    "2026-04-15T11:55:00Z",
						},
						{
							AgentProvider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
							AccountId:         "copilot-w1",
							BucketKey:         "ai_credits",
							PrimitiveKind:     leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
							Label:             "AI Credits",
							AmountUsedMicros:  45_000_000,
							AmountLimitMicros: 300_000_000,
							AmountCurrency:    "AIC",
							Status:            leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
							ObservedAt:        "2026-04-15T11:58:00Z",
						},
					},
					BurningTabs: []*leapmuxv1.UsageBurningTab{
						{
							AgentId:        "ag-burn-1",
							Title:          "Refactor billing",
							AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							ModelId:        "claude-opus-4-6",
							TokensPerMin:   18000,
							ContextPercent: new(64.5),
							ContextTokens:  129_000,
							ContextWindow:  200_000,
							ActiveTurn:     true,
						},
					},
					ScheduledRetries: []*leapmuxv1.UsageScheduledRetry{
						{
							AgentId:       "ag-retry-1",
							InputId:       "inp-1",
							Title:         "Finish tests",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
							ScheduledAt:   "2026-04-15T12:30:00Z",
							Reason:        "usage_limit",
						},
					},
				}, nil
			case w2:
				return &leapmuxv1.ListUsageQuotasResponse{
					Accounts: []*leapmuxv1.UsageAccount{
						{
							// Different local account_id, SAME canonical identity_key!
							Id:            "local-acct-w2",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							IdentityKey:   "claude:sha256:work",
							DisplayLabel:  "Claude Work",
						},
						{
							Id:            "codex-w2",
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
							IdentityKey:   "codex:sha256:work",
							DisplayLabel:  "Codex Pro",
						},
					},
					Snapshots: []*leapmuxv1.UsageQuotaSnapshot{
						{
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							AccountId:     "local-acct-w2",
							BucketKey:     "five_hour",
							PrimitiveKind: leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
							Label:         "5-hour window",
							// Fresher observation (11:59 > 11:55): must win without summing to 130%!
							Utilization: new(0.68),
							Status:      leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
							ResetsAt:    "2026-04-15T15:00:00Z",
							ObservedAt:  "2026-04-15T11:59:00Z",
						},
						{
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
							AccountId:     "codex-w2",
							BucketKey:     "five_hour",
							PrimitiveKind: leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
							Label:         "5-hour window",
							Utilization:   new(1.0),
							Status:        leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_EXCEEDED,
							ResetsAt:      "2026-04-15T13:00:00Z",
							ObservedAt:    "2026-04-15T11:59:00Z",
						},
					},
				}, nil
			default:
				t.Fatalf("offline worker %q must not be dialed", workerID)
				return nil, nil
			}
		},
	}
	peer := startUsageFakePeer(t, ipc)

	data := runUsageCLI(t, peer, now, "usage", "limits", "--json").Data(t)
	quotas, ok := data["quotas"].([]any)
	require.True(t, ok)
	// 3 unique quotas: Codex exceeded, Claude work 5h (deduped across 2 Workers!), Copilot AIC.
	require.Len(t, quotas, 3)

	// 1st: Codex EXCEEDED (highest exhaustion risk).
	first := quotas[0].(map[string]any)
	assert.Equal(t, "Codex", first["provider"])
	assert.Equal(t, "exceeded", first["status"])
	assert.Equal(t, "100%", first["usage"])

	// 2nd: Deduplicated Claude Work 5h — keeps fresher 68% (never summed to 130%) and lists both Workers.
	second := quotas[1].(map[string]any)
	assert.Equal(t, "Claude Code", second["provider"])
	assert.Equal(t, "Claude Work", second["account"])
	assert.Equal(t, float64(0.68), second["utilization"])
	assert.Equal(t, "68%", second["usage"])
	assert.Equal(t, []any{w2, w1}, second["workers"]) // sorted worker IDs ("wrk-dev-" < "wrk-imac")

	// 3rd: Copilot AI Credits formatted in native unit without fabricating a percentage.
	third := quotas[2].(map[string]any)
	assert.Equal(t, "GitHub Copilot", third["provider"])
	assert.Equal(t, "45.00 / 300.00 AIC", third["usage"])
	assert.Nil(t, third["utilization"])

	// Burning tabs, scheduled retries, and offline worker warning preserved.
	assert.Len(t, data["burning_tabs"], 1)
	assert.Len(t, data["scheduled_retries"], 1)
	assert.Len(t, data["worker_warnings"], 1)

	// Text table output works cleanly and shows deduplicated values.
	textOut := runUsageCLI(t, peer, now, "usage", "limits", "--wide")
	require.Equal(t, cli.ExitOK, textOut.Code, textOut.Stderr)
	assert.Contains(t, textOut.Stdout, "68%")
	assert.Contains(t, textOut.Stdout, "45.00 / 300.00 AIC")
	assert.NotContains(t, textOut.Stdout, "130%")
}

func TestUsageLimits_TablesShowTheWorkersAndTheContext(t *testing.T) {
	t.Parallel()
	w1, w2 := fullTestID("wrk-imac"), fullTestID("wrk-dev-")
	ipc := &usageFakeIPC{
		workers: onlineWorkers(w1, w2),
		onLimits: func(workerID string, _ *leapmuxv1.ListUsageQuotasRequest) (*leapmuxv1.ListUsageQuotasResponse, error) {
			resp := &leapmuxv1.ListUsageQuotasResponse{Snapshots: []*leapmuxv1.UsageQuotaSnapshot{{
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, BucketKey: "five_hour", Label: "5-hour window",
				PrimitiveKind: leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW, Utilization: new(0.42),
				Status: leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED, ObservedAt: "2026-04-15T12:00:00Z",
			}}}
			if workerID == w1 {
				resp.BurningTabs = []*leapmuxv1.UsageBurningTab{
					{AgentId: fullTestID("agt-one-"), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, TokensPerMin: 900, ContextPercent: new(45.52)},
					{AgentId: fullTestID("agt-two-"), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, TokensPerMin: 800},
				}
			}
			return resp, nil
		},
	}
	out := runUsageCLI(t, startUsageFakePeer(t, ipc), time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC), "usage", "limits")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Regexp(t, `BUCKET.*OBSERVED\s+WORKERS\n`, out.Stdout)
	assert.Regexp(t, `5-hour window.*\s(wrk-dev-, wrk-imac|wrk-imac, wrk-dev-)\n`, out.Stdout)
	assert.Regexp(t, `TOK/MIN\s+CTX%\n`, out.Stdout)
	assert.Regexp(t, `agt-one-.*\s900\s+45\.5\n`, out.Stdout)
	assert.Regexp(t, `agt-two-.*\s800\s+-\n`, out.Stdout)
}

func TestUsageLimits_RefreshFlagInvokesRefreshRPC(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	var sawForce bool
	var sawProviders []leapmuxv1.AgentProvider

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{
			{Id: fullTestID("wrk-one-"), Online: true},
		},
		onLimits: func(string, *leapmuxv1.ListUsageQuotasRequest) (*leapmuxv1.ListUsageQuotasResponse, error) {
			t.Fatal("ListUsageQuotas must not be called when --refresh is set")
			return nil, nil
		},
		onRefresh: func(_ string, req *leapmuxv1.RefreshUsageQuotasRequest) (*leapmuxv1.RefreshUsageQuotasResponse, error) {
			mu.Lock()
			sawForce = req.GetForce()
			sawProviders = req.GetProviders()
			mu.Unlock()
			return &leapmuxv1.RefreshUsageQuotasResponse{
				Accounts: []*leapmuxv1.UsageAccount{
					{
						Id:            "acct-1",
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						IdentityKey:   "claude:work",
						DisplayLabel:  "Claude Work",
					},
				},
				Snapshots: []*leapmuxv1.UsageQuotaSnapshot{
					{
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						AccountId:     "acct-1",
						BucketKey:     "five_hour",
						PrimitiveKind: leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_ROLLING_WINDOW,
						Label:         "5-hour window",
						Utilization:   new(0.42),
						Status:        leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
						ObservedAt:    "2026-04-15T12:00:00Z",
					},
				},
				ProviderStatuses: []*leapmuxv1.UsageQuotaRefreshStatus{
					{
						AgentProvider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						ServedFromCache: false,
					},
				},
			}, nil
		},
	}
	peer := startUsageFakePeer(t, ipc)

	data := runUsageCLI(t, peer, now, "usage", "limits", "--refresh", "--provider", "claude", "--json").Data(t)
	assert.True(t, sawForce)
	assert.Equal(t, []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, sawProviders)
	quotas := data["quotas"].([]any)
	require.Len(t, quotas, 1)
	assert.Equal(t, "42%", quotas[0].(map[string]any)["usage"])
	statuses := data["refresh_statuses"].([]any)
	require.Len(t, statuses, 1)
	assert.Equal(t, false, statuses[0].(map[string]any)["served_from_cache"])
}

func TestUsageSessions_MergesDeduplicatesSortsAndCaps(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	w1 := fullTestID("wrk-one-")
	w2 := fullTestID("wrk-two-")
	wOff := fullTestID("wrk-off-")

	var mu sync.Mutex
	var gotSearch string
	var gotLimit int32

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{
			{Id: w1, Online: true},
			{Id: w2, Online: true},
			{Id: wOff, Online: false},
		},
		onSessions: func(workerID string, req *leapmuxv1.QueryUsageSessionsRequest) (*leapmuxv1.QueryUsageSessionsResponse, error) {
			mu.Lock()
			gotSearch = req.GetSearchQuery()
			gotLimit = req.GetLimit()
			mu.Unlock()
			switch workerID {
			case w1:
				return &leapmuxv1.QueryUsageSessionsResponse{
					Sessions: []*leapmuxv1.UsageSessionSummary{
						{
							AgentSessionId: "sess-shared-1",
							AgentId:        "ag-live-1",
							AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							SourceOrigin:   leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE,
							Title:          "Auth refactor",
							PrimaryModelId: "claude-opus-4-6",
							IsLiveTab:      true,
							TurnCount:      12,
							Tokens:         &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 3000, NonReasoningOutputTokens: 1000},
							CostUsdMicros:  1_200_000,
							CostSource:     leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
							LastOccurredAt: "2026-04-15T11:50:00Z",
						},
						{
							AgentSessionId: "sess-older-2",
							AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
							SourceOrigin:   leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
							Title:          "Older task",
							PrimaryModelId: "gpt-5.4",
							TurnCount:      4,
							Tokens:         &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 1000},
							CostUsdMicros:  300_000,
							LastOccurredAt: "2026-04-14T09:00:00Z",
						},
					},
				}, nil
			case w2:
				return &leapmuxv1.QueryUsageSessionsResponse{
					Sessions: []*leapmuxv1.UsageSessionSummary{
						{
							// Duplicate of sess-shared-1 scanned on W2: live tab from W1 must win.
							AgentSessionId: "sess-shared-1",
							AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							SourceOrigin:   leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
							Title:          "Auth refactor",
							PrimaryModelId: "claude-opus-4-6",
							IsLiveTab:      false,
							TurnCount:      10,
							Tokens:         &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 2500},
							CostUsdMicros:  900_000,
							LastOccurredAt: "2026-04-15T11:45:00Z",
						},
						{
							AgentSessionId:      "sess-newest-3",
							AgentProvider:       leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
							SourceOrigin:        leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN,
							Title:               "Newest CLI run",
							PrimaryModelId:      "gemini-4-neon",
							PrimaryModelEfforts: []string{"high", "low"},
							TurnCount:           6,
							Tokens:              &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 2000},
							CostUsdMicros:       400_000,
							LastOccurredAt:      "2026-04-15T11:59:00Z",
						},
					},
				}, nil
			default:
				t.Fatalf("offline worker %q must not be dialed", workerID)
				return nil, nil
			}
		},
	}
	peer := startUsageFakePeer(t, ipc)

	data := runUsageCLI(t, peer, now, "usage", "sessions", "--limit", "2", "--search", "auth", "--json").Data(t)
	assert.Equal(t, "auth", gotSearch)
	assert.Equal(t, int32(2), gotLimit)

	sessions := data["sessions"].([]any)
	require.Len(t, sessions, 2, "merged sessions must be capped to --limit 2")
	assert.Equal(t, "sess-newest-3", sessions[0].(map[string]any)["id"])
	assert.Equal(t, "gemini-4-neon", sessions[0].(map[string]any)["model"])
	assert.Equal(t, []any{"high", "low"}, sessions[0].(map[string]any)["efforts"])
	shared := sessions[1].(map[string]any)
	assert.Equal(t, "sess-shared-1", shared["id"])
	assert.Equal(t, true, shared["is_live_tab"], "live tab entry must win over external scan duplicate")
	assert.Equal(t, "live", shared["source"])
	assert.Len(t, data["worker_warnings"], 1)

	// Quiet mode outputs session IDs one per line.
	quietOut := runUsageCLI(t, peer, now, "usage", "sessions", "--limit", "2", "-q")
	require.Equal(t, cli.ExitOK, quietOut.Code, quietOut.Stderr)
	assert.Equal(t, "sess-newest-3\nsess-shared-1\n", quietOut.Stdout)

	// Non-positive --limit is rejected as a usage error.
	badLimit := runUsageCLI(t, peer, now, "usage", "sessions", "--limit", "0", "--json")
	badLimit.requireFailure(t, cli.CodeUsage)
}

func TestUsageCommandTree_PassesCheckTreeAndCompletions(t *testing.T) {
	t.Parallel()
	root := NewCommand()
	usageCmd, _, err := root.Find([]string{"usage"})
	require.NoError(t, err)
	require.NotNil(t, usageCmd)

	clitest.CheckTree(t, root, clitest.TreeRules{
		RequireFlagGroupsAt: 8,
	})

	// Verify range completion returns presets.
	got, dir := completeUsageRangeFlag(usageCmd, nil, "3")
	assert.Equal(t, []string{"30d"}, got)
	assert.NotZero(t, dir)

	// Verify provider completion is wired on usage limits.
	limitsCmd, _, err := root.Find([]string{"usage", "limits"})
	require.NoError(t, err)
	fn, exists := limitsCmd.GetFlagCompletionFunc("provider")
	require.True(t, exists)
	providers, _ := fn(limitsCmd, nil, "cl")
	assert.NotEmpty(t, providers)
	var foundClaude bool
	for _, p := range providers {
		if strings.HasPrefix(p, "claude") {
			foundClaude = true
			break
		}
	}
	assert.True(t, foundClaude, "expected claude in provider completions: %v", providers)
}

func TestUsageJSONEnvelopeShape(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	ipc := &usageFakeIPC{workers: nil}
	peer := startUsageFakePeer(t, ipc)

	out := runUsageCLI(t, peer, now, "usage", "--json")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	var env struct {
		Data usageOverviewResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out.Stdout)), &env))
	assert.Equal(t, "7d", env.Data.Range)
	assert.Equal(t, 0, env.Data.WorkersQueried)
	assert.Empty(t, env.Data.Providers)
}

func TestUsageCostFormatting_HonestUnpricedCreditsAndPartialMarkers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	w1 := fullTestID("wrk-one-")

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{{Id: w1, Online: true}},
		onOverview: func(_ string, _ *leapmuxv1.QueryUsageOverviewRequest) (*leapmuxv1.QueryUsageOverviewResponse, error) {
			return &leapmuxv1.QueryUsageOverviewResponse{
				DistinctSessions: 4,
				Buckets: []*leapmuxv1.UsageHourlyBucket{
					{
						// Partially priced provider: one catalog-estimated model + one unpriced model.
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						ModelId:       "claude-opus-4-6",
						Tokens:        &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 1000},
						TotalTokens:   1000,
						PricedTokens:  1000,
						TurnCount:     1,
						CostUsdMicros: 1_500_000,
						CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
					},
					{
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						ModelId:       "claude-unknown-preview",
						Tokens:        &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 500},
						TotalTokens:   500,
						PricedTokens:  0,
						TurnCount:     1,
						CostUsdMicros: 0,
						CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
					},
					{
						// Credits-only provider.
						AgentProvider:       leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER,
						ModelId:             "qoder-auto",
						Tokens:              &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 2000},
						TotalTokens:         2000,
						PricedTokens:        0,
						TurnCount:           2,
						CostUsdMicros:       0,
						CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY,
						CreditsAmountMicros: 3_500_000,
						CreditsUnit:         "qoder_credits",
					},
					{
						// Unpriced-only provider.
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
						ModelId:       "codex-mystery",
						Tokens:        &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 800},
						TotalTokens:   800,
						PricedTokens:  0,
						TurnCount:     1,
						CostUsdMicros: 0,
						CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
					},
					{
						// Provider-reported exact cost.
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
						ModelId:       "pi-model",
						Tokens:        &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 400},
						TotalTokens:   400,
						PricedTokens:  400,
						TurnCount:     1,
						CostUsdMicros: 1_250_000,
						CostSource:    leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
					},
				},
			}, nil
		},
		onSessions: func(_ string, _ *leapmuxv1.QueryUsageSessionsRequest) (*leapmuxv1.QueryUsageSessionsResponse, error) {
			return &leapmuxv1.QueryUsageSessionsResponse{
				Sessions: []*leapmuxv1.UsageSessionSummary{
					{
						AgentSessionId: "s-unpriced",
						AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
						PrimaryModelId: "codex-mystery",
						Tokens:         &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 800},
						CostUsdMicros:  0,
						CostSource:     leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED,
						LastOccurredAt: "2026-04-15T11:59:00Z",
					},
					{
						AgentSessionId:      "s-credits",
						AgentProvider:       leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER,
						PrimaryModelId:      "qoder-auto",
						Tokens:              &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 2000},
						CostUsdMicros:       0,
						CostSource:          leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CREDITS_ONLY,
						CreditsAmountMicros: 3_500_000,
						CreditsUnit:         "qoder_credits",
						LastOccurredAt:      "2026-04-15T11:58:00Z",
					},
					{
						AgentSessionId: "s-est",
						AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
						PrimaryModelId: "claude-opus-4-6",
						Tokens:         &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 1000},
						CostUsdMicros:  1_500_000,
						CostSource:     leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_CATALOG_ESTIMATE,
						LastOccurredAt: "2026-04-15T11:57:00Z",
					},
					{
						AgentSessionId: "s-reported",
						AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
						PrimaryModelId: "pi-model",
						Tokens:         &leapmuxv1.UsageTokenBuckets{UncachedInputTokens: 400},
						CostUsdMicros:  1_250_000,
						CostSource:     leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_PROVIDER_REPORTED,
						LastOccurredAt: "2026-04-15T11:56:00Z",
					},
				},
			}, nil
		},
	}
	peer := startUsageFakePeer(t, ipc)

	ovData := runUsageCLI(t, peer, now, "usage", "overview", "--json").Data(t)
	provCost := map[string]string{}
	for _, raw := range ovData["providers"].([]any) {
		m := raw.(map[string]any)
		provCost[m["provider"].(string)] = m["cost"].(string)
	}
	assert.Equal(t, "~$1.50+", provCost[usageProviderLabel(leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)])
	assert.Equal(t, "Credits", provCost[usageProviderLabel(leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER)])
	assert.Equal(t, "Plan quota", provCost[usageProviderLabel(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)])
	assert.Equal(t, "$1.25", provCost[usageProviderLabel(leapmuxv1.AgentProvider_AGENT_PROVIDER_PI)])

	modelCost := map[string]string{}
	for _, raw := range ovData["models"].([]any) {
		m := raw.(map[string]any)
		modelCost[m["model"].(string)] = m["cost"].(string)
	}
	assert.Equal(t, "~$1.50", modelCost["claude-opus-4-6"])
	assert.Equal(t, "Plan quota", modelCost["claude-unknown-preview"])
	assert.Equal(t, "Credits", modelCost["qoder-auto"])
	assert.Equal(t, "Plan quota", modelCost["codex-mystery"])
	assert.Equal(t, "$1.25", modelCost["pi-model"])

	sessData := runUsageCLI(t, peer, now, "usage", "sessions", "--json").Data(t)
	sessCost := map[string]string{}
	for _, raw := range sessData["sessions"].([]any) {
		m := raw.(map[string]any)
		sessCost[m["id"].(string)] = m["cost"].(string)
	}
	assert.Equal(t, "Plan quota", sessCost["s-unpriced"])
	assert.Equal(t, "Credits", sessCost["s-credits"])
	assert.Equal(t, "~$1.50", sessCost["s-est"])
	assert.Equal(t, "$1.25", sessCost["s-reported"])
}

func TestFormatUsageCost_BoundaryCases(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "-", formatAggregateCost(usageCostAgg{}))
	assert.Equal(t, "-", formatSessionCost(0, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNPRICED, 0, 0))
	assert.Equal(t, "Credits", formatSessionCost(0, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_UNSPECIFIED, 100, 500_000))
	assert.Equal(t, "~$0.0025", formatSessionCost(2_500, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_USER_OVERRIDE, 100, 0))
	assert.Equal(t, "~$1.20", formatSessionCost(1_200_000, leapmuxv1.UsageCostSource_USAGE_COST_SOURCE_SERVER_ESTIMATE, 100, 0))
	assert.Equal(t, "$1,234.56", formatUSDMicros(1_234_560_000))
	assert.Equal(t, "$91,388.27", formatUSDMicros(91_388_270_000))
	assert.Equal(t, "-$30,289.18", formatUSDMicros(-30_289_180_000))
	assert.Equal(t, "$1,250.00 / $5,000.00", formatQuotaAmount(1_250_000_000, 5_000_000_000, nil, "USD"))
}

func TestUsageCLI_RegressionPriorPeriodOnlyOverlapAndLimitOverflow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	var pass2DigestsOnly bool
	var mu sync.Mutex

	ipc := &usageFakeIPC{
		workers: []*leapmuxv1.Worker{
			{Id: fullTestID("wrk-a---"), Online: true},
			{Id: fullTestID("wrk-b---"), Online: true},
		},
		onOverview: func(workerID string, req *leapmuxv1.QueryUsageOverviewRequest) (*leapmuxv1.QueryUsageOverviewResponse, error) {
			if req.GetIncludeDedupDigests() {
				mu.Lock()
				if req.GetDigestsOnly() {
					pass2DigestsOnly = true
				}
				mu.Unlock()
				// Prior-period-only overlap: current dedupDigests is empty, while both Workers
				// saw the same prior event (wrk-a via NATIVE_SCAN, wrk-b via LEAPMUX_LIVE).
				origin := leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_NATIVE_SCAN
				cost := int64(300_000)
				if workerID == fullTestID("wrk-b---") {
					origin = leapmuxv1.UsageSourceOrigin_USAGE_SOURCE_ORIGIN_LEAPMUX_LIVE
					cost = 500_000
				}
				return &leapmuxv1.QueryUsageOverviewResponse{
					PriorPeriodDedupDigests: []*leapmuxv1.UsagePriorDedupDigest{
						{
							AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
							DedupKey:      "prior-shared-key",
							TotalTokens:   2000,
							CostUsdMicros: cost,
							SourceOrigin:  origin,
						},
					},
				}, nil
			}
			// Pass 1: shared session key only from prior period.
			priorCost := int64(300_000)
			if workerID == fullTestID("wrk-b---") {
				priorCost = 500_000
			}
			return &leapmuxv1.QueryUsageOverviewResponse{
				SessionKeys:              []string{"1:sess-prior-only"},
				PriorPeriodTotalTokens:   2000,
				PriorPeriodCostUsdMicros: priorCost,
			}, nil
		},
	}
	peer := startUsageFakePeer(t, ipc)

	out := runUsageCLI(t, peer, now, "usage", "overview", "--json")
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	mu.Lock()
	assert.True(t, pass2DigestsOnly, "pass-2 overlap query must set digests_only=true")
	mu.Unlock()

	data := out.Data(t)
	assert.Equal(t, float64(2000), data["prior_period_tokens"])
	assert.Equal(t, float64(500_000), data["prior_period_cost_usd_micros"], "LEAPMUX_LIVE prior digest cost must win over NATIVE_SCAN")

	// TRAPS-5: --limit exceeding math.MaxInt32 must be rejected cleanly.
	limitErr := runUsageCLI(t, peer, now, "usage", "sessions", "--limit", "3000000000")
	assert.NotEqual(t, cli.ExitOK, limitErr.Code)

	// ALTITUDE-6: Burning tab without context_percent omits context_percent in JSON.
	limitsRes := deduplicateAndFormatLimits([]workerLimitsPayload{
		{
			workerID: fullTestID("wrk-a---"),
			burningTabs: []*leapmuxv1.UsageBurningTab{
				{
					AgentId:       "ag-no-ctx",
					AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					TokensPerMin:  5000,
					ContextTokens: 40_000,
					ActiveTurn:    true,
				},
			},
		},
	}, nil)
	require.Len(t, limitsRes.BurningTabs, 1)
	assert.Nil(t, limitsRes.BurningTabs[0].ContextPct)
	assert.Equal(t, int64(40_000), limitsRes.BurningTabs[0].ContextTokens)
}

func TestUsageCLI_OverageTokensAndUnlimitedLimits(t *testing.T) {
	t.Parallel()
	rng := usageRange{Label: "7d", StartRFC3339: "2026-12-14T00:00:00Z", EndRFC3339: "2026-12-21T12:00:00Z"}

	ov := aggregateUsageOverview(rng, "all", []usageWorkerOverview{
		{
			workerID: "w-1",
			resp: &leapmuxv1.QueryUsageOverviewResponse{
				Buckets: []*leapmuxv1.UsageHourlyBucket{
					{
						AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
						ModelId:       "gpt-5.4-codex",
						Tokens: &leapmuxv1.UsageTokenBuckets{
							UncachedInputTokens:      800,
							NonReasoningOutputTokens: 200,
						},
						TotalTokens:   1000,
						OverageTokens: 400,
						TurnCount:     2,
					},
				},
			},
		},
	}, nil)
	assert.Equal(t, int64(400), ov.OverageTokens)
	require.Len(t, ov.Providers, 1)
	assert.Equal(t, int64(400), ov.Providers[0].OverageTokens)
	require.Len(t, ov.Models, 1)
	assert.Equal(t, int64(400), ov.Models[0].OverageTokens)

	sess := mergeUsageSessions([]workerSessionsPayload{
		{
			workerID: "w-1",
			sessions: []*leapmuxv1.UsageSessionSummary{
				{
					AgentSessionId: "s-1",
					AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					Tokens: &leapmuxv1.UsageTokenBuckets{
						UncachedInputTokens: 600,
					},
					OverageTokens: 600,
					TurnCount:     1,
				},
			},
		},
	}, 10, nil)
	require.Len(t, sess.Sessions, 1)
	assert.Equal(t, int64(600), sess.Sessions[0].OverageTokens)

	rem := int64(18_500_000)
	lim := deduplicateAndFormatLimits([]workerLimitsPayload{
		{
			workerID: "w-1",
			snapshots: []*leapmuxv1.UsageQuotaSnapshot{
				{
					AgentProvider:         leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
					BucketKey:             "primary:credits",
					PrimitiveKind:         leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
					Label:                 "Codex Credits",
					AmountRemainingMicros: &rem,
					AmountCurrency:        "USD",
					Status:                leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
					IsUsingOverage:        true,
					ObservedAt:            "2026-12-21T11:59:00Z",
				},
				{
					AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
					BucketKey:     "chat",
					PrimitiveKind: leapmuxv1.UsageQuotaPrimitive_USAGE_QUOTA_PRIMITIVE_CREDIT_BALANCE,
					Label:         "Chat",
					Status:        leapmuxv1.UsageQuotaStatus_USAGE_QUOTA_STATUS_ALLOWED,
					IsUnlimited:   true,
					ObservedAt:    "2026-12-21T11:59:00Z",
				},
			},
		},
	}, nil)
	require.Len(t, lim.Quotas, 2)
	byBucket := map[string]usageQuotaRow{}
	for _, q := range lim.Quotas {
		byBucket[q.BucketKey] = q
	}
	assert.Equal(t, "$18.50 remaining (overage)", byBucket["primary:credits"].Usage)
	assert.True(t, byBucket["primary:credits"].IsUsingOverage)
	assert.False(t, byBucket["primary:credits"].IsUnlimited)
	assert.Equal(t, "Unlimited", byBucket["chat"].Usage)
	assert.True(t, byBucket["chat"].IsUnlimited)
}
