package cmd

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
)

// usageRates holds the prices of 1M tokens in US dollars.
type usageRates struct {
	Input      float64 `json:"input_usd_per_mtok"`
	Output     float64 `json:"output_usd_per_mtok"`
	CacheRead  float64 `json:"cache_read_usd_per_mtok"`
	CacheWrite float64 `json:"cache_write_usd_per_mtok"`
	Reasoning  float64 `json:"reasoning_usd_per_mtok"`
}

// usagePeriod is a price and the UTC day on which it starts.
type usagePeriod struct {
	From string `json:"from,omitempty"`
	usageRates
}

// usagePriceRow holds the texts of the table and the exact numbers behind them. The table shows only fields that have a
// name in the JSON.
type usagePriceRow struct {
	Model         string       `json:"model" table:"MODEL"`
	Name          string       `json:"name,omitempty"`
	Provider      string       `json:"provider"`
	Input         string       `json:"input,omitempty" table:"INPUT"`
	Output        string       `json:"output,omitempty" table:"OUTPUT"`
	CacheRead     string       `json:"cache_read,omitempty" table:"CACHE READ"`
	CacheWrite    string       `json:"cache_write,omitempty" table:"CACHE WRITE"`
	Context       string       `json:"context,omitempty" table:"CONTEXT"`
	Next          string       `json:"next,omitempty" table:"NEXT PRICE,dim"`
	Price         *usagePeriod `json:"price,omitempty"`
	NextPrice     *usagePeriod `json:"next_price,omitempty"`
	ContextWindow int64        `json:"context_window,omitempty"`
}

// usagePriceListRow is the price list that one Worker uses.
type usagePriceListRow struct {
	WorkerID       string `json:"worker_id" table:"WORKER,short"`
	Version        string `json:"version"`
	UpdatedAt      string `json:"updated_at" table:"UPDATED"`
	CheckedAt      string `json:"checked_at,omitempty" table:"CHECKED,dim"`
	RefreshEnabled bool   `json:"refresh_enabled"`
	RetryAfter     string `json:"retry_after,omitempty"`
	Error          string `json:"error,omitempty" table:"ERROR"`
}

type usagePricesResult struct {
	Models         []usagePriceRow      `json:"models"`
	PriceLists     []usagePriceListRow  `json:"price_lists"`
	WorkerWarnings []usageWorkerWarning `json:"worker_warnings,omitempty"`
}

func (r usagePricesResult) QuietLines() []string {
	lines := make([]string, len(r.Models))
	for i, m := range r.Models {
		lines[i] = m.Model
	}
	return lines
}

func newUsagePricesCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "prices [model]",
		Aliases: []string{"models"},
		Short:   "Show the prices and the context windows of models",
		Long: `Show the price list that LeapMux uses to estimate costs, and the context window of each model. The prices are US dollars for 1 million tokens.

A model can have any name that an agent reports for it, such as claude-opus-4-6, opus, or gpt-5-6-terra-medium. The command then shows the model whose price a cost estimate uses. For any other text, it lists the models whose name holds each word. Without a model, it lists the models of all vendors.

The list does not show a price that you set yourself. Such a price wins over the list.

Each Worker downloads a new price list once a day. --refresh checks for one now, at most once a minute. Only your own sign-in can do that, so --refresh needs --hub <url> inside a LeapMux tab. Without --worker, the command asks every online Worker and shows the newest list.`,
		Args: map[string]string{
			"model": "The name of a model, or words to search for. Quote a text with spaces.",
		},
		Examples: []cli.Example{
			{Comment: "Show the price of one model.", Command: "leapmux usage prices claude-opus-4-6"},
			{Comment: "Search for models by words.", Command: `leapmux usage prices "gemini flash"`},
			{Comment: "Check for new prices, and list all models as JSON.", Command: "leapmux usage prices --refresh --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFilterFlag(fs)
			fs.Bool("refresh", false, "check for a new price list on each Worker first")
		},
		Run: runUsagePrices,
	}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

type workerPriceList struct {
	workerID string
	status   *leapmuxv1.ModelCatalogStatus
	// data is empty when the Worker has the version that the command already knows.
	data []byte
}

func runUsagePrices(inv *cli.Invocation) (any, error) {
	query := strings.TrimSpace(inv.Arg("model"))
	s, err := openUsageSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()

	plan, err := resolveUsageWorkers(s)
	if err != nil {
		return nil, err
	}
	lists, warnings, err := collectUsageWorkerResults(plan, fetchPriceLists(s, plan.workerIDs, boolFlag(inv, "refresh")))
	if err != nil {
		if e := cli.FromError(err); e.Code == cli.CodePermissionDenied && boolFlag(inv, "refresh") {
			return nil, e.WithHint("only your own sign-in can refresh the prices; inside a LeapMux tab, pass --hub <url>")
		}
		return nil, err
	}
	emitUsageWarnings(inv, warnings, len(lists))
	catalog, err := newestPriceList(lists)
	if err != nil {
		return nil, err
	}

	day := modelcatalog.DayOf(usageNow(inv.Context))
	models := findPrices(catalog, query, day)
	if len(models) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "the price list has no model %q", query).
			WithHint(`run "leapmux usage prices" to list every model`)
	}
	out := usagePricesResult{
		Models:         make([]usagePriceRow, len(models)),
		PriceLists:     make([]usagePriceListRow, len(lists)),
		WorkerWarnings: warnings,
	}
	for i, m := range models {
		out.Models[i] = priceRow(m, day)
	}
	for i, list := range lists {
		out.PriceLists[i] = usagePriceListRow{
			WorkerID:       list.workerID,
			Version:        list.status.GetVersion(),
			UpdatedAt:      list.status.GetUpdatedAt(),
			CheckedAt:      list.status.GetCheckedAt(),
			RefreshEnabled: list.status.GetRefreshEnabled(),
			RetryAfter:     list.status.GetRetryAt(),
			Error:          list.status.GetLastError(),
		}
		if boolFlag(inv, "refresh") && !list.status.GetRefreshEnabled() && inv.Printer.Format == cli.FormatText {
			_ = inv.Printer.Notice("Worker %s downloads no prices, because model_catalog_refresh is false", cli.ShortID(list.workerID))
		}
	}
	return out, nil
}

