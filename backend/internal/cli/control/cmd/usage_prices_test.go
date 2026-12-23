package cmd

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog/modelcatalogtest"
)

var pricesNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

// priceList returns a list in which claude-opus-5-6 costs input dollars for 1M input tokens.
func priceList(t *testing.T, updatedAt string, input int) []byte {
	t.Helper()
	return modelcatalogtest.Compress(t, fmt.Sprintf(`{
		"schemaVersion": 1, "version": "v-%[1]s", "updatedAt": %[1]q,
		"vendors": ["anthropic", "google"],
		"providers": {"anthropic": {"name": "Anthropic"}, "google": {"name": "Google"}},
		"models": {
			"anthropic/claude-opus-5-6": {"provider": "anthropic", "id": "claude-opus-5-6", "name": "Claude Opus 5.6", "limits": {"context": 1000000}, "prices": [{"usdPerMtok": {"input": %[2]d, "output": 20, "cacheRead": 0.2, "cacheWrite": 5}}]},
			"google/gemini-3.8-flash": {"provider": "google", "id": "gemini-3.8-flash", "name": "Gemini 3.8 Flash", "prices": [{"usdPerMtok": {"input": 0.75, "output": 3.75, "cacheRead": 0.075}}, {"from": "2027-01-01", "usdPerMtok": {"input": 1.5, "output": 7.5}}]}
		},
		"names": {"claude-opus-5-6": "anthropic/claude-opus-5-6", "opus": "anthropic/claude-opus-5-6", "gemini-3.8-flash": "google/gemini-3.8-flash"}
	}`, updatedAt, input))
}

// catalogWorker answers GetModelCatalog as a Worker does: without the data when the caller has its version.
func catalogWorker(req *leapmuxv1.GetModelCatalogRequest, updatedAt string, data []byte) *leapmuxv1.InnerRpcResponse {
	resp := &leapmuxv1.GetModelCatalogResponse{Status: &leapmuxv1.ModelCatalogStatus{
		Version: "v-" + updatedAt, UpdatedAt: updatedAt, CheckedAt: updatedAt, RefreshEnabled: true,
	}}
	if req.GetKnownVersion() != resp.Status.Version {
		resp.CatalogJsonGzip = data
	}
	return marshalUsageReply(resp)
}

func onlineWorkers(ids ...string) []*leapmuxv1.Worker {
	workers := make([]*leapmuxv1.Worker, len(ids))
	for i, id := range ids {
		workers[i] = &leapmuxv1.Worker{Id: id, Online: true}
	}
	return workers
}

// pricesOfOneWorker runs `leapmux usage prices` against one Worker with the list of today.
func pricesOfOneWorker(t *testing.T, args ...string) cliOutcome {
	t.Helper()
	const today = "2026-12-24T06:00:00Z"
	data := priceList(t, today, 4)
	ipc := &usageFakeIPC{
		workers: onlineWorkers(fullTestID("wrk-one-")),
		onCatalog: func(_ string, req *leapmuxv1.GetModelCatalogRequest) *leapmuxv1.InnerRpcResponse {
			return catalogWorker(req, today, data)
		},
	}
	return runUsageCLI(t, startUsageFakePeer(t, ipc), pricesNow, append([]string{"usage", "prices"}, args...)...)
}

func modelNames(data map[string]any) []string {
	var names []string
	for _, m := range data["models"].([]any) {
		names = append(names, m.(map[string]any)["model"].(string))
	}
	return names
}

func TestUsagePrices_ShowsTheModelOfAName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claude-opus-5-6", "opus", "claude-opus-5.6-high"} {
		data := pricesOfOneWorker(t, name, "--json").Data(t)
		assert.Equal(t, []any{map[string]any{
			"model": "anthropic/claude-opus-5-6", "name": "Claude Opus 5.6", "provider": "Anthropic", "context_window": 1e6,
			"input": "$4.00", "output": "$20.00", "cache_read": "$0.20", "cache_write": "$5.00", "context": "1,000,000",
			"price": map[string]any{
				"input_usd_per_mtok": 4.0, "output_usd_per_mtok": 20.0, "cache_read_usd_per_mtok": 0.2,
				"cache_write_usd_per_mtok": 5.0, "reasoning_usd_per_mtok": 20.0,
			},
		}}, data["models"], name)
		assert.Equal(t, "2026-12-24T06:00:00Z", data["price_lists"].([]any)[0].(map[string]any)["updated_at"])
	}
}