// fetchPriceLists reads the price list of each Worker. A list has 1 MB, and the Workers usually have the same one. So the
// first Worker sends its list, and each other Worker sends its own only when it has another version.
func fetchPriceLists(s *session, workerIDs []string, refresh bool) []usageWorkerCallResult[workerPriceList] {
	var known string
	fetch := func(ctx context.Context, workerID string, w workerCall) (workerPriceList, error) {
		if refresh {
			var refreshed leapmuxv1.RefreshModelCatalogResponse
			if err := w.Call(ctx, leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, &leapmuxv1.RefreshModelCatalogRequest{}, &refreshed); err != nil {
				return workerPriceList{}, err
			}
		}
		var resp leapmuxv1.GetModelCatalogResponse
		err := w.Call(ctx, leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure, &leapmuxv1.GetModelCatalogRequest{KnownVersion: known}, &resp)
		return workerPriceList{workerID: workerID, status: resp.GetStatus(), data: resp.GetCatalogJsonGzip()}, err
	}
	first := min(1, len(workerIDs))
	results := fanOutUsageWorkers(s.ctx, s.c, workerIDs[:first], fetch)
	if first > 0 && results[0].err == nil {
		known = results[0].value.status.GetVersion()
	}
	return append(results, fanOutUsageWorkers(s.ctx, s.c, workerIDs[first:], fetch)...)
}

// newestPriceList reads the newest list. A Worker without a connection to the server of the catalog keeps an old one.
func newestPriceList(lists []workerPriceList) (*modelcatalog.Catalog, error) {
	var newest []byte
	var newestAt time.Time
	for _, list := range lists {
		if at := parseRFC3339Loose(list.status.GetUpdatedAt()); len(list.data) > 0 && (newest == nil || at.After(newestAt)) {
			newest, newestAt = list.data, at
		}
	}
	if newest == nil {
		return nil, cli.Newf(cli.CodeUnavailable, "no Worker sent a price list")
	}
	catalog, err := modelcatalog.Parse(newest)
	if err != nil {
		return nil, cli.Wrap(cli.CodeInternal, err, "read the price list")
	}
	return catalog, nil
}

func findPrices(catalog *modelcatalog.Catalog, query string, day modelcatalog.Day) []modelcatalog.Model {
	if query != "" {
		if found, ok := catalog.Find(query, day); ok {
			return []modelcatalog.Model{found}
		}
	}
	return catalog.Search(query, day)
}

func priceRow(m modelcatalog.Model, day modelcatalog.Day) usagePriceRow {
	row := usagePriceRow{
		Model:         m.Key,
		Name:          m.Name,
		Provider:      m.Provider,
		ContextWindow: m.ContextWindow,
	}
	if m.ContextWindow > 0 {
		row.Context = formatGroupedDecimal(strconv.FormatInt(m.ContextWindow, 10))
	}
	for _, price := range m.Prices {
		if price.From > day {
			row.NextPrice = pricePeriod(price)
			row.Next = string(price.From) + ": " + formatRate(row.NextPrice.Input) + " / " + formatRate(row.NextPrice.Output)
			break
		}
		row.Price = pricePeriod(price)
	}
	if row.Price != nil {
		row.Input = formatRate(row.Price.Input)
		row.Output = formatRate(row.Price.Output)
		row.CacheRead = formatRate(row.Price.CacheRead)
		row.CacheWrite = formatRate(row.Price.CacheWrite)
	}
	return row
}

func pricePeriod(p modelcatalog.Price) *usagePeriod {
	usd := func(micros int64) float64 { return float64(micros) / 1e6 }
	return &usagePeriod{From: string(p.From), usageRates: usageRates{
		Input:      usd(p.Rates.InputUSDPerMtokMicros),
		Output:     usd(p.Rates.OutputUSDPerMtokMicros),
		CacheRead:  usd(p.Rates.CacheReadUSDPerMtokMicros),
		CacheWrite: usd(p.Rates.CacheWriteUSDPerMtokMicros),
		Reasoning:  usd(p.Rates.ReasoningUSDPerMtokMicros),
	}}
}

// formatRate writes a price with two decimals, or with more when the price has more, such as $0.075.
func formatRate(usd float64) string {
	exact := strconv.FormatFloat(usd, 'f', -1, 64)
	if _, decimals, _ := strings.Cut(exact, "."); len(decimals) < 2 {
		exact = strconv.FormatFloat(usd, 'f', 2, 64)
	}
	return "$" + formatGroupedDecimal(exact)
}