func TestUsagePrices_SearchesForWordsAndListsAll(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"google/gemini-3.8-flash"}, modelNames(pricesOfOneWorker(t, "flash gemini", "--json").Data(t)))
	assert.Equal(t, []string{"anthropic/claude-opus-5-6", "google/gemini-3.8-flash"}, modelNames(pricesOfOneWorker(t, "--json").Data(t)))
	assert.Equal(t, "anthropic/claude-opus-5-6\ngoogle/gemini-3.8-flash\n", pricesOfOneWorker(t, "--quiet").Stdout)

	unknown := pricesOfOneWorker(t, "no such model")
	assert.NotEqual(t, cli.ExitOK, unknown.Code)
	assert.Contains(t, unknown.Stderr, `the price list has no model "no such model"`)
	assert.Contains(t, unknown.Stderr, "leapmux usage prices")
}

func TestUsagePrices_TableShowsTheNextPrice(t *testing.T) {
	t.Parallel()
	out := pricesOfOneWorker(t)
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Regexp(t, `anthropic/claude-opus-5-6\s+\$4\.00\s+\$20\.00\s+\$0\.20\s+\$5\.00\s+1,000,000`, out.Stdout)
	assert.Regexp(t, `google/gemini-3\.8-flash\s+\$0\.75\s+\$3\.75\s+\$0\.075\s+\$0\.75\s+-\s+2027-01-01: \$1\.50 / \$7\.50`, out.Stdout)
	assert.Contains(t, out.Stdout, "2026-12-24")

	next := pricesOfOneWorker(t, "gemini-3.8-flash", "--json").Data(t)["models"].([]any)[0].(map[string]any)["next_price"].(map[string]any)
	assert.Equal(t, "2027-01-01", next["from"])
	assert.InDelta(t, 1.5, next["input_usd_per_mtok"], 1e-9)
}

func TestUsagePrices_ReadsEachListOnceAndShowsTheNewest(t *testing.T) {
	t.Parallel()
	const older, newer = "2026-12-20T06:00:00Z", "2026-12-24T06:00:00Z"
	first, same, stale, old := fullTestID("wrk-one-"), fullTestID("wrk-two-"), fullTestID("wrk-three-"), fullTestID("wrk-four-")
	lists := map[string][]byte{newer: priceList(t, newer, 4), older: priceList(t, older, 9)}
	sent := make(chan string, 8)
	ipc := &usageFakeIPC{
		workers: onlineWorkers(first, same, stale, old),
		onCatalog: func(workerID string, req *leapmuxv1.GetModelCatalogRequest) *leapmuxv1.InnerRpcResponse {
			updatedAt := newer
			switch workerID {
			case stale:
				updatedAt = older
			case old:
				return usageRPCError(codes.Unimplemented, "unknown method")
			}
			if req.GetKnownVersion() != "v-"+updatedAt {
				sent <- workerID
			}
			return catalogWorker(req, updatedAt, lists[updatedAt])
		},
	}
	data := runUsageCLI(t, startUsageFakePeer(t, ipc), pricesNow, "usage", "prices", "opus", "--json").Data(t)
	close(sent)
	var senders []string
	for id := range sent {
		senders = append(senders, id)
	}
	assert.ElementsMatch(t, []string{first, stale}, senders, "a Worker with the known version sends no list")
	price := data["models"].([]any)[0].(map[string]any)["price"].(map[string]any)
	assert.InDelta(t, 4, price["input_usd_per_mtok"], 1e-9, "the newest list wins")
	assert.Len(t, data["price_lists"], 3)
	require.Len(t, data["worker_warnings"], 1)
	assert.Equal(t, old, data["worker_warnings"].([]any)[0].(map[string]any)["worker_id"])
}

func TestUsagePrices_RefreshChecksBeforeItReads(t *testing.T) {
	t.Parallel()
	worker := fullTestID("wrk-one-")
	const before, after = "2026-12-20T06:00:00Z", "2026-12-24T06:00:00Z"
	updatedAt, input := before, 9
	ipc := &usageFakeIPC{
		workers: onlineWorkers(worker),
		onCatalogRefresh: func(string) *leapmuxv1.InnerRpcResponse {
			updatedAt, input = after, 4
			return marshalUsageReply(&leapmuxv1.RefreshModelCatalogResponse{})
		},
	}
	ipc.onCatalog = func(_ string, req *leapmuxv1.GetModelCatalogRequest) *leapmuxv1.InnerRpcResponse {
		return catalogWorker(req, updatedAt, priceList(t, updatedAt, input))
	}
	peer := startUsageFakePeer(t, ipc)
	price := func(args ...string) any {
		data := runUsageCLI(t, peer, pricesNow, append([]string{"usage", "prices", "opus", "--json"}, args...)...).Data(t)
		return data["models"].([]any)[0].(map[string]any)["price"].(map[string]any)["input_usd_per_mtok"]
	}
	assert.InDelta(t, 9, price(), 1e-9)
	assert.InDelta(t, 4, price("--refresh"), 1e-9)
	assert.Equal(t, []string{
		"worker." + leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure,
		"worker." + leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure,
		"worker." + leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure,
	}, ipc.workerCalls[worker])
}

func TestUsagePrices_ReportsWhyARefreshDidNothing(t *testing.T) {
	t.Parallel()
	const today = "2026-12-24T06:00:00Z"
	status := &leapmuxv1.ModelCatalogStatus{Version: "v", UpdatedAt: today}
	ipc := &usageFakeIPC{
		workers: onlineWorkers(fullTestID("wrk-one-")),
		onCatalogRefresh: func(string) *leapmuxv1.InnerRpcResponse {
			return marshalUsageReply(&leapmuxv1.RefreshModelCatalogResponse{})
		},
		onCatalog: func(string, *leapmuxv1.GetModelCatalogRequest) *leapmuxv1.InnerRpcResponse {
			return marshalUsageReply(&leapmuxv1.GetModelCatalogResponse{Status: status, CatalogJsonGzip: priceList(t, today, 4)})
		},
	}
	peer := startUsageFakePeer(t, ipc)
	disabled := runUsageCLI(t, peer, pricesNow, "usage", "prices", "opus", "--refresh")
	require.Equal(t, cli.ExitOK, disabled.Code, disabled.Stderr)
	assert.Contains(t, disabled.Stderr, "model_catalog_refresh is false")
	assert.NotContains(t, runUsageCLI(t, peer, pricesNow, "usage", "prices", "opus").Stderr, "model_catalog_refresh")

	status.RefreshEnabled, status.LastError = true, "404 Not Found"
	failed := runUsageCLI(t, peer, pricesNow, "usage", "prices", "opus", "--refresh")
	require.Equal(t, cli.ExitOK, failed.Code, "the Worker keeps its list")
	assert.Contains(t, failed.Stdout, "404 Not Found")
	assert.Contains(t, failed.Stdout, "$4.00")

	// A call from a LeapMux tab cannot refresh.
	ipc.onCatalogRefresh = func(string) *leapmuxv1.InnerRpcResponse {
		return usageRPCError(codes.PermissionDenied, "refreshing the model catalog requires a direct account with agent:write scope")
	}
	refused := runUsageCLI(t, peer, pricesNow, "usage", "prices", "--refresh")
	assert.NotEqual(t, cli.ExitOK, refused.Code)
	assert.Contains(t, refused.Stderr, "--hub <url>")
}

func TestUsagePrices_NeedsAnAnswerOfAWorker(t *testing.T) {
	t.Parallel()
	offline := &usageFakeIPC{workers: []*leapmuxv1.Worker{{Id: fullTestID("wrk-one-")}}}
	out := runUsageCLI(t, startUsageFakePeer(t, offline), pricesNow, "usage", "prices")
	assert.NotEqual(t, cli.ExitOK, out.Code)
	assert.Contains(t, out.Stderr, "no Worker sent a price list")

	damaged := &usageFakeIPC{
		workers: onlineWorkers(fullTestID("wrk-one-")),
		onCatalog: func(string, *leapmuxv1.GetModelCatalogRequest) *leapmuxv1.InnerRpcResponse {
			return marshalUsageReply(&leapmuxv1.GetModelCatalogResponse{Status: &leapmuxv1.ModelCatalogStatus{}, CatalogJsonGzip: []byte("damaged")})
		},
	}
	out = runUsageCLI(t, startUsageFakePeer(t, damaged), pricesNow, "usage", "prices")
	assert.NotEqual(t, cli.ExitOK, out.Code)
	assert.Contains(t, out.Stderr, "read the price list")
}

func TestPriceRowOfAModelWithoutAPrice(t *testing.T) {
	t.Parallel()
	future := modelcatalog.Price{From: "2027-01-01", Rates: modelcatalog.Rates{InputUSDPerMtokMicros: 1_500_000, OutputUSDPerMtokMicros: 7_500_000}}
	assert.Equal(t, usagePriceRow{Model: "a/b", Provider: "A"}, priceRow(modelcatalog.Model{Key: "a/b", Provider: "A"}, "2026-12-24"))
	row := priceRow(modelcatalog.Model{Key: "a/b", Provider: "A", Prices: []modelcatalog.Price{future}}, "2026-12-31")
	assert.Nil(t, row.Price, "the price starts tomorrow")
	assert.Equal(t, "2027-01-01: $1.50 / $7.50", row.Next)
	row = priceRow(modelcatalog.Model{Key: "a/b", Provider: "A", Prices: []modelcatalog.Price{future}}, "2027-01-01")
	assert.Equal(t, "$1.50", row.Input)
	assert.Empty(t, row.Next)
}

func TestFormatRate(t *testing.T) {
	t.Parallel()
	for usd, want := range map[float64]string{0: "$0.00", 4: "$4.00", 0.2: "$0.20", 0.075: "$0.075", 0.0000125: "$0.0000125", 1234.5: "$1,234.50"} {
		assert.Equal(t, want, formatRate(usd))
	}
}
